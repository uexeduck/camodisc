package fingerprint

import (
	"encoding/json"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"
)

func intPtr(v int) *int { return &v }

func sortedStrings(values []string) []string {
	out := append([]string(nil), values...)
	sort.Strings(out)
	return out
}

func configKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Real sample values from fingerprint-presets.json (first macos preset).
func macFixturePreset() *Preset {
	return &Preset{
		Navigator: PresetNavigator{
			UserAgent:           "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:148.0) Gecko/20100101 Firefox/148.0",
			Platform:            "MacIntel",
			HardwareConcurrency: 4,
			MaxTouchPoints:      intPtr(0),
		},
		Screen: PresetScreen{
			Width:            1440,
			Height:           900,
			ColorDepth:       30,
			AvailWidth:       1440,
			AvailHeight:      900,
			DevicePixelRatio: 2,
		},
		Webgl: PresetWebGL{
			UnmaskedVendor:   "Intel Inc.",
			UnmaskedRenderer: "Intel(R) HD Graphics 400, or similar",
		},
	}
}

func TestFromPresetSchemaParity(t *testing.T) {
	config, err := FromPreset(macFixturePreset(), "151")
	if err != nil {
		t.Fatalf("FromPreset: %v", err)
	}
	expectedKeys := sortedStrings([]string{
		"navigator.userAgent",
		"navigator.platform",
		"navigator.hardwareConcurrency",
		"navigator.oscpu",
		"navigator.appVersion",
		"navigator.maxTouchPoints",
		"screen.width",
		"screen.height",
		"screen.colorDepth",
		"screen.pixelDepth",
		"screen.availWidth",
		"screen.availHeight",
		"webGl:vendor",
		"webGl:renderer",
		"fonts:spacing_seed",
		"audio:seed",
		"canvas:seed",
		"fonts",
		"voices",
	})
	if got := configKeys(config); !reflect.DeepEqual(got, expectedKeys) {
		t.Fatalf("keys mismatch\n got: %v\nwant: %v", got, expectedKeys)
	}

	if got, want := config["navigator.userAgent"], "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:151.0) Gecko/20100101 Firefox/151.0"; got != want {
		t.Errorf("userAgent = %v, want %v", got, want)
	}
	if got := config["navigator.platform"]; got != "MacIntel" {
		t.Errorf("platform = %v", got)
	}
	if got := config["navigator.hardwareConcurrency"]; got != 4 {
		t.Errorf("hardwareConcurrency = %v (%T)", got, got)
	}
	if got := config["navigator.oscpu"]; got != "Intel Mac OS X 10.15" {
		t.Errorf("oscpu = %v", got)
	}
	if got := config["navigator.appVersion"]; got != "5.0 (Macintosh)" {
		t.Errorf("appVersion = %v", got)
	}
	if got, ok := config["navigator.maxTouchPoints"]; !ok || got != 0 {
		t.Errorf("maxTouchPoints = %v (present=%v), want 0 present", got, ok)
	}
	for key, want := range map[string]int{
		"screen.width":       1440,
		"screen.height":      900,
		"screen.colorDepth":  30,
		"screen.pixelDepth":  30,
		"screen.availWidth":  1440,
		"screen.availHeight": 900,
	} {
		if got := config[key]; got != want {
			t.Errorf("%s = %v (%T), want %d", key, got, got, want)
		}
	}
	if config["webGl:vendor"] != "Intel Inc." || config["webGl:renderer"] != "Intel(R) HD Graphics 400, or similar" {
		t.Errorf("webgl mismatch: %v / %v", config["webGl:vendor"], config["webGl:renderer"])
	}
	for _, key := range []string{"fonts:spacing_seed", "audio:seed", "canvas:seed", "fonts"} {
		if _, ok := config[key]; !ok {
			t.Errorf("missing %s", key)
		}
	}
	for _, key := range []string{"fonts:spacing_seed", "audio:seed", "canvas:seed"} {
		seed, ok := config[key].(int)
		if !ok || seed < 1 || seed > 4294967295 {
			t.Errorf("%s = %v (%T), want int in [1, 4294967295]", key, config[key], config[key])
		}
	}

	fonts, ok := config["fonts"].([]string)
	if !ok || len(fonts) == 0 {
		t.Fatalf("fonts = %T %v", config["fonts"], config["fonts"])
	}
	fontSet := map[string]bool{}
	for _, f := range fonts {
		if fontSet[f] {
			t.Errorf("duplicate font %q", f)
		}
		fontSet[f] = true
	}
	for _, marker := range macOSMarkerFonts {
		if !fontSet[marker] {
			t.Errorf("missing macOS marker font %q", marker)
		}
	}

	voices, ok := config["voices"].([]map[string]any)
	if !ok || len(voices) == 0 {
		t.Fatalf("voices = %T %v", config["voices"], config["voices"])
	}
	defaults := 0
	for i, voice := range voices {
		for _, field := range []string{"name", "lang", "voiceUri", "isDefault", "isLocalService"} {
			if _, ok := voice[field]; !ok {
				t.Errorf("voice[%d] missing %s", i, field)
			}
		}
		if _, ok := voice["name"].(string); !ok {
			t.Errorf("voice[%d] name not string", i)
		}
		if _, ok := voice["lang"].(string); !ok {
			t.Errorf("voice[%d] lang not string", i)
		}
		uri, _ := voice["voiceUri"].(string)
		if !strings.HasPrefix(uri, "urn:moz-tts:osx:") {
			t.Errorf("voice[%d] uri = %q", i, uri)
		}
		if _, ok := voice["isLocalService"].(bool); !ok {
			t.Errorf("voice[%d] isLocalService not bool", i)
		}
		if isDefault, _ := voice["isDefault"].(bool); isDefault {
			defaults++
		}
	}
	if defaults != 1 {
		t.Errorf("default voices = %d, want 1", defaults)
	}
}

