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
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/uexeduck/camodisc/internal/browser"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/export"
	"github.com/uexeduck/camodisc/internal/messaging"
	"github.com/uexeduck/camodisc/internal/telemetry"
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
		Telemetry:       tel,
		loginFn: func(o browser.LoginOptions) (*browser.Session, error) {
			return browser.LoginFromCreds(o)
		},
	}
	s.opsFactory = func(sess *browser.Session) Ops {
		return newLiveOpsWithIdleTTL(sess, s.Ledger, opts.IdlePageTTL)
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
	if bin := strings.TrimSpace(os.Getenv("CAMOUFOX_BIN")); bin != "" {
		opts.Launch.ExecutablePath = bin
	}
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
	heapHandler, profileHandler := pprofHandlers()
	mux.Handle("GET /debug/pprof/heap", heapHandler)
	mux.Handle("GET /debug/pprof/profile", profileHandler)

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

func (s *Server) handleWhoAmI(w http.ResponseWriter, r *http.Request) {
	defer s.beginPhase("whoami")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	user, err := ops.WhoAmI(r.Context())
	if err != nil {
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, user)
}

type readRequest struct {
	URL   string `json:"url"`
	Limit *int   `json:"limit"`
	API   bool   `json:"api"`
}

func (s *Server) handleRead(w http.ResponseWriter, r *http.Request) {
	var req readRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.Limit != nil && *req.Limit < 0 {
		writeError(w, http.StatusBadRequest, "limit must be non-negative")
		return
	}

	defer s.beginPhase("read")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	msgs, err := ops.Read(r.Context(), req.URL, req.Limit, req.API)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if msgs == nil {
		msgs = []discord.Message{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": msgs})
}

type urlRequest struct {
	URL string `json:"url"`
}

func (s *Server) handleLatest(w http.ResponseWriter, r *http.Request) {
	var req urlRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}

	defer s.beginPhase("latest")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	msg, err := ops.Latest(r.Context(), req.URL)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if msg == nil {
		writeError(w, http.StatusNotFound, "no messages")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": msg})
}

type sendRequest struct {
	URL  string `json:"url"`
	Text string `json:"text"`
}

func (s *Server) handleSend(w http.ResponseWriter, r *http.Request) {
	var req sendRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.Text == "" {
		writeError(w, http.StatusBadRequest, "text is required")
		return
	}

	defer s.beginPhase("send")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	msg, err := ops.Send(r.Context(), req.URL, req.Text)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if msg == nil {
		writeError(w, http.StatusInternalServerError, "message was not sent")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": msg})
}

func (s *Server) handleTyping(w http.ResponseWriter, r *http.Request) {
	var req urlRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}

	defer s.beginPhase("typing")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	ok, err := ops.Typing(r.Context(), req.URL)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": ok})
}

type deleteRequest struct {
	URL string   `json:"url"`
	IDs []string `json:"ids"`
	Yes bool     `json:"yes"`
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	var req deleteRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	ids := make([]string, 0, len(req.IDs))
	for _, id := range req.IDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			ids = append(ids, trimmed)
		}
	}
	if len(ids) == 0 {
		writeError(w, http.StatusBadRequest, "ids is required")
		return
	}
	// Same guard as the CLI's --yes: without confirmation, list nothing and
	// delete nothing.
	if !req.Yes {
		writeError(w, http.StatusConflict, "deleting messages requires yes=true")
		return
	}

	defer s.beginPhase("delete")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	deleted, err := ops.Delete(r.Context(), req.URL, ids)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"deleted": deleted})
}

type reactRequest struct {
	URL       string `json:"url"`
	MessageID string `json:"messageId"`
	Emoji     string `json:"emoji"`
}

