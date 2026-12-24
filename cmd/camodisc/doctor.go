package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/browser"
	"github.com/uexeduck/camodisc/internal/constants"
)

// playwrightDriverPin mirrors internal/browser's playwrightDriverVersion,
// kept local because cmd cannot reach that unexported constant.
const playwrightDriverPin = "1.62.1"

type doctorStatus string

const (
	doctorOK   doctorStatus = "OK"
	doctorWarn doctorStatus = "WARN"
	doctorFail doctorStatus = "FAIL"
)

type doctorCheck struct {
	status doctorStatus
	name   string
	detail string
}

type doctorReport struct {
	checks []doctorCheck
}

func (r *doctorReport) add(status doctorStatus, name, detail string) {
	r.checks = append(r.checks, doctorCheck{status: status, name: name, detail: detail})
}

func (r *doctorReport) ok(name, detail string)   { r.add(doctorOK, name, detail) }
func (r *doctorReport) fail(name, detail string) { r.add(doctorFail, name, detail) }

func (r *doctorReport) counts() (ok, warn, fail int) {
	for _, c := range r.checks {
		switch c.status {
		case doctorOK:
			ok++
		case doctorWarn:
			warn++
		case doctorFail:
			fail++
		}
	}
	return ok, warn, fail
}

func (r *doctorReport) print(w io.Writer) {
	for _, c := range r.checks {
		fmt.Fprintf(w, "[%s] %s: %s\n", c.status, c.name, c.detail)
	}
	ok, warn, fail := r.counts()
	fmt.Fprintf(w, "doctor: %d ok, %d warnings, %d failures\n", ok, warn, fail)
}

// resolveDoctorBrowser delegates to the shared browser finder so doctor sees
// the same env, XDG install directories and PATH names as real launches.
func resolveDoctorBrowser() (path, source string, err error) {
	return browser.FindBrowserBinaryInfo()
}

// scanPlaywrightDriver returns the newest ms-playwright-go version directory
// containing node and package/index.js.
func scanPlaywrightDriver(cacheDir string) (version, dir string, found bool) {
	root := filepath.Join(cacheDir, "ms-playwright-go")
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", "", false
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	nodeName := "node"
	if runtime.GOOS == "windows" {
		nodeName = "node.exe"
	}
	for _, name := range names {
		candidate := filepath.Join(root, name)
		if _, err := os.Stat(filepath.Join(candidate, nodeName)); err != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(candidate, "package", "index.js")); err != nil {
			continue
		}
		return name, candidate, true
	}
	return "", "", false
}

func checkPlaywrightDriver(cacheDir string) doctorCheck {
	if env := strings.TrimSpace(os.Getenv("PLAYWRIGHT_DRIVER_PATH")); env != "" {
		nodeName := "node"
		if runtime.GOOS == "windows" {
			nodeName = "node.exe"
		}
		node := filepath.Join(env, nodeName)
		if _, err := os.Stat(node); err != nil {
			return doctorCheck{doctorFail, "playwright-driver", fmt.Sprintf("PLAYWRIGHT_DRIVER_PATH=%s has no %s", env, nodeName)}
		}
		if _, err := os.Stat(filepath.Join(env, "package", "index.js")); err != nil {
			return doctorCheck{doctorFail, "playwright-driver", fmt.Sprintf("PLAYWRIGHT_DRIVER_PATH=%s has no package/index.js", env)}
		}
		version := filepath.Base(env)
		if version != playwrightDriverPin {
			return doctorCheck{doctorWarn, "playwright-driver", fmt.Sprintf("%s at %s (PLAYWRIGHT_DRIVER_PATH); pinned pairing is %s for playwright-go v0.6201.1", version, env, playwrightDriverPin)}
		}
		return doctorCheck{doctorOK, "playwright-driver", fmt.Sprintf("%s at %s (PLAYWRIGHT_DRIVER_PATH)", version, env)}
	}
	version, dir, found := scanPlaywrightDriver(cacheDir)
	if !found {
		return doctorCheck{doctorFail, "playwright-driver", fmt.Sprintf("none found under %s (wanted %s with node + package/index.js)", filepath.Join(cacheDir, "ms-playwright-go"), playwrightDriverPin)}
	}
	if version != playwrightDriverPin {
		return doctorCheck{doctorWarn, "playwright-driver", fmt.Sprintf("%s at %s; pinned pairing is %s for playwright-go v0.6201.1", version, dir, playwrightDriverPin)}
	}
	return doctorCheck{doctorOK, "playwright-driver", fmt.Sprintf("%s at %s", version, dir)}
}

