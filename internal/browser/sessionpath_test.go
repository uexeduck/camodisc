package browser

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDefaultSessionPathResolution(t *testing.T) {
	t.Run("env override wins", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		override := filepath.Join(dir, "custom", "s.json")
		t.Setenv("CAMODISC_SESSION_PATH", override)
		t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "xdg"))
		t.Setenv("HOME", filepath.Join(dir, "home"))
		if got := DefaultSessionPath(); got != override {
			t.Fatalf("DefaultSessionPath() = %q, want %q", got, override)
		}
	})

	t.Run("cwd session.json compat", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "session.json"), []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Chdir(dir)
		t.Setenv("CAMODISC_SESSION_PATH", "")
		t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "xdg"))
		t.Setenv("HOME", filepath.Join(dir, "home"))
		if got := DefaultSessionPath(); got != "session.json" {
			t.Fatalf("DefaultSessionPath() = %q, want session.json", got)
		}
	})

	t.Run("XDG_DATA_HOME set", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("CAMODISC_SESSION_PATH", "")
		t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "xdg"))
		t.Setenv("HOME", filepath.Join(dir, "home"))
		want := filepath.Join(dir, "xdg", "camodisc", "session.json")
		if got := DefaultSessionPath(); got != want {
			t.Fatalf("DefaultSessionPath() = %q, want %q", got, want)
		}
	})

	t.Run("XDG unset HOME set", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("CAMODISC_SESSION_PATH", "")
		t.Setenv("XDG_DATA_HOME", "")
		t.Setenv("HOME", filepath.Join(dir, "home"))
		want := filepath.Join(dir, "home", ".local", "share", "camodisc", "session.json")
		if got := DefaultSessionPath(); got != want {
			t.Fatalf("DefaultSessionPath() = %q, want %q", got, want)
		}
	})

	t.Run("XDG and HOME unset", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("CAMODISC_SESSION_PATH", "")
		t.Setenv("XDG_DATA_HOME", "")
		t.Setenv("HOME", "")
		if got := DefaultSessionPath(); got != "session.json" {
			t.Fatalf("DefaultSessionPath() = %q, want session.json", got)
		}
	})
}

func TestEnsureSessionDirCreatesPrivateParent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits only")
	}
	root := t.TempDir()
	path := filepath.Join(root, "a", "b", "session.json")
	if err := EnsureSessionDir(path); err != nil {
		t.Fatalf("EnsureSessionDir: %v", err)
	}
	info, err := os.Stat(filepath.Join(root, "a", "b"))
	if err != nil {
		t.Fatalf("stat parent: %v", err)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("parent mode = %04o, want no group/world bits", perm)
	}
}

func TestWriteSessionAtomicPermsAndAtomicity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits only")
	}
	root := t.TempDir()
	path := filepath.Join(root, "nested", "session.json")
	payload := `{"cookies":[],"origins":[]}`
	if err := writeSessionAtomic(path, func(tmpPath string) error {
		return os.WriteFile(tmpPath, []byte(payload), 0o644)
	}); err != nil {
		t.Fatalf("writeSessionAtomic: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat session: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("session mode = %04o, want 0600", perm)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != payload {
		t.Fatalf("session content = %q (%v), want %q", raw, err, payload)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".session-") {
			t.Fatalf("leftover temp file %q", e.Name())
		}
	}

	// A failed write must leave the previous file untouched and clean up temp.
	if err := writeSessionAtomic(path, func(tmpPath string) error {
		if err := os.WriteFile(tmpPath, []byte("partial"), 0o600); err != nil {
			return err
		}
		return errors.New("simulated failure")
	}); err == nil {
		t.Fatal("expected failure from write callback")
	}
	raw, err = os.ReadFile(path)
	if err != nil || string(raw) != payload {
		t.Fatalf("session content after failed write = %q (%v), want old content", raw, err)
	}
	entries, _ = os.ReadDir(filepath.Dir(path))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".session-") {
			t.Fatalf("leftover temp file after failure %q", e.Name())
		}
	}
}

func TestDefaultCredsPathResolution(t *testing.T) {
	t.Run("env override wins", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		override := filepath.Join(dir, "custom", "creds.txt")
		t.Setenv("CAMODISC_CREDS_PATH", override)
		t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "xdg"))
		if got := DefaultCredsPath(); got != override {
			t.Fatalf("DefaultCredsPath() = %q, want %q", got, override)
		}
	})

	t.Run("cwd creds.txt compat", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "creds.txt"), []byte("email=a@b.c\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Chdir(dir)
		t.Setenv("CAMODISC_CREDS_PATH", "")
		t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "xdg"))
		if got := DefaultCredsPath(); got != "creds.txt" {
			t.Fatalf("DefaultCredsPath() = %q, want creds.txt", got)
		}
	})

	t.Run("XDG_DATA_HOME set", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("CAMODISC_CREDS_PATH", "")
		t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "xdg"))
		want := filepath.Join(dir, "xdg", "camodisc", "creds.txt")
		if got := DefaultCredsPath(); got != want {
			t.Fatalf("DefaultCredsPath() = %q, want %q", got, want)
		}
	})
}
