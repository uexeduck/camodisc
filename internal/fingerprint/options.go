package fingerprint

import "fmt"

// ScreenCons constrains screen geometry the way camoufox's get_screen_cons
// returns browserforge's Screen(max_width=display.width, max_height=display.height)
// (utils.py:326-338). On the preset path only the maximum constraints are
// used, by ClampScreenToDisplay; a non-positive value is unset.
type ScreenCons struct {
	MaxWidth  int
	MaxHeight int
}

// GenerateOptions configures the preset-path config generator. The field set
// mirrors the relevant launch_options arguments (utils.py:575-611).
//
// Window is accepted for launch_options parity. Python applies window= only
// to synthetic BrowserForge fingerprints (generate_fingerprint ->
// handle_window_size, fingerprints.py:1239-1270); on the preset path it is
// ignored, and Generate mirrors that behavior.
//
// BlockImages mirrors launch_options(block_images=True): it only sets the
// Firefox user pref permissions.default.image = 2 (utils.py:966-968). Python
// has no separate media-blocking option.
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

// Generate builds a CAMOU_CONFIG map via the preset path, following
// camoufox.utils.launch_options order for fingerprint_preset:
//
//  1. snapshot which domains UserConfig set (navigator., screen./window.,
//     mediaDevices:);
//  2. draw a random preset for OS/FFVersion and convert it with from_preset;
//  3. MergeInto(config, presetConfig) so caller keys win;
//  4. resolve target OS from the merged config;
//  5. FixNavigatorArch unless navigator.* was user-set;
//  6. unless screen.*/window.* was user-set: clamp screen to Screen (preset
//     path skips RaiseScreenToModernFloor, matching _used_preset), then
//     FixScreenNoTaskbar, ClampWindowDimensions, ClampWindowPosition;
//  7. launch_options defaults: fonts/voices fallbacks, set_into
//     voices:blockIfNotDefined, SetMediaDevicesDefaults unless user-set,
//     and set_into for the three random seeds;
//  8. WebGL sampling and merge (utils.py:975-1005): exact vendor/renderer
//     match when configured, else screen-coherent weighted sampling; the
//     webGl2Enabled value is popped onto Firefox user prefs along with
//     webgl.force-enabled.
//
// Generate returns only the CAMOU_CONFIG map for backward compatibility;
// GenerateWithResult also returns the Firefox user prefs launch_options
// produces (webgl.enable-webgl2, webgl.force-enabled, and
// permissions.default.image=2 when BlockImages is set).
func Generate(opts GenerateOptions) (map[string]any, error) {
	result, err := GenerateWithResult(opts)
	if err != nil {
		return nil, err
	}
	return result.Config, nil
}

// GenerateResult is the full output of fingerprint generation: the
// CAMOU_CONFIG map and the Firefox user preferences launch_options sets for
// the options GenerateOptions covers (utils.py:975-1005).
type GenerateResult struct {
	Config           Config
	FirefoxUserPrefs map[string]any
}

// GenerateWithResult is Generate plus the Firefox user prefs produced by the
// WebGL step. Prefs follow Python's merge_into defaults: the WebGL keys only
// apply where a caller's prefs map does not already set them.
func GenerateWithResult(opts GenerateOptions) (GenerateResult, error) {
	rnd := newRNG(opts.RandSeed)

	config := make(Config, len(opts.UserConfig))
	for key, value := range opts.UserConfig {
		config[key] = value
	}

	// Snapshot user-set domains before the preset fills the rest
	// (utils.py:749-751).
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
		// Presets are real devices: Python skips raise_screen_to_modern_floor
		// when _used_preset is true (utils.py:829-830).
		if opts.Screen != nil {
			ClampScreenToDisplay(config, opts.Screen.MaxWidth, opts.Screen.MaxHeight)
		}
		FixScreenNoTaskbar(config, targetOS)
		ClampWindowDimensions(config)
		ClampWindowPosition(config)
	}

	if !pyTruthy(config["fonts"]) {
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

	// WebGL merge (utils.py:975-1005). Runs after geometry fixes so the
	// coherence check sees the final screen dimensions.
	enableWebGL2, webglSet, err := sampleWebGLForConfig(config, targetOS, userSetWebGL, rnd)
	if err != nil {
		return GenerateResult{}, err
	}
	prefs := map[string]any{"webgl.force-enabled": true}
	if webglSet {
		prefs["webgl.enable-webgl2"] = enableWebGL2
	}
	// block_images sets only this Firefox pref (utils.py:966-968); it adds
	// no CAMOU_CONFIG keys.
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