// checkSessionDefaultPath reports the resolved default session path and warns
// when it is missing or has looser permissions than 0600.
func checkSessionDefaultPath(path string) doctorCheck {
	if path == "" {
		path = browser.DefaultSessionPath()
	}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return doctorCheck{doctorWarn, "session-path", fmt.Sprintf("missing at %s (run camodisc -setup)", path)}
		}
		return doctorCheck{doctorWarn, "session-path", fmt.Sprintf("stat %s: %v", path, err)}
	}
	mode := info.Mode().Perm()
	if runtime.GOOS != "windows" && mode&0o077 != 0 {
		return doctorCheck{doctorWarn, "session-path", fmt.Sprintf("%s: mode %04o is group/world accessible (want 0600)", path, mode)}
	}
	return doctorCheck{doctorOK, "session-path", fmt.Sprintf("%s: mode %04o", path, mode)}
}

// checkCredsEnv reports whether the environment credential pair is present
// without ever printing credential values.
func checkCredsEnv() doctorCheck {
	emailSet := strings.TrimSpace(os.Getenv("CAMODISC_EMAIL")) != ""
	passwordSet := os.Getenv("CAMODISC_PASSWORD") != ""
	siteSet := strings.TrimSpace(os.Getenv("CAMODISC_LOGIN_SITE")) != ""
	detail := fmt.Sprintf("CAMODISC_EMAIL set=%s, CAMODISC_PASSWORD set=%s, CAMODISC_LOGIN_SITE set=%s", boolString(emailSet), boolString(passwordSet), boolString(siteSet))
	if emailSet != passwordSet {
		return doctorCheck{doctorWarn, "creds-env", detail + " (partial pair; set both or neither)"}
	}
	return doctorCheck{doctorOK, "creds-env", detail}
}

// checkSessionFile reports counts only; cookie and localStorage values are
// never read into the output.
func checkSessionFile(path string) doctorCheck {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return doctorCheck{doctorFail, "session", fmt.Sprintf("missing at %s", path)}
		}
		return doctorCheck{doctorFail, "session", fmt.Sprintf("unreadable at %s: %v", path, err)}
	}
	var data struct {
		Cookies []json.RawMessage `json:"cookies"`
		Origins []struct {
			Origin       string `json:"origin"`
			LocalStorage []struct {
				Name string `json:"name"`
			} `json:"localStorage"`
		} `json:"origins"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return doctorCheck{doctorFail, "session", fmt.Sprintf("invalid JSON at %s", path)}
	}
	hasToken := false
	for _, origin := range data.Origins {
		for _, kv := range origin.LocalStorage {
			if kv.Name == "token" {
				hasToken = true
			}
		}
	}
	detail := fmt.Sprintf("%s: %d cookies, %d origins, localStorage token %s", path, len(data.Cookies), len(data.Origins), map[bool]string{true: "present", false: "absent"}[hasToken])
	if len(data.Cookies) == 0 || !hasToken {
		return doctorCheck{doctorWarn, "session", detail}
	}
	return doctorCheck{doctorOK, "session", detail}
}

func checkDaemonStateFile(path string) doctorCheck {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return doctorCheck{doctorOK, "daemon-state", fmt.Sprintf("absent at %s (optional; daemon not running)", path)}
		}
		return doctorCheck{doctorFail, "daemon-state", fmt.Sprintf("stat %s: %v", path, err)}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return doctorCheck{doctorFail, "daemon-state", fmt.Sprintf("unreadable at %s: %v", path, err)}
	}
	var st struct {
		Port  int    `json:"port"`
		PID   int    `json:"pid"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return doctorCheck{doctorFail, "daemon-state", fmt.Sprintf("invalid JSON at %s", path)}
	}
	if st.Port <= 0 {
		return doctorCheck{doctorFail, "daemon-state", fmt.Sprintf("%s: invalid port %d", path, st.Port)}
	}
	var notes []string
	notes = append(notes, fmt.Sprintf("port=%d pid=%d token %s", st.Port, st.PID, map[bool]string{true: "present", false: "absent"}[st.Token != ""]))
	if st.PID <= 0 {
		notes = append(notes, "pid missing")
	}
	mode := info.Mode().Perm()
	if runtime.GOOS != "windows" && mode&0o077 != 0 {
		notes = append(notes, fmt.Sprintf("mode %04o is group/world accessible (want 0600)", mode))
		return doctorCheck{doctorWarn, "daemon-state", path + ": " + strings.Join(notes, "; ")}
	}
	if st.PID <= 0 || st.Token == "" {
		return doctorCheck{doctorWarn, "daemon-state", path + ": " + strings.Join(notes, "; ")}
	}
	notes = append(notes, fmt.Sprintf("mode %04o", mode))
	return doctorCheck{doctorOK, "daemon-state", path + ": " + strings.Join(notes, "; ")}
}

