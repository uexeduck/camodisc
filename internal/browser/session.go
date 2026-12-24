// Package browser holds Discord's browser session and persistent-server layer.
//
// Sessions stay alive until an explicit (*Session).Close() call; there are no
// automatic scopes.
package browser

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/constants"
	"github.com/uexeduck/camodisc/internal/fingerprint"
	"github.com/uexeduck/camodisc/internal/telemetry"
)

// Geometry is a pinned screen/window size. A zero Geometry means "let the
// browser choose".
type Geometry struct {
	Width  int
	Height int
}

// Enabled reports whether both dimensions were pinned.
func (g Geometry) Enabled() bool {
	return g.Width > 0 && g.Height > 0
}

// WindowSize returns the browser size to use, or (0, 0) to leave it to the
// browser's fingerprint generation.
//
//	DISCORDLIB_WINDOW=1440x900    a window of that size
//	DISCORDLIB_WINDOW=off         let the browser size itself
//
// A malformed value falls back to the default rather than failing a launch.
func WindowSize() (int, int) {
	spec := strings.ToLower(strings.TrimSpace(os.Getenv("DISCORDLIB_WINDOW")))
	switch spec {
	case "off", "none", "auto", "0":
		return 0, 0
	}
	width, height := constants.WindowWidth, constants.WindowHeight
	if spec != "" {
		cleaned := strings.ReplaceAll(spec, " ", "")
		parts := strings.Split(cleaned, "x")
		if len(parts) == 2 && isDigits(parts[0]) && isDigits(parts[1]) {
			if w, err := strconv.Atoi(parts[0]); err == nil {
				if h, err := strconv.Atoi(parts[1]); err == nil {
					width, height = w, h
				}
			}
		}
	}
	if width < 480 {
		width = 480
	}
	if height < 360 {
		height = 360
	}
	return width, height
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// LaunchGeometry returns the geometry to pin at launch, derived from
// DISCORDLIB_WINDOW. A zero Geometry means no pinning was requested.
func LaunchGeometry() Geometry {
	width, height := WindowSize()
	if width == 0 || height == 0 {
		return Geometry{}
	}
	return Geometry{Width: width, Height: height}
}

// Profile selects a launch preset. The zero value (ProfileInteractive) is the
// default, unblocked profile used by CLI/direct launches.
type Profile int

const (
	// ProfileInteractive is the default: images and media load normally.
	ProfileInteractive Profile = iota
	// ProfileBot blocks images (permissions.default.image=2), intended for
	// headless bot sessions.
	ProfileBot
)

// LaunchOptions are the browser launch settings.
type LaunchOptions struct {
	Headless       bool
	Humanize       bool
	Profile        Profile
	ExecutablePath string
	OS             string
	ScreenWidth    int
	ScreenHeight   int
	Args           []string
	Env            map[string]string
	// Fingerprint configures the Camoufox fingerprint generator
	// (internal/fingerprint). Nil means defaults: all OSes, FFVersion
	// defaultFFVersion, Screen from ScreenWidth/ScreenHeight or
	// LaunchGeometry(), Window from LaunchGeometry(). When non-nil, its
	// fields (including BlockImages) take precedence over Profile.
	Fingerprint          *fingerprint.GenerateOptions
	FirefoxUserPrefs     map[string]any
	Proxy                *playwright.Proxy
	TimeoutMs            float64
	IgnoreDefaultArgs    []string
	IgnoreAllDefaultArgs *bool
	// Telemetry, when non-nil, receives request/response/POST events from
	// pages created for this session (see (*telemetry.Collector).Attach).
	Telemetry *telemetry.Collector
}

// WithProfile returns a copy of o with profile p applied. It only records the
// profile; fingerprintGenerateOptions resolves it when building Fingerprint
// defaults, so an explicit Fingerprint pointer always wins over the profile.
func (o LaunchOptions) WithProfile(p Profile) LaunchOptions {
	o.Profile = p
	return o
}

// defaultFFVersion is used when LaunchOptions.Fingerprint does not set
// FFVersion. There is no Camoufox binary version detection in this package
// (and unpackaged builds carry no version.json); 159 selects the bundled
// v150 preset bundle (presetsV150MinFF = 149) and keeps UA/version rewriting
// current. Callers needing a specific version set Fingerprint.FFVersion.
const defaultFFVersion = "159"

// Session is a live browser + page that stays open until Close is called.
//
// Close has these ownership rules: a normal session closes its context,
// browser and Playwright driver; an attached session never closes the shared
// browser, and keeps its context when KeepContext is set.
type Session struct {
	Playwright  *playwright.Playwright
	Browser     playwright.Browser
	Ctx         playwright.BrowserContext
	Page        playwright.Page
	LoggedIn    bool
	SessionPath string
	Attached    bool
	KeepContext bool
	// Telemetry is the optional collector pages created by this session are
	// attached to.
	Telemetry *telemetry.Collector

	closed  bool
	closeMu sync.Mutex
}

func resolveSessionPath(path string) string {
	if path == "" {
		return DefaultSessionPath()
	}
	return path
}

// SessionExists reports whether path is a non-empty file that looks like a
// saved Playwright storage state (contains cookies or origins).
func SessionExists(path string) bool {
	p := resolveSessionPath(path)
	info, err := os.Stat(p)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return false
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return false
	}
	_, hasCookies := data["cookies"]
	_, hasOrigins := data["origins"]
	return hasCookies || hasOrigins
}

