// Package fingerprint ports the Camoufox fingerprint preset path to Go.
//
// It covers the bundled real-fingerprint presets, conversion of a preset to a
// CAMOU_CONFIG map (preset.go), the post-generation consistency fixes applied
// by camoufox.utils.launch_options (config.go), WebGL sampling from the
// bundled webgl_data export (webgl.go), and Camoufox's chunked
// CAMOU_CONFIG_<n> environment encoding (env.go). Synthetic BrowserForge
// generation is out of scope for this package.
package fingerprint

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Preset bundles embedded alongside the package. They are copies of the
// camoufox 0.5.6 package data files; stay byte-identical to those sources.
//
//go:embed data/fingerprint-presets.json
var presetsJSON []byte

//go:embed data/fingerprint-presets-v150.json
var presetsV150JSON []byte

//go:embed data/fonts.json
var fontsJSON []byte

//go:embed data/voices.json
var voicesJSON []byte

// presetsV150MinFF is the Firefox major version at which Python prefers the
// v150 preset bundle (fingerprints.py:27, _select_presets_file).
const presetsV150MinFF = 149

// ErrNoPresets is returned when the selected preset bundle has no entries for
// the requested OS list.
var ErrNoPresets = errors.New("fingerprint: no presets available for requested OS")

// PresetFile matches the top-level bundled preset JSON schema.
type PresetFile struct {
	Version           int         `json:"version"`
	GeneratedAt       string      `json:"generated_at"`
	Source            string      `json:"source,omitempty"`
	MinFirefoxVersion int         `json:"min_firefox_version,omitempty"`
	Presets           PresetPools `json:"presets"`
}

// PresetPools holds presets grouped by the three supported OS keys.
type PresetPools struct {
	MacOS   []Preset `json:"macos"`
	Windows []Preset `json:"windows"`
	Linux   []Preset `json:"linux"`
}

// Preset is one real fingerprint preset. Fields mirror the bundled JSON plus
// optional fields from_preset tolerates on caller-supplied presets.
type Preset struct {
	Navigator    PresetNavigator `json:"navigator"`
	Screen       PresetScreen    `json:"screen"`
	Webgl        PresetWebGL     `json:"webgl"`
	SpeechVoices []any           `json:"speechVoices,omitempty"`
	Timezone     string          `json:"timezone,omitempty"`
	Fonts        []string        `json:"fonts,omitempty"`
}

// PresetNavigator is the preset's navigator block.
//
// MaxTouchPoints is a pointer because from_preset emits
// navigator.maxTouchPoints whenever the JSON key exists, even when the value
// is 0 (presets.py:815-816).
type PresetNavigator struct {
	UserAgent           string `json:"userAgent"`
	Platform            string `json:"platform"`
	HardwareConcurrency int    `json:"hardwareConcurrency"`
	MaxTouchPoints      *int   `json:"maxTouchPoints,omitempty"`
	OSCPU               string `json:"oscpu,omitempty"`
	AppVersion          string `json:"appVersion,omitempty"`
}

// PresetScreen is the preset's screen block. DevicePixelRatio is kept for
// schema completeness; from_preset does not copy it into CAMOU_CONFIG.
type PresetScreen struct {
	Width            int     `json:"width"`
	Height           int     `json:"height"`
	ColorDepth       int     `json:"colorDepth"`
	AvailWidth       int     `json:"availWidth"`
	AvailHeight      int     `json:"availHeight"`
	DevicePixelRatio float64 `json:"devicePixelRatio,omitempty"`
}

// PresetWebGL is the preset's webgl block.
type PresetWebGL struct {
	UnmaskedVendor   string `json:"unmaskedVendor"`
	UnmaskedRenderer string `json:"unmaskedRenderer"`
}

// osPresetKeys normalizes OS names the same way fingerprints.py:697-704 and
// get_random_preset do.
var osPresetKeys = map[string]string{
	"windows": "windows",
	"macos":   "macos",
	"linux":   "linux",
	"win":     "windows",
	"mac":     "macos",
	"lin":     "linux",
}

var (
	presetsMu       sync.Mutex
	presetsCache    = map[bool]*PresetFile{}
	presetsCacheErr = map[bool]error{}
)

func ffMajor(ffVersion string) int {
	if ffVersion == "" {
		return 0
	}
	head := ffVersion
	if i := strings.IndexByte(head, '.'); i >= 0 {
		head = head[:i]
	}
	head = strings.TrimSpace(head)
	major, err := strconv.Atoi(head)
	if err != nil {
		return 0
	}
	return major
}

