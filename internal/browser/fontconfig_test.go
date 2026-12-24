package browser

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/uexeduck/camodisc/internal/fingerprint"
)

const fontconfigFixture = `<?xml version="1.0"?>
<fontconfig>
	<dir prefix="cwd">fonts</dir>
</fontconfig>
`

func writeFontconfigFixture(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir template dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fonts.conf"), []byte(fontconfigFixture), 0o644); err != nil {
		t.Fatalf("write fonts.conf: %v", err)
	}
}

func TestFontconfigPatchesTemplateAndWritesHashCopy(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("FONTCONFIG_FILE is generated on Linux only")
	}
	tmp := t.TempDir()
	cacheHome := filepath.Join(tmp, "cache")
	t.Setenv("XDG_CACHE_HOME", cacheHome)

	exeDir := filepath.Join(tmp, "bundle")
	writeFontconfigFixture(t, filepath.Join(exeDir, "fontconfig", "linux"))
	exePath := filepath.Join(exeDir, "camoucat-bin")

	runtimePath, ok, err := browserFontconfigFile(exePath, "lin")
	if err != nil {
		t.Fatalf("browserFontconfigFile: %v", err)
	}
	if !ok {
		t.Fatalf("browserFontconfigFile did not find template")
	}

	fontsDir := filepath.Join(exeDir, "fonts")
	expectedContent := strings.ReplaceAll(fontconfigFixture, cwdFontsDirLine, "<dir>"+fontsDir+"</dir>")
	sum := sha256.Sum256([]byte(expectedContent))
	wantPath := filepath.Join(cacheHome, "camoufox", "fontconfig", "fonts-"+hex.EncodeToString(sum[:])[:12]+".conf")
	if runtimePath != wantPath {
		t.Fatalf("runtime path = %q, want %q", runtimePath, wantPath)
	}
	got, err := os.ReadFile(runtimePath)
	if err != nil {
		t.Fatalf("read runtime conf: %v", err)
	}
	if string(got) != expectedContent {
		t.Fatalf("runtime content = %q, want %q", string(got), expectedContent)
	}
	if strings.Contains(string(got), cwdFontsDirLine) {
		t.Fatalf("runtime conf still contains cwd fonts entry")
	}
}

func TestFontconfigTemplateSearchOrder(t *testing.T) {
	tmp := t.TempDir()
	exePath := filepath.Join(tmp, "bundle", "camoucat-bin")
	legacyDir := filepath.Join(tmp, "bundle", "fontconfigs", "linux")
	writeFontconfigFixture(t, legacyDir)

	if got, ok := findFontconfigTemplate(exePath, "lin"); !ok || got != legacyDir {
		t.Fatalf("legacy lookup = %q, %v; want %q, true", got, ok, legacyDir)
	}

	modernDir := filepath.Join(tmp, "bundle", "fontconfig", "linux")
	writeFontconfigFixture(t, modernDir)
	if got, ok := findFontconfigTemplate(exePath, "lin"); !ok || got != modernDir {
		t.Fatalf("modern lookup = %q, %v; want %q, true", got, ok, modernDir)
	}
}

func TestFontconfigMissingTemplateNoOp(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("FONTCONFIG_FILE is generated on Linux only")
	}
	tmp := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "cache"))
	t.Setenv("FONTCONFIG_FILE", "")

	exePath := filepath.Join(tmp, "bundle", "camoucat-bin")
	runtimePath, ok, err := browserFontconfigFile(exePath, "lin")
	if err != nil {
		t.Fatalf("browserFontconfigFile: %v", err)
	}
	if ok || runtimePath != "" {
		t.Fatalf("missing template returned %q, %v; want no-op", runtimePath, ok)
	}

	env, _, err := buildBrowserEnv(nil, LaunchOptions{
		ExecutablePath: exePath,
		Fingerprint: &fingerprint.GenerateOptions{
			OS:        []string{"linux"},
			FFVersion: "150",
			RandSeed:  1,
		},
	})
	if err != nil {
		t.Fatalf("buildBrowserEnv: %v", err)
	}
	if got := env["FONTCONFIG_FILE"]; got != "" {
		t.Fatalf("FONTCONFIG_FILE = %q, want empty on missing template", got)
	}
}

func TestBuildBrowserEnvAddsFontconfigFile(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("FONTCONFIG_FILE is generated on Linux only")
	}
	tmp := t.TempDir()
	cacheHome := filepath.Join(tmp, "cache")
	t.Setenv("XDG_CACHE_HOME", cacheHome)
	t.Setenv("FONTCONFIG_FILE", "")

	exeDir := filepath.Join(tmp, "bundle")
	writeFontconfigFixture(t, filepath.Join(exeDir, "fontconfig", "linux"))
	exePath := filepath.Join(exeDir, "camoucat-bin")

	env, _, err := buildBrowserEnv(nil, LaunchOptions{
		ExecutablePath: exePath,
		Fingerprint: &fingerprint.GenerateOptions{
			OS:        []string{"linux"},
			FFVersion: "150",
			RandSeed:  1,
		},
	})
	if err != nil {
		t.Fatalf("buildBrowserEnv: %v", err)
	}
	if env["CAMOU_CONFIG_1"] == "" {
		t.Fatalf("generated config missing CAMOU_CONFIG_1")
	}

	fontsDir := filepath.Join(exeDir, "fonts")
	expectedContent := strings.ReplaceAll(fontconfigFixture, cwdFontsDirLine, "<dir>"+fontsDir+"</dir>")
	sum := sha256.Sum256([]byte(expectedContent))
	wantPath := filepath.Join(cacheHome, "camoufox", "fontconfig", "fonts-"+hex.EncodeToString(sum[:])[:12]+".conf")
	if got := env["FONTCONFIG_FILE"]; got != wantPath {
		t.Fatalf("FONTCONFIG_FILE = %q, want %q", got, wantPath)
	}
	got, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("read runtime conf: %v", err)
	}
	if string(got) != expectedContent {
		t.Fatalf("runtime content = %q, want %q", string(got), expectedContent)
	}
}
