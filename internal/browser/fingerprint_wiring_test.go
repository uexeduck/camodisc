package browser

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/uexeduck/camodisc/internal/constants"
	"github.com/uexeduck/camodisc/internal/fingerprint"
)

func reassembleConfig(t *testing.T, env map[string]string) map[string]any {
	t.Helper()
	raw := ""
	for i := 1; ; i++ {
		chunk, ok := env[fmt.Sprintf("CAMOU_CONFIG_%d", i)]
		if !ok {
			break
		}
		raw += chunk
	}
	if raw == "" {
		t.Fatalf("no CAMOU_CONFIG_* chunks in env")
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("config chunks are not valid JSON: %v", err)
	}
	return parsed
}

func TestBuildBrowserEnvDefaultGeneratesFingerprint(t *testing.T) {
	env, prefs, err := buildBrowserEnv(nil, LaunchOptions{})
	if err != nil {
		t.Fatalf("buildBrowserEnv: %v", err)
	}
	if env == nil {
		t.Fatalf("buildBrowserEnv returned nil env")
	}
	cfg := reassembleConfig(t, env)
	for _, key := range []string{
		"navigator.userAgent", "navigator.platform", "navigator.oscpu",
		"screen.width", "screen.height", "screen.availWidth", "screen.availHeight",
		"webGl:vendor", "webGl:renderer", "webGl:contextAttributes",
		"webGl:parameters", "webGl:shaderPrecisionFormats", "webGl:supportedExtensions",
		"fonts", "voices", "voices:blockIfNotDefined",
		"mediaDevices:enabled", "fonts:spacing_seed", "audio:seed", "canvas:seed",
	} {
		if _, ok := cfg[key]; !ok {
			t.Errorf("generated config missing %s", key)
		}
	}
	if _, exists := cfg["humanize"]; exists {
		t.Errorf("humanize should be absent when Humanize is false")
	}
	width, _ := cfg["screen.width"].(float64)
	height, _ := cfg["screen.height"].(float64)
	if width <= 0 || height <= 0 || width > float64(constants.WindowWidth) || height > float64(constants.WindowHeight) {
		t.Errorf("screen %vx%v exceeds default pin %dx%d", width, height, constants.WindowWidth, constants.WindowHeight)
	}
	if prefs["webgl.force-enabled"] != true {
		t.Errorf("webgl.force-enabled pref = %v", prefs["webgl.force-enabled"])
	}
	if _, ok := prefs["webgl.enable-webgl2"].(bool); !ok {
		t.Errorf("webgl.enable-webgl2 pref missing/non-bool: %v", prefs["webgl.enable-webgl2"])
	}
}

func TestBuildBrowserEnvHumanizeAndUserConfig(t *testing.T) {
	opts := LaunchOptions{
		Humanize: true,
		Fingerprint: &fingerprint.GenerateOptions{
			OS:        []string{"linux"},
			FFVersion: "150",
			RandSeed:  11,
			UserConfig: map[string]any{
				"screen.width":       1234,
				"screen.height":      777,
				"screen.availWidth":  1234,
				"screen.availHeight": 777,
			},
		},
	}
	env, _, err := buildBrowserEnv(nil, opts)
	if err != nil {
		t.Fatalf("buildBrowserEnv: %v", err)
	}
	cfg := reassembleConfig(t, env)
	if cfg["humanize"] != true {
		t.Errorf("humanize = %v, want true", cfg["humanize"])
	}
	if cfg["screen.width"] != float64(1234) || cfg["screen.height"] != float64(777) {
		t.Errorf("user screen not kept: %v x %v", cfg["screen.width"], cfg["screen.height"])
	}

	// Explicit user humanize=false wins over LaunchOptions.Humanize (set_into).
	opts.Fingerprint = &fingerprint.GenerateOptions{
		OS:         []string{"linux"},
		FFVersion:  "150",
		RandSeed:   11,
		UserConfig: map[string]any{"humanize": false},
	}
	env, _, err = buildBrowserEnv(nil, opts)
	if err != nil {
		t.Fatalf("buildBrowserEnv: %v", err)
	}
	cfg = reassembleConfig(t, env)
	if cfg["humanize"] != false {
		t.Errorf("user humanize=false overridden: %v", cfg["humanize"])
	}
}