func TestFromPresetOptionalFieldsAndPlatformDerivation(t *testing.T) {
	base := &Preset{
		Navigator: PresetNavigator{
			UserAgent:           "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:147.0) Gecko/20100101 Firefox/147.0",
			Platform:            "Win32",
			HardwareConcurrency: 6,
			MaxTouchPoints:      intPtr(0),
		},
		Screen:   PresetScreen{Width: 1920, Height: 1080, ColorDepth: 24, AvailWidth: 1920, AvailHeight: 1032},
		Webgl:    PresetWebGL{UnmaskedVendor: "Google Inc. (Intel)", UnmaskedRenderer: "ANGLE (Intel)"},
		Timezone: "Europe/Berlin",
	}
	config, err := FromPreset(base, "")
	if err != nil {
		t.Fatal(err)
	}
	if config["navigator.oscpu"] != "Windows NT 10.0; Win64; x64" {
		t.Errorf("Win32 oscpu = %v", config["navigator.oscpu"])
	}
	if config["navigator.appVersion"] != "5.0 (Windows)" {
		t.Errorf("Windows appVersion = %v", config["navigator.appVersion"])
	}
	if config["timezone"] != "Europe/Berlin" {
		t.Errorf("timezone = %v", config["timezone"])
	}

	// Explicit oscpu/appVersion win over derivation; Linux UA keeps its distro token.
	base.Navigator = PresetNavigator{
		UserAgent:           "Mozilla/5.0 (X11; Ubuntu; Linux x86_64; rv:150.0) Gecko/20100101 Firefox/150.0",
		Platform:            "Linux x86_64",
		HardwareConcurrency: 8,
		MaxTouchPoints:      intPtr(0),
		OSCPU:               "Custom oscpu",
		AppVersion:          "Custom app",
	}
	config, err = FromPreset(base, "")
	if err != nil {
		t.Fatal(err)
	}
	if config["navigator.oscpu"] != "Custom oscpu" {
		t.Errorf("explicit oscpu = %v", config["navigator.oscpu"])
	}
	if config["navigator.appVersion"] != "Custom app" {
		t.Errorf("explicit appVersion = %v", config["navigator.appVersion"])
	}
	base.Navigator.OSCPU = ""
	base.Navigator.AppVersion = ""
	config, err = FromPreset(base, "")
	if err != nil {
		t.Fatal(err)
	}
	if config["navigator.oscpu"] != "Linux x86_64" {
		t.Errorf("Linux oscpu = %v", config["navigator.oscpu"])
	}
	if config["navigator.appVersion"] != "5.0 (X11; Ubuntu)" {
		t.Errorf("Ubuntu appVersion = %v", config["navigator.appVersion"])
	}

	// Missing platform defaults target_os to macOS for fonts/voices and emits no oscpu.
	base.Navigator = PresetNavigator{UserAgent: "Mozilla/5.0 (X11; Linux x86_64; rv:150.0) Gecko/20100101 Firefox/150.0"}
	config, err = FromPreset(base, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := config["navigator.oscpu"]; ok {
		t.Errorf("unexpected oscpu without platform: %v", config["navigator.oscpu"])
	}
	if config["navigator.appVersion"] != "5.0 (X11)" {
		t.Errorf("X11 appVersion = %v", config["navigator.appVersion"])
	}
	voices := config["voices"].([]map[string]any)
	if !strings.HasPrefix(voices[0]["voiceUri"].(string), "urn:moz-tts:osx:") {
		t.Errorf("missing platform did not default to macOS voices: %v", voices[0]["voiceUri"])
	}
}

func TestAppVersionFromUserAgent(t *testing.T) {
	cases := []struct {
		ua   string
		want string
		ok   bool
	}{
		{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:148.0) Gecko/20100101 Firefox/148.0", "5.0 (Macintosh)", true},
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:147.0) Gecko/20100101 Firefox/147.0", "5.0 (Windows)", true},
		{"Mozilla/5.0 (X11; Linux x86_64; rv:148.0) Gecko/20100101 Firefox/148.0", "5.0 (X11)", true},
		{"Mozilla/5.0 (X11; Ubuntu; Linux x86_64; rv:150.0) Gecko/20100101 Firefox/150.0", "5.0 (X11; Ubuntu)", true},
		{"not a browser", "", false},
		{"Mozilla/5.0 (rv:150.0; Win64; x64)", "", false},
		{"Mozilla/5.0 ()", "5.0 ()", true},
	}
	for _, tc := range cases {
		got, ok := appVersionFromUserAgent(tc.ua)
		if ok != tc.ok || got != tc.want {
			t.Errorf("appVersionFromUserAgent(%q) = (%q,%v), want (%q,%v)", tc.ua, got, ok, tc.want, tc.ok)
		}
	}
}

