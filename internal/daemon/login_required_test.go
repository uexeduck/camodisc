package daemon

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/uexeduck/camodisc/internal/browser"
)

func TestLoginRequiredMapsTo401(t *testing.T) {
	srv, err := New(Options{CredsPath: "creds.txt", AuditLogDisabled: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var logins atomic.Int32
	srv.loginFn = func(browser.LoginOptions) (*browser.Session, error) {
		logins.Add(1)
		return nil, fmt.Errorf("no session: %w", browser.ErrLoginRequired)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		srv.Close()
	})

	resp, out := doJSON(t, ts, http.MethodPost, "/read", srv.Token(), map[string]any{
		"url": "https://discord.com/channels/1/2",
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("read status = %d, want 401 (body %v)", resp.StatusCode, out)
	}
	msg, _ := out["error"].(string)
	if !strings.Contains(msg, "login_required") {
		t.Fatalf("error = %q, want login_required", msg)
	}
	if got := logins.Load(); got != 1 {
		t.Fatalf("loginFn calls = %d, want 1", got)
	}
}

func TestRecoveryLoginRequiredDoesNotLoopAndMaps401(t *testing.T) {
	srv, ts, logins, created := supervisedServer(t, fmt.Errorf("expired: %w", browser.ErrLoginRequired))
	resp, out := doJSON(t, ts, http.MethodPost, "/whoami", srv.Token(), nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("whoami status = %d, want 401 (body %v)", resp.StatusCode, out)
	}
	msg, _ := out["error"].(string)
	if !strings.Contains(msg, "login_required") {
		t.Fatalf("error = %q, want login_required", msg)
	}
	if *logins != 2 {
		t.Fatalf("loginFn calls = %d, want exactly 2 (initial + one recovery attempt)", *logins)
	}
	if len(*created) != 1 {
		t.Fatalf("backends created = %d, want 1", len(*created))
	}
	if got := (*created)[0].closeCalls.Load(); got != 1 {
		t.Fatalf("dead backend Close calls = %d, want 1", got)
	}
}

func TestEnsureLockedRefreshSessionTokenOnce(t *testing.T) {
	srv, err := New(Options{CredsPath: "creds.txt", AuditLogDisabled: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	fake := &supervisedFake{}
	fake.alive.Store(true)
	srv.ops = fake
	srv.session = &browser.Session{}
	var probeCalls, refreshCalls atomic.Int32
	srv.probeAuth = func(*browser.Session) bool {
		probeCalls.Add(1)
		return probeCalls.Load() > 1
	}
	srv.refreshAuth = func(*browser.Session) error {
		refreshCalls.Add(1)
		return nil
	}
	srv.loginFn = func(browser.LoginOptions) (*browser.Session, error) {
		t.Fatal("loginFn should not be called when refresh succeeds")
		return nil, errors.New("unreached")
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		srv.Close()
	})

	resp, out := doJSON(t, ts, http.MethodPost, "/whoami", srv.Token(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("whoami status = %d, want 200 (body %v)", resp.StatusCode, out)
	}
	if got := probeCalls.Load(); got != 1 {
		t.Fatalf("probeAuth calls = %d, want 1", got)
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("refreshAuth calls = %d, want 1", got)
	}
}

func TestEnsureLockedRefreshFailureRecoversOnce(t *testing.T) {
	srv, err := New(Options{CredsPath: "creds.txt", AuditLogDisabled: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	fake := &supervisedFake{}
	fake.alive.Store(true)
	srv.ops = fake
	srv.session = &browser.Session{}
	var probeCalls, refreshCalls, loginCalls atomic.Int32
	srv.probeAuth = func(*browser.Session) bool {
		probeCalls.Add(1)
		return false
	}
	srv.refreshAuth = func(*browser.Session) error {
		refreshCalls.Add(1)
		return errors.New("refresh failed")
	}
	srv.loginFn = func(browser.LoginOptions) (*browser.Session, error) {
		loginCalls.Add(1)
		return nil, fmt.Errorf("still expired: %w", browser.ErrLoginRequired)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		srv.Close()
	})

	resp, out := doJSON(t, ts, http.MethodPost, "/read", srv.Token(), map[string]any{
		"url": "https://discord.com/channels/1/2",
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("read status = %d, want 401 (body %v)", resp.StatusCode, out)
	}
	if msg, _ := out["error"].(string); !strings.Contains(msg, "login_required") {
		t.Fatalf("error = %q, want login_required", msg)
	}
	if got := probeCalls.Load(); got != 1 {
		t.Fatalf("probeAuth calls = %d, want 1", got)
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("refreshAuth calls = %d, want 1", got)
	}
	if got := loginCalls.Load(); got != 1 {
		t.Fatalf("loginFn calls = %d, want 1 recovery attempt", got)
	}
}

func TestLoginOptionsForDefersToFinder(t *testing.T) {
	// Even with both env vars set, the daemon must not pin ExecutablePath
	// from CAMOUFOX_BIN: the browser finder applies the documented order
	// (CAMOUFOX_EXECUTABLE_PATH first, then CAMOUFOX_BIN).
	t.Setenv("CAMOUFOX_EXECUTABLE_PATH", "/opt/from-executable-path/camoucat-bin")
	t.Setenv("CAMOUFOX_BIN", "/opt/from-bin/camoucat-bin")
	opts := loginOptionsFor(Options{}, nil)
	if opts.Launch.ExecutablePath != "" {
		t.Fatalf("Launch.ExecutablePath = %q, want empty (finder decides)", opts.Launch.ExecutablePath)
	}
}