func TestBuildBrowserEnvEnvOverride(t *testing.T) {
	override := `{"humanize":true,"custom":1}`
	extra := map[string]string{
		"CAMOU_CONFIG_1":    override,
		"CAMODISC_TEST_VAR": "kept",
	}
	env, prefs, err := buildBrowserEnv(extra, LaunchOptions{})
	if err != nil {
		t.Fatalf("buildBrowserEnv: %v", err)
	}
	if env["CAMOU_CONFIG_1"] != override {
		t.Errorf("explicit CAMOU_CONFIG_1 overwritten: %q", env["CAMOU_CONFIG_1"])
	}
	if env["CAMODISC_TEST_VAR"] != "kept" {
		t.Errorf("extra env lost: %v", env["CAMODISC_TEST_VAR"])
	}
	if prefs != nil {
		t.Errorf("prefs should be nil when config env is caller-supplied: %v", prefs)
	}
}

func TestBuildBrowserEnvPrefsMerge(t *testing.T) {
	opts := LaunchOptions{
		FirefoxUserPrefs: map[string]any{
			"webgl.force-enabled": false,
			"custom.pref":         1,
		},
	}
	_, prefs, err := buildBrowserEnv(nil, opts)
	if err != nil {
		t.Fatalf("buildBrowserEnv: %v", err)
	}
	if prefs["webgl.force-enabled"] != false {
		t.Errorf("caller webgl.force-enabled overridden: %v", prefs["webgl.force-enabled"])
	}
	if prefs["custom.pref"] != 1 {
		t.Errorf("custom pref lost: %v", prefs["custom.pref"])
	}
	if _, ok := prefs["webgl.enable-webgl2"].(bool); !ok {
		t.Errorf("webgl.enable-webgl2 missing: %v", prefs["webgl.enable-webgl2"])
	}
}

func TestBuildBrowserEnvProfiles(t *testing.T) {
	// ProfileBot without explicit Fingerprint blocks images: prefs carry
	// permissions.default.image = 2; config has no block keys.
	env, prefs, err := buildBrowserEnv(nil, LaunchOptions{}.WithProfile(ProfileBot))
	if err != nil {
		t.Fatalf("buildBrowserEnv ProfileBot: %v", err)
	}
	reassembleConfig(t, env) // generated config still valid JSON
	if prefs["permissions.default.image"] != 2 {
		t.Errorf("ProfileBot permissions.default.image = %v, want 2", prefs["permissions.default.image"])
	}
	if _, ok := prefs["webgl.force-enabled"]; !ok {
		t.Errorf("ProfileBot lost webgl.force-enabled pref: %v", prefs)
	}

	// Default/Interactive does not set the block pref.
	_, prefs, err = buildBrowserEnv(nil, LaunchOptions{})
	if err != nil {
		t.Fatalf("buildBrowserEnv interactive: %v", err)
	}
	if _, exists := prefs["permissions.default.image"]; exists {
		t.Errorf("interactive profile set permissions.default.image: %v", prefs["permissions.default.image"])
	}

	// Explicit Fingerprint opts win over ProfileBot (BlockImages=false).
	_, prefs, err = buildBrowserEnv(nil, LaunchOptions{
		Profile:     ProfileBot,
		Fingerprint: &fingerprint.GenerateOptions{OS: []string{"linux"}, FFVersion: "150", RandSeed: 3, BlockImages: false},
	})
	if err != nil {
		t.Fatalf("buildBrowserEnv explicit Fingerprint: %v", err)
	}
	if _, exists := prefs["permissions.default.image"]; exists {
		t.Errorf("explicit Fingerprint.BlockImages=false did not win: %v", prefs["permissions.default.image"])
	}

	// Explicit Fingerprint opts can enable BlockImages on Interactive.
	_, prefs, err = buildBrowserEnv(nil, LaunchOptions{
		Fingerprint: &fingerprint.GenerateOptions{OS: []string{"linux"}, FFVersion: "150", RandSeed: 3, BlockImages: true},
	})
	if err != nil {
		t.Fatalf("buildBrowserEnv explicit BlockImages=true: %v", err)
	}
	if prefs["permissions.default.image"] != 2 {
		t.Errorf("explicit Fingerprint.BlockImages=true missing pref: %v", prefs)
	}

	// Python assigns the block pref after caller prefs, so it overwrites a
	// caller-supplied permissions.default.image.
	_, prefs, err = buildBrowserEnv(nil, LaunchOptions{
		Profile: ProfileBot,
		FirefoxUserPrefs: map[string]any{
			"permissions.default.image": 1,
		},
	})
	if err != nil {
		t.Fatalf("buildBrowserEnv caller pref: %v", err)
	}
	if prefs["permissions.default.image"] != 2 {
		t.Errorf("ProfileBot did not overwrite caller permissions.default.image: %v", prefs["permissions.default.image"])
	}
}

