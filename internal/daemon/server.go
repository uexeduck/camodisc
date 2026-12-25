// Package daemon is the long-lived camodisc HTTP daemon.
//
// It holds one browser session (created lazily through browser.LoginFromCreds)
// and a pool with one page per channel. Server.mu guards only session lifecycle
// (login/close); page operations are serialized per channel by the page pool,
// because a Playwright page is not safe for concurrent use while distinct
// pages in the same context are independent. JSON is marshaled only at the
// HTTP boundary; the operations backend speaks the Go packages' structs.
package daemon

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/uexeduck/camodisc/internal/browser"
	"github.com/uexeduck/camodisc/internal/telemetry"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// Options are the stored login/session settings used whenever the daemon opens
// its browser session lazily.
type Options struct {
	CredsPath   string
	SessionPath string
	Headless    bool
	Humanize    bool

	// AllowWriteTools lets POST /tools/{name} invoke write-scope tools without
	// the X-Camodisc-Allow-Write: true confirmation header. Default false.
	AllowWriteTools bool
	// AuditLogPath is the send-side JSONL audit ledger path. Empty selects
	// DefaultAuditLogPath (./camodisc-audit.jsonl).
	AuditLogPath string
	// AuditLogDisabled turns the audit ledger off entirely (tests).
	AuditLogDisabled bool
	// TraceNetwork enables network/timing telemetry collection and
	// GET /debug/network. When false, Server.Telemetry is nil.
	TraceNetwork bool
	// IdlePageTTL is how long an unused pooled channel page may sit before
	// an acquire sweep closes it. Zero selects DefaultIdlePageTTL (5m);
	// negative disables idle eviction.
	IdlePageTTL time.Duration
	// DomMode routes message mutations through the Discord web UI instead of
	// direct REST calls. Verification readbacks may still use REST reads.
	// See camodisc.Options.DomMode for the routed operations and exceptions.
	DomMode bool
	// DisablePprof omits /debug/pprof/heap and /debug/pprof/profile from the
	// HTTP mux. /debug/memory remains enabled.
	DisablePprof bool
}

// Server is the daemon: one lazily opened browser session, an operations
// backend bound to it, and the HTTP handler that exposes both.
type Server struct {
	mu      sync.Mutex
	session *browser.Session
	ops     Ops
	cfg     Options
	token   string

	// Tools is the public extensibility seam: GET /tools lists it and
	// POST /tools/{name} invokes a registered tool. A nil registry behaves as
	// an empty one.
	Tools *ToolRegistry

	// Ledger is the append-only send-side audit log used by liveOps wrappers.
	Ledger *AuditLedger

	// AllowWriteTools mirrors Options.AllowWriteTools and lets callers flip
	// write-scope tool confirmation on at runtime.
	AllowWriteTools bool

	// DomMode mirrors Options.DomMode: message mutations (edit, delete, reply,
	// react, unreact, pin, unpin, poll create/vote, thread creation from a
	// message) go through the Discord web UI.
	DomMode bool

	// Telemetry is the network/timing collector. It is nil unless
	// Options.TraceNetwork was set when the server was created.
	Telemetry *telemetry.Collector

	// Seams for tests (and only for tests). Production uses browser.LoginFromCreds
	// and constructs liveOps around the resulting session.
	loginFn     func(browser.LoginOptions) (*browser.Session, error)
	opsFactory  func(*browser.Session) Ops
	probeAuth   func(*browser.Session) bool
	refreshAuth func(*browser.Session) error
}

// State is the JSON written to the state file so clients can find the port and
// authenticate to the daemon.
type State struct {
	Port  int    `json:"port"`
	PID   int    `json:"pid"`
	Token string `json:"token"`
}

