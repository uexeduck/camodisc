package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeDoctorFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func setupFakeDoctorEnv(t *testing.T) (tmp, fixturePath string) {
	t.Helper()
	tmp = t.TempDir()

	exe := filepath.Join(tmp, "bin", "camoucat-bin")
	writeDoctorFile(t, exe, "#!/bin/sh\n", 0o755)
	t.Setenv("CAMOUFOX_EXECUTABLE_PATH", exe)
	t.Setenv("CAMOUFOX_BIN", "")
	t.Setenv("PLAYWRIGHT_DRIVER_PATH", "")

	cacheHome := filepath.Join(tmp, "cache")
	t.Setenv("XDG_CACHE_HOME", cacheHome)
	t.Setenv("HOME", filepath.Join(tmp, "home"))
	driverDir := filepath.Join(cacheHome, "ms-playwright-go", "1.62.1")
	writeDoctorFile(t, filepath.Join(driverDir, "node"), "#!/bin/sh\n", 0o755)
	writeDoctorFile(t, filepath.Join(driverDir, "package", "index.js"), "// driver\n", 0o644)

	fixturePath = ""

	session := `{"cookies":[{"name":"c","value":"secret-cookie-value"}],"origins":[{"origin":"https://discord.com","localStorage":[{"name":"token","value":"SUPERSECRETTOKENVALUE"}]}]}`
	writeDoctorFile(t, filepath.Join(tmp, "session.json"), session, 0o600)

	state := `{"port":4242,"pid":99,"token":"state-secret-token"}`
	stateMode := os.FileMode(0o600)
	if runtime.GOOS == "windows" {
		stateMode = 0o644
	}
	writeDoctorFile(t, filepath.Join(tmp, "camodiscd.json"), state, stateMode)
	return tmp, fixturePath
}

func TestDoctorQuickAllOK(t *testing.T) {
	tmp, _ := setupFakeDoctorEnv(t)
	t.Chdir(tmp)

	var out, errOut bytes.Buffer
	code := run(context.Background(), []string{"--doctor"}, &out, &errOut, strings.NewReader(""))
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; out=%s err=%s", code, out.String(), errOut.String())
	}
	if errOut.Len() != 0 {
		t.Fatalf("unexpected stderr: %s", errOut.String())
	}
	got := out.String()
	for _, want := range []string{
		"[OK] camoufox:",
		"[OK] playwright-driver: 1.62.1 at ",
		"[OK] session: ",
		"1 cookies, 1 origins, localStorage token present",
		"[OK] session-path: ",
		"[OK] creds-env: CAMODISC_EMAIL set=False, CAMODISC_PASSWORD set=False",
		"[OK] daemon-state: ",
		"port=4242 pid=99 token present",
		"[OK] go-runtime: " + runtime.Version(),
		"doctor: 7 ok, 0 warnings, 0 failures",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q\nfull output:\n%s", want, got)
		}
	}
	for _, secret := range []string{"SUPERSECRETTOKENVALUE", "secret-cookie-value", "state-secret-token"} {
		if strings.Contains(got, secret) {
			t.Errorf("output leaked secret %q:\n%s", secret, got)
		}
	}
}

func TestDoctorQuickWarnsWithoutFailing(t *testing.T) {
	tmp, _ := setupFakeDoctorEnv(t)
	if err := os.Remove(filepath.Join(tmp, "camodiscd.json")); err != nil {
		t.Fatalf("remove state: %v", err)
	}
	cacheHome := filepath.Join(tmp, "cache")
	// Replace the pinned driver dir with a newer version.
	if err := os.RemoveAll(filepath.Join(cacheHome, "ms-playwright-go")); err != nil {
		t.Fatalf("remove drivers: %v", err)
	}
	driverDir := filepath.Join(cacheHome, "ms-playwright-go", "1.63.0")
	writeDoctorFile(t, filepath.Join(driverDir, "node"), "#!/bin/sh\n", 0o755)
	writeDoctorFile(t, filepath.Join(driverDir, "package", "index.js"), "// driver\n", 0o644)
	t.Chdir(tmp)

	var out, errOut bytes.Buffer
	code := run(context.Background(), []string{"--doctor"}, &out, &errOut, strings.NewReader(""))
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; out=%s err=%s", code, out.String(), errOut.String())
	}
	got := out.String()
	for _, want := range []string{
		"[WARN] playwright-driver: 1.63.0 at ",
		"pinned pairing is 1.62.1",
		"[OK] daemon-state: absent at ",
		"doctor: 6 ok, 1 warnings, 0 failures",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q\nfull output:\n%s", want, got)
		}
	}
}

