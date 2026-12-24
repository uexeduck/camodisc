package fingerprint

import (
	"bytes"
	"encoding/json"
	"fmt"
	"runtime"
)

const (
	// chunkSizeWindows is the CAMOU_CONFIG_<n> chunk size Python uses on
	// Windows (utils.py:166).
	chunkSizeWindows = 2047
	// chunkSizeDefault is the chunk size on Linux/macOS (utils.py:166).
	chunkSizeDefault = 32767
)

// marshalConfig serializes config the way orjson.dumps does: compact
// separators, UTF-8 unescaped, no HTML escaping.
func marshalConfig(config map[string]any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(config); err != nil {
		return nil, err
	}
	raw := buf.Bytes()
	if len(raw) > 0 && raw[len(raw)-1] == '\n' {
		raw = raw[:len(raw)-1]
	}
	return raw, nil
}

// ChunkedEnv encodes config into Camoufox's CAMOU_CONFIG_<n> environment
// variables exactly like get_env_vars (utils.py:158-176):
//
//   - serialize to compact UTF-8 JSON (no base64);
//   - chunk size 2047 on Windows, 32767 elsewhere;
//   - chunks are measured in characters (Unicode code points), not bytes, so
//     every chunk is valid UTF-8 even when multi-byte text straddles a bound;
//   - names are CAMOU_CONFIG_1, CAMOU_CONFIG_2, ... in order.
//
// FONTCONFIG_FILE (Linux fontconfig setup) is added in internal/browser
// (fontconfig.go), since it depends on the browser executable's directory.
//
// Returns nil if config cannot be JSON-serialized (for example, a UserConfig
// carrying a func or channel value); Generate validates serializability up
// front so configs it returns always succeed here.
func ChunkedEnv(config map[string]any) map[string]string {
	raw, err := marshalConfig(config)
	if err != nil {
		return nil
	}
	chunkSize := chunkSizeDefault
	if runtime.GOOS == "windows" {
		chunkSize = chunkSizeWindows
	}
	return chunkString(string(raw), chunkSize)
}

// chunkString splits text on code-point boundaries, matching Python's
// string-slice chunking. chunkSize must be positive.
func chunkString(text string, chunkSize int) map[string]string {
	env := make(map[string]string)
	if chunkSize <= 0 {
		return env
	}
	runes := []rune(text)
	index := 1
	for i := 0; i < len(runes); i += chunkSize {
		end := i + chunkSize
		if end > len(runes) {
			end = len(runes)
		}
		env[fmt.Sprintf("CAMOU_CONFIG_%d", index)] = string(runes[i:end])
		index++
	}
	return env
}