func TestFingerprintGenerateOptionsDefaults(t *testing.T) {
	gen := fingerprintGenerateOptions(LaunchOptions{})
	if len(gen.OS) != 0 {
		t.Errorf("default OS = %v, want nil/all", gen.OS)
	}
	if gen.FFVersion != "159" {
		t.Errorf("default FFVersion = %q", gen.FFVersion)
	}
	if gen.Screen == nil || gen.Screen.MaxWidth != constants.WindowWidth || gen.Screen.MaxHeight != constants.WindowHeight {
		t.Errorf("default Screen = %+v, want %dx%d", gen.Screen, constants.WindowWidth, constants.WindowHeight)
	}
	if gen.Window == nil || gen.Window[0] != constants.WindowWidth || gen.Window[1] != constants.WindowHeight {
		t.Errorf("default Window = %v, want %dx%d", gen.Window, constants.WindowWidth, constants.WindowHeight)
	}

	gen = fingerprintGenerateOptions(LaunchOptions{ScreenWidth: 1366, ScreenHeight: 768})
	if gen.Screen == nil || gen.Screen.MaxWidth != 1366 || gen.Screen.MaxHeight != 768 {
		t.Errorf("ScreenWidth/Height override ignored: %+v", gen.Screen)
	}

	if gen.BlockImages {
		t.Errorf("default ProfileInteractive set BlockImages")
	}

	gen = fingerprintGenerateOptions(LaunchOptions{}.WithProfile(ProfileBot))
	if !gen.BlockImages {
		t.Errorf("ProfileBot without Fingerprint did not set BlockImages")
	}

	// Explicit Fingerprint wins over Profile, even if BlockImages is false.
	gen = fingerprintGenerateOptions(LaunchOptions{
		Profile:     ProfileBot,
		Fingerprint: &fingerprint.GenerateOptions{BlockImages: false},
	})
	if gen.BlockImages {
		t.Errorf("explicit Fingerprint.BlockImages=false overridden by ProfileBot")
	}

	explicitScreen := &fingerprint.ScreenCons{MaxWidth: 2560, MaxHeight: 1440}
	explicitWindow := [2]int{1600, 900}
	gen = fingerprintGenerateOptions(LaunchOptions{
		Fingerprint: &fingerprint.GenerateOptions{
			OS:        []string{"macos", "windows"},
			FFVersion: "150",
			Screen:    explicitScreen,
			Window:    &explicitWindow,
			RandSeed:  5,
		},
		ScreenWidth:  1366,
		ScreenHeight: 768,
	})
	if len(gen.OS) != 2 || gen.OS[0] != "macos" || gen.FFVersion != "150" || gen.Screen != explicitScreen || gen.Window != &explicitWindow || gen.RandSeed != 5 {
		t.Errorf("explicit Fingerprint options not preserved: %+v", gen)
	}
}
