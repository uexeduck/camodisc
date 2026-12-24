package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetupAndLoginFlagsRegistry(t *testing.T) {
	o, err := parseArgs([]string{"--setup", "-no-download", "--login-mode", "qr"})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if !o.setup || !o.noDownload || o.loginMode != "qr" {
		t.Fatalf("setup flags = %+v", o)
	}
	cmd, ok := defaultRegistry().Resolve(o)
	if !ok || cmd.Name != "setup" {
		t.Fatalf("Resolve(--setup) = (%q, %v), want setup", cmd.Name, ok)
	}
	for _, mode := range []string{"", "existing", "qr", "creds", "manual"} {
		if _, err := normalizeLoginMode(mode); err != nil {
			t.Errorf("normalizeLoginMode(%q) = %v", mode, err)
		}
	}
	if _, err := normalizeLoginMode("bogus"); err == nil {
		t.Error("normalizeLoginMode(bogus) succeeded, want error")
	}
	o, err = parseArgs([]string{"--login"})
	if err != nil {
		t.Fatalf("parseArgs --login: %v", err)
	}
	cmd, ok = defaultRegistry().Resolve(o)
	if !ok || cmd.Name != "login" {
		t.Fatalf("Resolve(--login) = (%q, %v), want login", cmd.Name, ok)
	}
}

func TestSetupNoDownloadFailsCleanlyWhenBinaryMissing(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sessionPath := filepath.Join(root, "session.json")
	if err := os.WriteFile(sessionPath, []byte(`{"cookies":[],"origins":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CAMOUFOX_EXECUTABLE_PATH", "")
	t.Setenv("CAMOUFOX_BIN", "")
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "xdg"))
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("PATH", binDir)

	var out, errOut bytes.Buffer
	code := run(t.Context(), []string{"--setup", "-no-download", "--session", sessionPath}, &out, &errOut, strings.NewReader(""))
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; out=%s err=%s", code, out.String(), errOut.String())
	}
	if !strings.Contains(errOut.String(), "not found") {
		t.Fatalf("stderr = %q, want binary not found", errOut.String())
	}
}

func TestDoctorSessionPathAndCredsEnvChecks(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("POSIX permission bits only")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "session.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	chk := checkSessionDefaultPath(path)
	if chk.status != doctorWarn || !strings.Contains(chk.detail, "mode 0644") {
		t.Fatalf("loose perms check = %+v, want WARN mode 0644", chk)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if chk := checkSessionDefaultPath(path); chk.status != doctorOK {
		t.Fatalf("strict perms check = %+v, want OK", chk)
	}
	if chk := checkSessionDefaultPath(filepath.Join(dir, "missing.json")); chk.status != doctorWarn || !strings.Contains(chk.detail, "missing") {
		t.Fatalf("missing check = %+v, want WARN missing", chk)
	}

	t.Setenv("CAMODISC_EMAIL", "secret-email@example.com")
	t.Setenv("CAMODISC_PASSWORD", "secret-password-value")
	t.Setenv("CAMODISC_LOGIN_SITE", "")
	chk = checkCredsEnv()
	if chk.status != doctorOK || !strings.Contains(chk.detail, "CAMODISC_EMAIL set=True") || !strings.Contains(chk.detail, "CAMODISC_PASSWORD set=True") {
		t.Fatalf("creds env check = %+v", chk)
	}
	if strings.Contains(chk.detail, "secret-email") || strings.Contains(chk.detail, "secret-password") {
		t.Fatalf("creds env check leaked a value: %q", chk.detail)
	}
	t.Setenv("CAMODISC_PASSWORD", "")
	if chk := checkCredsEnv(); chk.status != doctorWarn {
		t.Fatalf("partial creds env check = %+v, want WARN", chk)
	}
}
