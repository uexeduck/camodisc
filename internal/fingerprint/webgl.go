package fingerprint

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"regexp"
	"strings"
	"sync"
)

// webglJSON is data/webgl.json, exported from camoufox 0.5.6
// webgl/webgl_data.db (33 rows, original row order preserved).
//
//go:embed data/webgl.json
var webglJSON []byte

// WebGLRow is one row of webgl_fingerprints: the vendor/renderer pair, its
// per-OS sampling weights, and the CAMOU_CONFIG payload.
type WebGLRow struct {
	Vendor   string         `json:"vendor"`
	Renderer string         `json:"renderer"`
	Win      float64        `json:"win"`
	Mac      float64        `json:"mac"`
	Lin      float64        `json:"lin"`
	Data     map[string]any `json:"data"`
}

var (
	webglOnce sync.Once
	webglRows []WebGLRow
	webglErr  error
)

func loadWebGLRows() ([]WebGLRow, error) {
	webglOnce.Do(func() {
		dec := json.NewDecoder(strings.NewReader(string(webglJSON)))
		dec.UseNumber()
		webglErr = dec.Decode(&webglRows)
		if webglErr != nil {
			webglErr = fmt.Errorf("fingerprint: parse embedded webgl data: %w", webglErr)
		}
	})
	return webglRows, webglErr
}

// softwareRenderers mirrors fingerprints.py:505-510.
var softwareRenderers = []string{
	"llvmpipe",
	"Microsoft Basic Render Driver",
	"SwiftShader",
	"Generic Renderer",
}

// discreteGPUBuckets mirrors fingerprints.py:518-525 (_DISCRETE_GPU_BUCKETS).
var discreteGPUBuckets = map[string]struct{}{
	"GeForce 8800 GTX":     {},
	"GeForce GTX 480":      {},
	"GeForce GTX 980":      {},
	"Radeon R9 200 Series": {},
}

// netbookMaxPixels mirrors fingerprints.py:534 (_NETBOOK_MAX_PIXELS).
const netbookMaxPixels = 1024 * 600

var (
	// fingerprints.py:536-538 (_ANGLE_D3D_RE, _ANGLE_VULKAN_RE, _PCIE_SSE2_RE).
	angleD3DRE    = regexp.MustCompile(`^ANGLE \([^,]*, (.*?) Direct3D.*\)$`)
	angleVulkanRE = regexp.MustCompile(`^ANGLE \((.*)\) on Vulkan$`)
	pcieSSE2RE    = regexp.MustCompile(`^(.*)/PCIe?/SSE2$`)
)

// RendererBucket reduces a reported renderer to Gecko's sanitized device
// bucket (fingerprints.py:540-558, _renderer_bucket).
func RendererBucket(renderer string) string {
	core := strings.TrimSuffix(renderer, ", or similar")
	if match := angleD3DRE.FindStringSubmatch(core); match != nil {
		core = match[1]
	} else if match := angleVulkanRE.FindStringSubmatch(core); match != nil {
		core = match[1]
	}
	if match := pcieSSE2RE.FindStringSubmatch(core); match != nil {
		core = match[1]
	}
	return strings.TrimPrefix(core, "NVIDIA ")
}

// IsSoftwareRenderer reports whether renderer is a software rasterizer
// (fingerprints.py:606-608, is_software_renderer).
func IsSoftwareRenderer(renderer string) bool {
	if renderer == "" {
		return false
	}
	for _, name := range softwareRenderers {
		if strings.Contains(renderer, name) {
			return true
		}
	}
	return false
}

// GPUScreenIsPlausible reports whether renderer is a GPU that plausibly drives
// a width x height screen (fingerprints.py:611-624, gpu_screen_is_plausible).
// Non-positive width or height means unset (Python None/0).
func GPUScreenIsPlausible(renderer string, width, height int) bool {
	if renderer == "" || width <= 0 || height <= 0 {
		return true
	}
	if IsSoftwareRenderer(renderer) {
		return true
	}
	if _, ok := discreteGPUBuckets[RendererBucket(renderer)]; !ok {
		return true
	}
	return width*height > netbookMaxPixels
}

func isValidWebGLOS(targetOS string) bool {
	switch targetOS {
	case "win", "mac", "lin":
		return true
	}
	return false
}

func osWeight(row WebGLRow, targetOS string) float64 {
	switch targetOS {
	case "win":
		return row.Win
	case "mac":
		return row.Mac
	case "lin":
		return row.Lin
	}
	return 0
}

func copyProfile(data map[string]any) map[string]any {
	out := make(map[string]any, len(data))
	for k, v := range data {
		out[k] = v
	}
	return out
}

// SampleWebGL mirrors camoufox/webgl/sample.py sample_webgl:
//
//   - invalid targetOS (anything but win/mac/lin) is an error;
//   - when vendor and renderer are both non-empty, returns the first matching
//     row's data if that pair has a positive weight for targetOS, else an
//     error (Python raises ValueError);
//   - otherwise samples a row with positive OS weight, weighted by that
//     weight, using rnd for deterministic runs (nil uses math/rand's global
//     source).
func SampleWebGL(targetOS, vendor, renderer string, rnd *rand.Rand) (map[string]any, error) {
	rows, err := loadWebGLRows()
	if err != nil {
		return nil, err
	}
	return sampleWebGLFromRows(targetOS, vendor, renderer, rnd, rows)
}