// loadPresets mirrors _select_presets_file + load_presets. The v150 bundle is
// used when the Firefox major version is >= 149; otherwise the original bundle
// is used.
func loadPresets(ffVersion string) (*PresetFile, error) {
	useV150 := ffMajor(ffVersion) >= presetsV150MinFF
	presetsMu.Lock()
	defer presetsMu.Unlock()
	if file, ok := presetsCache[useV150]; ok {
		return file, presetsCacheErr[useV150]
	}
	raw := presetsJSON
	if useV150 {
		raw = presetsV150JSON
	}
	var file PresetFile
	err := json.Unmarshal(raw, &file)
	if err != nil {
		err = fmt.Errorf("fingerprint: parse bundled presets: %w", err)
		presetsCacheErr[useV150] = err
		return nil, err
	}
	presetsCache[useV150] = &file
	presetsCacheErr[useV150] = nil
	return &file, nil
}

// GetRandomPreset returns a random preset from the bundle matching ffVersion.
//
// osSpec follows Python's get_random_preset: nil or empty means all OSes;
// entries may be windows/macos/linux or the short forms win/mac/lin. Duplicate
// entries weight their pool repeatedly, exactly like Python's candidate list.
// rnd supplies randomness; nil uses math/rand's package-level source.
func GetRandomPreset(osSpec []string, ffVersion string, rnd *rand.Rand) (*Preset, error) {
	file, err := loadPresets(ffVersion)
	if err != nil {
		return nil, err
	}
	allOS := []string{"macos", "windows", "linux"}
	keys := allOS
	if len(osSpec) > 0 {
		keys = make([]string, 0, len(osSpec))
		for _, o := range osSpec {
			if mapped, ok := osPresetKeys[o]; ok {
				keys = append(keys, mapped)
			} else {
				keys = append(keys, o)
			}
		}
	}
	var candidates []*Preset
	for _, key := range keys {
		var pool []Preset
		switch key {
		case "macos":
			pool = file.Presets.MacOS
		case "windows":
			pool = file.Presets.Windows
		case "linux":
			pool = file.Presets.Linux
		default:
			continue
		}
		for i := range pool {
			candidates = append(candidates, &pool[i])
		}
	}
	if len(candidates) == 0 {
		return nil, ErrNoPresets
	}
	return candidates[rngIntn(rnd, len(candidates))], nil
}

// FromPreset converts a preset to CAMOU_CONFIG format, mirroring
// fingerprints.py:768-876. Random seeds, font subsets, and voices use the
// package random source; use Generate with RandSeed for a deterministic run.
func FromPreset(preset *Preset, ffVersion string) (map[string]any, error) {
	return fromPresetWithRand(preset, ffVersion, nil)
}

