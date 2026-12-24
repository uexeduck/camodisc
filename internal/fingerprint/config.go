package fingerprint

import (
	"encoding/json"
	"math"
	"reflect"
	"runtime"
	"strings"
)

// Config is Camoufox's CAMOU_CONFIG map.
type Config = map[string]any

// ModernScreenFloor is the smallest mainstream screen geometry BrowserForge
// fingerprints are raised to (fingerprints.py:568).
const (
	ModernScreenFloorWidth  = 1366
	ModernScreenFloorHeight = 768
)

// MergeInto copies keys from source into target only where target does not
// already have them (utils.py:399-406). Shallow, matching Python.
func MergeInto(target, source Config) {
	if target == nil {
		return
	}
	for key, value := range source {
		if _, exists := target[key]; !exists {
			target[key] = value
		}
	}
}

// SetInto sets key in target only if it is not already present
// (utils.py:409-415).
func SetInto(target Config, key string, value any) {
	if target == nil {
		return
	}
	if _, exists := target[key]; !exists {
		target[key] = value
	}
}

// IsDomainSet reports whether any key in config matches one of properties.
// Properties ending in '.' or ':' match by prefix; others match exactly
// (utils.py:418-434).
func IsDomainSet(config Config, properties ...string) bool {
	for _, prop := range properties {
		if prop == "" {
			continue
		}
		last := prop[len(prop)-1]
		if last == '.' || last == ':' {
			for key := range config {
				if strings.HasPrefix(key, prop) {
					return true
				}
			}
			continue
		}
		if _, ok := config[prop]; ok {
			return true
		}
	}
	return false
}

// DetermineUAOS maps a user agent to Camoufox's target OS code: "mac", "win",
// or "lin" (utils.py:312-323, mirroring ua_parser's OS family prefixes).
func DetermineUAOS(userAgent string) string {
	if strings.Contains(userAgent, "Windows") {
		return "win"
	}
	if strings.Contains(userAgent, "Macintosh") || strings.Contains(userAgent, "Mac OS X") {
		return "mac"
	}
	return "lin"
}

func hostOS() string {
	switch runtime.GOOS {
	case "windows":
		return "win"
	case "darwin":
		return "mac"
	default:
		return "lin"
	}
}

// GetTargetOS derives the target OS from config's navigator.userAgent, or the
// host OS when no UA is set (utils.py:302-309).
func GetTargetOS(config Config) string {
	if raw, ok := config["navigator.userAgent"]; ok && pyTruthy(raw) {
		if ua, ok := raw.(string); ok {
			return DetermineUAOS(ua)
		}
	}
	return hostOS()
}

// FixNavigatorArch forces navigator.platform and navigator.oscpu to match the
// Linux architecture in the UA (fingerprints.py:319-343).
func FixNavigatorArch(config Config, targetOS string) {
	if targetOS != "lin" {
		return
	}
	ua, _ := config["navigator.userAgent"].(string)
	if ua == "" {
		return
	}
	target := ""
	switch {
	case strings.Contains(ua, "Linux x86_64"):
		target = "Linux x86_64"
	case strings.Contains(ua, "Linux i686"):
		target = "Linux i686"
	default:
		return
	}
	if !valueEqualsString(config["navigator.platform"], target) {
		config["navigator.platform"] = target
	}
	if !valueEqualsString(config["navigator.oscpu"], target) {
		config["navigator.oscpu"] = target
	}
}

func valueEqualsString(value any, want string) bool {
	s, ok := value.(string)
	return ok && s == want
}

// FixScreenNoTaskbar ensures screen.availHeight < screen.height and clamps
// window.outerHeight/innerHeight to the new available height
// (fingerprints.py:346-371).
func FixScreenNoTaskbar(config Config, targetOS string) {
	swV, okSW := config["screen.width"]
	shV, okSH := config["screen.height"]
	awV, okAW := config["screen.availWidth"]
	ahV, okAH := config["screen.availHeight"]
	if !okSW || !okSH || !okAW || !okAH {
		return
	}
	if !pyTruthy(swV) || !pyTruthy(shV) || !numericEqual(awV, swV) || !numericEqual(ahV, shV) {
		return
	}
	shN, ok := toNum(shV)
	if !ok {
		return
	}
	taskbar := 27.0
	switch targetOS {
	case "win":
		taskbar = 40
	case "mac":
		taskbar = 25
	}
	newAvail := shN - taskbar
	availAsInt := isIntKind(shV)
	putNum(config, "screen.availHeight", newAvail, availAsInt)

	ohV, hasOH := config["window.outerHeight"]
	if !hasOH || !pyTruthy(ohV) {
		return
	}
	ohN, okOH := toNum(ohV)
	if !okOH || ohN <= newAvail {
		return
	}
	ihV, hasIH := config["window.innerHeight"]
	ihTruth := hasIH && pyTruthy(ihV)
	ihN, okIH := toNum(ihV)
	if ihTruth && !okIH {
		return
	}
	chrome := 0.0
	if ihTruth {
		chrome = ohN - ihN
	}
	putNum(config, "window.outerHeight", newAvail, availAsInt)
	if ihTruth {
		asInt := isIntKind(shV) && isIntKind(ohV) && isIntKind(ihV)
		putNum(config, "window.innerHeight", newAvail-chrome, asInt)
	}
}

