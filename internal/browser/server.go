package browser

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/auth"
	"github.com/uexeduck/camodisc/internal/constants"
	"github.com/uexeduck/camodisc/internal/reading"
	"github.com/uexeduck/camodisc/internal/telemetry"
)

//go:embed launch_server.js
var launchServerJS string

// playwrightDriverVersion matches the driver bundled with
// github.com/mxschmitt/playwright-go v0.6201.1. See playwrightDriverPaths for
// the resolution order and the environment overrides.
const playwrightDriverVersion = "1.62.1"

var (
	ipv6EndpointRe = regexp.MustCompile(`^ws://\[([^\]]+)\]:(\d+)`)
	hostEndpointRe = regexp.MustCompile(`^ws://([^:/]+):(\d+)`)
	wsEndpointRe   = regexp.MustCompile(`ws://\S+`)
	ansiRe         = regexp.MustCompile(`\x1b\[[0-9;]*m`)
)

func endpointIn(line string) string {
	clean := ansiRe.ReplaceAllString(line, "")
	return strings.TrimSpace(wsEndpointRe.FindString(clean))
}

// wsHostPort splits a websocket endpoint into (host, port), handling the
// bracketed IPv6 form Playwright often reports, e.g. ws://[::1]:63523/<guid>.
func wsHostPort(endpoint string) (string, int, bool) {
	if m := ipv6EndpointRe.FindStringSubmatch(endpoint); m != nil {
		port, err := strconv.Atoi(m[2])
		if err != nil {
			return "", 0, false
		}
		return m[1], port, true
	}
	if m := hostEndpointRe.FindStringSubmatch(endpoint); m != nil {
		port, err := strconv.Atoi(m[2])
		if err != nil {
			return "", 0, false
		}
		return m[1], port, true
	}
	return "", 0, false
}

// ServerState is the record written to browser.json for the persistent
// browser daemon.
type ServerState struct {
	Endpoint string `json:"endpoint"`
	PID      int    `json:"pid"`
	Headless bool   `json:"headless"`
	Humanize bool   `json:"humanize"`
	Started  string `json:"started"`
}

func resolveStatePath(path string) string {
	if path == "" {
		return constants.DefaultBrowserState
	}
	return path
}

func firstPath(paths []string) string {
	if len(paths) > 0 {
		return paths[0]
	}
	return ""
}

// BrowserServerState reads the running persistent browser's details, or nil
// when there is no valid record. Missing headless/humanize fields default to
// true, matching Python's bool(state.get(..., True)).
func BrowserServerState(path ...string) *ServerState {
	p := resolveStatePath(firstPath(path))
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil || data == nil {
		return nil
	}
	endpoint, ok := data["endpoint"].(string)
	if !ok || endpoint == "" {
		return nil
	}
	state := &ServerState{Endpoint: endpoint, Headless: true, Humanize: true}
	if v, ok := data["pid"].(float64); ok {
		state.PID = int(v)
	}
	if v, ok := data["headless"].(bool); ok {
		state.Headless = v
	}
	if v, ok := data["humanize"].(bool); ok {
		state.Humanize = v
	}
	if v, ok := data["started"].(string); ok {
		state.Started = v
	}
	return state
}