func fromPresetWithRand(preset *Preset, ffVersion string, rnd *rand.Rand) (map[string]any, error) {
	if preset == nil {
		return nil, errors.New("fingerprint: nil preset")
	}
	config := make(map[string]any)

	nav := preset.Navigator
	if nav.UserAgent != "" {
		ua := nav.UserAgent
		if ffVersion != "" {
			ua = uaFirefoxVersionRE.ReplaceAllLiteralString(ua, "Firefox/"+ffVersion+".0")
			ua = uaRVVersionRE.ReplaceAllLiteralString(ua, "rv:"+ffVersion+".0")
		}
		config["navigator.userAgent"] = ua
	}
	if nav.Platform != "" {
		config["navigator.platform"] = nav.Platform
	}
	if nav.HardwareConcurrency != 0 {
		config["navigator.hardwareConcurrency"] = nav.HardwareConcurrency
	}
	if nav.OSCPU != "" {
		config["navigator.oscpu"] = nav.OSCPU
	} else if nav.Platform != "" {
		// Derive oscpu from platform when not explicitly in the preset.
		switch {
		case nav.Platform == "MacIntel":
			config["navigator.oscpu"] = "Intel Mac OS X 10.15"
		case nav.Platform == "Win32":
			config["navigator.oscpu"] = "Windows NT 10.0; Win64; x64"
		case strings.Contains(nav.Platform, "Linux") || strings.Contains(nav.Platform, "linux"):
			config["navigator.oscpu"] = "Linux x86_64"
		}
	}
	if nav.AppVersion != "" {
		config["navigator.appVersion"] = nav.AppVersion
	} else if ua, ok := config["navigator.userAgent"].(string); ok && ua != "" {
		if derived, ok := appVersionFromUserAgent(ua); ok {
			config["navigator.appVersion"] = derived
		}
	}
	if nav.MaxTouchPoints != nil {
		config["navigator.maxTouchPoints"] = *nav.MaxTouchPoints
	}

	screen := preset.Screen
	if screen.Width != 0 {
		config["screen.width"] = screen.Width
	}
	if screen.Height != 0 {
		config["screen.height"] = screen.Height
	}
	if screen.ColorDepth != 0 {
		config["screen.colorDepth"] = screen.ColorDepth
		config["screen.pixelDepth"] = screen.ColorDepth
	}
	if screen.AvailWidth != 0 {
		config["screen.availWidth"] = screen.AvailWidth
	}
	if screen.AvailHeight != 0 {
		config["screen.availHeight"] = screen.AvailHeight
	}

	webgl := preset.Webgl
	if webgl.UnmaskedVendor != "" {
		config["webGl:vendor"] = webgl.UnmaskedVendor
	}
	if webgl.UnmaskedRenderer != "" {
		config["webGl:renderer"] = webgl.UnmaskedRenderer
	}

	// Unique random seeds per launch (1 to 2^32-1, excluding 0 which is a
	// no-op in C++). Order matches Python: seeds, fonts, voices.
	config["fonts:spacing_seed"] = randomSeed(rnd)
	config["audio:seed"] = randomSeed(rnd)
	config["canvas:seed"] = randomSeed(rnd)

	if preset.Timezone != "" {
		config["timezone"] = preset.Timezone
	}

	targetOS := presetTargetOS(preset)

	fonts, err := generateRandomFontSubset(targetOS, rnd)
	if err == nil {
		config["fonts"] = fonts
	} else if len(preset.Fonts) > 0 {
		// Fallback to preset fonts if font generation fails.
		fonts = append([]string(nil), preset.Fonts...)
		ensureMarkerFonts(fonts, markerFontsFor(targetOS))
		config["fonts"] = fonts
	}

	voices, err := generateRandomVoiceSubset(targetOS, "", rnd)
	if err == nil {
		config["voices"] = voices
	} else if len(preset.SpeechVoices) > 0 {
		config["voices"] = normalizePresetVoices(preset.SpeechVoices, targetOS)
	}

	return config, nil
}

var (
	uaFirefoxVersionRE = regexp.MustCompile(`Firefox/\d+\.0`)
	uaRVVersionRE      = regexp.MustCompile(`rv:\d+\.0`)
	uaBlockRE          = regexp.MustCompile(`^Mozilla/5\.0 \(([^)]*)\)`)
)

// appVersionFromUserAgent mirrors _app_version_from_user_agent
// (fingerprints.py:746-765).
func appVersionFromUserAgent(userAgent string) (string, bool) {
	if userAgent == "" {
		return "", false
	}
	match := uaBlockRE.FindStringSubmatch(userAgent)
	if match == nil {
		return "", false
	}
	var kept []string
	for _, rawToken := range strings.Split(match[1], ";") {
		token := strings.TrimSpace(rawToken)
		if strings.HasPrefix(token, "rv:") ||
			token == "Win64" || token == "x64" || token == "Mobile" || token == "Tablet" ||
			strings.HasPrefix(token, "Linux ") ||
			strings.HasPrefix(token, "Intel Mac OS X") {
			continue
		}
		if strings.HasPrefix(token, "Windows") {
			token = "Windows"
		}
		kept = append(kept, token)
	}
	if len(kept) == 0 {
		return "", false
	}
	return "5.0 (" + strings.Join(kept, "; ") + ")", true
}

// presetTargetOS is the target_os derivation inside from_preset
// (fingerprints.py:845-854): based on navigator.platform, defaulting to macos.
func presetTargetOS(preset *Preset) string {
	plat := preset.Navigator.Platform
	switch {
	case plat == "MacIntel":
		return "macos"
	case plat == "Win32":
		return "windows"
	case strings.Contains(plat, "Linux") || strings.Contains(plat, "linux"):
		return "linux"
	default:
		return "macos"
	}
}

func osKeyForTarget(targetOS string) string {
	switch targetOS {
	case "windows":
		return "win"
	case "linux":
		return "lin"
	case "macos":
		return "mac"
	default:
		return "mac"
	}
}

