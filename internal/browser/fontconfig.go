package browser

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/uexeduck/camodisc/internal/fingerprint"
)

// cwdFontsDirLine is the relative bundled-fonts entry in the Camoufox
// fonts.conf templates that breaks when the browser's cwd differs from its
// install dir (utils.py:75-78).
const cwdFontsDirLine = `<dir prefix="cwd">fonts</dir>`

// fontconfigOSDir maps Camoufox target OS codes to the bundle directory names
// (utils.py:182-187).
func fontconfigOSDir(targetOS string) string {
	switch targetOS {
	case "lin":
		return "linux"
	case "mac":
		return "macos"
	case "win":
		return "windows"
	}
	return targetOS
}

// findFontconfigTemplate searches beside the browser executable in Python's
// order (utils.py:195-197): fontconfig/<os>/fonts.conf first, then the legacy
// fontconfigs/<os>/fonts.conf. It reports false when neither exists.
func findFontconfigTemplate(exePath, targetOS string) (string, bool) {
	exeDir := filepath.Dir(exePath)
	osDir := fontconfigOSDir(targetOS)
	for _, name := range []string{"fontconfig", "fontconfigs"} {
		dir := filepath.Join(exeDir, name, osDir)
		if info, err := os.Stat(filepath.Join(dir, "fonts.conf")); err == nil && !info.IsDir() {
			return dir, true
		}
	}
	return "", false
}

// renderFontconfig replaces the relative fonts dir entry with an absolute one
// exactly like Python's str.replace (utils.py:75-78).
func renderFontconfig(content, fontsDir string) string {
	return strings.ReplaceAll(content, cwdFontsDirLine, "<dir>"+fontsDir+"</dir>")
}

// fontconfigCacheDir mirrors Python's INSTALL_DIR / 'fontconfig', where
// INSTALL_DIR is platformdirs user_cache_dir("camoufox") (pkgman.py:64,
// utils.py:81). On Linux os.UserCacheDir() honors XDG_CACHE_HOME like
// platformdirs; a temp fallback is used only if the user cache dir is
// unavailable.
func fontconfigCacheDir() string {
	if cache, err := os.UserCacheDir(); err == nil && cache != "" {
		return filepath.Join(cache, "camoufox", "fontconfig")
	}
	return filepath.Join(os.TempDir(), "camodisc", "fontconfig")
}

// writeFontconfigRuntime writes a content-hash-named copy
// fonts-<sha256[:12]>.conf and returns its path, leaving an existing copy
// untouched (utils.py:84-90).
func writeFontconfigRuntime(content string) (string, error) {
	dir := fontconfigCacheDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create fontconfig cache dir: %w", err)
	}
	sum := sha256.Sum256([]byte(content))
	hash := hex.EncodeToString(sum[:])[:12]
	path := filepath.Join(dir, "fonts-"+hash+".conf")
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return "", fmt.Errorf("write runtime fontconfig: %w", err)
	}
	return path, nil
}

// browserFontconfigFile resolves the template beside exePath, patches the
// cwd fonts dir to the absolute bundle fonts dir, writes the hashed runtime
// copy, and returns its path. On non-Linux hosts or when the bundle has no
// template it returns false with no error.
func browserFontconfigFile(exePath, targetOS string) (string, bool, error) {
	if runtime.GOOS != "linux" {
		return "", false, nil
	}
	fontconfigDir, ok := findFontconfigTemplate(exePath, targetOS)
	if !ok {
		return "", false, nil
	}
	raw, err := os.ReadFile(filepath.Join(fontconfigDir, "fonts.conf"))
	if err != nil {
		return "", false, fmt.Errorf("read fontconfig template: %w", err)
	}
	fontsDir := filepath.Join(filepath.Dir(exePath), "fonts")
	if abs, absErr := filepath.Abs(fontsDir); absErr == nil {
		fontsDir = abs
	}
	content := renderFontconfig(string(raw), fontsDir)
	runtimePath, err := writeFontconfigRuntime(content)
	if err != nil {
		return "", false, err
	}
	return runtimePath, true, nil
}

// addFontconfigEnv adds FONTCONFIG_FILE for Linux hosts when the bundle
// template exists and the caller has not already supplied a value. Python
// raises FileNotFoundError when fonts.conf is missing (utils.py:200-204);
// this port treats a missing template as a best-effort no-op so minimal
// bundles and launches without a resolved binary still work.
func addFontconfigEnv(env map[string]string, explicitExe, targetOS string) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	if env["FONTCONFIG_FILE"] != "" {
		return nil
	}
	exePath := explicitExe
	if exePath == "" {
		resolved, err := findBrowserExecutable("")
		if err != nil {
			return nil
		}
		exePath = resolved
	}
	runtimePath, ok, err := browserFontconfigFile(exePath, targetOS)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	env["FONTCONFIG_FILE"] = runtimePath
	return nil
}

// targetOSFromConfigEnv derives the target OS from caller-supplied
// CAMOU_CONFIG_<n> chunks, falling back to the host OS like GetTargetOS.
func targetOSFromConfigEnv(env map[string]string) string {
	var raw strings.Builder
	for i := 1; ; i++ {
		chunk, ok := env[fmt.Sprintf("CAMOU_CONFIG_%d", i)]
		if !ok {
			break
		}
		raw.WriteString(chunk)
	}
	if raw.Len() > 0 {
		var cfg fingerprint.Config
		if err := json.Unmarshal([]byte(raw.String()), &cfg); err == nil {
			return fingerprint.GetTargetOS(cfg)
		}
	}
	return fingerprint.GetTargetOS(nil)
}
