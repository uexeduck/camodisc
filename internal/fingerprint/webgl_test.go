package fingerprint

import (
	"encoding/json"
	"math/rand"
	"strconv"
	"strings"
	"testing"
)

func TestWebGLDatasetLoaded(t *testing.T) {
	rows, err := loadWebGLRows()
	if err != nil {
		t.Fatalf("loadWebGLRows: %v", err)
	}
	if len(rows) != 33 {
		t.Fatalf("webgl rows = %d, want 33", len(rows))
	}
	for i, row := range rows {
		if row.Vendor == "" || row.Renderer == "" {
			t.Errorf("row %d missing vendor/renderer", i)
		}
		for _, key := range []string{
			"webGl:vendor", "webGl:renderer", "webGl:contextAttributes",
			"webGl:parameters", "webGl:shaderPrecisionFormats",
			"webGl:supportedExtensions", "webGl2Enabled",
		} {
			if _, ok := row.Data[key]; !ok {
				t.Errorf("row %d (%s) data missing %s", i, row.Renderer, key)
			}
		}
		if row.Win < 0 || row.Mac < 0 || row.Lin < 0 {
			t.Errorf("row %d has negative weight", i)
		}
	}
}

func TestRendererBucket(t *testing.T) {
	cases := map[string]string{
		"ANGLE (NVIDIA, NVIDIA GeForce GTX 980 Direct3D11 vs_5_0 ps_5_0), or similar": "GeForce GTX 980",
		"ANGLE (NVIDIA, NVIDIA GeForce GTX 980 Direct3D11 vs_5_0 ps_5_0)":             "GeForce GTX 980",
		"NVIDIA GeForce GTX 980/PCIe/SSE2":                                            "GeForce GTX 980",
		"NVIDIA GeForce GTX 980/PCI/SSE2":                                             "GeForce GTX 980",
		"GeForce GTX 980, or similar":                                                 "GeForce GTX 980",
		"ANGLE (NVIDIA GeForce GTX 480) on Vulkan":                                    "GeForce GTX 480",
		"ANGLE (AMD, Radeon R9 200 Series Direct3D11 vs_5_0 ps_5_0), or similar":      "Radeon R9 200 Series",
		"ATI Technologies Inc.":                                                       "ATI Technologies Inc.",
		"Intel(R) HD Graphics, or similar":                                            "Intel(R) HD Graphics",
		"ANGLE (NVIDIA, NVIDIA GeForce 8800 GTX Direct3D11 vs_4_0 ps_4_0)":            "GeForce 8800 GTX",
	}
	for input, want := range cases {
		if got := RendererBucket(input); got != want {
			t.Errorf("RendererBucket(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestIsSoftwareRenderer(t *testing.T) {
	software := []string{
		"llvmpipe",
		"llvmpipe, or similar",
		"Mesa llvmpipe",
		"ANGLE (Microsoft, Microsoft Basic Render Driver Direct3D11 vs_5_0 ps_5_0), or similar",
		"ANGLE (Google, Vulkan 1.3.0 (SwiftShader Device (Subzero) (0x0000C0DE)), SwiftShader driver)",
		"Generic Renderer",
	}
	for _, renderer := range software {
		if !IsSoftwareRenderer(renderer) {
			t.Errorf("IsSoftwareRenderer(%q) = false, want true", renderer)
		}
	}
	hardware := []string{
		"",
		"ANGLE (NVIDIA, NVIDIA GeForce GTX 980 Direct3D11 vs_5_0 ps_5_0), or similar",
		"Intel(R) HD Graphics, or similar",
		"Apple M1, or similar",
		"Radeon R9 200 Series, or similar",
	}
	for _, renderer := range hardware {
		if IsSoftwareRenderer(renderer) {
			t.Errorf("IsSoftwareRenderer(%q) = true, want false", renderer)
		}
	}
}

func TestGPUScreenIsPlausible(t *testing.T) {
	cases := []struct {
		name     string
		renderer string
		width    int
		height   int
		want     bool
	}{
		{"netbook + gtx980", "ANGLE (NVIDIA, NVIDIA GeForce GTX 980 Direct3D11 vs_5_0 ps_5_0), or similar", 1024, 600, false},
		{"exact threshold + gtx980", "NVIDIA GeForce GTX 980/PCIe/SSE2", 1024, 600, false},
		{"laptop + gtx980", "ANGLE (NVIDIA, NVIDIA GeForce GTX 980 Direct3D11 vs_5_0 ps_5_0), or similar", 1366, 768, true},
		{"1280x800 + gtx980", "GeForce GTX 980, or similar", 1280, 800, true},
		{"netbook + gtx480 vulkan", "ANGLE (NVIDIA GeForce GTX 480) on Vulkan", 1024, 600, false},
		{"netbook + radeon r9", "Radeon R9 200 Series, or similar", 1024, 600, false},
		{"netbook + 8800 gtx", "ANGLE (NVIDIA, NVIDIA GeForce 8800 GTX Direct3D11 vs_4_0 ps_4_0)", 1024, 600, false},
		{"netbook + intel", "Intel(R) HD Graphics, or similar", 1024, 600, true},
		{"netbook + software", "llvmpipe, or similar", 1024, 600, true},
		{"unset renderer", "", 1024, 600, true},
		{"unset width", "ANGLE (NVIDIA, NVIDIA GeForce GTX 980 Direct3D11 vs_5_0 ps_5_0), or similar", 0, 600, true},
		{"unset height", "ANGLE (NVIDIA, NVIDIA GeForce GTX 980 Direct3D11 vs_5_0 ps_5_0), or similar", 1024, 0, true},
	}
	for _, tc := range cases {
		if got := GPUScreenIsPlausible(tc.renderer, tc.width, tc.height); got != tc.want {
			t.Errorf("%s: GPUScreenIsPlausible = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestSampleWebGLExactPairHit(t *testing.T) {
	vendor := "Google Inc. (NVIDIA)"
	renderer := "ANGLE (NVIDIA, NVIDIA GeForce GTX 980 Direct3D11 vs_5_0 ps_5_0), or similar"
	profile, err := SampleWebGL("win", vendor, renderer, rand.New(rand.NewSource(1)))
	if err != nil {
		t.Fatalf("SampleWebGL exact pair: %v", err)
	}
	if profile["webGl:vendor"] != vendor || profile["webGl:renderer"] != renderer {
		t.Errorf("exact pair mismatch: %v / %v", profile["webGl:vendor"], profile["webGl:renderer"])
	}
	if _, ok := profile["webGl:contextAttributes"]; !ok {
		t.Errorf("exact pair profile missing contextAttributes")
	}
	if _, ok := profile["webGl2Enabled"]; !ok {
		t.Errorf("exact pair profile missing webGl2Enabled")
	}
}

func TestSampleWebGLOSFilteredMiss(t *testing.T) {
	// Pair exists for mac but has zero weight on win.
	if _, err := SampleWebGL("win", "Apple", "Apple M1, or similar", nil); err == nil {
		t.Fatalf("expected error for mac-only pair on win")
	} else if !strings.Contains(err.Error(), "not valid") {
		t.Errorf("unexpected error: %v", err)
	}
	profile, err := SampleWebGL("mac", "Apple", "Apple M1, or similar", nil)
	if err != nil {
		t.Fatalf("mac exact pair: %v", err)
	}
	if profile["webGl:vendor"] != "Apple" {
		t.Errorf("vendor = %v", profile["webGl:vendor"])
	}

	// Pair absent from the database entirely (e.g. Mozilla/Mozilla presets).
	if _, err := SampleWebGL("win", "Mozilla", "Mozilla", nil); err == nil {
		t.Fatalf("expected error for missing pair")
	} else if !strings.Contains(err.Error(), "no WebGL data found") {
		t.Errorf("unexpected error: %v", err)
	}

	if _, err := SampleWebGL("bsd", "", "", nil); err == nil {
		t.Fatalf("expected error for invalid OS")
	} else if !strings.Contains(err.Error(), "invalid OS") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestSampleWebGLWeightedOSFilter(t *testing.T) {
	rows, err := loadWebGLRows()
	if err != nil {
		t.Fatal(err)
	}
	eligible := map[string]map[string]bool{"win": {}, "mac": {}, "lin": {}}
	osWeightFn := func(row WebGLRow, os string) float64 {
		switch os {
		case "win":
			return row.Win
		case "mac":
			return row.Mac
		case "lin":
			return row.Lin
		}
		return 0
	}
	for _, row := range rows {
		for os := range eligible {
			if osWeightFn(row, os) > 0 {
				eligible[os][row.Vendor+"|"+row.Renderer] = true
			}
		}
	}
	for _, os := range []string{"win", "mac", "lin"} {
		rnd := rand.New(rand.NewSource(99))
		for i := 0; i < 300; i++ {
			profile, err := SampleWebGL(os, "", "", rnd)
			if err != nil {
				t.Fatalf("%s draw %d: %v", os, i, err)
			}
			key := profile["webGl:vendor"].(string) + "|" + profile["webGl:renderer"].(string)
			if !eligible[os][key] {
				t.Fatalf("%s drew pair %q with zero OS weight", os, key)
			}
		}
	}
}

func TestSampleWebGLForScreenRejectionAndFallback(t *testing.T) {
	rows := []WebGLRow{
		{
			Vendor:   "NVIDIA Corporation",
			Renderer: "NVIDIA GeForce GTX 980/PCIe/SSE2",
			Win:      1,
			Data: map[string]any{
				"webGl:vendor":   "NVIDIA Corporation",
				"webGl:renderer": "NVIDIA GeForce GTX 980/PCIe/SSE2",
				"webGl2Enabled":  true,
				"marker":         "discrete",
			},
		},
		{
			Vendor:   "Mesa",
			Renderer: "llvmpipe, or similar",
			Win:      1,
			Data: map[string]any{
				"webGl:vendor":   "Mesa",
				"webGl:renderer": "llvmpipe, or similar",
				"webGl2Enabled":  false,
				"marker":         "software",
			},
		},
		{
			Vendor:   "Intel",
			Renderer: "Intel(R) HD Graphics, or similar",
			Win:      1,
			Data: map[string]any{
				"webGl:vendor":   "Intel",
				"webGl:renderer": "Intel(R) HD Graphics, or similar",
				"webGl2Enabled":  true,
				"marker":         "intel",
			},
		},
	}
	seedFor := func(pool []WebGLRow, marker string) int64 {
		for seed := int64(1); seed < 500; seed++ {
			p, err := sampleWebGLFromRows("win", "", "", rand.New(rand.NewSource(seed)), pool)
			if err == nil && p["marker"] == marker {
				return seed
			}
		}
		t.Fatalf("no seed drew marker %q", marker)
		return 0
	}

	// First draw is discrete (netbook rejects it); subsequent software draws
	// are skipped, and the Intel row is accepted.
	profile, err := sampleWebGLForScreenFromRows("win", 1024, 600, 32, rand.New(rand.NewSource(seedFor(rows, "discrete"))), rows)
	if err != nil {
		t.Fatalf("rejection sampling: %v", err)
	}
	if profile["marker"] != "intel" {
		t.Errorf("profile marker = %v, want intel (rejected discrete, skipped software)", profile["marker"])
	}

	// Pool with nothing coherent falls back to the first draw.
	fallbackRows := []WebGLRow{rows[0], rows[1]}
	seed := seedFor(fallbackRows, "discrete")
	first, err := sampleWebGLFromRows("win", "", "", rand.New(rand.NewSource(seed)), fallbackRows)
	if err != nil {
		t.Fatal(err)
	}
	fallback, err := sampleWebGLForScreenFromRows("win", 1024, 600, 8, rand.New(rand.NewSource(seed)), fallbackRows)
	if err != nil {
		t.Fatalf("fallback: %v", err)
	}
	if fallback["marker"] != first["marker"] || fallback["marker"] != "discrete" {
		t.Errorf("fallback marker = %v, first draw = %v; want first draw discrete", fallback["marker"], first["marker"])
	}

	// A software first draw is never resampled, even when coherent hardware
	// rows exist.
	softwareFirst := []WebGLRow{
		{
			Vendor:   "Mesa",
			Renderer: "llvmpipe, or similar",
			Win:      1,
			Data: map[string]any{
				"webGl:vendor":   "Mesa",
				"webGl:renderer": "llvmpipe, or similar",
				"webGl2Enabled":  false,
				"marker":         "software",
			},
		},
		rows[1],
		rows[2],
	}
	profile, err = sampleWebGLForScreenFromRows("win", 1024, 600, 32, rand.New(rand.NewSource(seedFor(softwareFirst, "software"))), softwareFirst)
	if err != nil {
		t.Fatal(err)
	}
	if profile["marker"] != "software" {
		t.Errorf("software first draw was resampled: marker = %v", profile["marker"])
	}
}

func TestSampleWebGLForConfigFallbackAndUserPair(t *testing.T) {
	rows, err := loadWebGLRows()
	if err != nil {
		t.Fatal(err)
	}
	winPair := map[string]any{
		"webGl:vendor":   "Google Inc. (NVIDIA)",
		"webGl:renderer": "ANGLE (NVIDIA, NVIDIA GeForce GTX 980 Direct3D11 vs_5_0 ps_5_0), or similar",
		"screen.width":   1920,
		"screen.height":  1080,
	}

	// Preset pair valid on win but missing on lin falls back to a lin-valid
	// sampled pair.
	config := Config{}
	for k, v := range winPair {
		config[k] = v
	}
	enableWebGL2, ok, err := sampleWebGLForConfig(config, "lin", false, rand.New(rand.NewSource(3)))
	if err != nil {
		t.Fatalf("fallback failed: %v", err)
	}
	if !ok {
		t.Errorf("expected webgl2 pref value")
	}
	if _, isBool := enableWebGL2.(bool); !isBool {
		t.Errorf("webgl2 pref value = %T %v, want bool", enableWebGL2, enableWebGL2)
	}
	vendor, _ := config["webGl:vendor"].(string)
	renderer, _ := config["webGl:renderer"].(string)
	if vendor == winPair["webGl:vendor"] && renderer == winPair["webGl:renderer"] {
		t.Errorf("fallback kept lin-invalid pair")
	}
	linValid := false
	for _, row := range rows {
		if row.Vendor == vendor && row.Renderer == renderer && row.Lin > 0 {
			linValid = true
			break
		}
	}
	if !linValid {
		t.Errorf("fallback pair %q / %q is not lin-valid", vendor, renderer)
	}
	if _, exists := config["webGl:contextAttributes"]; !exists {
		t.Errorf("fallback did not merge contextAttributes")
	}
	if _, exists := config["webGl2Enabled"]; exists {
		t.Errorf("webGl2Enabled must be popped before merge")
	}

	// User-set invalid pair errors like Python instead of being overwritten.
	userConfig := Config{}
	for k, v := range winPair {
		userConfig[k] = v
	}
	if _, _, err := sampleWebGLForConfig(userConfig, "lin", true, rand.New(rand.NewSource(3))); err == nil {
		t.Errorf("expected error for user-set pair invalid on target OS")
	}
	if userConfig["webGl:vendor"] != winPair["webGl:vendor"] {
		t.Errorf("user pair was overwritten on error")
	}

	// Valid exact pair keeps the preset pair and merges the rest.
	exact := Config{
		"webGl:vendor":   "Apple",
		"webGl:renderer": "Apple M1, or similar",
		"screen.width":   1440,
		"screen.height":  900,
	}
	if _, ok, err := sampleWebGLForConfig(exact, "mac", true, rand.New(rand.NewSource(3))); err != nil || !ok {
		t.Fatalf("exact mac pair: ok=%v err=%v", ok, err)
	}
	if exact["webGl:vendor"] != "Apple" || exact["webGl:renderer"] != "Apple M1, or similar" {
		t.Errorf("exact pair changed: %v / %v", exact["webGl:vendor"], exact["webGl:renderer"])
	}
	if _, exists := exact["webGl:contextAttributes"]; !exists {
		t.Errorf("exact pair merge missing contextAttributes")
	}
}

func TestGenerateIncludesWebGLAndPrefs(t *testing.T) {
	opts := GenerateOptions{OS: []string{"windows"}, FFVersion: "150", RandSeed: 42}
	result, err := GenerateWithResult(opts)
	if err != nil {
		t.Fatalf("GenerateWithResult: %v", err)
	}
	config := result.Config
	for _, key := range []string{
		"webGl:vendor", "webGl:renderer", "webGl:contextAttributes",
		"webGl:parameters", "webGl:shaderPrecisionFormats",
		"webGl:supportedExtensions",
	} {
		if _, ok := config[key]; !ok {
			t.Errorf("generated config missing %s", key)
		}
	}
	if _, exists := config["webGl2Enabled"]; exists {
		t.Errorf("generated config must not keep webGl2Enabled")
	}
	if result.FirefoxUserPrefs["webgl.force-enabled"] != true {
		t.Errorf("webgl.force-enabled pref = %v", result.FirefoxUserPrefs["webgl.force-enabled"])
	}
	if _, ok := result.FirefoxUserPrefs["webgl.enable-webgl2"].(bool); !ok {
		t.Errorf("webgl.enable-webgl2 pref = %T %v", result.FirefoxUserPrefs["webgl.enable-webgl2"], result.FirefoxUserPrefs["webgl.enable-webgl2"])
	}
	if _, ok := result.FirefoxUserPrefs["webgl.enable-webgl2"]; !ok {
		t.Errorf("missing webgl.enable-webgl2 pref")
	}

	again, err := GenerateWithResult(opts)
	if err != nil {
		t.Fatal(err)
	}
	raw1, _ := marshalConfig(result.Config)
	raw2, _ := marshalConfig(again.Config)
	if string(raw1) != string(raw2) {
		t.Errorf("same RandSeed produced different config with WebGL")
	}
	if result.FirefoxUserPrefs["webgl.enable-webgl2"] != again.FirefoxUserPrefs["webgl.enable-webgl2"] {
		t.Errorf("same RandSeed produced different webgl.enable-webgl2 pref")
	}

	plain, err := Generate(opts)
	if err != nil {
		t.Fatal(err)
	}
	plainRaw, _ := marshalConfig(plain)
	if string(plainRaw) != string(raw1) {
		t.Errorf("Generate and GenerateWithResult.Config differ")
	}

	// Generated config still round-trips through ChunkedEnv.
	env := ChunkedEnv(result.Config)
	if len(env) == 0 {
		t.Fatalf("ChunkedEnv empty")
	}
	var reassembled strings.Builder
	for i := 1; ; i++ {
		chunk, ok := env["CAMOU_CONFIG_"+strconv.Itoa(i)]
		if !ok {
			break
		}
		reassembled.WriteString(chunk)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(reassembled.String()), &parsed); err != nil {
		t.Errorf("reassembled env JSON invalid: %v", err)
	}
}