func (s *Server) handleReact(w http.ResponseWriter, r *http.Request) {
	var req reactRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.MessageID = strings.TrimSpace(req.MessageID)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.MessageID == "" {
		writeError(w, http.StatusBadRequest, "messageId is required")
		return
	}
	if req.Emoji == "" {
		writeError(w, http.StatusBadRequest, "emoji is required")
		return
	}

	defer s.beginPhase("react")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	ok, err := ops.React(r.Context(), req.URL, req.MessageID, req.Emoji)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": ok})
}

func (s *Server) handleUnreact(w http.ResponseWriter, r *http.Request) {
	var req reactRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.MessageID = strings.TrimSpace(req.MessageID)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.MessageID == "" {
		writeError(w, http.StatusBadRequest, "messageId is required")
		return
	}
	if req.Emoji == "" {
		writeError(w, http.StatusBadRequest, "emoji is required")
		return
	}

	defer s.beginPhase("unreact")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if err := ops.Unreact(r.Context(), req.URL, req.MessageID, req.Emoji); err != nil {
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type messageTextRequest struct {
	URL       string `json:"url"`
	MessageID string `json:"messageId"`
	Text      string `json:"text"`
}

func (s *Server) handleEdit(w http.ResponseWriter, r *http.Request) {
	var req messageTextRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.MessageID = strings.TrimSpace(req.MessageID)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.MessageID == "" {
		writeError(w, http.StatusBadRequest, "messageId is required")
		return
	}
	if req.Text == "" {
		writeError(w, http.StatusBadRequest, "text is required")
		return
	}

	defer s.beginPhase("edit")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	msg, err := ops.Edit(r.Context(), req.URL, req.MessageID, req.Text)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if msg == nil {
		writeError(w, http.StatusInternalServerError, "edit failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": msg})
}

func (s *Server) handleReply(w http.ResponseWriter, r *http.Request) {
	var req messageTextRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.MessageID = strings.TrimSpace(req.MessageID)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.MessageID == "" {
		writeError(w, http.StatusBadRequest, "messageId is required")
		return
	}
	if req.Text == "" {
		writeError(w, http.StatusBadRequest, "text is required")
		return
	}

	defer s.beginPhase("reply")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	msg, err := ops.Reply(r.Context(), req.URL, req.MessageID, req.Text)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if msg == nil {
		writeError(w, http.StatusInternalServerError, "reply failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": msg})
}

type pollAnswerRequest struct {
	Text  string `json:"text"`
	Emoji string `json:"emoji"`
}

type pollRequest struct {
	URL              string              `json:"url"`
	Content          string              `json:"content"`
	Question         string              `json:"question"`
	Answers          []pollAnswerRequest `json:"answers"`
	DurationHours    int                 `json:"durationHours"`
	AllowMultiselect bool                `json:"allowMultiselect"`
}

func (s *Server) handlePoll(w http.ResponseWriter, r *http.Request) {
	var req pollRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.Question = strings.TrimSpace(req.Question)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.Question == "" {
		writeError(w, http.StatusBadRequest, "question is required")
		return
	}
	if len(req.Answers) == 0 {
		writeError(w, http.StatusBadRequest, "answers is required")
		return
	}
	if len(req.Answers) > 10 {
		writeError(w, http.StatusBadRequest, "at most 10 answers are allowed")
		return
	}
	answers := make([]messaging.PollAnswerSpec, 0, len(req.Answers))
	for i, a := range req.Answers {
		text := strings.TrimSpace(a.Text)
		if text == "" {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("answers[%d].text is required", i))
			return
		}
		answers = append(answers, messaging.PollAnswerSpec{Text: text, Emoji: strings.TrimSpace(a.Emoji)})
	}
	spec := messaging.PollSpec{
		Content:          req.Content,
		Question:         req.Question,
		Answers:          answers,
		DurationHours:    req.DurationHours,
		AllowMultiselect: req.AllowMultiselect,
	}

	defer s.beginPhase("poll")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	msg, err := ops.CreatePoll(r.Context(), req.URL, spec)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if msg == nil {
		writeError(w, http.StatusInternalServerError, "poll create failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": msg})
}

type pollVoteRequest struct {
	URL       string `json:"url"`
	MessageID string `json:"messageId"`
	AnswerIDs []int  `json:"answerIds"`
}

func (s *Server) handlePollVote(w http.ResponseWriter, r *http.Request) {
	var req pollVoteRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.MessageID = strings.TrimSpace(req.MessageID)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.MessageID == "" {
		writeError(w, http.StatusBadRequest, "messageId is required")
		return
	}
	if len(req.AnswerIDs) == 0 {
		writeError(w, http.StatusBadRequest, "answerIds is required")
		return
	}
	for _, id := range req.AnswerIDs {
		if id <= 0 {
			writeError(w, http.StatusBadRequest, "answerIds must be positive integers")
			return
		}
	}

	defer s.beginPhase("poll_vote")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if err := ops.VotePoll(r.Context(), req.URL, req.MessageID, req.AnswerIDs); err != nil {
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type pollMessageRequest struct {
	URL       string `json:"url"`
	MessageID string `json:"messageId"`
}

func (s *Server) handlePollResults(w http.ResponseWriter, r *http.Request) {
	var req pollMessageRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.MessageID = strings.TrimSpace(req.MessageID)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.MessageID == "" {
		writeError(w, http.StatusBadRequest, "messageId is required")
		return
	}

	defer s.beginPhase("poll_results")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	poll, err := ops.PollResults(r.Context(), req.URL, req.MessageID)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if poll == nil {
		writeError(w, http.StatusNotFound, "poll results unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"poll": poll})
}

type pollVotersRequest struct {
	URL       string `json:"url"`
	MessageID string `json:"messageId"`
	AnswerID  int    `json:"answerId"`
}

func (s *Server) handlePollVoters(w http.ResponseWriter, r *http.Request) {
	var req pollVotersRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.MessageID = strings.TrimSpace(req.MessageID)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.MessageID == "" {
		writeError(w, http.StatusBadRequest, "messageId is required")
		return
	}
	if req.AnswerID <= 0 {
		writeError(w, http.StatusBadRequest, "answerId is required")
		return
	}

	defer s.beginPhase("poll_voters")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	users, err := ops.PollVoters(r.Context(), req.URL, req.MessageID, req.AnswerID)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if users == nil {
		users = []messaging.PollVoter{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

type pinRequest struct {
	URL       string `json:"url"`
	MessageID string `json:"messageId"`
	Action    string `json:"action"`
}

func (s *Server) handlePin(w http.ResponseWriter, r *http.Request) {
	var req pinRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.MessageID = strings.TrimSpace(req.MessageID)
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.MessageID == "" {
		writeError(w, http.StatusBadRequest, "messageId is required")
		return
	}
	if action != "pin" && action != "unpin" {
		writeError(w, http.StatusBadRequest, "action must be 'pin' or 'unpin'")
		return
	}

	defer s.beginPhase(action)()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if action == "pin" {
		err = ops.Pin(r.Context(), req.URL, req.MessageID)
	} else {
		err = ops.Unpin(r.Context(), req.URL, req.MessageID)
	}
	if err != nil {
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handlePins(w http.ResponseWriter, r *http.Request) {
	var req urlRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}

	defer s.beginPhase("pins")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	pins, err := ops.ListPins(r.Context(), req.URL)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if pins == nil {
		pins = []discord.Message{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"pins": pins})
}

func (s *Server) handleGuilds(w http.ResponseWriter, r *http.Request) {
	var req struct{}
	if err := decodeJSON(r, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	defer s.beginPhase("guilds")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	guilds, err := ops.ListGuilds(r.Context())
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if guilds == nil {
		guilds = []discord.Guild{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"guilds": guilds})
}

type channelsRequest struct {
	GuildID string `json:"guildId"`
}

type channelResponse struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     int    `json:"type"`
	ParentID string `json:"parentId"`
	NSFW     bool   `json:"nsfw"`
	Topic    string `json:"topic"`
}

func (s *Server) handleChannels(w http.ResponseWriter, r *http.Request) {
	var req channelsRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.GuildID = strings.TrimSpace(req.GuildID)
	if req.GuildID == "" {
		writeError(w, http.StatusBadRequest, "guildId is required")
		return
	}
	defer s.beginPhase("channels")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	channels, err := ops.ListChannels(r.Context(), req.GuildID)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	out := make([]channelResponse, 0, len(channels))
	for _, ch := range channels {
		out = append(out, channelResponse{
			ID: ch.ID, Name: ch.Name, Type: ch.Type,
			ParentID: ch.ParentID, NSFW: ch.NSFW, Topic: ch.Topic,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": out})
}

type searchRequest struct {
	GuildID string `json:"guildId"`
	Query   string `json:"query"`
	Limit   *int   `json:"limit"`
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	var req searchRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.GuildID = strings.TrimSpace(req.GuildID)
	req.Query = strings.TrimSpace(req.Query)
	if req.GuildID == "" {
		writeError(w, http.StatusBadRequest, "guildId is required")
		return
	}
	if req.Query == "" {
		writeError(w, http.StatusBadRequest, "query is required")
		return
	}
	if req.Limit != nil && *req.Limit < 0 {
		writeError(w, http.StatusBadRequest, "limit must be non-negative")
		return
	}
	limit := 0
	if req.Limit != nil {
		limit = *req.Limit
	}
	defer s.beginPhase("search")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	total, msgs, err := ops.SearchMessages(r.Context(), req.GuildID, req.Query, limit)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if msgs == nil {
		msgs = []discord.Message{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "messages": msgs})
}

type dmRequest struct {
	UserID string `json:"userId"`
	Text   string `json:"text"`
}

func (s *Server) handleDM(w http.ResponseWriter, r *http.Request) {
	var req dmRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.UserID = strings.TrimSpace(req.UserID)
	if req.UserID == "" {
		writeError(w, http.StatusBadRequest, "userId is required")
		return
	}
	if req.Text == "" {
		writeError(w, http.StatusBadRequest, "text is required")
		return
	}
	defer s.beginPhase("dm")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	msg, err := ops.SendDM(r.Context(), req.UserID, req.Text)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if msg == nil {
		writeError(w, http.StatusInternalServerError, "message was not sent")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": msg})
}

// validateSnowflakeID mirrors messaging.validateSnowflake at the HTTP
// boundary: trimmed non-empty all-digit snowflake.
func validateSnowflakeID(raw, field string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("%s is required (non-empty numeric snowflake)", field)
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return "", fmt.Errorf("%s must be a numeric snowflake, got %q", field, raw)
		}
	}
	return s, nil
}

type groupDMRequest struct {
	RecipientIDs []string `json:"recipientIds"`
}

func (s *Server) handleGroupDM(w http.ResponseWriter, r *http.Request) {
	var req groupDMRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(req.RecipientIDs) == 0 {
		writeError(w, http.StatusBadRequest, "recipientIds is required (at least 2)")
		return
	}
	clean := make([]string, 0, len(req.RecipientIDs))
	seen := make(map[string]struct{}, len(req.RecipientIDs))
	for i, raw := range req.RecipientIDs {
		id, err := validateSnowflakeID(raw, fmt.Sprintf("recipientIds[%d]", i))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		clean = append(clean, id)
	}
	if len(clean) < 2 {
		writeError(w, http.StatusBadRequest, fmt.Sprintf(
			"group DM needs at least 2 unique recipients (got %d)", len(clean)))
		return
	}
	if len(clean) > 10 {
		writeError(w, http.StatusBadRequest, fmt.Sprintf(
			"discord allows at most 10 recipients in a group DM, got %d", len(clean)))
		return
	}

	defer s.beginPhase("group_dm")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	groupID, err := ops.CreateGroupDM(r.Context(), clean)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if groupID == "" {
		writeError(w, http.StatusInternalServerError, "group DM was not created")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"groupId": groupID})
}

type stickerRequest struct {
	URL        string   `json:"url"`
	StickerIDs []string `json:"stickerIds"`
}

func (s *Server) handleSticker(w http.ResponseWriter, r *http.Request) {
	var req stickerRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if len(req.StickerIDs) == 0 {
		writeError(w, http.StatusBadRequest, "stickerIds is required (1 to 3)")
		return
	}
	if len(req.StickerIDs) > 3 {
		writeError(w, http.StatusBadRequest, fmt.Sprintf(
			"discord allows at most 3 stickers per message, got %d", len(req.StickerIDs)))
		return
	}
	ids := make([]string, 0, len(req.StickerIDs))
	for i, raw := range req.StickerIDs {
		id, err := validateSnowflakeID(raw, fmt.Sprintf("stickerIds[%d]", i))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		ids = append(ids, id)
	}

	defer s.beginPhase("sticker")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	msg, err := ops.SendSticker(r.Context(), req.URL, ids)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if msg == nil {
		writeError(w, http.StatusInternalServerError, "sticker was not sent")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": msg})
}

type presenceRequest struct {
	Status string `json:"status"`
}

func (s *Server) handlePresence(w http.ResponseWriter, r *http.Request) {
	var req presenceRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	status := strings.ToLower(strings.TrimSpace(req.Status))
	switch status {
	case "online", "idle", "dnd", "invisible":
	default:
		writeError(w, http.StatusBadRequest, fmt.Sprintf(
			"invalid presence status %q (want one of: online, idle, dnd, invisible)", req.Status))
		return
	}

	defer s.beginPhase("presence")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if err := ops.SetPresence(r.Context(), status); err != nil {
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type threadCreateRequest struct {
	URL                string `json:"url"`
	Name               string `json:"name"`
	AutoArchiveMinutes int    `json:"autoArchiveMinutes"`
}

func (s *Server) handleThreadCreate(w http.ResponseWriter, r *http.Request) {
	var req threadCreateRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.Name = strings.TrimSpace(req.Name)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if req.AutoArchiveMinutes < 0 {
		writeError(w, http.StatusBadRequest, "autoArchiveMinutes must be non-negative")
		return
	}
	defer s.beginPhase("thread_create")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	thread, channelID, err := ops.CreateThread(r.Context(), req.URL, req.Name, req.AutoArchiveMinutes)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if thread == nil {
		writeError(w, http.StatusInternalServerError, "thread was not created")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"thread": thread, "channelId": channelID})
}

func (s *Server) handleThreads(w http.ResponseWriter, r *http.Request) {
	var req urlRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	defer s.beginPhase("threads")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	threads, err := ops.ListThreads(r.Context(), req.URL)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if threads == nil {
		threads = []discord.Thread{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"threads": threads})
}

type threadJoinRequest struct {
	ThreadID string `json:"threadId"`
}

func (s *Server) handleThreadJoin(w http.ResponseWriter, r *http.Request) {
	var req threadJoinRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.ThreadID = strings.TrimSpace(req.ThreadID)
	if req.ThreadID == "" {
		writeError(w, http.StatusBadRequest, "threadId is required")
		return
	}
	defer s.beginPhase("thread_join")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if err := ops.JoinThread(r.Context(), req.ThreadID); err != nil {
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// attachRequest carries DAEMON-HOST local paths. Attach uploads files from the
// daemon machine, not the CLI machine, so it is only reachable on the bearer-
// authenticated loopback listener.
type attachRequest struct {
	URL   string   `json:"url"`
	Paths []string `json:"paths"`
}

func (s *Server) handleAttach(w http.ResponseWriter, r *http.Request) {
	var req attachRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if len(req.Paths) == 0 {
		writeError(w, http.StatusBadRequest, "paths is required")
		return
	}
	paths := make([]string, 0, len(req.Paths))
	for i, p := range req.Paths {
		p = strings.TrimSpace(p)
		if p == "" {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("paths[%d] must not be empty", i))
			return
		}
		paths = append(paths, p)
	}
	defer s.beginPhase("attach")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	ok, err := ops.Attach(r.Context(), req.URL, paths)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if !ok {
		writeError(w, http.StatusInternalServerError, "attach was not confirmed in the channel")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type slashRequest struct {
	URL     string   `json:"url"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

func (s *Server) handleSlash(w http.ResponseWriter, r *http.Request) {
	var req slashRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.Command = strings.TrimSpace(req.Command)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.Command == "" {
		writeError(w, http.StatusBadRequest, "command is required")
		return
	}
	if req.Args == nil {
		req.Args = []string{}
	}

	defer s.beginPhase("slash")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	reply, err := ops.Slash(r.Context(), req.URL, req.Command, req.Args)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if reply == nil {
		writeError(w, http.StatusInternalServerError, "command was not sent or no reply received")
		return
	}
	writeJSON(w, http.StatusOK, reply)
}

type exportRequest struct {
	URL    string `json:"url"`
	Format string `json:"format"`
	Limit  *int   `json:"limit"`
	Source string `json:"source"`
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	var req exportRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format != "json" && format != "md" {
		writeError(w, http.StatusBadRequest, "format must be 'json' or 'md'")
		return
	}
	if req.Limit != nil && *req.Limit < 0 {
		writeError(w, http.StatusBadRequest, "limit must be non-negative")
		return
	}
	source := strings.ToLower(strings.TrimSpace(req.Source))
	if source == "" {
		source = "dom"
	}
	if source != "dom" && source != "api" {
		writeError(w, http.StatusBadRequest, "source must be 'dom' or 'api'")
		return
	}

	defer s.beginPhase("export")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	content, meta, err := ops.Export(r.Context(), req.URL, format, req.Limit, source)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Content string      `json:"content"`
		Meta    export.Meta `json:"meta"`
	}{Content: content, Meta: meta})
}

type watchRequest struct {
	URL        string `json:"url"`
	Source     string `json:"source"`
	IntervalMs int    `json:"intervalMs"`
}

// handleWatch streams watcher events as Server-Sent Events:
//
//	data: {"type":"message","message":{...}}
//
// ops.Watch holds only this channel's page lock for the entire stream because
// watcher.WatchChannel drives the Playwright page inline on this goroutine.
// Other channels keep working concurrently; a second request for the same
// channel waits on its page lock. The client ends the stream by closing the
// connection (cancelling r.Context()).
func (s *Server) handleWatch(w http.ResponseWriter, r *http.Request) {
	var req watchRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	source := strings.ToLower(strings.TrimSpace(req.Source))
	if source == "" {
		source = "dom"
	}
	if source != "dom" && source != "api" {
		writeError(w, http.StatusBadRequest, "source must be 'dom' or 'api'")
		return
	}
	if req.IntervalMs < 0 {
		writeError(w, http.StatusBadRequest, "intervalMs must be non-negative")
		return
	}
	interval := 2 * time.Second
	if req.IntervalMs > 0 {
		interval = time.Duration(req.IntervalMs) * time.Millisecond
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming is not supported")
		return
	}

	defer s.beginPhase("watch")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	emit := func(ev WatchEvent) {
		data, err := json.Marshal(ev)
		if err != nil {
			return
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			cancel()
			return
		}
		flusher.Flush()
	}

	if err := ops.Watch(ctx, req.URL, source, interval, emit); err != nil && ctx.Err() == nil {
		emit(WatchEvent{Type: "error", Message: err.Error()})
	}
}

func (s *Server) handleSessionInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.DescribeSession())
}