func osNameForTarget(targetOS string) string {
	switch targetOS {
	case "win":
		return "windows"
	case "mac":
		return "macos"
	case "lin":
		return "linux"
	default:
		return "macos"
	}
}

// -- Fonts -----------------------------------------------------------------

var (
	macOSMarkerFonts = []string{"Helvetica Neue", "PingFang HK", "PingFang SC", "PingFang TC"}
	linuxMarkerFonts = []string{"Arimo", "Cousine", "Tinos", "Twemoji Mozilla"}
	winMarkerFonts   = []string{"Segoe UI", "Tahoma", "Cambria Math", "Nirmala UI"}

	essentialFontsMacOS = []string{
		"Arial", "Helvetica", "Times New Roman", "Courier New", "Verdana",
		"Georgia", "Trebuchet MS", "Tahoma", "Helvetica Neue", "Lucida Grande",
		"Menlo", "Monaco", "Geneva", "PingFang HK", "PingFang SC", "PingFang TC",
	}
	essentialFontsWindows = []string{
		"Arial", "Times New Roman", "Courier New", "Verdana", "Georgia",
		"Trebuchet MS", "Tahoma", "Segoe UI", "Calibri", "Cambria Math",
		"Nirmala UI", "Consolas",
	}
	essentialFontsLinux = []string{
		"Arimo", "Cousine", "Tinos", "Twemoji Mozilla",
		"Noto Sans Devanagari", "Noto Sans JP", "Noto Sans KR",
		"Noto Sans SC", "Noto Sans TC",
	}
)

func markerFontsFor(targetOS string) []string {
	switch targetOS {
	case "windows":
		return winMarkerFonts
	case "linux":
		return linuxMarkerFonts
	default:
		return macOSMarkerFonts
	}
}

func essentialFontsFor(targetOS string) map[string]struct{} {
	var list []string
	switch targetOS {
	case "windows":
		list = essentialFontsWindows
	case "linux":
		list = essentialFontsLinux
	default:
		list = essentialFontsMacOS
	}
	set := make(map[string]struct{}, len(list))
	for _, f := range list {
		set[f] = struct{}{}
	}
	return set
}

func ensureMarkerFonts(fonts []string, markers []string) []string {
	existing := make(map[string]struct{}, len(fonts))
	for _, f := range fonts {
		existing[f] = struct{}{}
	}
	for _, m := range markers {
		if _, ok := existing[m]; !ok {
			fonts = append(fonts, m)
			existing[m] = struct{}{}
		}
	}
	return fonts
}

var (
	fontsOnce sync.Once
	fontsData map[string][]string
	fontsErr  error
)

func loadOSFonts() (map[string][]string, error) {
	fontsOnce.Do(func() {
		var data map[string][]string
		if err := json.Unmarshal(fontsJSON, &data); err != nil {
			fontsErr = fmt.Errorf("fingerprint: parse bundled fonts.json: %w", err)
			return
		}
		fontsData = data
	})
	return fontsData, fontsErr
}

func generateRandomFontSubset(targetOS string, rnd *rand.Rand) ([]string, error) {
	data, err := loadOSFonts()
	if err != nil {
		return nil, err
	}
	osKey := osKeyForTarget(targetOS)
	fullList := data[osKey]
	if fullList == nil {
		fullList = data["mac"]
	}
	essential := essentialFontsFor(targetOS)
	markers := markerFontsFor(targetOS)

	result := make([]string, 0, len(fullList))
	nonEssential := make([]string, 0, len(fullList))
	for _, f := range fullList {
		if _, ok := essential[f]; ok {
			result = append(result, f)
		} else {
			nonEssential = append(nonEssential, f)
		}
	}

	// Random percentage between 30-78%.
	pct := 30 + int(rngFloat64(rnd)*49)
	count := int(math.RoundToEven((float64(pct) / 100) * float64(len(nonEssential))))
	if count < len(nonEssential) {
		result = append(result, sampleStrings(rnd, nonEssential, count)...)
	} else {
		result = append(result, nonEssential...)
	}
	result = ensureMarkerFonts(result, markers)
	return result, nil
}

// -- Voices ----------------------------------------------------------------

var (
	essentialVoicesMacOS = []string{
		"Samantha", "Alex", "Fred", "Victoria", "Karen", "Daniel",
	}
	voiceURIPrefix = map[string]string{
		"mac": "urn:moz-tts:osx:",
		"win": "urn:moz-tts:sapi:",
		"lin": "urn:moz-tts:speechd:",
	}
	voiceSlugRE = regexp.MustCompile(`[^a-z0-9]+`)
)