func writeSessionAtomic(p string, write func(tmpPath string) error) error {
	if err := EnsureSessionDir(p); err != nil {
		return fmt.Errorf("create session directory: %w", err)
	}
	dir := filepath.Dir(p)
	if dir == "" {
		dir = "."
	}
	tmp, err := os.CreateTemp(dir, ".session-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp session file: %w", err)
	}
	tmpPath := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close temp session file: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := write(tmpPath); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil && !os.IsPermission(err) {
		return fmt.Errorf("chmod temp session %s: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, p); err != nil {
		return fmt.Errorf("replace session %s: %w", p, err)
	}
	cleanup = false
	_ = os.Chmod(p, 0o600) // best effort
	return nil
}

// SaveSession persists cookies and localStorage from ctx so future runs skip
// login. The write is atomic (temp file + rename) and the result is forced to
// 0600 where supported.
func SaveSession(ctx playwright.BrowserContext, path string) (string, error) {
	p := resolveSessionPath(path)
	if ctx == nil {
		return p, errors.New("nil browser context")
	}
	err := writeSessionAtomic(p, func(tmpPath string) error {
		if _, err := ctx.StorageState(playwright.BrowserContextStorageStateOptions{Path: &tmpPath}); err != nil {
			return fmt.Errorf("save storage state to %s: %w", p, err)
		}
		return nil
	})
	if err != nil {
		return p, err
	}
	return p, nil
}

// ClearSession deletes a saved session file. It returns true when a file was
// removed.
func ClearSession(path string) bool {
	p := resolveSessionPath(path)
	err := os.Remove(p)
	if err == nil {
		return true
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	return false
}

// DescribeSession summarises a saved session without exposing secret values.
func DescribeSession(path string) map[string]any {
	p := resolveSessionPath(path)
	if !SessionExists(p) {
		return map[string]any{"exists": false, "path": p}
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return map[string]any{"exists": false, "path": p}
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return map[string]any{"exists": false, "path": p}
	}
	cookies := 0
	if list, ok := data["cookies"].([]any); ok {
		cookies = len(list)
	}
	originsRaw, _ := data["origins"].([]any)
	origins := make([]any, 0, len(originsRaw))
	keys := make([]any, 0)
	hasToken := false
	for _, item := range originsRaw {
		origin, ok := item.(map[string]any)
		if !ok {
			continue
		}
		origins = append(origins, origin["origin"])
		local, _ := origin["localStorage"].([]any)
		for _, pair := range local {
			kv, ok := pair.(map[string]any)
			if !ok {
				continue
			}
			name := kv["name"]
			keys = append(keys, name)
			if s, ok := name.(string); ok && s == "token" {
				hasToken = true
			}
		}
	}
	var size int64
	if info, err := os.Stat(p); err == nil {
		size = info.Size()
	}
	return map[string]any{
		"exists":             true,
		"path":               p,
		"cookies":            cookies,
		"origins":            origins,
		"local_storage_keys": keys,
		"has_token":          hasToken,
		"size_bytes":         size,
	}
}

// HasToken reports whether Discord's auth token is present in localStorage.
func HasToken(page playwright.Page) bool {
	if page == nil {
		return false
	}
	value, err := page.Evaluate("() => localStorage.getItem('token')")
	if err != nil {
		return false
	}
	return truthy(value)
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0
	case int:
		return x != 0
	default:
		return true
	}
}