// New builds a Server with a fresh random bearer token.
func New(opts Options) (*Server, error) {
	if opts.CredsPath == "" {
		opts.CredsPath = browser.DefaultCredsPath()
	}
	if opts.SessionPath == "" {
		opts.SessionPath = browser.DefaultSessionPath()
	}
	token, err := randomToken()
	if err != nil {
		return nil, err
	}
	var tel *telemetry.Collector
	if opts.TraceNetwork {
		tel = telemetry.New()
	}
	s := &Server{
		cfg:             opts,
		token:           token,
		Tools:           NewToolRegistry(),
		Ledger:          newAuditLedger(opts.AuditLogPath, opts.AuditLogDisabled),
		AllowWriteTools: opts.AllowWriteTools,
		DomMode:         opts.DomMode,
		Telemetry:       tel,
		loginFn: func(o browser.LoginOptions) (*browser.Session, error) {
			return browser.LoginFromCreds(o)
		},
	}
	s.opsFactory = func(sess *browser.Session) Ops {
		return newLiveOpsWithDomMode(sess, s.Ledger, opts.IdlePageTTL, opts.DomMode)
	}
	s.probeAuth = func(sess *browser.Session) bool {
		if sess == nil || sess.Page == nil {
			return true
		}
		return browser.ProbeAuthenticated(sess.Page)
	}
	s.refreshAuth = func(sess *browser.Session) error {
		if sess == nil || sess.Page == nil {
			return errors.New("refresh session token: no browser page")
		}
		return browser.RefreshSessionToken(sess.Page)
	}
	return s, nil
}
func randomToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate bearer token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// Token returns the bearer token clients must send in Authorization.
func (s *Server) Token() string { return s.token }

// Close closes the browser session, if one was opened. It resets the page pool
// first, which waits for in-flight page operations (including a /watch stream)
// to release their channel locks.
func (s *Server) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	closeOps(s.ops)
	if s.session != nil {
		s.session.Close()
		s.session = nil
	}
	s.ops = nil
}

// closeOps resets a page-pool-backed Ops implementation, closing its pooled
// pages before the browser session they belong to is closed.
func closeOps(ops Ops) {
	if c, ok := ops.(interface{ Close() }); ok {
		c.Close()
	}
}

// errSessionRecovered is returned to non-retryable (mutation) requests when
// the dead session was replaced during this request. The caller must retry
// explicitly so a send is never silently executed twice.
var errSessionRecovered = errors.New("session recovered; retry request")

// supervisedOps is implemented by backends that can report whether their
// browser session still answers. liveOps implements it with a short page ping;
// test backends may implement it to simulate a dead session.
type supervisedOps interface {
	sessionAlive() bool
}

// opsForRequest returns the operations backend, opening the session on first
// use. Server.mu is released before the caller runs its page operation so slow
// reads and long /watch streams do not block other channels.
//
// Crash supervision: when ensureLocked finds the session dead it closes the
// old session/ops, logs in once more with the stored options and rebuilds the
// page pool. Read-only handlers pass retryable=true and run on the fresh
// session (a single logical retry). Mutating handlers pass retryable=false and
// receive errSessionRecovered instead of running, so they never double-send.
func (s *Server) opsForRequest(retryable bool) (Ops, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ops, recovered, err := s.ensureLocked()
	if err != nil {
		return nil, err
	}
	if recovered && !retryable {
		return nil, errSessionRecovered
	}
	return ops, nil
}

// DescribeSession reports what the saved session file contains.
func (s *Server) DescribeSession() map[string]any {
	return browser.DescribeSession(s.cfg.SessionPath)
}

// EnsureLogin opens the browser session now instead of on the first request.
func (s *Server) EnsureLogin() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _, err := s.ensureLocked()
	return err
}
func loginOptionsFor(cfg Options, tel *telemetry.Collector) browser.LoginOptions {
	opts := browser.LoginOptions{
		CredsPath:   cfg.CredsPath,
		Headless:    cfg.Headless,
		Humanize:    cfg.Humanize,
		SessionPath: cfg.SessionPath,
		// A daemon has no interactive stdin to press Enter on; waiting for a
		// human would hang the login handler forever.
		NoWait: true,
		// Daemon sessions are bot sessions: block images (ProfileBot).
		Launch: browser.LaunchOptions{}.WithProfile(browser.ProfileBot),
	}
	opts.Launch.Telemetry = tel
	// ExecutablePath stays empty here: the browser finder applies the
	// documented order (CAMOUFOX_EXECUTABLE_PATH, then CAMOUFOX_BIN, then
	// XDG install locations, then PATH) at launch time.
	return opts
}