func sampleWebGLFromRows(targetOS, vendor, renderer string, rnd *rand.Rand, rows []WebGLRow) (map[string]any, error) {
	if !isValidWebGLOS(targetOS) {
		return nil, fmt.Errorf("fingerprint: invalid OS %q, must be one of: win, mac, lin", targetOS)
	}

	if vendor != "" && renderer != "" {
		for _, row := range rows {
			if row.Vendor != vendor || row.Renderer != renderer {
				continue
			}
			if osWeight(row, targetOS) <= 0 {
				return nil, fmt.Errorf("fingerprint: WebGL vendor %q and renderer %q not valid for %s", vendor, renderer, targetOS)
			}
			return copyProfile(row.Data), nil
		}
		return nil, fmt.Errorf("fingerprint: no WebGL data found for vendor %q and renderer %q", vendor, renderer)
	}

	var eligible []WebGLRow
	var total float64
	for _, row := range rows {
		w := osWeight(row, targetOS)
		if w > 0 {
			eligible = append(eligible, row)
			total += w
		}
	}
	if len(eligible) == 0 {
		return nil, fmt.Errorf("fingerprint: no WebGL data found for OS %s", targetOS)
	}

	target := rngFloat64(rnd) * total
	var acc float64
	for _, row := range eligible {
		acc += osWeight(row, targetOS)
		if target < acc {
			return copyProfile(row.Data), nil
		}
	}
	return copyProfile(eligible[len(eligible)-1].Data), nil
}

// SampleWebGLForScreen mirrors fingerprints.py:627-664,
// sample_webgl_for_screen. attempts <= 0 uses Python's default of 32;
// non-positive width/height mean unset (Python None/0).
func SampleWebGLForScreen(targetOS string, width, height, attempts int, rnd *rand.Rand) (map[string]any, error) {
	rows, err := loadWebGLRows()
	if err != nil {
		return nil, err
	}
	return sampleWebGLForScreenFromRows(targetOS, width, height, attempts, rnd, rows)
}

func sampleWebGLForScreenFromRows(targetOS string, width, height, attempts int, rnd *rand.Rand, rows []WebGLRow) (map[string]any, error) {
	if attempts <= 0 {
		attempts = 32
	}
	first, err := sampleWebGLFromRows(targetOS, "", "", rnd, rows)
	if err != nil {
		return nil, err
	}
	renderer, _ := first["webGl:renderer"].(string)
	if IsSoftwareRenderer(renderer) || GPUScreenIsPlausible(renderer, width, height) {
		return first, nil
	}

	for i := 0; i < attempts-1; i++ {
		candidate, err := sampleWebGLFromRows(targetOS, "", "", rnd, rows)
		if err != nil {
			return nil, err
		}
		renderer, _ := candidate["webGl:renderer"].(string)
		if IsSoftwareRenderer(renderer) {
			continue
		}
		if GPUScreenIsPlausible(renderer, width, height) {
			return candidate, nil
		}
	}
	return first, nil
}

// configScreenSize reads screen.width/height as positive ints; non-positive
// or missing values return 0 (unset).
func configScreenSize(config Config) (int, int) {
	width := 0
	height := 0
	if n, ok := toNum(config["screen.width"]); ok && n > 0 {
		width = int(n)
	}
	if n, ok := toNum(config["screen.height"]); ok && n > 0 {
		height = int(n)
	}
	return width, height
}

// sampleWebGLForConfig applies camoufox.utils.launch_options WebGL handling
// (utils.py:975-1005) to a config that already has the preset merged.
//
// Python raises ValueError when a preset's explicit vendor/renderer pair is
// absent from webgl_data.db for targetOS (sample_webgl); several bundled
// presets (Mozilla/Mozilla, Arc A750, ...) hit that. When the pair came from
// the preset (userSetWebGL false) this falls back to a screen-coherent
// weighted sample and replaces the pair; a user-supplied pair still errors.
//
// Returns (enableWebGL2 pref value, ok).
func sampleWebGLForConfig(config Config, targetOS string, userSetWebGL bool, rnd *rand.Rand) (any, bool, error) {
	vendor, _ := config["webGl:vendor"].(string)
	renderer, _ := config["webGl:renderer"].(string)

	var webglFP map[string]any
	var err error
	if vendor != "" && renderer != "" {
		webglFP, err = SampleWebGL(targetOS, vendor, renderer, rnd)
		if err != nil {
			if userSetWebGL {
				return nil, false, err
			}
			width, height := configScreenSize(config)
			webglFP, err = SampleWebGLForScreen(targetOS, width, height, 32, rnd)
			if err != nil {
				return nil, false, err
			}
			config["webGl:vendor"] = webglFP["webGl:vendor"]
			config["webGl:renderer"] = webglFP["webGl:renderer"]
		}
	} else {
		width, height := configScreenSize(config)
		webglFP, err = SampleWebGLForScreen(targetOS, width, height, 32, rnd)
		if err != nil {
			return nil, false, err
		}
	}

	enableWebGL2, ok := webglFP["webGl2Enabled"]
	if !ok {
		return nil, false, errors.New("fingerprint: WebGL profile missing webGl2Enabled")
	}
	delete(webglFP, "webGl2Enabled")
	MergeInto(config, webglFP)
	return enableWebGL2, true, nil
}