// IsLoggedIn is the best-effort check that the current page has an
// authenticated session.
func IsLoggedIn(page playwright.Page) bool {
	return HasToken(page)
}

// LocalToken reads Discord's auth token from the page's localStorage, if
// present. It retries briefly because page.evaluate can throw mid-navigation.
// opts[0] is the attempt count (default 3); delay between attempts is fixed at
// 250ms.
func LocalToken(page playwright.Page, attempts ...int) string {
	if page == nil {
		return ""
	}
	count := 3
	if len(attempts) > 0 {
		count = attempts[0]
	}
	if count < 1 {
		count = 1
	}
	const delayMs = 250.0
	for attempt := 0; attempt < count; attempt++ {
		value, err := page.Evaluate("() => localStorage.getItem('token')")
		if err == nil && truthy(value) {
			switch v := value.(type) {
			case string:
				return strings.Trim(v, `"`)
			default:
				return strings.Trim(fmt.Sprint(v), `"`)
			}
		}
		if attempt+1 < count {
			page.WaitForTimeout(delayMs)
		}
	}
	return ""
}

// WaitForToken waits for the token to reach localStorage rather than sampling
// once. opts[0] is the timeout in seconds (default 8.0); poll interval is
// 400ms. Returns "" once the budget is spent.
func WaitForToken(page playwright.Page, timeoutS ...float64) string {
	if page == nil {
		return ""
	}
	timeout := 8.0
	if len(timeoutS) > 0 {
		timeout = timeoutS[0]
	}
	const pollMs = 400.0
	waited := 0.0
	for {
		if token := LocalToken(page); token != "" {
			return token
		}
		if waited >= timeout*1000 {
			return ""
		}
		page.WaitForTimeout(pollMs)
		waited += pollMs
	}
}

// WaitUntilLoggedIn waits for the auth token to appear rather than sampling
// once. opts[0] is the timeout in seconds (default 20.0); poll interval is
// 500ms.
func WaitUntilLoggedIn(page playwright.Page, timeoutS ...float64) bool {
	if page == nil {
		return false
	}
	timeout := 20.0
	if len(timeoutS) > 0 {
		timeout = timeoutS[0]
	}
	const pollMs = 500.0
	waited := 0.0
	for {
		if IsLoggedIn(page) {
			return true
		}
		if waited >= timeout*1000 {
			return false
		}
		page.WaitForTimeout(pollMs)
		waited += pollMs
	}
}

// OpenContext creates a browser context, optionally restoring a saved session.
// An empty or missing session path produces a fresh context. The variadic
// argument is the session path; the OS fingerprint argument is not supported
// by the plain Playwright context used here.
func OpenContext(browser playwright.Browser, sessionPath ...string) (playwright.BrowserContext, error) {
	if browser == nil {
		return nil, errors.New("nil browser")
	}
	opts := playwright.BrowserNewContextOptions{}
	if len(sessionPath) > 0 && sessionPath[0] != "" && SessionExists(sessionPath[0]) {
		p := sessionPath[0]
		opts.StorageStatePath = &p
	}
	ctx, err := browser.NewContext(opts)
	if err != nil {
		return nil, fmt.Errorf("new browser context: %w", err)
	}
	return ctx, nil
}