func TestPresetFileSelection(t *testing.T) {
	oldFile, err := loadPresets("148")
	if err != nil {
		t.Fatal(err)
	}
	if len(oldFile.Presets.MacOS) != 30 || len(oldFile.Presets.Windows) != 75 || len(oldFile.Presets.Linux) != 18 {
		t.Errorf("old preset counts = %d/%d/%d, want 30/75/18",
			len(oldFile.Presets.MacOS), len(oldFile.Presets.Windows), len(oldFile.Presets.Linux))
	}
	if oldFile.Source != "" {
		t.Errorf("old file source = %q", oldFile.Source)
	}
	newFile, err := loadPresets("149.0")
	if err != nil {
		t.Fatal(err)
	}
	if len(newFile.Presets.MacOS) != 67 || len(newFile.Presets.Windows) != 180 || len(newFile.Presets.Linux) != 65 {
		t.Errorf("v150 preset counts = %d/%d/%d, want 67/180/65",
			len(newFile.Presets.MacOS), len(newFile.Presets.Windows), len(newFile.Presets.Linux))
	}
	if newFile.MinFirefoxVersion != 149 || newFile.Source == "" {
		t.Errorf("v150 metadata = %+v", newFile)
	}
	emptyMajor, err := loadPresets("")
	if err != nil {
		t.Fatal(err)
	}
	if emptyMajor != oldFile {
		t.Errorf("empty ffVersion should select original bundle")
	}
	bad, err := loadPresets("not-a-version")
	if err != nil {
		t.Fatal(err)
	}
	if bad != oldFile {
		t.Errorf("unparseable ffVersion should select original bundle")
	}
	// Schema sanity: maxTouchPoints presence survives pointer decoding.
	first := oldFile.Presets.Windows[0]
	if first.Navigator.MaxTouchPoints == nil || *first.Navigator.MaxTouchPoints != 0 {
		t.Errorf("first windows maxTouchPoints = %v", first.Navigator.MaxTouchPoints)
	}
	if first.Navigator.UserAgent == "" || first.Navigator.Platform != "Win32" {
		t.Errorf("first windows navigator = %+v", first.Navigator)
	}
}

func TestGetRandomPresetOSFiltering(t *testing.T) {
	for i := 0; i < 40; i++ {
		rnd := rand.New(rand.NewSource(int64(i + 1)))
		p, err := GetRandomPreset([]string{"windows"}, "150", rnd)
		if err != nil {
			t.Fatal(err)
		}
		if p.Navigator.Platform != "Win32" || strings.Contains(p.Navigator.UserAgent, "Linux") || strings.Contains(p.Navigator.UserAgent, "Macintosh") {
			t.Fatalf("windows-only draw leaked other OS: %+v", p.Navigator)
		}
	}
	for i := 0; i < 20; i++ {
		rnd := rand.New(rand.NewSource(int64(i + 100)))
		p, err := GetRandomPreset([]string{"win"}, "150", rnd)
		if err != nil {
			t.Fatal(err)
		}
		if p.Navigator.Platform != "Win32" {
			t.Fatalf("win alias draw = %+v", p.Navigator)
		}
	}
	for i := 0; i < 20; i++ {
		rnd := rand.New(rand.NewSource(int64(i + 200)))
		p, err := GetRandomPreset([]string{"linux"}, "148", rnd)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(p.Navigator.Platform, "Linux") {
			t.Fatalf("linux-only draw = %+v", p.Navigator)
		}
	}
	for i := 0; i < 20; i++ {
		rnd := rand.New(rand.NewSource(int64(i + 300)))
		p, err := GetRandomPreset([]string{"mac"}, "150", rnd)
		if err != nil {
			t.Fatal(err)
		}
		if p.Navigator.Platform != "MacIntel" {
			t.Fatalf("mac alias draw = %+v", p.Navigator)
		}
	}
	for i := 0; i < 40; i++ {
		rnd := rand.New(rand.NewSource(int64(i + 400)))
		p, err := GetRandomPreset([]string{"linux", "windows"}, "150", rnd)
		if err != nil {
			t.Fatal(err)
		}
		if p.Navigator.Platform == "MacIntel" {
			t.Fatalf("linux/windows pool returned macOS preset")
		}
	}
	if _, err := GetRandomPreset([]string{"solaris"}, "150", rand.New(rand.NewSource(1))); err == nil {
		t.Errorf("unknown OS should return error")
	}
	if p, err := GetRandomPreset(nil, "", nil); err != nil || p == nil {
		t.Errorf("nil OS/empty version/nil rnd: p=%v err=%v", p, err)
	}
}