// ensureLocked returns the operations backend, opening the browser session on
// first use. The caller must hold s.mu. The second result reports whether a
// dead session was recovered during this call.
//
// Crash supervision lives here rather than in every Ops method: a backend that
// implements supervisedOps is pinged once per request; a dead session is
// closed (closeOps resets the page pool first), re-logged-in once through the
// stored loginFn/options, and rebuilt via opsFactory. Recovery is attempted at
// most once per call. Whether the caller's operation may run on the fresh
// session is decided in opsForRequest.
func (s *Server) ensureLocked() (Ops, bool, error) {
	// A pre-injected backend (tests) wins and needs no browser.
	if s.ops != nil {
		if sup, ok := s.ops.(supervisedOps); ok {
			if !sup.sessionAlive() {
				return s.recoverLocked()
			}
			if !s.sessionUsableLocked() {
				return s.recoverLocked()
			}
		}
		return s.ops, false, nil
	}
	sess, err := s.loginFn(loginOptionsFor(s.cfg, s.Telemetry))
	if err != nil {
		return nil, false, err
	}
	if sess == nil {
		return nil, false, errors.New("login returned no session")
	}
	s.session = sess
	ops := s.opsFactory(sess)
	if ops == nil {
		sess.Close()
		s.session = nil
		return nil, false, errors.New("login produced no operations backend")
	}
	s.ops = ops
	if sup, ok := ops.(supervisedOps); ok {
		if !sup.sessionAlive() {
			// The freshly opened session is already unusable; recover once.
			return s.recoverLocked()
		}
		if !s.sessionUsableLocked() {
			return s.recoverLocked()
		}
	}
	return ops, false, nil
}

// sessionUsableLocked probes the live session's authentication state. When
// the page ping succeeds but whoami rejects the token, it calls
// RefreshSessionToken once before declaring the session dead. The caller must
// hold s.mu.
func (s *Server) sessionUsableLocked() bool {
	if s.session == nil || s.probeAuth == nil {
		return true
	}
	if s.probeAuth(s.session) {
		return true
	}
	if s.refreshAuth == nil {
		return false
	}
	if err := s.refreshAuth(s.session); err == nil {
		return true
	}
	return false
}

// recoverLocked replaces a dead session: it closes the old ops (page pool)
// and browser session, then logs in once more with the stored options and
// builds a fresh backend. The caller must hold s.mu.
func (s *Server) recoverLocked() (Ops, bool, error) {
	if s.loginFn == nil {
		return nil, false, errors.New("session is dead and no login function is available")
	}
	closeOps(s.ops)
	if s.session != nil {
		s.session.Close()
		s.session = nil
	}
	s.ops = nil

	sess, err := s.loginFn(loginOptionsFor(s.cfg, s.Telemetry))
	if err != nil {
		return nil, false, fmt.Errorf("recover dead session: %w", err)
	}
	if sess == nil {
		return nil, false, errors.New("recover dead session: login returned no session")
	}
	s.session = sess
	ops := s.opsFactory(sess)
	if ops == nil {
		sess.Close()
		s.session = nil
		return nil, false, errors.New("recover dead session: login produced no operations backend")
	}
	s.ops = ops
	return ops, true, nil
}

// WriteState writes the state file atomically enough for its purpose: create,
// write, restrict permissions, then rename into place.
func WriteState(path string, st State) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// RemoveState deletes the state file, ignoring a missing one.
func RemoveState(path string) {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		// Nothing useful to do on shutdown; the path was our own file.
		_ = err
	}
}