type osVoice struct {
	name string
	lang string
	kind string
}

var (
	voicesOnce sync.Once
	voicesData map[string][]osVoice
	voicesErr  error
)

func loadOSVoices() (map[string][]osVoice, error) {
	voicesOnce.Do(func() {
		var raw map[string][]string
		if err := json.Unmarshal(voicesJSON, &raw); err != nil {
			voicesErr = fmt.Errorf("fingerprint: parse bundled voices.json: %w", err)
			return
		}
		parsed := make(map[string][]osVoice, len(raw))
		for osKey, entries := range raw {
			list := make([]osVoice, 0, len(entries))
			for _, entry := range entries {
				last := strings.LastIndexByte(entry, ':')
				if last < 0 {
					continue
				}
				vtype := entry[last+1:]
				before := entry[:last]
				langsep := strings.LastIndexByte(before, ':')
				if langsep < 0 {
					continue
				}
				lang := before[langsep+1:]
				name := before[:langsep]
				if name != "" && lang != "" {
					list = append(list, osVoice{name: name, lang: lang, kind: vtype})
				}
			}
			parsed[osKey] = list
		}
		voicesData = parsed
	})
	return voicesData, voicesErr
}

func voiceURISlug(name string) string {
	slug := voiceSlugRE.ReplaceAllString(strings.ToLower(name), ".")
	return strings.Trim(slug, ".")
}

func voiceURI(osKey, name, lang string) string {
	if osKey == "lin" {
		// Firefox's SpeechDispatcherService escapes spaces and non-ASCII bytes.
		var b strings.Builder
		for _, ch := range name {
			switch {
			case ch == ' ':
				b.WriteString("%20")
			case ch <= 0x7F:
				b.WriteRune(ch)
			default:
				for _, bt := range []byte(string(ch)) {
					fmt.Fprintf(&b, "%%%02X", bt)
				}
			}
		}
		return voiceURIPrefix["lin"] + b.String() + "?" + lang
	}
	return voiceURIPrefix[osKey] + voiceURISlug(name)
}

func generateRandomVoiceSubset(targetOS, locale string, rnd *rand.Rand) ([]map[string]any, error) {
	data, err := loadOSVoices()
	if err != nil {
		return nil, err
	}
	osKey := osKeyForTarget(targetOS)
	fullList := data[osKey]
	if len(fullList) == 0 {
		return []map[string]any{}, nil
	}

	var selected []osVoice
	if osKey == "win" || osKey == "lin" {
		selected = append([]osVoice(nil), fullList...)
	} else {
		essential := make(map[string]struct{}, len(essentialVoicesMacOS))
		for _, n := range essentialVoicesMacOS {
			essential[n] = struct{}{}
		}
		result := make([]osVoice, 0, len(fullList))
		nonEssential := make([]osVoice, 0, len(fullList))
		for _, v := range fullList {
			if _, ok := essential[v.name]; ok {
				result = append(result, v)
			} else {
				nonEssential = append(nonEssential, v)
			}
		}
		pct := 40 + int(rngFloat64(rnd)*41) // 40-80%
		count := int(math.RoundToEven((float64(pct) / 100) * float64(len(nonEssential))))
		if count < len(nonEssential) {
			result = append(result, sampleVoices(rnd, nonEssential, count)...)
		} else {
			result = append(result, nonEssential...)
		}
		selected = result
	}

	voices := make([]map[string]any, 0, len(selected))
	for _, v := range selected {
		voices = append(voices, map[string]any{
			"name":           v.name,
			"lang":           v.lang,
			"voiceUri":       voiceURI(osKey, v.name, v.lang),
			"isDefault":      false,
			"isLocalService": v.kind == "local",
		})
	}
	if len(voices) > 0 {
		prefix := "en"
		if locale != "" {
			parts := strings.SplitN(locale, "-", 2)
			prefix = strings.ToLower(parts[0])
		}
		idx := -1
		if locale != "" {
			for i, v := range voices {
				if strings.EqualFold(v["lang"].(string), locale) {
					idx = i
					break
				}
			}
		}
		if idx < 0 {
			for i, v := range voices {
				lang := v["lang"].(string)
				parts := strings.SplitN(lang, "-", 2)
				if strings.EqualFold(parts[0], prefix) {
					idx = i
					break
				}
			}
		}
		if idx < 0 {
			idx = 0
		}
		voices[idx]["isDefault"] = true
	}
	return voices, nil
}