// ClampWindowDimensions enforces inner <= outer <= avail <= screen on both
// axes (fingerprints.py:374-406).
func ClampWindowDimensions(config Config) {
	for _, axis := range []struct {
		cap   string
		lower string
	}{
		{"Width", "width"},
		{"Height", "height"},
	} {
		screenKey := "screen." + axis.lower
		availKey := "screen.avail" + axis.cap
		outerKey := "window.outer" + axis.cap
		innerKey := "window.inner" + axis.cap

		screenV := config[screenKey]
		availV := config[availKey]
		outerV := config[outerKey]
		innerV := config[innerKey]
		screenN, screenOK := toNum(screenV)
		availN, availOK := toNum(availV)
		outerN, outerOK := toNum(outerV)
		innerN, innerOK := toNum(innerV)

		// avail must not exceed screen.
		if pyTruthy(screenV) && pyTruthy(availV) && screenOK && availOK && availN > screenN {
			config[availKey] = screenV
		}

		// outer must not exceed avail (or screen if avail is unknown).
		availClampedV, hasAvail := config[availKey]
		if !hasAvail {
			availClampedV = screenV
		}
		outerCapV := availClampedV
		if outerCapV == nil {
			outerCapV = screenV
		}
		outerCapN, outerCapOK := toNum(outerCapV)
		if pyTruthy(outerV) && pyTruthy(outerCapV) && outerOK && outerCapOK && outerN > outerCapN {
			chrome := 0.0
			if pyTruthy(innerV) {
				if !innerOK {
					continue
				}
				chrome = math.Max(0, outerN-innerN)
			}
			config[outerKey] = outerCapV
			if pyTruthy(innerV) {
				asInt := isIntKind(outerCapV) && isIntKind(innerV)
				putNum(config, innerKey, math.Max(1, outerCapN-chrome), asInt)
			}
		}

		// inner must not exceed outer.
		outerClampedV, hasOuter := config[outerKey]
		if !hasOuter {
			outerClampedV = outerV
		}
		outerClampedN, outerClampedOK := toNum(outerClampedV)
		innerNowV := config[innerKey]
		innerNowN, innerNowOK := toNum(innerNowV)
		if pyTruthy(innerNowV) && pyTruthy(outerClampedV) && innerNowOK && outerClampedOK && innerNowN > outerClampedN {
			config[innerKey] = outerClampedV
		}
	}
}

// ClampScreenToDisplay shrinks screen.width/height to maxWidth/maxHeight,
// preserving the screen-to-avail taskbar delta (fingerprints.py:409-436).
// A non-positive bound is treated as unset (Python None).
func ClampScreenToDisplay(config Config, maxWidth, maxHeight int) {
	for _, axis := range []struct {
		name string
		cap  int
	}{
		{"width", maxWidth},
		{"height", maxHeight},
	} {
		if axis.cap <= 0 {
			continue
		}
		screenKey := "screen." + axis.name
		screenV := config[screenKey]
		screenN, screenOK := toNum(screenV)
		if !pyTruthy(screenV) || !screenOK || screenN <= float64(axis.cap) {
			continue
		}
		availKey := "screen.availWidth"
		if axis.name == "height" {
			availKey = "screen.availHeight"
		}
		availV := config[availKey]
		availN, availOK := toNum(availV)
		config[screenKey] = axis.cap
		if pyTruthy(availV) && availOK {
			gap := math.Max(0, screenN-availN)
			value := math.Max(1, float64(axis.cap)-gap)
			asInt := isIntKind(screenV) && isIntKind(availV)
			putNum(config, availKey, value, asInt)
		}
	}
}

// ClampWindowPosition keeps the window box inside the screen:
// 0 <= screenX/Y <= screen - outer (fingerprints.py:439-452).
func ClampWindowPosition(config Config) {
	for _, item := range []struct {
		cap    string
		lower  string
		posKey string
	}{
		{"Width", "width", "window.screenX"},
		{"Height", "height", "window.screenY"},
	} {
		screenV := config["screen."+item.lower]
		outerV := config["window.outer"+item.cap]
		posV, hasPos := config[item.posKey]
		if !hasPos || posV == nil {
			continue
		}
		if !pyTruthy(screenV) || !pyTruthy(outerV) {
			continue
		}
		screenN, screenOK := toNum(screenV)
		outerN, outerOK := toNum(outerV)
		posN, posOK := toNum(posV)
		if !screenOK || !outerOK || !posOK {
			continue
		}
		diffN := screenN - outerN
		diffInt := isIntKind(screenV) && isIntKind(outerV)
		var result any
		switch {
		case posN <= diffN:
			result = posV
		case diffInt:
			result = int(diffN)
		default:
			result = diffN
		}
		if resultN, ok := toNum(result); ok && resultN < 0 {
			result = 0
		}
		config[item.posKey] = result
	}
}