// Handler returns the HTTP handler. Every endpoint except GET /health requires
// Authorization: Bearer <token>.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("POST /login", s.handleLogin)
	mux.HandleFunc("POST /whoami", s.handleWhoAmI)
	mux.HandleFunc("POST /read", s.handleRead)
	mux.HandleFunc("POST /latest", s.handleLatest)
	mux.HandleFunc("POST /send", s.handleSend)
	mux.HandleFunc("POST /typing", s.handleTyping)
	mux.HandleFunc("POST /delete", s.handleDelete)
	mux.HandleFunc("POST /react", s.handleReact)
	mux.HandleFunc("POST /unreact", s.handleUnreact)
	mux.HandleFunc("POST /edit", s.handleEdit)
	mux.HandleFunc("POST /reply", s.handleReply)
	mux.HandleFunc("POST /poll", s.handlePoll)
	mux.HandleFunc("POST /poll/vote", s.handlePollVote)
	mux.HandleFunc("POST /poll/results", s.handlePollResults)
	mux.HandleFunc("POST /poll/voters", s.handlePollVoters)
	mux.HandleFunc("POST /pin", s.handlePin)
	mux.HandleFunc("POST /pins", s.handlePins)
	mux.HandleFunc("POST /guilds", s.handleGuilds)
	mux.HandleFunc("POST /channels", s.handleChannels)
	mux.HandleFunc("POST /search", s.handleSearch)
	mux.HandleFunc("POST /dm", s.handleDM)
	mux.HandleFunc("POST /dm/group", s.handleGroupDM)
	mux.HandleFunc("POST /sticker", s.handleSticker)
	mux.HandleFunc("POST /presence", s.handlePresence)
	mux.HandleFunc("POST /threads", s.handleThreadCreate)
	mux.HandleFunc("POST /threads/from", s.handleThreadCreateFrom)
	mux.HandleFunc("POST /threads/list", s.handleThreads)
	mux.HandleFunc("POST /threads/join", s.handleThreadJoin)
	mux.HandleFunc("POST /attach", s.handleAttach)
	mux.HandleFunc("POST /slash", s.handleSlash)
	mux.HandleFunc("POST /export", s.handleExport)
	mux.HandleFunc("POST /watch", s.handleWatch)
	mux.HandleFunc("GET /session-info", s.handleSessionInfo)
	mux.HandleFunc("GET /tools", s.handleToolsList)
	mux.HandleFunc("POST /tools/{name}", s.handleToolInvoke)
	mux.HandleFunc("GET /debug/memory", s.handleMemory)
	mux.HandleFunc("GET /debug/network", s.handleNetwork)
	if !s.cfg.DisablePprof {
		heapHandler, profileHandler := pprofHandlers()
		mux.Handle("GET /debug/pprof/heap", heapHandler)
		mux.Handle("GET /debug/pprof/profile", profileHandler)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			mux.ServeHTTP(w, r)
			return
		}
		if !s.authorized(r) {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		mux.ServeHTTP(w, r)
	})
}
func (s *Server) authorized(r *http.Request) bool {
	header := r.Header.Get("Authorization")
	want := "Bearer " + s.token
	return subtle.ConstantTimeCompare([]byte(header), []byte(want)) == 1
}
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// writeRequestError maps a missing/invalid login to the daemon's stable 401
// login_required response so clients can tell "run camodisc setup" apart from
// internal failures.
func writeRequestError(w http.ResponseWriter, err error) {
	if browser.IsLoginRequired(err) {
		writeError(w, http.StatusUnauthorized, "login_required: run camodisc setup")
		return
	}
	writeError(w, http.StatusInternalServerError, err.Error())
}
func decodeJSON(r *http.Request, dst any, optional bool) error {
	if r.Body == nil {
		if optional {
			return nil
		}
		return errors.New("request body is required")
	}
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		if optional && errors.Is(err, io.EOF) {
			return nil
		}
		return fmt.Errorf("invalid JSON: %w", err)
	}
	return nil
}
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type loginRequest struct {
	CredsPath string `json:"credsPath"`
	Headless  *bool  `json:"headless"`
	Humanize  *bool  `json:"humanize"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	defer s.beginPhase("login")()
	var req loginRequest
	if err := decodeJSON(r, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg := s.cfg
	if req.CredsPath != "" {
		cfg.CredsPath = strings.TrimSpace(req.CredsPath)
		if cfg.CredsPath == "" {
			writeError(w, http.StatusBadRequest, "credsPath must not be empty")
			return
		}
	}
	if req.Headless != nil {
		cfg.Headless = *req.Headless
	}
	if req.Humanize != nil {
		cfg.Humanize = *req.Humanize
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	closeOps(s.ops)
	if s.session != nil {
		s.session.Close()
		s.session = nil
	}
	s.ops = nil
	oldCfg := s.cfg
	s.cfg = cfg
	if _, _, err := s.ensureLocked(); err != nil {
		s.cfg = oldCfg
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
func (s *Server) handleSessionInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.DescribeSession())
}