// WriteBrowserServerState writes the daemon state file with 0600 permissions
// where supported.
func WriteBrowserServerState(path string, state *ServerState) error {
	p := resolveStatePath(path)
	if state == nil {
		return errors.New("nil browser server state")
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(p, data, 0o600); err != nil {
		return err
	}
	_ = os.Chmod(p, 0o600) // best effort
	return nil
}

// AliveOptions controls BrowserServerAlive. Zero fields select defaults: read
// the default state path, 2 second dial timeout.
type AliveOptions struct {
	State    *ServerState
	Path     string
	TimeoutS float64
}

// BrowserServerAlive reports whether the recorded browser is still listening.
// It connects to the endpoint port rather than trusting the pid.
func BrowserServerAlive(opts ...AliveOptions) bool {
	var o AliveOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	state := o.State
	if state == nil {
		state = BrowserServerState(o.Path)
	}
	if state == nil || state.Endpoint == "" {
		return false
	}
	host, port, ok := wsHostPort(state.Endpoint)
	if !ok {
		return false
	}
	timeoutS := o.TimeoutS
	if timeoutS <= 0 {
		timeoutS = 2.0
	}
	conn, err := net.DialTimeout(
		"tcp",
		net.JoinHostPort(host, strconv.Itoa(port)),
		time.Duration(timeoutS*float64(time.Second)),
	)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// ServerOptions configure StartBrowserServer. Launch carries extra launch
// kwargs, applied after the default geometry, like Python launch_kwargs.
type ServerOptions struct {
	Headless       bool
	Humanize       bool
	ExecutablePath string
	Launch         LaunchOptions
	StatePath      string
	LogPath        string
	TimeoutS       float64
}

// playwrightDriverPaths returns the node executable and Playwright driver
// package directory used to run the embedded launch_server.js.
//
// Resolution order (intentionally mirrors playwright-go's RunOptions):
//  1. PLAYWRIGHT_DRIVER_PATH (driver root containing node and package/);
//     otherwise the user cache directory:
//     Linux ~/.cache/ms-playwright-go/1.62.1,
//     macOS ~/Library/Caches/ms-playwright-go/1.62.1,
//     Windows %USERPROFILE%\AppData\Local\ms-playwright-go\1.62.1.
//  2. If that version directory is absent, scan sibling version directories
//     under ms-playwright-go/ (newest name first) for one containing
//     node + package/index.js.
//  3. Node binary can be overridden with PLAYWRIGHT_NODEJS_PATH; the package
//     directory can be redirected with PLAYWRIGHT_CLI_PATH (its directory is
//     assumed to hold index.js, for distro/Nix layouts).
//
// Fragility note: step 1 hardcodes playwrightDriverVersion = "1.62.1" to
// match playwright-go v0.6201.1; an upgrade that changes the driver version
// should update that constant (or set PLAYWRIGHT_DRIVER_PATH).
func playwrightDriverPaths() (string, string, error) {
	var dirs []string
	if env := strings.TrimSpace(os.Getenv("PLAYWRIGHT_DRIVER_PATH")); env != "" {
		dirs = append(dirs, env)
	} else {
		cache, err := defaultCacheDirectory()
		if err != nil {
			return "", "", err
		}
		root := filepath.Join(cache, "ms-playwright-go")
		exact := filepath.Join(root, playwrightDriverVersion)
		dirs = append(dirs, exact)
		if entries, rerr := os.ReadDir(root); rerr == nil {
			var names []string
			for _, entry := range entries {
				if entry.IsDir() {
					names = append(names, entry.Name())
				}
			}
			sort.Strings(names)
			for i := len(names) - 1; i >= 0; i-- {
				candidate := filepath.Join(root, names[i])
				if candidate != exact {
					dirs = append(dirs, candidate)
				}
			}
		}
	}
	var tried []string
	for _, dir := range dirs {
		node := strings.TrimSpace(os.Getenv("PLAYWRIGHT_NODEJS_PATH"))
		if node == "" {
			name := "node"
			if runtime.GOOS == "windows" {
				name = "node.exe"
			}
			node = filepath.Join(dir, name)
		}
		pkgDir := filepath.Join(dir, "package")
		if cli := strings.TrimSpace(os.Getenv("PLAYWRIGHT_CLI_PATH")); cli != "" {
			pkgDir = filepath.Dir(cli)
		}
		tried = append(tried, dir)
		resolvedNode, ok := resolveExecutable(node)
		if !ok {
			continue
		}
		if _, err := os.Stat(filepath.Join(pkgDir, "index.js")); err != nil {
			continue
		}
		return resolvedNode, pkgDir, nil
	}
	return "", "", fmt.Errorf(
		"playwright driver not found (tried %s; set PLAYWRIGHT_DRIVER_PATH to the driver root containing node and package/): last directory %s",
		strings.Join(tried, ", "),
		firstPathOrDefault(tried),
	)
}

func firstPathOrDefault(paths []string) string {
	if len(paths) > 0 {
		return paths[len(paths)-1]
	}
	return "<none>"
}

func defaultCacheDirectory() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("could not get user home directory: %w", err)
	}
	switch runtime.GOOS {
	case "windows":
		return filepath.Join(home, "AppData", "Local"), nil
	case "darwin":
		return filepath.Join(home, "Library", "Caches"), nil
	case "linux":
		return filepath.Join(home, ".cache"), nil
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("could not determine cache directory: %w", err)
	}
	return cache, nil
}