// RaiseScreenToModernFloor lifts netbook-era screen geometry to
// ModernScreenFloor while keeping the screen-to-avail gap
// (fingerprints.py:571-601).
func RaiseScreenToModernFloor(config Config) {
	swV, okSW := config["screen.width"]
	shV, okSH := config["screen.height"]
	if !okSW || !okSH || !pyTruthy(swV) || !pyTruthy(shV) {
		return
	}
	swN, okSWN := toNum(swV)
	shN, okSHN := toNum(shV)
	if !okSWN || !okSHN {
		return
	}
	if swN >= ModernScreenFloorWidth && shN >= ModernScreenFloorHeight {
		return
	}

	awV, hasAW := config["screen.availWidth"]
	ahV, hasAH := config["screen.availHeight"]
	awN, okAW := toNum(awV)
	ahN, okAH := toNum(ahV)
	var gapW, gapH *float64
	if hasAW && pyTruthy(awV) && okAW {
		gap := swN - awN
		gapW = &gap
	}
	if hasAH && pyTruthy(ahV) && okAH {
		gap := shN - ahN
		gapH = &gap
	}

	newW := math.Max(swN, ModernScreenFloorWidth)
	newH := math.Max(shN, ModernScreenFloorHeight)
	if swN >= ModernScreenFloorWidth {
		config["screen.width"] = swV
	} else {
		config["screen.width"] = ModernScreenFloorWidth
	}
	if shN >= ModernScreenFloorHeight {
		config["screen.height"] = shV
	} else {
		config["screen.height"] = ModernScreenFloorHeight
	}
	if gapW != nil {
		value := math.Max(1, newW-math.Max(0, *gapW))
		putNum(config, "screen.availWidth", value, isIntKind(swV) && isIntKind(awV))
	}
	if gapH != nil {
		value := math.Max(1, newH-math.Max(0, *gapH))
		putNum(config, "screen.availHeight", value, isIntKind(shV) && isIntKind(ahV))
	}
}

// SetMediaDevicesDefaults spoofs plausible enumerateDevices() entries unless
// any mediaDevices: key is already set (fingerprints.py:455-470).
func SetMediaDevicesDefaults(config Config) {
	for key := range config {
		if strings.HasPrefix(key, "mediaDevices:") {
			return
		}
	}
	config["mediaDevices:enabled"] = true
	config["mediaDevices:micros"] = 1
	config["mediaDevices:webcams"] = 1
	config["mediaDevices:speakers"] = 0
}

// -- Numeric and truthiness helpers ---------------------------------------

// pyTruthy mirrors Python's bool() for values that appear in CAMOU_CONFIG.
func pyTruthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case int:
		return v != 0
	case int8:
		return v != 0
	case int16:
		return v != 0
	case int32:
		return v != 0
	case int64:
		return v != 0
	case uint:
		return v != 0
	case uint8:
		return v != 0
	case uint16:
		return v != 0
	case uint32:
		return v != 0
	case uint64:
		return v != 0
	case float32:
		return v != 0
	case float64:
		return v != 0
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			return v != ""
		}
		return f != 0
	}
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Slice, reflect.Map, reflect.Array:
		return rv.Len() > 0
	}
	return true
}

func toNum(value any) (float64, bool) {
	switch v := value.(type) {
	case int:
		return float64(v), true
	case int8:
		return float64(v), true
	case int16:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case uint:
		return float64(v), true
	case uint8:
		return float64(v), true
	case uint16:
		return float64(v), true
	case uint32:
		return float64(v), true
	case uint64:
		return float64(v), true
	case float32:
		return float64(v), true
	case float64:
		return v, true
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			return 0, false
		}
		return f, true
	}
	return 0, false
}

func isIntKind(value any) bool {
	switch v := value.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return true
	case json.Number:
		return !strings.ContainsAny(v.String(), ".eE")
	}
	return false
}

func putNum(config Config, key string, value float64, asInt bool) {
	if asInt {
		config[key] = int(value)
		return
	}
	config[key] = value
}

func numericEqual(a, b any) bool {
	an, aok := toNum(a)
	bn, bok := toNum(b)
	if aok && bok {
		return an == bn
	}
	return reflect.DeepEqual(a, b)
}