func TestDoctorQuickFailsOnBadInputs(t *testing.T) {
	tmp, _ := setupFakeDoctorEnv(t)
	writeDoctorFile(t, filepath.Join(tmp, "session.json"), "{not json", 0o600)
	writeDoctorFile(t, filepath.Join(tmp, "camodiscd.json"), `{"port":0,"pid":1,"token":"x"}`, 0o600)
	cacheHome := filepath.Join(tmp, "cache")
	if err := os.RemoveAll(filepath.Join(cacheHome, "ms-playwright-go")); err != nil {
		t.Fatalf("remove drivers: %v", err)
	}
	t.Setenv("CAMOUFOX_EXECUTABLE_PATH", filepath.Join(tmp, "does-not-exist"))
	t.Chdir(tmp)

	var out, errOut bytes.Buffer
	code := run(context.Background(), []string{"--doctor"}, &out, &errOut, strings.NewReader(""))
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; out=%s err=%s", code, out.String(), errOut.String())
	}
	got := out.String()
	for _, want := range []string{
		"[FAIL] camoufox: CAMOUFOX_EXECUTABLE_PATH=",
		"[FAIL] playwright-driver: none found under ",
		"[FAIL] session: invalid JSON at ",
		"[FAIL] daemon-state: ",
		"invalid port 0",
		"[FAIL]",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q\nfull output:\n%s", want, got)
		}
	}
	if !strings.Contains(got, "doctor: 3 ok, 0 warnings, 4 failures") {
		t.Errorf("unexpected summary:\n%s", got)
	}
}

func TestCheckDaemonStatePermissionsTidiness(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits only")
	}
	path := filepath.Join(t.TempDir(), "camodiscd.json")
	writeDoctorFile(t, path, `{"port":5000,"pid":7,"token":"t"}`, 0o644)
	chk := checkDaemonStateFile(path)
	if chk.status != doctorWarn {
		t.Fatalf("status = %s, want WARN (%s)", chk.status, chk.detail)
	}
	if !strings.Contains(chk.detail, "mode 0644") {
		t.Fatalf("detail = %q, want mode note", chk.detail)
	}
	if strings.Contains(chk.detail, "token:") && strings.Contains(chk.detail, ": t") {
		t.Fatalf("detail leaked token value: %q", chk.detail)
	}
}

func TestCheckPlaywrightDriverPicksNewest(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("PLAYWRIGHT_DRIVER_PATH", "")
	for _, version := range []string{"1.61.0", "1.63.0", "1.62.0"} {
		dir := filepath.Join(cache, "ms-playwright-go", version)
		writeDoctorFile(t, filepath.Join(dir, "node"), "#!/bin/sh\n", 0o755)
		writeDoctorFile(t, filepath.Join(dir, "package", "index.js"), "// driver\n", 0o644)
	}
	// An incomplete newer dir must be ignored.
	writeDoctorFile(t, filepath.Join(cache, "ms-playwright-go", "9.9.9", "node"), "#!/bin/sh\n", 0o755)

	version, _, found := scanPlaywrightDriver(cache)
	if !found || version != "1.63.0" {
		t.Fatalf("scanPlaywrightDriver = (%q, found=%v), want 1.63.0", version, found)
	}
	chk := checkPlaywrightDriver(cache)
	if chk.status != doctorWarn || !strings.Contains(chk.detail, "1.63.0") {
		t.Fatalf("check = %+v, want WARN for 1.63.0", chk)
	}
}

func TestDoctorFlagsAndRegistry(t *testing.T) {
	o, err := parseArgs([]string{"--doctor"})
	if err != nil {
		t.Fatalf("parseArgs --doctor: %v", err)
	}
	if !o.doctor || o.doctorLive {
		t.Fatalf("doctor flags = %+v", o)
	}
	o, err = parseArgs([]string{"--doctor-live", "--headed"})
	if err != nil {
		t.Fatalf("parseArgs --doctor-live: %v", err)
	}
	if o.doctor || !o.doctorLive || !o.headed {
		t.Fatalf("doctor-live flags = %+v", o)
	}
	cmd, ok := defaultRegistry().Resolve(o)
	if !ok || cmd.Name != "doctor" {
		t.Fatalf("resolve --doctor-live = (%q, %v), want doctor", cmd.Name, ok)
	}
}