func TestChunkedEnvRoundTrip(t *testing.T) {
	small := map[string]any{"a": 1, "b": "x", "c": []string{"y"}}
	env := ChunkedEnv(small)
	if len(env) != 1 {
		t.Fatalf("small env chunks = %d, want 1", len(env))
	}
	raw, err := marshalConfig(small)
	if err != nil {
		t.Fatal(err)
	}
	if env["CAMOU_CONFIG_1"] != string(raw) {
		t.Errorf("small chunk = %q, want %q", env["CAMOU_CONFIG_1"], raw)
	}

	// Large ASCII config forces multiple chunks.
	large := map[string]any{"blob": strings.Repeat("a", 40000)}
	env = ChunkedEnv(large)
	raw, err = marshalConfig(large)
	if err != nil {
		t.Fatal(err)
	}
	if len(env) != 2 {
		t.Fatalf("large env chunks = %d, want 2", len(env))
	}
	if len(env["CAMOU_CONFIG_1"]) != chunkSizeDefault {
		t.Errorf("chunk1 len = %d, want %d", len(env["CAMOU_CONFIG_1"]), chunkSizeDefault)
	}
	if len(env["CAMOU_CONFIG_2"]) != len(raw)-chunkSizeDefault {
		t.Errorf("chunk2 len = %d, want %d", len(env["CAMOU_CONFIG_2"]), len(raw)-chunkSizeDefault)
	}
	if env["CAMOU_CONFIG_1"]+env["CAMOU_CONFIG_2"] != string(raw) {
		t.Errorf("reassembled ASCII chunks != serialized JSON")
	}

	// Multi-byte text must chunk on code points, not bytes.
	unicodeCfg := map[string]any{"blob": strings.Repeat("é", 40000)}
	env = ChunkedEnv(unicodeCfg)
	raw, err = marshalConfig(unicodeCfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(env) != 2 {
		t.Fatalf("unicode env chunks = %d, want 2", len(env))
	}
	var reassembled strings.Builder
	for i := 1; i <= len(env); i++ {
		key := "CAMOU_CONFIG_" + string(rune('0'+i))
		chunk := env[key]
		if chunk == "" {
			t.Fatalf("missing/empty %s", key)
		}
		if !utf8.ValidString(chunk) {
			t.Errorf("%s is not valid UTF-8 (byte split)", key)
		}
		if utf8.RuneCountInString(chunk) > chunkSizeDefault {
			t.Errorf("%s has %d runes > %d", key, utf8.RuneCountInString(chunk), chunkSizeDefault)
		}
		reassembled.WriteString(chunk)
	}
	if reassembled.String() != string(raw) {
		t.Errorf("reassembled unicode chunks != serialized JSON")
	}
	if utf8.RuneCountInString(env["CAMOU_CONFIG_1"]) != chunkSizeDefault {
		t.Errorf("chunk1 runes = %d, want %d", utf8.RuneCountInString(env["CAMOU_CONFIG_1"]), chunkSizeDefault)
	}

	// Direct chunkString boundary check.
	parts := chunkString("abcdefgh", 3)
	if len(parts) != 3 || parts["CAMOU_CONFIG_1"] != "abc" || parts["CAMOU_CONFIG_2"] != "def" || parts["CAMOU_CONFIG_3"] != "gh" {
		t.Errorf("chunkString(abcdefgh,3) = %v", parts)
	}

	// Reassembled JSON parses.
	var parsed map[string]any
	if err := json.Unmarshal([]byte(env["CAMOU_CONFIG_1"]+env["CAMOU_CONFIG_2"]), &parsed); err != nil {
		t.Errorf("reassembled JSON invalid: %v", err)
	}
}

func TestGeneratePresetPathWindows(t *testing.T) {
	opts := GenerateOptions{OS: []string{"windows"}, FFVersion: "150", RandSeed: 42}
	config, err := Generate(opts)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	required := []string{
		"navigator.userAgent", "navigator.platform", "navigator.hardwareConcurrency",
		"navigator.oscpu", "navigator.appVersion", "navigator.maxTouchPoints",
		"screen.width", "screen.height", "screen.colorDepth", "screen.pixelDepth",
		"screen.availWidth", "screen.availHeight", "webGl:vendor", "webGl:renderer",
		"fonts:spacing_seed", "audio:seed", "canvas:seed", "fonts", "voices",
		"voices:blockIfNotDefined",
		"mediaDevices:enabled", "mediaDevices:micros", "mediaDevices:webcams", "mediaDevices:speakers",
	}
	for _, key := range required {
		if _, ok := config[key]; !ok {
			t.Errorf("Generate config missing %s", key)
		}
	}
	if config["navigator.platform"] != "Win32" {
		t.Errorf("platform = %v", config["navigator.platform"])
	}
	ua, _ := config["navigator.userAgent"].(string)
	if !strings.Contains(ua, "Firefox/150.0") || !strings.Contains(ua, "rv:150.0") {
		t.Errorf("UA not version-rewritten: %q", ua)
	}
	if config["voices:blockIfNotDefined"] != true {
		t.Errorf("voices:blockIfNotDefined = %v", config["voices:blockIfNotDefined"])
	}
	if config["mediaDevices:enabled"] != true || config["mediaDevices:micros"] != 1 ||
		config["mediaDevices:webcams"] != 1 || config["mediaDevices:speakers"] != 0 {
		t.Errorf("mediaDevices defaults mismatch: %v", config)
	}
	if fonts, ok := config["fonts"].([]string); !ok || len(fonts) == 0 {
		t.Errorf("fonts = %T %v", config["fonts"], config["fonts"])
	}
	if voices, ok := config["voices"].([]map[string]any); !ok || len(voices) == 0 {
		t.Errorf("voices = %T", config["voices"])
	}
	// Clamp invariants on screen geometry.
	sw, _ := toNum(config["screen.width"])
	sh, _ := toNum(config["screen.height"])
	aw, _ := toNum(config["screen.availWidth"])
	ah, _ := toNum(config["screen.availHeight"])
	if !(sw > 0 && sh > 0 && aw > 0 && ah > 0 && aw <= sw && ah <= sh) {
		t.Errorf("screen geometry invariant failed: w=%v h=%v aw=%v ah=%v", sw, sh, aw, ah)
	}

	// Deterministic under RandSeed.
	again, err := Generate(opts)
	if err != nil {
		t.Fatal(err)
	}
	raw1, _ := marshalConfig(config)
	raw2, _ := marshalConfig(again)
	if string(raw1) != string(raw2) {
		t.Errorf("same RandSeed produced different config")
	}
	other, err := Generate(GenerateOptions{OS: []string{"windows"}, FFVersion: "150", RandSeed: 43})
	if err != nil {
		t.Fatal(err)
	}
	raw3, _ := marshalConfig(other)
	if string(raw1) == string(raw3) {
		t.Errorf("different RandSeed produced identical config")
	}
}

func TestGenerateRespectsUserConfigAndSkipsFixes(t *testing.T) {
	user := map[string]any{
		"navigator.userAgent":  "Mozilla/5.0 (X11; Linux x86_64; rv:148.0) Gecko/20100101 Firefox/148.0",
		"navigator.platform":   "Linux armv81",
		"navigator.oscpu":      "Linux armv81",
		"screen.width":         1234,
		"screen.height":        777,
		"screen.availWidth":    1234,
		"screen.availHeight":   777,
		"mediaDevices:enabled": false,
		"fonts:spacing_seed":   7,
	}
	config, err := Generate(GenerateOptions{
		OS:         []string{"linux"},
		FFVersion:  "150",
		UserConfig: user,
		RandSeed:   7,
	})
	if err != nil {
		t.Fatal(err)
	}
	if config["navigator.userAgent"] != user["navigator.userAgent"] {
		t.Errorf("user UA overridden: %v", config["navigator.userAgent"])
	}
	if config["navigator.platform"] != "Linux armv81" || config["navigator.oscpu"] != "Linux armv81" {
		t.Errorf("navigator.* user values should block FixNavigatorArch: %v / %v", config["navigator.platform"], config["navigator.oscpu"])
	}
	if config["screen.width"] != 1234 || config["screen.height"] != 777 {
		t.Errorf("screen.* user values overridden: %v x %v", config["screen.width"], config["screen.height"])
	}
	if config["screen.availHeight"] != 777 {
		t.Errorf("screen fixes should be skipped entirely: availHeight=%v", config["screen.availHeight"])
	}
	if config["mediaDevices:enabled"] != false {
		t.Errorf("user mediaDevices value lost: %v", config["mediaDevices:enabled"])
	}
	if _, exists := config["mediaDevices:micros"]; exists {
		t.Errorf("mediaDevices defaults should not be added when domain user-set")
	}
	if config["fonts:spacing_seed"] != 7 {
		t.Errorf("user seed lost: %v", config["fonts:spacing_seed"])
	}

	// Screen constraint clamps preset defaults when screen.* was not user-set.
	config, err = Generate(GenerateOptions{
		OS:        []string{"windows"},
		FFVersion: "150",
		Screen:    &ScreenCons{MaxWidth: 300, MaxHeight: 200},
		RandSeed:  1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if config["screen.width"] != 300 || config["screen.height"] != 200 {
		t.Errorf("Screen clamp not applied: width=%v height=%v", config["screen.width"], config["screen.height"])
	}
	if aw, _ := toNum(config["screen.availWidth"]); aw > 300 {
		t.Errorf("availWidth %v > 300", config["screen.availWidth"])
	}
	if ah, _ := toNum(config["screen.availHeight"]); ah > 200 {
		t.Errorf("availHeight %v > 200", config["screen.availHeight"])
	}
}

func TestFixNavigatorArch(t *testing.T) {
	cases := []struct {
		name         string
		targetOS     string
		ua           string
		platform     any
		oscpu        any
		wantPlatform any
		wantOscpu    any
	}{
		{
			name:         "linux x86_64 mismatch fixed",
			targetOS:     "lin",
			ua:           "Mozilla/5.0 (X11; Linux x86_64; rv:150.0) Gecko/20100101 Firefox/150.0",
			platform:     "Linux armv81",
			oscpu:        "Linux armv81",
			wantPlatform: "Linux x86_64",
			wantOscpu:    "Linux x86_64",
		},
		{
			name:         "linux i686 fixed",
			targetOS:     "lin",
			ua:           "Mozilla/5.0 (X11; Linux i686; rv:150.0) Gecko/20100101 Firefox/150.0",
			platform:     "Linux x86_64",
			oscpu:        "Linux x86_64",
			wantPlatform: "Linux i686",
			wantOscpu:    "Linux i686",
		},
		{
			name:         "windows untouched",
			targetOS:     "win",
			ua:           "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:150.0) Gecko/20100101 Firefox/150.0",
			platform:     "Windows",
			oscpu:        "Linux x86_64",
			wantPlatform: "Windows",
			wantOscpu:    "Linux x86_64",
		},
		{
			name:         "linux unknown arch untouched",
			targetOS:     "lin",
			ua:           "Mozilla/5.0 (X11; Linux aarch64; rv:150.0) Gecko/20100101 Firefox/150.0",
			platform:     "Linux armv81",
			oscpu:        "Linux armv81",
			wantPlatform: "Linux armv81",
			wantOscpu:    "Linux armv81",
		},
		{
			name:         "missing values populated",
			targetOS:     "lin",
			ua:           "Mozilla/5.0 (X11; Linux x86_64; rv:150.0) Gecko/20100101 Firefox/150.0",
			wantPlatform: "Linux x86_64",
			wantOscpu:    "Linux x86_64",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{"navigator.userAgent": tc.ua}
			if tc.platform != nil {
				cfg["navigator.platform"] = tc.platform
			}
			if tc.oscpu != nil {
				cfg["navigator.oscpu"] = tc.oscpu
			}
			FixNavigatorArch(cfg, tc.targetOS)
			if cfg["navigator.platform"] != tc.wantPlatform {
				t.Errorf("platform = %v, want %v", cfg["navigator.platform"], tc.wantPlatform)
			}
			if cfg["navigator.oscpu"] != tc.wantOscpu {
				t.Errorf("oscpu = %v, want %v", cfg["navigator.oscpu"], tc.wantOscpu)
			}
		})
	}
}

func TestFixScreenNoTaskbar(t *testing.T) {
	win := Config{
		"screen.width": 1920, "screen.height": 1080,
		"screen.availWidth": 1920, "screen.availHeight": 1080,
		"window.outerHeight": 1080, "window.innerHeight": 1000,
	}
	FixScreenNoTaskbar(win, "win")
	if win["screen.availHeight"] != 1040 {
		t.Errorf("win availHeight = %v, want 1040", win["screen.availHeight"])
	}
	if win["window.outerHeight"] != 1040 {
		t.Errorf("win outerHeight = %v, want 1040", win["window.outerHeight"])
	}
	if win["window.innerHeight"] != 960 {
		t.Errorf("win innerHeight = %v, want 960", win["window.innerHeight"])
	}

	mac := Config{
		"screen.width": 1440, "screen.height": 900,
		"screen.availWidth": 1440, "screen.availHeight": 900,
	}
	FixScreenNoTaskbar(mac, "mac")
	if mac["screen.availHeight"] != 875 {
		t.Errorf("mac availHeight = %v, want 875", mac["screen.availHeight"])
	}

	lin := Config{
		"screen.width": 1368, "screen.height": 912,
		"screen.availWidth": 1368, "screen.availHeight": 912,
	}
	FixScreenNoTaskbar(lin, "lin")
	if lin["screen.availHeight"] != 885 {
		t.Errorf("lin availHeight = %v, want 885", lin["screen.availHeight"])
	}

	already := Config{
		"screen.width": 1920, "screen.height": 1080,
		"screen.availWidth": 1920, "screen.availHeight": 1032,
	}
	FixScreenNoTaskbar(already, "win")
	if already["screen.availHeight"] != 1032 {
		t.Errorf("non-equal availHeight changed: %v", already["screen.availHeight"])
	}

	widthDiff := Config{
		"screen.width": 1440, "screen.height": 900,
		"screen.availWidth": 1400, "screen.availHeight": 900,
	}
	FixScreenNoTaskbar(widthDiff, "mac")
	if widthDiff["screen.availHeight"] != 900 {
		t.Errorf("fix ran despite availWidth != width: %v", widthDiff["screen.availHeight"])
	}
}

func TestClampWindowDimensions(t *testing.T) {
	cfg := Config{
		"screen.width": 1000, "screen.height": 800,
		"screen.availWidth": 1200, "screen.availHeight": 850,
		"window.outerWidth": 1100, "window.outerHeight": 900,
		"window.innerWidth": 1000, "window.innerHeight": 800,
	}
	ClampWindowDimensions(cfg)
	if cfg["screen.availWidth"] != 1000 || cfg["screen.availHeight"] != 800 {
		t.Errorf("avail clamp = %v x %v, want 1000x800", cfg["screen.availWidth"], cfg["screen.availHeight"])
	}
	if cfg["window.outerWidth"] != 1000 || cfg["window.innerWidth"] != 900 {
		t.Errorf("width outer/inner = %v/%v, want 1000/900", cfg["window.outerWidth"], cfg["window.innerWidth"])
	}
	if cfg["window.outerHeight"] != 800 || cfg["window.innerHeight"] != 700 {
		t.Errorf("height outer/inner = %v/%v, want 800/700", cfg["window.outerHeight"], cfg["window.innerHeight"])
	}

	innerTooBig := Config{
		"screen.width": 1000, "screen.availWidth": 1000,
		"window.outerWidth": 500, "window.innerWidth": 900,
	}
	ClampWindowDimensions(innerTooBig)
	if innerTooBig["window.innerWidth"] != 500 {
		t.Errorf("inner clamps to outer: %v", innerTooBig["window.innerWidth"])
	}

	// Missing avail falls back to screen for the outer cap.
	noAvail := Config{
		"screen.width":      1000,
		"window.outerWidth": 1200,
		"window.innerWidth": 1100,
	}
	ClampWindowDimensions(noAvail)
	if noAvail["window.outerWidth"] != 1000 || noAvail["window.innerWidth"] != 900 {
		t.Errorf("screen fallback clamp = %v/%v", noAvail["window.outerWidth"], noAvail["window.innerWidth"])
	}
}

func TestClampScreenToDisplayAndPosition(t *testing.T) {
	cfg := Config{
		"screen.width": 2560, "screen.height": 1440,
		"screen.availWidth": 2560, "screen.availHeight": 1400,
		"window.outerWidth": 2200, "window.outerHeight": 1300,
		"window.innerWidth": 2180, "window.innerHeight": 1230,
		"window.screenX": 900, "window.screenY": -20,
	}
	ClampScreenToDisplay(cfg, 1920, 1080)
	if cfg["screen.width"] != 1920 || cfg["screen.availWidth"] != 1920 {
		t.Errorf("width clamp = %v/%v", cfg["screen.width"], cfg["screen.availWidth"])
	}
	if cfg["screen.height"] != 1080 || cfg["screen.availHeight"] != 1040 {
		t.Errorf("height clamp = %v/%v", cfg["screen.height"], cfg["screen.availHeight"])
	}
	ClampWindowDimensions(cfg)
	if cfg["window.outerWidth"] != 1920 || cfg["window.innerWidth"] != 1900 {
		t.Errorf("window width cascade = %v/%v", cfg["window.outerWidth"], cfg["window.innerWidth"])
	}
	if cfg["window.outerHeight"] != 1040 || cfg["window.innerHeight"] != 970 {
		t.Errorf("window height cascade = %v/%v", cfg["window.outerHeight"], cfg["window.innerHeight"])
	}
	ClampWindowPosition(cfg)
	if cfg["window.screenX"] != 0 {
		t.Errorf("screenX = %v, want 0 (1920-1920)", cfg["window.screenX"])
	}
	if cfg["window.screenY"] != 0 {
		t.Errorf("screenY = %v, want 0", cfg["window.screenY"])
	}

	pos := Config{
		"screen.width": 1000, "screen.height": 800,
		"window.outerWidth": 400, "window.outerHeight": 300,
		"window.screenX": 900, "window.screenY": 100,
	}
	ClampWindowPosition(pos)
	if pos["window.screenX"] != 600 || pos["window.screenY"] != 100 {
		t.Errorf("position clamp = %v/%v, want 600/100", pos["window.screenX"], pos["window.screenY"])
	}

	small := Config{"screen.width": 800, "screen.height": 600}
	ClampScreenToDisplay(small, 1920, 1080)
	if small["screen.width"] != 800 || small["screen.height"] != 600 {
		t.Errorf("small screen should be untouched: %v/%v", small["screen.width"], small["screen.height"])
	}
}

func TestRaiseScreenToModernFloor(t *testing.T) {
	cfg := Config{
		"screen.width": 1024, "screen.height": 600,
		"screen.availWidth": 1024, "screen.availHeight": 580,
	}
	RaiseScreenToModernFloor(cfg)
	if cfg["screen.width"] != 1366 || cfg["screen.height"] != 768 {
		t.Errorf("raised screen = %v/%v, want 1366/768", cfg["screen.width"], cfg["screen.height"])
	}
	if cfg["screen.availWidth"] != 1366 || cfg["screen.availHeight"] != 748 {
		t.Errorf("raised avail = %v/%v, want 1366/748", cfg["screen.availWidth"], cfg["screen.availHeight"])
	}

	okCfg := Config{
		"screen.width": 1920, "screen.height": 1080,
		"screen.availWidth": 1920, "screen.availHeight": 1032,
	}
	RaiseScreenToModernFloor(okCfg)
	if okCfg["screen.width"] != 1920 || okCfg["screen.availHeight"] != 1032 {
		t.Errorf("modern screen should be untouched: %v", okCfg)
	}

	partial := Config{
		"screen.width": 2560, "screen.height": 540,
		"screen.availWidth": 2560, "screen.availHeight": 520,
	}
	RaiseScreenToModernFloor(partial)
	if partial["screen.width"] != 2560 || partial["screen.height"] != 768 {
		t.Errorf("partial raise = %v/%v, want 2560/768", partial["screen.width"], partial["screen.height"])
	}
	if partial["screen.availHeight"] != 748 {
		t.Errorf("partial availHeight = %v, want 748", partial["screen.availHeight"])
	}
}

func TestMergeAndDomainHelpers(t *testing.T) {
	target := Config{"navigator.userAgent": "user"}
	MergeInto(target, map[string]any{"navigator.userAgent": "preset", "screen.width": 100})
	if target["navigator.userAgent"] != "user" || target["screen.width"] != 100 {
		t.Errorf("MergeInto = %v", target)
	}
	SetInto(target, "screen.width", 999)
	SetInto(target, "voices:blockIfNotDefined", true)
	if target["screen.width"] != 100 || target["voices:blockIfNotDefined"] != true {
		t.Errorf("SetInto = %v", target)
	}
	if !IsDomainSet(target, "navigator.") || IsDomainSet(target, "window.", "screen:") || !IsDomainSet(target, "screen.width") {
		t.Errorf("IsDomainSet results unexpected")
	}
	SetMediaDevicesDefaults(target)
	if target["mediaDevices:enabled"] != true || target["mediaDevices:speakers"] != 0 {
		t.Errorf("media defaults = %v", target)
	}
	existing := Config{"mediaDevices:enabled": false}
	SetMediaDevicesDefaults(existing)
	if len(existing) != 1 || existing["mediaDevices:enabled"] != false {
		t.Errorf("existing mediaDevices domain changed: %v", existing)
	}

	if got := DetermineUAOS("Mozilla/5.0 (Windows NT 10.0; Win64; x64)"); got != "win" {
		t.Errorf("DetermineUAOS windows = %q", got)
	}
	if got := DetermineUAOS("Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15)"); got != "mac" {
		t.Errorf("DetermineUAOS mac = %q", got)
	}
	if got := DetermineUAOS("Mozilla/5.0 (X11; Ubuntu; Linux x86_64)"); got != "lin" {
		t.Errorf("DetermineUAOS linux = %q", got)
	}
	if got := GetTargetOS(Config{"navigator.userAgent": "Mozilla/5.0 (Windows NT 10.0)"}); got != "win" {
		t.Errorf("GetTargetOS windows = %q", got)
	}
	if got := GetTargetOS(Config{}); got != hostOS() {
		t.Errorf("GetTargetOS empty = %q, want host %q", got, hostOS())
	}
}

func TestEmbeddedPresetConversion(t *testing.T) {
	file, err := loadPresets("150")
	if err != nil {
		t.Fatal(err)
	}
	preset := file.Presets.Windows[0]
	config, err := FromPreset(&preset, "150")
	if err != nil {
		t.Fatal(err)
	}
	if config["navigator.platform"] != "Win32" {
		t.Errorf("embedded windows platform = %v", config["navigator.platform"])
	}
	if config["navigator.appVersion"] != "5.0 (Windows)" {
		t.Errorf("embedded windows appVersion = %v", config["navigator.appVersion"])
	}
	if config["screen.pixelDepth"] != config["screen.colorDepth"] {
		t.Errorf("pixelDepth %v != colorDepth %v", config["screen.pixelDepth"], config["screen.colorDepth"])
	}
	voices := config["voices"].([]map[string]any)
	if len(voices) != 53 {
		t.Errorf("windows voice count = %d, want 53 (whole SAPI set)", len(voices))
	}
	for _, v := range voices {
		if !strings.HasPrefix(v["voiceUri"].(string), "urn:moz-tts:sapi:") {
			t.Errorf("windows voiceUri = %v", v["voiceUri"])
			break
		}
	}
	fonts := config["fonts"].([]string)
	fontSet := map[string]bool{}
	for _, f := range fonts {
		fontSet[f] = true
	}
	for _, marker := range winMarkerFonts {
		if !fontSet[marker] {
			t.Errorf("missing windows marker font %q", marker)
		}
	}
	if bad := ChunkedEnv(map[string]any{"bad": func() {}}); bad != nil {
		t.Errorf("ChunkedEnv on unserializable config = %v, want nil", bad)
	}
}

func TestVoiceURIAndNormalizeVoices(t *testing.T) {
	if got := voiceURI("mac", "Eddy (English (UK))", "en-GB"); got != "urn:moz-tts:osx:eddy.english.uk" {
		t.Errorf("mac voiceURI = %q", got)
	}
	if got := voiceURI("win", "Microsoft David - English (United States)", "en-US"); got != "urn:moz-tts:sapi:microsoft.david.english.united.states" {
		t.Errorf("win voiceURI = %q", got)
	}
	if got := voiceURI("lin", "Áudio Teste", "pt-BR"); got != "urn:moz-tts:speechd:%C3%81udio%20Teste?pt-BR" {
		t.Errorf("lin voiceURI = %q", got)
	}

	normalized := normalizePresetVoices([]any{
		"Alex:en-US:local",
		"BadEntry",
		map[string]any{"name": "Already", "lang": "fr-FR", "voiceUri": "x", "isDefault": false, "isLocalService": true},
	}, "macos")
	if len(normalized) != 2 {
		t.Fatalf("normalize voices len = %d: %v", len(normalized), normalized)
	}
	if normalized[0]["name"] != "Alex" || normalized[0]["lang"] != "en-US" ||
		normalized[0]["voiceUri"] != "urn:moz-tts:osx:alex" || normalized[0]["isLocalService"] != true {
		t.Errorf("normalized[0] = %v", normalized[0])
	}
	if normalized[0]["isDefault"] != true || normalized[1]["isDefault"] != false {
		t.Errorf("default marking = %v / %v", normalized[0]["isDefault"], normalized[1]["isDefault"])
	}
	// Existing default is preserved.
	preserved := normalizePresetVoices([]any{
		map[string]any{"name": "A", "lang": "en", "voiceUri": "x", "isDefault": true, "isLocalService": false},
		map[string]any{"name": "B", "lang": "en", "voiceUri": "y", "isDefault": false, "isLocalService": false},
	}, "macos")
	if preserved[0]["isDefault"] != true || preserved[1]["isDefault"] != false {
		t.Errorf("existing default not preserved: %v", preserved)
	}
}

func TestFontSubsetInvariants(t *testing.T) {
	for _, targetOS := range []string{"macos", "windows", "linux"} {
		config, err := FromPreset(&Preset{
			Navigator: PresetNavigator{Platform: map[string]string{"macos": "MacIntel", "windows": "Win32", "linux": "Linux x86_64"}[targetOS]},
		}, "")
		if err != nil {
			t.Fatal(err)
		}
		fonts, ok := config["fonts"].([]string)
		if !ok || len(fonts) == 0 {
			t.Fatalf("%s fonts = %T %v", targetOS, config["fonts"], config["fonts"])
		}
		set := map[string]bool{}
		for _, f := range fonts {
			if set[f] {
				t.Errorf("%s duplicate font %q", targetOS, f)
			}
			set[f] = true
		}
		for _, marker := range markerFontsFor(targetOS) {
			if !set[marker] {
				t.Errorf("%s missing marker font %q", targetOS, marker)
			}
		}
		voices, ok := config["voices"].([]map[string]any)
		if !ok || len(voices) == 0 {
			t.Fatalf("%s voices = %T", targetOS, config["voices"])
		}
		// A preset with no UA/platform still emits fonts/voices but no screen keys.
		if len(config) == 0 {
			t.Errorf("%s empty config", targetOS)
		}
	}
}

func TestGenerateBlockImagesPref(t *testing.T) {
	// Python launch_options block_images (utils.py:966-968) sets exactly one
	// Firefox user pref: permissions.default.image = 2, and no CAMOU_CONFIG
	// keys.
	base := GenerateOptions{OS: []string{"windows"}, FFVersion: "150", RandSeed: 42}

	off, err := GenerateWithResult(base)
	if err != nil {
		t.Fatalf("GenerateWithResult off: %v", err)
	}
	if _, exists := off.FirefoxUserPrefs["permissions.default.image"]; exists {
		t.Errorf("BlockImages absent set permissions.default.image: %v", off.FirefoxUserPrefs["permissions.default.image"])
	}
	for k := range off.FirefoxUserPrefs {
		if k == "permissions.default.image" {
			t.Errorf("unexpected block pref without BlockImages")
		}
	}

	on := base
	on.BlockImages = true
	res, err := GenerateWithResult(on)
	if err != nil {
		t.Fatalf("GenerateWithResult on: %v", err)
	}
	got, exists := res.FirefoxUserPrefs["permissions.default.image"]
	if !exists {
		t.Fatalf("BlockImages=true missing permissions.default.image; prefs=%v", res.FirefoxUserPrefs)
	}
	if got != 2 {
		t.Errorf("permissions.default.image = %T %v, want 2", got, got)
	}
	// Only the expected prefs are present: the webgl pair plus the block pref.
	wantPrefs := map[string]any{
		"webgl.force-enabled":       true,
		"webgl.enable-webgl2":       res.FirefoxUserPrefs["webgl.enable-webgl2"],
		"permissions.default.image": 2,
	}
	if !reflect.DeepEqual(res.FirefoxUserPrefs, wantPrefs) {
		t.Errorf("prefs = %v, want %v", res.FirefoxUserPrefs, wantPrefs)
	}
	// BlockImages adds no CAMOU_CONFIG keys.
	if !reflect.DeepEqual(res.Config, off.Config) {
		t.Errorf("BlockImages changed CAMOU_CONFIG: on=%v off=%v", configKeys(res.Config), configKeys(off.Config))
	}
}