// Save saves the current session state. It returns "" and nil when the page is
// not logged in; otherwise it returns the saved path.
func (s *Session) Save(path ...string) (string, error) {
	if s == nil {
		return "", errors.New("nil session")
	}
	if !s.LoggedIn && !IsLoggedIn(s.Page) {
		return "", nil
	}
	target := ""
	if len(path) > 0 {
		target = path[0]
	}
	if target == "" {
		target = s.SessionPath
	}
	if target == "" {
		target = DefaultSessionPath()
	}
	s.SessionPath = target
	s.LoggedIn = true
	return SaveSession(s.Ctx, target)
}

// Close tears down what this session owns, leaving anything shared alone.
func (s *Session) Close() {
	if s == nil {
		return
	}
	s.closeMu.Lock()
	if s.closed {
		s.closeMu.Unlock()
		return
	}
	s.closed = true
	s.closeMu.Unlock()

	if !s.KeepContext && s.Ctx != nil {
		_ = s.Ctx.Close()
	}
	if !s.Attached && s.Browser != nil {
		_ = s.Browser.Close()
	}
	if s.Playwright != nil {
		_ = s.Playwright.Stop()
	}
}

// findBrowserExecutable resolves the browser binary: an explicit option wins,
// then FindBrowserBinary (environment overrides, XDG install locations and
// PATH).
func findBrowserExecutable(explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	return FindBrowserBinary()
}

func processEnvMap() map[string]string {
	env := make(map[string]string)
	for _, kv := range os.Environ() {
		key, value, ok := strings.Cut(kv, "=")
		if ok {
			env[key] = value
		}
	}
	return env
}

func hasCamouConfig(env map[string]string) bool {
	for k := range env {
		if strings.HasPrefix(k, "CAMOU_CONFIG_") {
			return true
		}
	}
	return false
}

// fingerprintGenerateOptions fills LaunchOptions.Fingerprint defaults:
// OS nil = all, FFVersion defaultFFVersion, Screen from ScreenWidth/Height or
// the LaunchGeometry() pin (constants.WindowWidth x WindowHeight by default),
// Window from LaunchGeometry(). When opts.Fingerprint is nil, ProfileBot sets
// BlockImages=true (ProfileInteractive leaves it false). When opts.Fingerprint
// is non-nil the caller wins: its BlockImages value is used as-is and the
// profile does not modify it.
func fingerprintGenerateOptions(opts LaunchOptions) fingerprint.GenerateOptions {
	var gen fingerprint.GenerateOptions
	if opts.Fingerprint != nil {
		gen = *opts.Fingerprint
	} else if opts.Profile == ProfileBot {
		gen.BlockImages = true
	}
	if gen.FFVersion == "" {
		gen.FFVersion = defaultFFVersion
	}
	if gen.Screen == nil {
		width, height := opts.ScreenWidth, opts.ScreenHeight
		if width <= 0 || height <= 0 {
			if geom := LaunchGeometry(); geom.Enabled() {
				width, height = geom.Width, geom.Height
			}
		}
		if width > 0 && height > 0 {
			gen.Screen = &fingerprint.ScreenCons{MaxWidth: width, MaxHeight: height}
		}
	}
	if gen.Window == nil {
		if geom := LaunchGeometry(); geom.Enabled() {
			window := [2]int{geom.Width, geom.Height}
			gen.Window = &window
		}
	}
	return gen
}