func resolveExecutable(candidate string) (string, bool) {
	if candidate == "" {
		return "", false
	}
	if strings.ContainsAny(candidate, `/\`) || filepath.IsAbs(candidate) {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, true
		}
	}
	if found, err := exec.LookPath(candidate); err == nil {
		return found, true
	}
	if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
		return candidate, true
	}
	return "", false
}

// StartBrowserServer starts the browser in the background and records how to
// reach it in browser.json. Output goes to logPath rather than a pipe so the
// daemon survives the parent exiting; the detached node process is stopped
// with StopBrowserServer.
func StartBrowserServer(opts ...ServerOptions) (*ServerState, error) {
	var o ServerOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	statePath := resolveStatePath(o.StatePath)
	logPath := o.LogPath
	if logPath == "" {
		logPath = constants.BrowserServerLog
	}
	timeoutS := o.TimeoutS
	if timeoutS <= 0 {
		timeoutS = 120.0
	}

	if BrowserServerAlive(AliveOptions{Path: statePath}) {
		if existing := BrowserServerState(statePath); existing != nil {
			return existing, nil
		}
	}

	launch := LaunchOptions{Headless: o.Headless, Humanize: o.Humanize}
	if geom := LaunchGeometry(); geom.Enabled() {
		launch.ScreenWidth = geom.Width
		launch.ScreenHeight = geom.Height
	}
	launch = mergeLaunchOptions(launch, o.Launch)
	if o.ExecutablePath != "" {
		launch.ExecutablePath = o.ExecutablePath
	}

	execPath, err := findBrowserExecutable(launch.ExecutablePath)
	if err != nil {
		return nil, err
	}
	nodePath, pkgDir, err := playwrightDriverPaths()
	if err != nil {
		return nil, err
	}

	env, prefs, err := buildBrowserEnv(launch.Env, launch)
	if err != nil {
		return nil, err
	}
	jsOptions := map[string]any{
		"executablePath": execPath,
		"headless":       launch.Headless,
	}
	if len(launch.Args) > 0 {
		jsOptions["args"] = launch.Args
	}
	if len(prefs) > 0 {
		jsOptions["firefoxUserPrefs"] = prefs
	}
	if launch.Proxy != nil {
		proxy := map[string]any{"server": launch.Proxy.Server}
		if launch.Proxy.Bypass != nil {
			proxy["bypass"] = *launch.Proxy.Bypass
		}
		if launch.Proxy.Username != nil {
			proxy["username"] = *launch.Proxy.Username
		}
		if launch.Proxy.Password != nil {
			proxy["password"] = *launch.Proxy.Password
		}
		jsOptions["proxy"] = proxy
	}
	if len(env) > 0 {
		jsOptions["env"] = env
	}
	if launch.TimeoutMs > 0 {
		jsOptions["timeout"] = launch.TimeoutMs
	}
	if len(launch.IgnoreDefaultArgs) > 0 {
		jsOptions["ignoreDefaultArgs"] = launch.IgnoreDefaultArgs
	}
	if launch.IgnoreAllDefaultArgs != nil {
		jsOptions["ignoreAllDefaultArgs"] = *launch.IgnoreAllDefaultArgs
	}
	payload, err := json.Marshal(jsOptions)
	if err != nil {
		return nil, fmt.Errorf("encode browser server options: %w", err)
	}

	// Truncate rather than append: a previous run's endpoint line would hand
	// out a dead endpoint as if the server had just started.
	logFile, err := os.Create(logPath)
	if err != nil {
		return nil, fmt.Errorf("open browser server log %s: %w", logPath, err)
	}
	cmd := exec.Command(nodePath, "-e", launchServerJS, pkgDir)
	cmd.Dir = pkgDir
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("create browser server stdin: %w", err)
	}
	// Detach into a new session so the daemon survives this process exiting.
	// POSIX only; a Windows build needs a _windows helper for CreationFlags.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("spawn browser server with %s: %w", nodePath, err)
	}
	_ = logFile.Close()

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	frame := base64.StdEncoding.EncodeToString(payload) + "\n"
	_, _ = stdin.Write([]byte(frame))
	_ = stdin.Close()

	endpoint := ""
	deadline := time.Now().Add(time.Duration(timeoutS * float64(time.Second)))
	for time.Now().Before(deadline) {
		select {
		case waitErr := <-waitCh:
			code := 0
			if waitErr != nil {
				var exitErr *exec.ExitError
				if errors.As(waitErr, &exitErr) {
					code = exitErr.ExitCode()
				} else {
					code = -1
				}
			}
			tail := strings.TrimSpace(readLogTail(logPath, 400))
			if tail != "" {
				return nil, fmt.Errorf("browser server exited with code %d: %s", code, tail)
			}
			return nil, fmt.Errorf("browser server exited with code %d", code)
		default:
		}
		if data, rerr := os.ReadFile(logPath); rerr == nil {
			if endpoint = endpointIn(string(data)); endpoint != "" {
				break
			}
		}
		time.Sleep(400 * time.Millisecond)
	}

	if endpoint == "" {
		terminateProcess(cmd.Process)
		return nil, fmt.Errorf(
			"browser server did not report an endpoint within %.0fs; see %s",
			timeoutS, logPath,
		)
	}

	state := &ServerState{
		Endpoint: endpoint,
		PID:      cmd.Process.Pid,
		Headless: launch.Headless,
		Humanize: launch.Humanize,
		Started:  time.Now().Format("2006-01-02T15:04:05"),
	}
	if err := WriteBrowserServerState(statePath, state); err != nil {
		return nil, fmt.Errorf("write browser state %s: %w", statePath, err)
	}
	return state, nil
}

func readLogTail(path string, n int) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	text := strings.ToValidUTF8(string(raw), "")
	runes := []rune(text)
	if len(runes) > n {
		runes = runes[len(runes)-n:]
	}
	return string(runes)
}

func terminateProcess(proc *os.Process) {
	if proc == nil {
		return
	}
	if runtime.GOOS == "windows" {
		_ = proc.Kill()
		return
	}
	_ = proc.Signal(syscall.SIGTERM)
}

// StopOptions control StopBrowserServer.
type StopOptions struct {
	Path  string
	WaitS float64
}

// StopBrowserServer stops the persistent browser. It returns true if a state
// record existed (a running server was signalled), matching Python.
func StopBrowserServer(opts ...StopOptions) bool {
	var o StopOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	path := resolveStatePath(o.Path)
	state := BrowserServerState(path)
	if state == nil {
		return false
	}
	waitS := o.WaitS
	if waitS == 0 {
		waitS = 10.0
	}
	if state.PID > 0 {
		if proc, err := os.FindProcess(state.PID); err == nil {
			terminateProcess(proc)
		}
	}
	deadline := time.Now().Add(time.Duration(waitS * float64(time.Second)))
	for time.Now().Before(deadline) {
		if !BrowserServerAlive(AliveOptions{State: state}) {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	_ = os.Remove(path)
	return true
}

// ConnectBrowser attaches to a running Camoufox and returns the Playwright
// driver plus browser.
func ConnectBrowser(endpoint string, timeoutMs ...float64) (*playwright.Playwright, playwright.Browser, error) {
	timeout := 30000.0
	if len(timeoutMs) > 0 {
		timeout = timeoutMs[0]
	}
	pw, err := startPlaywright()
	if err != nil {
		return nil, nil, err
	}
	options := playwright.BrowserTypeConnectOptions{Timeout: &timeout}
	browser, err := pw.Firefox.Connect(endpoint, options)
	if err != nil {
		_ = pw.Stop()
		return nil, nil, fmt.Errorf("connect browser %s: %w", endpoint, err)
	}
	return pw, browser, nil
}

func warmDiscordPage(browser playwright.Browser, host ...string) (playwright.BrowserContext, playwright.Page) {
	wantedHost := "discord.com"
	if len(host) > 0 && host[0] != "" {
		wantedHost = host[0]
	}
	for _, ctx := range browser.Contexts() {
		for _, page := range ctx.Pages() {
			if page == nil || page.IsClosed() {
				continue
			}
			if strings.Contains(page.URL(), wantedHost) {
				return ctx, page
			}
		}
	}
	return nil, nil
}

// AttachOptions configure AttachedSession. Validate, ReusePage and KeepContext
// default to true when left nil, matching Python's keyword defaults.
type AttachOptions struct {
	Site        string
	SessionPath string
	StatePath   string
	OSName      string
	Validate    *bool
	ReusePage   *bool
	KeepContext *bool
	Goto        string
	// Telemetry, when non-nil, is attached to pages created or adopted while
	// attaching to the persistent browser.
	Telemetry *telemetry.Collector
}

func boolOr(ptr *bool, fallback bool) bool {
	if ptr == nil {
		return fallback
	}
	return *ptr
}

func durationPtr(ms float64) *float64 {
	return &ms
}

// AttachedSession attaches to the persistent browser and restores the saved
// session. It returns nil, nil when no browser is running, when connecting
// fails, or when the saved session no longer authenticates. The returned
// Session does not own the browser.
func AttachedSession(opts ...AttachOptions) (*Session, error) {
	var o AttachOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	site := o.Site
	if site == "" {
		site = constants.DefaultSite
	}
	sessionPath := o.SessionPath
	if sessionPath == "" {
		sessionPath = constants.DefaultSession
	}
	statePath := o.StatePath
	if statePath == "" {
		statePath = constants.DefaultBrowserState
	}
	validate := boolOr(o.Validate, true)
	reusePage := boolOr(o.ReusePage, true)
	keepContext := boolOr(o.KeepContext, true)

	state := BrowserServerState(statePath)
	if state == nil || !BrowserServerAlive(AliveOptions{State: state, Path: statePath}) {
		return nil, nil
	}
	pw, browser, err := ConnectBrowser(state.Endpoint)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[discordlib] could not attach to the browser server (%v)\n", err)
		return nil, nil
	}

	var ctx playwright.BrowserContext
	cleanup := func() {
		if ctx != nil {
			_ = ctx.Close()
		}
		if pw != nil {
			_ = pw.Stop()
		}
	}

	if reusePage {
		warmCtx, warmPage := warmDiscordPage(browser)
		if warmPage != nil {
			session := &Session{
				Playwright:  pw,
				Browser:     browser,
				Ctx:         warmCtx,
				Page:        warmPage,
				SessionPath: sessionPath,
				Attached:    true,
				KeepContext: keepContext,
				Telemetry:   o.Telemetry,
			}
			AttachTelemetry(warmPage, o.Telemetry)
			reading.DismissAppPrompt(warmPage)
			if !validate || (IsLoggedIn(warmPage) && waitUntilAuthenticated(warmPage) && reading.ClientReady(warmPage)) {
				session.LoggedIn = true
				if o.Goto != "" {
					if err := reading.GotoChannel(warmPage, o.Goto, reading.GotoChannelOptions{TimeoutS: 90}); err != nil {
						fmt.Fprintf(os.Stderr, "[discordlib] could not open %s (%v)\n", o.Goto, err)
					}
				}
				return session, nil
			}
			// Token gone or page not a usable client: fall through to a fresh
			// context in the same running browser.
		}
	}

	newCtx, err := OpenContext(browser, sessionPath)
	if err != nil {
		cleanup()
		return nil, err
	}
	ctx = newCtx
	page, err := ctx.NewPage()
	if err != nil {
		cleanup()
		return nil, err
	}
	session := &Session{
		Playwright:  pw,
		Browser:     browser,
		Ctx:         ctx,
		Page:        page,
		SessionPath: sessionPath,
		Attached:    true,
		KeepContext: keepContext,
		Telemetry:   o.Telemetry,
	}
	AttachTelemetry(page, o.Telemetry)
	if !validate {
		session.LoggedIn = true
		return session, nil
	}

	gotoSite := playwright.PageGotoOptions{
		WaitUntil: playwright.WaitUntilStateDomcontentloaded,
		Timeout:   durationPtr(60000),
	}
	if _, err := page.Goto(site, gotoSite); err != nil {
		if _, err2 := page.Goto(site, gotoSite); err2 != nil {
			cleanup()
			return nil, err2
		}
	}
	if !WaitUntilLoggedIn(page, 20.0) || !waitUntilAuthenticated(page) {
		session.Close()
		return nil, nil
	}
	session.LoggedIn = true
	if o.Goto == "" && strings.Contains(page.URL(), "/login") {
		_, _ = page.Goto("https://discord.com/channels/@me", playwright.PageGotoOptions{
			WaitUntil: playwright.WaitUntilStateDomcontentloaded,
			Timeout:   durationPtr(60000),
		})
	}
	if o.Goto != "" {
		if err := reading.GotoChannel(page, o.Goto, reading.GotoChannelOptions{TimeoutS: 90}); err != nil {
			fmt.Fprintf(os.Stderr, "[discordlib] could not open %s (%v)\n", o.Goto, err)
		}
	}
	return session, nil
}

func daemonCanServe(headless bool, statePath string, humanize bool) bool {
	state := BrowserServerState(statePath)
	if state == nil || !BrowserServerAlive(AliveOptions{State: state, Path: statePath}) {
		return true
	}
	daemonHeadless := state.Headless
	daemonHumanize := state.Humanize
	if daemonHeadless != headless {
		daemonLabel := "headed"
		if daemonHeadless {
			daemonLabel = "headless"
		}
		requestedLabel := "a visible window"
		if headless {
			requestedLabel = "headless"
		}
		fmt.Printf(
			"[discordlib] the persistent browser is %s, but this run asked for %s; launching its own browser instead of attaching\n",
			daemonLabel, requestedLabel,
		)
		return false
	}
	if daemonHumanize != humanize {
		fmt.Printf(
			"[discordlib] the persistent browser was started with humanize=%s but this run asked for humanize=%s; launching its own browser instead of attaching (run --stop-server then --serve to change it for good)\n",
			pyBool(daemonHumanize), pyBool(humanize),
		)
		return false
	}
	return true
}

// LoginOptions configure LoginFromCreds. Booleans whose Python defaults are
// true are inverted so the zero value keeps those defaults: NoReuseSession,
// NoSave, NoServer; CloseContext inverts keep_context.
//
// NoWait is kept for compatibility but only suppresses the interactive stdin
// prompts; stdin is never read unless Interactive is true. A non-interactive
// call with no valid saved session returns an error wrapping ErrLoginRequired
// instead of blocking.
type LoginOptions struct {
	CredsPath        string
	Site             string
	Headless         bool
	Humanize         bool
	DryRun           bool
	NoWait           bool
	SessionPath      string
	NoReuseSession   bool
	NoSave           bool
	Launch           LaunchOptions
	NoServer         bool
	BrowserStatePath string
	AttachGoto       string
	CloseContext     bool
	// Interactive allows a fresh headed/visible login flow (QR, password form
	// or manual) and the stdin captcha/2FA prompts.
	Interactive bool
	// QRCode selects QR login in interactive mode. Setup/login default to it.
	QRCode bool
	// Manual opens the login page and waits for the user to log in by hand
	// instead of filling credentials or showing a QR code.
	Manual bool
}

// LoginFromCreds logs in, reusing a saved session when possible, and returns a
// live Session.
//  1. If a persistent browser is running with matching settings and the saved
//     session still authenticates, attach to it.
//  2. If a session file exists and still authenticates, reuse a fresh launch.
//     A token whose whoami failed gets one RefreshSessionToken attempt.
//  3. Otherwise, when Interactive is set, launch a fresh browser and run QR
//     login (QRCode), the manual login wait (Manual), or fill the password
//     form from environment credentials (CAMODISC_EMAIL/CAMODISC_PASSWORD)
//     then creds.txt. Captcha/2FA stdin waits happen only in interactive mode.
//  4. Non-interactive calls with no valid session return an error wrapping
//     ErrLoginRequired and never touch stdin.
//  5. Saving writes the session atomically with 0600 permissions.
func LoginFromCreds(opts ...LoginOptions) (*Session, error) {
	var o LoginOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	credsPath := o.CredsPath
	if credsPath == "" {
		credsPath = DefaultCredsPath()
	}
	sessionPath := o.SessionPath
	if sessionPath == "" {
		sessionPath = DefaultSessionPath()
	}
	statePath := o.BrowserStatePath
	if statePath == "" {
		statePath = constants.DefaultBrowserState
	}
	wait := o.Interactive && !o.NoWait
	reuseSession := !o.NoReuseSession
	save := !o.NoSave
	useServer := !o.NoServer

	// Credentials are resolved lazily: a valid saved session needs neither
	// creds.txt nor environment credentials (zero-config Open).
	creds, _, credsErr := LoginCredsEnv(credsPath)
	site := o.Site
	if site == "" {
		site = strings.TrimSpace(os.Getenv("CAMODISC_LOGIN_SITE"))
	}
	if site == "" && credsErr == nil {
		site = creds.Site
	}
	if site == "" {
		site = constants.DefaultSite
	}

	hasReusableSession := reuseSession && SessionExists(sessionPath)
	if !o.DryRun && !o.Interactive && !hasReusableSession {
		if credsErr != nil {
			return nil, fmt.Errorf("%w: no saved session at %s (%v); run camodisc setup", ErrLoginRequired, sessionPath, credsErr)
		}
		return nil, fmt.Errorf("%w: no saved session at %s; run camodisc setup", ErrLoginRequired, sessionPath)
	}

	// --- 0) attach to a persistent browser, if one is running ---------------
	if reuseSession && !o.DryRun && SessionExists(sessionPath) && useServer &&
		daemonCanServe(o.Headless, statePath, o.Humanize) {
		keepContext := !o.CloseContext
		attached, aerr := AttachedSession(AttachOptions{
			Site:        site,
			SessionPath: sessionPath,
			StatePath:   statePath,
			Goto:        o.AttachGoto,
			KeepContext: &keepContext,
			Telemetry:   o.Launch.Telemetry,
		})
		if aerr != nil {
			return nil, aerr
		}
		if attached != nil {
			fmt.Println("[discordlib] attached to the persistent browser")
			if wait {
				auth.WaitForUser("Already logged in. Press Enter to close.")
			}
			return attached, nil
		}
	}

	launch := LaunchOptions{Headless: o.Headless, Humanize: o.Humanize}
	if geom := LaunchGeometry(); geom.Enabled() {
		launch.ScreenWidth = geom.Width
		launch.ScreenHeight = geom.Height
	}
	launch = mergeLaunchOptions(launch, o.Launch)

	pw, err := startPlaywright()
	if err != nil {
		return nil, err
	}
	browser, err := launchFirefox(pw, launch)
	if err != nil {
		_ = pw.Stop()
		return nil, err
	}

	var session *Session
	cleanup := func() {
		if session != nil {
			session.Close()
			return
		}
		if browser != nil {
			_ = browser.Close()
		}
		_ = pw.Stop()
	}

	// --- 1) try an existing session -----------------------------------------
	if reuseSession && !o.DryRun && SessionExists(sessionPath) {
		ctx, cerr := OpenContext(browser, sessionPath)
		if cerr != nil {
			fmt.Printf("[discordlib] session reuse failed (%v); logging in again\n", cerr)
		} else if page, perr := ctx.NewPage(); perr != nil {
			fmt.Printf("[discordlib] session reuse failed (%v); logging in again\n", perr)
			_ = ctx.Close()
		} else {
			session = &Session{
				Playwright:  pw,
				Browser:     browser,
				Ctx:         ctx,
				Page:        page,
				LoggedIn:    true,
				SessionPath: sessionPath,
				Telemetry:   o.Launch.Telemetry,
			}
			AttachTelemetry(page, o.Launch.Telemetry)
			valid := false
			var failure error
			func() {
				gotoSite := playwright.PageGotoOptions{
					WaitUntil: playwright.WaitUntilStateDomcontentloaded,
					Timeout:   durationPtr(60000),
				}
				if _, err := page.Goto(site, gotoSite); err != nil {
					// One retry: a dropped connection must not cost the session.
					if _, err2 := page.Goto(site, gotoSite); err2 != nil {
						failure = err2
						return
					}
				}
				if WaitUntilLoggedIn(page, 20.0) && waitUntilAuthenticated(page) {
					valid = true
					return
				}
				// Token exists but whoami rejected it: Discord may have rotated
				// it. Refresh once before declaring the session dead.
				if HasToken(page) {
					if rerr := RefreshSessionToken(page); rerr == nil {
						valid = true
						return
					}
				}
				fmt.Println("[discordlib] saved session is no longer valid; logging in again")
				session.LoggedIn = false
			}()
			if failure != nil {
				fmt.Printf("[discordlib] session reuse failed (%v); logging in again\n", failure)
				session.LoggedIn = false
			}
			if valid {
				session.LoggedIn = true
				fmt.Printf("[discordlib] reused saved session from %s\n", sessionPath)
				if wait {
					auth.WaitForUser("Already logged in. Press Enter to close.")
				}
				return session, nil
			}
			_ = ctx.Close()
			session = nil
		}
	}

	// --- 2) fresh login -----------------------------------------------------
	ctx, err := OpenContext(browser)
	if err != nil {
		cleanup()
		return nil, err
	}
	page, err := ctx.NewPage()
	if err != nil {
		cleanup()
		return nil, err
	}
	session = &Session{
		Playwright:  pw,
		Browser:     browser,
		Ctx:         ctx,
		Page:        page,
		SessionPath: sessionPath,
		Telemetry:   o.Launch.Telemetry,
	}
	AttachTelemetry(page, o.Launch.Telemetry)

	if o.DryRun {
		email, password := creds.Email, creds.Password
		if email == "" {
			email = "dryrun@example.com"
		}
		if password == "" {
			password = "placeholder-not-a-real-password"
		}
		if err := auth.GotoLoginPage(page, site, 60); err != nil {
			cleanup()
			return nil, err
		}
		if err := auth.FillLogin(page, email, password, 60); err != nil {
			cleanup()
			return nil, err
		}
		if _, err := auth.SubmitLogin(page, true, 60); err != nil {
			cleanup()
			return nil, err
		}
		fmt.Println("[discordlib] dry run complete (nothing submitted)")
		return session, nil
	}

	if !o.Interactive {
		cleanup()
		if credsErr != nil {
			return nil, fmt.Errorf("%w: no usable saved session at %s (%v)", ErrLoginRequired, sessionPath, credsErr)
		}
		return nil, fmt.Errorf("%w: no usable saved session at %s", ErrLoginRequired, sessionPath)
	}

	switch {
	case o.QRCode && !o.Manual:
		fmt.Println("[discordlib] starting QR login; scan the code in the browser window")
		if err := LoginQR(context.Background(), page, defaultQRWait); err != nil {
			cleanup()
			return nil, fmt.Errorf("%w: %v", ErrLoginRequired, err)
		}
		session.LoggedIn = true
	case o.Manual:
		if _, err := page.Goto(site, playwright.PageGotoOptions{
			WaitUntil: playwright.WaitUntilStateDomcontentloaded,
			Timeout:   durationPtr(60000),
		}); err != nil {
			cleanup()
			return nil, fmt.Errorf("%w: goto %s: %v", ErrLoginRequired, site, err)
		}
		if wait {
			auth.WaitForUser("Log in in the browser window, then press Enter.")
		}
		if !WaitUntilLoggedIn(page, 20.0) || !waitUntilAuthenticated(page) {
			cleanup()
			return nil, fmt.Errorf("%w: manual login did not authenticate", ErrLoginRequired)
		}
		session.LoggedIn = true
	default:
		if credsErr != nil {
			cleanup()
			return nil, fmt.Errorf("%w: resolve credentials: %v", ErrLoginRequired, credsErr)
		}
		email, password := creds.Email, creds.Password
		if email == "" || password == "" {
			cleanup()
			return nil, fmt.Errorf("%w: %s must set both email and password (or set CAMODISC_EMAIL/CAMODISC_PASSWORD)", ErrLoginRequired, credsPath)
		}
		if err := auth.GotoLoginPage(page, site, 60); err != nil {
			cleanup()
			return nil, fmt.Errorf("%w: %v", ErrLoginRequired, err)
		}
		if err := auth.FillLogin(page, email, password, 60); err != nil {
			cleanup()
			return nil, fmt.Errorf("%w: %v", ErrLoginRequired, err)
		}
		ok, err := auth.SubmitLogin(page, false, 60)
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("%w: %v", ErrLoginRequired, err)
		}
		fmt.Printf(
			"[discordlib] submitted (navigated away: %s). Handle captcha/2FA in the browser.\n",
			pyBool(ok),
		)
		if wait {
			auth.WaitForUser("Browser left open. Handle captcha/2FA, then press Enter.")
		}
		validated := WaitUntilLoggedIn(page, 20.0) && waitUntilAuthenticated(page)
		if !validated && HasToken(page) {
			if rerr := RefreshSessionToken(page); rerr == nil {
				validated = true
			}
		}
		if !validated {
			cleanup()
			return nil, fmt.Errorf("%w: login did not authenticate", ErrLoginRequired)
		}
		session.LoggedIn = true
	}

	// --- 3) persist the session ---------------------------------------------
	if save && IsLoggedIn(page) && session.LoggedIn {
		saved, serr := SaveSession(ctx, sessionPath)
		if serr != nil {
			cleanup()
			return nil, serr
		}
		fmt.Printf("[discordlib] saved session -> %s\n", saved)
	} else if save {
		fmt.Println("[discordlib] not logged in yet, so no session was saved")
	}
	return session, nil
}

func pyBool(v bool) string {
	if v {
		return "True"
	}
	return "False"
}

func whoami(page playwright.Page) bool {
	token := WaitForToken(page)
	if token == "" {
		return false
	}
	client := &http.Client{Timeout: 20 * time.Second}
	for attempt := 0; attempt < 3; attempt++ {
		req, err := http.NewRequest("GET", "https://discord.com/api/v9/users/@me", http.NoBody)
		if err != nil {
			return false
		}
		req.Header.Set("Authorization", token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			if attempt+1 >= 3 {
				return false
			}
			time.Sleep(time.Second)
			continue
		}
		status := resp.StatusCode
		if status == http.StatusTooManyRequests {
			var payload map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&payload)
			_ = resp.Body.Close()
			wait := 1.0
			if v, ok := payload["retry_after"].(float64); ok {
				wait = v
			}
			if wait > 10.0 {
				wait = 10.0
			}
			time.Sleep(time.Duration((wait + 0.25) * float64(time.Second)))
			continue
		}
		if status == http.StatusOK || status == http.StatusCreated || status == http.StatusNoContent {
			var payload map[string]any
			err := json.NewDecoder(resp.Body).Decode(&payload)
			_ = resp.Body.Close()
			if err != nil || payload == nil {
				return false
			}
			return true
		}
		_ = resp.Body.Close()
		return false
	}
	return false
}

func waitUntilAuthenticated(page playwright.Page, timeoutS ...float64) bool {
	if page == nil {
		return false
	}
	timeout := 25.0
	if len(timeoutS) > 0 && timeoutS[0] > 0 {
		timeout = timeoutS[0]
	}
	const pollMs = 800.0
	waited := 0.0
	for {
		if whoami(page) {
			return true
		}
		if waited >= timeout*1000 {
			return false
		}
		page.WaitForTimeout(pollMs)
		waited += pollMs
	}
}