func normalizePresetVoices(voices []any, targetOS string) []map[string]any {
	osKey := osKeyForTarget(targetOS)
	result := make([]map[string]any, 0, len(voices))
	for _, entry := range voices {
		if obj, ok := entry.(map[string]any); ok {
			result = append(result, obj)
			continue
		}
		text, ok := entry.(string)
		if !ok {
			continue
		}
		last := strings.LastIndexByte(text, ':')
		if last < 0 {
			continue
		}
		vtype := text[last+1:]
		before := text[:last]
		langsep := strings.LastIndexByte(before, ':')
		if langsep < 0 {
			continue
		}
		lang := before[langsep+1:]
		name := before[:langsep]
		if name == "" || lang == "" {
			continue
		}
		result = append(result, map[string]any{
			"name":           name,
			"lang":           lang,
			"voiceUri":       voiceURI(osKey, name, lang),
			"isDefault":      false,
			"isLocalService": vtype == "local",
		})
	}
	if len(result) > 0 {
		hasDefault := false
		for _, v := range result {
			if pyTruthy(v["isDefault"]) {
				hasDefault = true
				break
			}
		}
		if !hasDefault {
			result[0]["isDefault"] = true
		}
	}
	return result
}

// updateFonts mirrors utils.py:341-352 when font subset generation fails.
func updateFonts(config Config, targetOS string) {
	data, err := loadOSFonts()
	if err != nil {
		return
	}
	fonts, ok := data[targetOS]
	if !ok {
		return
	}
	existing, hasExisting := config["fonts"]
	if !hasExisting {
		config["fonts"] = append([]string(nil), fonts...)
		return
	}
	combined := append([]string(nil), fonts...)
	if list, ok := existing.([]string); ok {
		combined = append(combined, list...)
	}
	seen := make(map[string]struct{}, len(combined))
	unique := make([]string, 0, len(combined))
	for _, f := range combined {
		if _, ok := seen[f]; ok {
			continue
		}
		seen[f] = struct{}{}
		unique = append(unique, f)
	}
	sort.Strings(unique)
	config["fonts"] = unique
}

// -- Random helpers --------------------------------------------------------

func rngIntn(rnd *rand.Rand, n int) int {
	if rnd != nil {
		return rnd.Intn(n)
	}
	return rand.Intn(n)
}

func rngInt63n(rnd *rand.Rand, n int64) int64 {
	if rnd != nil {
		return rnd.Int63n(n)
	}
	return rand.Int63n(n)
}

func rngFloat64(rnd *rand.Rand) float64 {
	if rnd != nil {
		return rnd.Float64()
	}
	return rand.Float64()
}

func randomSeed(rnd *rand.Rand) int {
	return int(rngInt63n(rnd, 4294967295)) + 1
}

func sampleStrings(rnd *rand.Rand, pool []string, count int) []string {
	if count <= 0 {
		return []string{}
	}
	if count >= len(pool) {
		return append([]string(nil), pool...)
	}
	perm := make([]int, len(pool))
	for i := range perm {
		perm[i] = i
	}
	for i := len(perm) - 1; i > 0; i-- {
		j := rngIntn(rnd, i+1)
		perm[i], perm[j] = perm[j], perm[i]
	}
	out := make([]string, 0, count)
	for i := 0; i < count; i++ {
		out = append(out, pool[perm[i]])
	}
	return out
}

func sampleVoices(rnd *rand.Rand, pool []osVoice, count int) []osVoice {
	if count <= 0 {
		return []osVoice{}
	}
	if count >= len(pool) {
		return append([]osVoice(nil), pool...)
	}
	perm := make([]int, len(pool))
	for i := range perm {
		perm[i] = i
	}
	for i := len(perm) - 1; i > 0; i-- {
		j := rngIntn(rnd, i+1)
		perm[i], perm[j] = perm[j], perm[i]
	}
	out := make([]osVoice, 0, count)
	for i := 0; i < count; i++ {
		out = append(out, pool[perm[i]])
	}
	return out
}

// newRNG returns a deterministic generator for a non-zero seed, or a
// time-seeded generator when seed is zero.
func newRNG(seed int64) *rand.Rand {
	if seed == 0 {
		seed = time.Now().UnixNano()
	}
	return rand.New(rand.NewSource(seed))
}