// buildBrowserEnv merges the process environment with extra, then adds the
// generated fingerprint's CAMOU_CONFIG_<n> variables (fingerprint.ChunkedEnv)
// and returns the Firefox user prefs set for the covered options.
// Caller-supplied CAMOU_CONFIG_* vars already in the process/extra environment
// win: generation is skipped, preserving the previous override behavior and
// the extra-over-process env ordering.
//
// humanize maps to config["humanize"]=true, the same key the Camoufox binary
// reads for its mouse humanization.
func buildBrowserEnv(extra map[string]string, opts LaunchOptions) (map[string]string, map[string]any, error) {
	env := processEnvMap()
	for k, v := range extra {
		env[k] = v
	}
	if hasCamouConfig(env) {
		if err := addFontconfigEnv(env, opts.ExecutablePath, targetOSFromConfigEnv(env)); err != nil {
			return nil, nil, fmt.Errorf("fontconfig: %w", err)
		}
		return env, nil, nil
	}
	gen := fingerprintGenerateOptions(opts)
	result, err := fingerprint.GenerateWithResult(gen)
	if err != nil {
		return nil, nil, fmt.Errorf("generate fingerprint: %w", err)
	}
	if opts.Humanize {
		fingerprint.SetInto(result.Config, "humanize", true)
	}
	generated := fingerprint.ChunkedEnv(result.Config)
	if generated == nil {
		return nil, nil, errors.New("generate fingerprint: config not JSON-serializable")
	}
	for k, v := range generated {
		env[k] = v
	}
	if err := addFontconfigEnv(env, opts.ExecutablePath, fingerprint.GetTargetOS(result.Config)); err != nil {
		return nil, nil, fmt.Errorf("fontconfig: %w", err)
	}
	prefs := make(map[string]any, len(opts.FirefoxUserPrefs)+len(result.FirefoxUserPrefs))
	for k, v := range opts.FirefoxUserPrefs {
		prefs[k] = v
	}
	// WebGL prefs only fill keys the caller has not already set; caller prefs win.
	for k, v := range result.FirefoxUserPrefs {
		fingerprint.SetInto(prefs, k, v)
	}
	// BlockImages forces permissions.default.image = 2 directly, so it
	// overwrites a caller pref.
	if gen.BlockImages {
		prefs["permissions.default.image"] = 2
	}
	return env, prefs, nil
}

func mergeLaunchOptions(base LaunchOptions, extra LaunchOptions) LaunchOptions {
	if extra.Headless {
		base.Headless = true
	}
	if extra.Humanize {
		base.Humanize = true
	}
	if extra.Profile != 0 {
		base.Profile = extra.Profile
	}
	if extra.ExecutablePath != "" {
		base.ExecutablePath = extra.ExecutablePath
	}
	if extra.OS != "" {
		base.OS = extra.OS
	}
	if extra.ScreenWidth > 0 {
		base.ScreenWidth = extra.ScreenWidth
	}
	if extra.ScreenHeight > 0 {
		base.ScreenHeight = extra.ScreenHeight
	}
	if len(extra.Args) > 0 {
		base.Args = append([]string(nil), extra.Args...)
	}
	if len(extra.Env) > 0 {
		merged := make(map[string]string, len(base.Env)+len(extra.Env))
		for k, v := range base.Env {
			merged[k] = v
		}
		for k, v := range extra.Env {
			merged[k] = v
		}
		base.Env = merged
	}
	if extra.Fingerprint != nil {
		base.Fingerprint = extra.Fingerprint
	}
	if len(extra.FirefoxUserPrefs) > 0 {
		merged := make(map[string]any, len(base.FirefoxUserPrefs)+len(extra.FirefoxUserPrefs))
		for k, v := range base.FirefoxUserPrefs {
			merged[k] = v
		}
		for k, v := range extra.FirefoxUserPrefs {
			merged[k] = v
		}
		base.FirefoxUserPrefs = merged
	}
	if extra.Proxy != nil {
		base.Proxy = extra.Proxy
	}
	if extra.TimeoutMs > 0 {
		base.TimeoutMs = extra.TimeoutMs
	}
	if len(extra.IgnoreDefaultArgs) > 0 {
		base.IgnoreDefaultArgs = append([]string(nil), extra.IgnoreDefaultArgs...)
	}
	if extra.IgnoreAllDefaultArgs != nil {
		base.IgnoreAllDefaultArgs = extra.IgnoreAllDefaultArgs
	}
	if extra.Telemetry != nil {
		base.Telemetry = extra.Telemetry
	}
	return base
}

