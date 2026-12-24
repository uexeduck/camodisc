package camodisc

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/uexeduck/camodisc/internal/browser"
)

func TestZeroConfigResolveOptions(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("CAMODISC_SESSION_PATH", "")
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "xdg"))
	t.Setenv("HOME", filepath.Join(dir, "home"))
	wantSession := filepath.Join(dir, "xdg", "camodisc", "session.json")

	r := resolveOptions(Options{})
	if r.sessionPath != wantSession || r.sessionPath != browser.DefaultSessionPath() {
		t.Fatalf("sessionPath = %q, want default resolved path %q", r.sessionPath, wantSession)
	}
	if wantCreds := filepath.Join(dir, "xdg", "camodisc", "creds.txt"); r.credsPath != wantCreds {
		t.Fatalf("credsPath = %q, want %q", r.credsPath, wantCreds)
	}
	if r.headless {
		t.Fatal("zero-config headless = true, want default visible window")
	}
	if r.executablePath != "" {
		t.Fatalf("executablePath = %q, want empty (finder decides)", r.executablePath)
	}
}

func TestZeroConfigMissingSessionWrapsLoginRequired(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "session.json")
	t.Setenv("CAMOUFOX_EXECUTABLE_PATH", "")
	t.Setenv("CAMOUFOX_BIN", "")
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "xdg-empty"))
	t.Setenv("HOME", filepath.Join(dir, "home"))
	t.Setenv("PATH", filepath.Join(dir, "empty-path"))
	_, err := Open(context.Background(), Options{SessionPath: missing, CredsPath: filepath.Join(dir, "no-creds.txt")})
	if err == nil {
		t.Fatal("Open with missing session returned nil error")
	}
	if !browser.IsLoginRequired(err) {
		t.Fatalf("Open error = %v, want wrapped ErrLoginRequired", err)
	}
	if !errors.Is(err, browser.ErrLoginRequired) {
		t.Fatalf("errors.Is(err, ErrLoginRequired) = false for %v", err)
	}
}