func (a *app) runDoctor(ctx context.Context) error {
	report := &doctorReport{}
	a.doctorQuick(report)
	if a.opts.doctorLive {
		a.doctorLive(ctx, report)
	}
	report.print(a.out)
	_, _, fail := report.counts()
	if fail > 0 {
		return &silentExit{code: 1}
	}
	return nil
}

func (a *app) doctorQuick(report *doctorReport) {
	if path, source, err := resolveDoctorBrowser(); err != nil {
		report.fail("camoufox", err.Error())
	} else {
		report.ok("camoufox", fmt.Sprintf("%s (%s)", path, source))
	}

	cacheDir := ""
	if dir, err := os.UserCacheDir(); err == nil {
		cacheDir = dir
	} else {
		report.fail("playwright-driver", fmt.Sprintf("cannot resolve user cache dir: %v", err))
	}
	if cacheDir != "" {
		chk := checkPlaywrightDriver(cacheDir)
		report.add(chk.status, "playwright-driver", chk.detail)
	}

	sess := checkSessionFile(a.opts.session)
	report.add(sess.status, "session", sess.detail)
	sessPath := checkSessionDefaultPath(a.opts.session)
	report.add(sessPath.status, "session-path", sessPath.detail)
	creds := checkCredsEnv()
	report.add(creds.status, "creds-env", creds.detail)
	daemon := checkDaemonStateFile(a.opts.state)
	report.add(daemon.status, "daemon-state", daemon.detail)

	report.ok("go-runtime", fmt.Sprintf("%s %s/%s", runtime.Version(), runtime.GOOS, runtime.GOARCH))
}

func (a *app) doctorLive(ctx context.Context, report *doctorReport) {
	bin, _, err := resolveDoctorBrowser()
	if err != nil {
		report.fail("live-browser", err.Error())
		return
	}
	_ = ctx
	headless := !a.opts.headed // default true for doctor; --headed opts out
	session, err := browser.StartBrowser(browser.LaunchOptions{
		ExecutablePath: bin,
		Headless:       headless,
		TimeoutMs:      60000,
	})
	if err != nil {
		report.fail("live-browser", fmt.Sprintf("launch failed: %v", err))
		return
	}
	defer session.Close()
	report.ok("live-browser", fmt.Sprintf("launched headless=%s", boolString(headless)))

	// Verify the public login page responded with a Discord title.
	if _, gerr := session.Page.Goto(constants.DefaultSite, playwright.PageGotoOptions{
		WaitUntil: playwright.WaitUntilStateDomcontentloaded,
	}); gerr != nil {
		report.fail("live-page", fmt.Sprintf("goto %s: %v", constants.DefaultSite, gerr))
		return
	}
	report.ok("live-page", "opened "+constants.DefaultSite)
	title, terr := session.Page.Title()
	if terr != nil {
		report.fail("live-login", fmt.Sprintf("title: %v", terr))
		return
	}
	if !strings.Contains(title, "Discord") {
		report.fail("live-login", fmt.Sprintf("title %q does not contain Discord", title))
		return
	}
	report.ok("live-login", fmt.Sprintf("title contains Discord (%q)", title))
}