// AttachTelemetry attaches page to c when both are non-nil. Attach is
// idempotent, so callers may call it at every page-creation point.
func AttachTelemetry(page playwright.Page, c *telemetry.Collector) {
	if page != nil && c != nil {
		c.Attach(page)
	}
}

// ensurePlaywrightDriver installs the Playwright driver (Node runtime +
// driver package, no browsers) on first use, so a fresh machine needs no
// separate setup step. It is a no-op download when the driver already exists
// in the user cache. Runs once per process.
var (
	driverInstallOnce sync.Once
	driverInstallErr  error
)

func ensurePlaywrightDriver() error {
	driverInstallOnce.Do(func() {
		driverInstallErr = playwright.Install(&playwright.RunOptions{SkipInstallBrowsers: true})
	})
	return driverInstallErr
}

func startPlaywright() (*playwright.Playwright, error) {
	if err := ensurePlaywrightDriver(); err != nil {
		return nil, fmt.Errorf("install playwright driver: %w", err)
	}
	pw, err := playwright.Run(&playwright.RunOptions{SkipInstallBrowsers: true})
	if err != nil {
		return nil, fmt.Errorf("start playwright driver: %w", err)
	}
	return pw, nil
}

func launchFirefox(pw *playwright.Playwright, opts LaunchOptions) (playwright.Browser, error) {
	execPath, err := findBrowserExecutable(opts.ExecutablePath)
	if err != nil {
		return nil, err
	}
	headless := opts.Headless
	launch := playwright.BrowserTypeLaunchOptions{
		ExecutablePath: &execPath,
		Headless:       &headless,
	}
	if len(opts.Args) > 0 {
		launch.Args = opts.Args
	}
	if opts.Proxy != nil {
		launch.Proxy = opts.Proxy
	}
	if opts.TimeoutMs > 0 {
		timeout := opts.TimeoutMs
		launch.Timeout = &timeout
	}
	if len(opts.IgnoreDefaultArgs) > 0 {
		launch.IgnoreDefaultArgs = opts.IgnoreDefaultArgs
	}
	if opts.IgnoreAllDefaultArgs != nil {
		launch.IgnoreAllDefaultArgs = opts.IgnoreAllDefaultArgs
	}
	env, prefs, err := buildBrowserEnv(opts.Env, opts)
	if err != nil {
		return nil, err
	}
	if len(prefs) > 0 {
		launch.FirefoxUserPrefs = prefs
	}
	if len(env) > 0 {
		launch.Env = env
	}
	browser, err := pw.Firefox.Launch(launch)
	if err != nil {
		return nil, fmt.Errorf("launch browser with %s: %w", execPath, err)
	}
	return browser, nil
}

// StartBrowser starts a browser without logging in. Headless defaults to
// constants.DefaultHeadless when the zero LaunchOptions is used; humanize is
// off by default.
func StartBrowser(opts LaunchOptions) (*Session, error) {
	pw, err := startPlaywright()
	if err != nil {
		return nil, err
	}
	browser, err := launchFirefox(pw, opts)
	if err != nil {
		_ = pw.Stop()
		return nil, err
	}
	ctx, err := OpenContext(browser)
	if err != nil {
		_ = browser.Close()
		_ = pw.Stop()
		return nil, err
	}
	page, err := ctx.NewPage()
	if err != nil {
		_ = ctx.Close()
		_ = browser.Close()
		_ = pw.Stop()
		return nil, err
	}
	sess := &Session{
		Playwright: pw,
		Browser:    browser,
		Ctx:        ctx,
		Page:       page,
		Telemetry:  opts.Telemetry,
	}
	AttachTelemetry(page, opts.Telemetry)
	return sess, nil
}
