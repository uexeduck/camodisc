package fingerprint

import "fmt"

// ScreenCons constrains screen geometry to the maximum display bounds. On the
// preset path only the maximum constraints are used, by ClampScreenToDisplay;
// a non-positive value is unset.
type ScreenCons struct {
	MaxWidth  int
	MaxHeight int
}

// GenerateOptions configures the preset-path config generator. The field set
// mirrors the relevant launch options.
//
// Window is accepted for launch-option compatibility. It applies only to
// synthetic BrowserForge fingerprints; on the preset path it is ignored.
//
// BlockImages only sets the Firefox user pref permissions.default.image = 2;
// there is no separate media-blocking option.
//
// RandSeed selects the random source. Non-zero yields a deterministic
// generator; zero seeds from time.Now().UnixNano().
type GenerateOptions struct {
	OS          []string
	FFVersion   string
	Screen      *ScreenCons
	Window      *[2]int
	UserConfig  map[string]any
	RandSeed    int64
	BlockImages bool
}

// Generate builds a CAMOU_CONFIG map via the preset path:
//
//  1. snapshot which domains UserConfig set (navigator., screen./window.,
//     mediaDevices:);
//  2. draw a random preset for OS/FFVersion and convert it to config format;
//  3. MergeInto(config, presetConfig) so caller keys win;
//  4. resolve target OS from the merged config;
//  5. FixNavigatorArch unless navigator.* was user-set;
//  6. unless screen.*/window.* was user-set: clamp screen to Screen (preset
//     path skips RaiseScreenToModernFloor because presets are real devices),
//     then FixScreenNoTaskbar, ClampWindowDimensions, ClampWindowPosition;
//  7. defaults: fonts/voices fallbacks, set voices:blockIfNotDefined,
//     SetMediaDevicesDefaults unless user-set, and fill the three random
//     seeds;
//  8. WebGL sampling and merge: exact vendor/renderer match when configured,
//     else screen-coherent weighted sampling; the webGl2Enabled value is
//     popped onto Firefox user prefs along with webgl.force-enabled.
//
// Generate returns only the CAMOU_CONFIG map for backward compatibility;
// GenerateWithResult also returns the Firefox user prefs produced
// (webgl.enable-webgl2, webgl.force-enabled, and permissions.default.image=2
// when BlockImages is set).
func Generate(opts GenerateOptions) (map[string]any, error) {
	result, err := GenerateWithResult(opts)
	if err != nil {
		return nil, err
	}
	return result.Config, nil
}

// GenerateResult is the full output of fingerprint generation: the
// CAMOU_CONFIG map and the Firefox user preferences produced for the options
// GenerateOptions covers.
type GenerateResult struct {
	Config           Config
	FirefoxUserPrefs map[string]any
}

// GenerateWithResult is Generate plus the Firefox user prefs produced by the
// WebGL step. The WebGL keys only apply where a caller's prefs map does not
// already set them.
func GenerateWithResult(opts GenerateOptions) (GenerateResult, error) {
	rnd := newRNG(opts.RandSeed)

	config := make(Config, len(opts.UserConfig))
	for key, value := range opts.UserConfig {
		config[key] = value
	}

	// Snapshot user-set domains before the preset fills the rest.
	userSetNavigator := IsDomainSet(config, "navigator.")
	userSetScreenWindow := IsDomainSet(config, "screen.", "window.")
	userSetMediaDevices := IsDomainSet(config, "mediaDevices:")
	userSetWebGL := IsDomainSet(config, "webGl:vendor", "webGl:renderer")

	preset, err := GetRandomPreset(opts.OS, opts.FFVersion, rnd)
	if err != nil {
		return GenerateResult{}, err
	}
	presetConfig, err := fromPresetWithRand(preset, opts.FFVersion, rnd)
	if err != nil {
		return GenerateResult{}, err
	}
	MergeInto(config, presetConfig)

	targetOS := GetTargetOS(config)

	if !userSetNavigator {
		FixNavigatorArch(config, targetOS)
	}
	if !userSetScreenWindow {
		// Presets are real devices: the modern-screen floor is skipped on the
		// preset path.
		if opts.Screen != nil {
			ClampScreenToDisplay(config, opts.Screen.MaxWidth, opts.Screen.MaxHeight)
		}
		FixScreenNoTaskbar(config, targetOS)
		ClampWindowDimensions(config)
		ClampWindowPosition(config)
	}

	if !isTruthy(config["fonts"]) {
		osName := osNameForTarget(targetOS)
		fonts, genErr := generateRandomFontSubset(osName, rnd)
		if genErr == nil {
			config["fonts"] = fonts
		} else {
			updateFonts(config, targetOS)
		}
	}

	if _, exists := config["voices"]; !exists {
		osName := osNameForTarget(targetOS)
		locale, _ := config["navigator.language"].(string)
		voices, genErr := generateRandomVoiceSubset(osName, locale, rnd)
		if genErr != nil {
			config["voices"] = []map[string]any{}
		} else {
			config["voices"] = voices
		}
	}

	SetInto(config, "voices:blockIfNotDefined", true)
	if !userSetMediaDevices {
		SetMediaDevicesDefaults(config)
	}
	SetInto(config, "fonts:spacing_seed", randomSeed(rnd))
	SetInto(config, "audio:seed", randomSeed(rnd))
	SetInto(config, "canvas:seed", randomSeed(rnd))

	// WebGL merge. Runs after geometry fixes so the coherence check sees the
	// final screen dimensions.
	enableWebGL2, webglSet, err := sampleWebGLForConfig(config, targetOS, userSetWebGL, rnd)
	if err != nil {
		return GenerateResult{}, err
	}
	prefs := map[string]any{"webgl.force-enabled": true}
	if webglSet {
		prefs["webgl.enable-webgl2"] = enableWebGL2
	}
	// BlockImages sets only this Firefox pref; it adds no CAMOU_CONFIG keys.
	if opts.BlockImages {
		prefs["permissions.default.image"] = 2
	}

	// Fail loudly if UserConfig carried a value that cannot be serialized to
	// CAMOU_CONFIG instead of failing later in ChunkedEnv.
	if _, err := marshalConfig(config); err != nil {
		return GenerateResult{}, fmt.Errorf("fingerprint: config not JSON-serializable: %w", err)
	}
	return GenerateResult{Config: config, FirefoxUserPrefs: prefs}, nil
}
