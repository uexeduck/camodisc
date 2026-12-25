package browser

import (
	"os"
	"path/filepath"
	"testing"
)

func TestChunkRanges(t *testing.T) {
	cases := []struct {
		name       string
		total      int64
		parts      int64
		wantRanges int
		wantFirst  byteRange
		wantLast   byteRange
	}{
		{"zero total", 0, 64, 0, byteRange{}, byteRange{}},
		{"negative total", -5, 4, 0, byteRange{}, byteRange{}},
		{"zero parts", 10, 0, 0, byteRange{}, byteRange{}},
		{"negative parts", 10, -1, 0, byteRange{}, byteRange{}},
		{"exact division", 10, 2, 2, byteRange{0, 4}, byteRange{5, 9}},
		{"uneven", 10, 3, 3, byteRange{0, 3}, byteRange{7, 9}},
		{"more parts than bytes", 3, 5, 3, byteRange{0, 0}, byteRange{2, 2}},
		{"single part", 7, 1, 1, byteRange{0, 6}, byteRange{0, 6}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := chunkRanges(tc.total, tc.parts)
			if len(got) != tc.wantRanges {
				t.Fatalf("len(chunkRanges(%d,%d)) = %d (%v), want %d", tc.total, tc.parts, len(got), got, tc.wantRanges)
			}
			if tc.wantRanges == 0 {
				return
			}
			if got[0] != tc.wantFirst || got[len(got)-1] != tc.wantLast {
				t.Fatalf("ranges = %v, want first %v last %v", got, tc.wantFirst, tc.wantLast)
			}
			var expectStart int64
			for i, br := range got {
				if br.Start != expectStart {
					t.Fatalf("range %d starts at %d, want %d", i, br.Start, expectStart)
				}
				if br.End < br.Start {
					t.Fatalf("range %d ends before start: %v", i, br)
				}
				expectStart = br.End + 1
			}
			if expectStart != tc.total {
				t.Fatalf("ranges cover %d bytes, want %d", expectStart, tc.total)
			}
		})
	}
}

func writeExecutable(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func isolateFinderEnv(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("CAMOUFOX_EXECUTABLE_PATH", "")
	t.Setenv("CAMOUFOX_BIN", "")
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "xdg"))
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("PATH", filepath.Join(root, "empty-path"))
	return root
}

func TestFindBrowserBinaryPrecedence(t *testing.T) {
	t.Run("env executable path wins", func(t *testing.T) {
		root := isolateFinderEnv(t)
		exe := filepath.Join(root, "explicit", "camoucat-bin")
		writeExecutable(t, exe)
		t.Setenv("CAMOUFOX_EXECUTABLE_PATH", exe)
		xdg := filepath.Join(root, "xdg", "camodisc-bin", "camoucat-bin")
		writeExecutable(t, xdg)
		p, src, err := FindBrowserBinaryInfo()
		if err != nil || p != exe || src != "CAMOUFOX_EXECUTABLE_PATH" {
			t.Fatalf("got (%q, %q, %v), want (%q, CAMOUFOX_EXECUTABLE_PATH, nil)", p, src, err, exe)
		}
	})

	t.Run("env CAMOUFOX_BIN", func(t *testing.T) {
		root := isolateFinderEnv(t)
		exe := filepath.Join(root, "legacy", "camoucat-bin")
		writeExecutable(t, exe)
		t.Setenv("CAMOUFOX_BIN", exe)
		p, src, err := FindBrowserBinaryInfo()
		if err != nil || p != exe || src != "CAMOUFOX_BIN" {
			t.Fatalf("got (%q, %q, %v)", p, src, err)
		}
	})

	t.Run("invalid env path errors", func(t *testing.T) {
		root := isolateFinderEnv(t)
		t.Setenv("CAMOUFOX_EXECUTABLE_PATH", filepath.Join(root, "missing-bin"))
		_, _, err := FindBrowserBinaryInfo()
		if err == nil || !contains(err.Error(), "CAMOUFOX_EXECUTABLE_PATH=") {
			t.Fatalf("err = %v, want CAMOUFOX_EXECUTABLE_PATH error", err)
		}
	})

	t.Run("XDG camodisc-bin", func(t *testing.T) {
		root := isolateFinderEnv(t)
		exe := filepath.Join(root, "xdg", "camodisc-bin", "camoucat-bin")
		writeExecutable(t, exe)
		p, _, err := FindBrowserBinaryInfo()
		if err != nil || p != exe {
			t.Fatalf("got (%q, %v), want %q", p, err, exe)
		}
	})

	t.Run("legacy camoufox-bin under HOME", func(t *testing.T) {
		root := isolateFinderEnv(t)
		exe := filepath.Join(root, "home", ".local", "share", "camoufox-bin", "camoucat-bin")
		writeExecutable(t, exe)
		p, _, err := FindBrowserBinaryInfo()
		if err != nil || p != exe {
			t.Fatalf("got (%q, %v), want %q", p, err, exe)
		}
	})

	t.Run("PATH camoucat", func(t *testing.T) {
		root := isolateFinderEnv(t)
		binDir := filepath.Join(root, "bin")
		exe := filepath.Join(binDir, "camoucat")
		writeExecutable(t, exe)
		t.Setenv("PATH", binDir)
		p, src, err := FindBrowserBinaryInfo()
		if err != nil || p != exe || src != "PATH:camoucat" {
			t.Fatalf("got (%q, %q, %v), want (%q, PATH:camoucat, nil)", p, src, err, exe)
		}
	})

	t.Run("not found", func(t *testing.T) {
		isolateFinderEnv(t)
		if _, _, err := FindBrowserBinaryInfo(); err == nil {
			t.Fatal("expected not-found error")
		}
	})
}

func TestCamoufoxAssetFor(t *testing.T) {
	cases := []struct {
		goos, goarch string
		suffix       string
		size         int64
		sha256       string
		exeRel       string
	}{
		{"linux", "amd64", "lin.x86_64", 1736927675, "182a155bdab91dde5fc09274a16dcbb252533820a60449ae6fde366893c98dcf", "camoucat-bin"},
		{"linux", "arm64", "lin.arm64", 1729406654, "a397ff29b969250beb21a427bee110a055c49739c3aca0378721229110c29a45", "camoucat-bin"},
		{"darwin", "amd64", "mac.x86_64", 1735150668, "0f811a5b8f0ea9cb6908c98aa2473f29364c0257efd1f1be4b3ca5868b3598fd", "Camoucat.app/Contents/MacOS/camoucat"},
		{"darwin", "arm64", "mac.arm64", 1727104639, "25eb47543728c30d59c1529d93f663c7bbd49c0ed0adb0ffe3238f0c76806226", "Camoucat.app/Contents/MacOS/camoucat"},
		{"windows", "amd64", "win.x86_64", 1751915848, "533377a4272998a686dc512e5f20e548b6c8841fd9614084e121b0d5d8182e2b", "camoucat.exe"},
	}
	for _, tc := range cases {
		asset, err := camoufoxAssetFor(tc.goos, tc.goarch)
		if err != nil {
			t.Errorf("%s/%s: err = %v, want asset", tc.goos, tc.goarch, err)
			continue
		}
		wantURL := "https://github.com/daijro/camoucat/releases/download/v159.0-beta.52/camoucat-159.0-beta.52-" + tc.suffix + ".zip"
		if asset.URL != wantURL || asset.Size != tc.size || asset.SHA256 != tc.sha256 || asset.ExeRel != tc.exeRel {
			t.Errorf("%s/%s: asset = %+v, want URL %q size %d sha256 %s exe %q", tc.goos, tc.goarch, asset, wantURL, tc.size, tc.sha256, tc.exeRel)
		}
	}
	for _, bad := range [][2]string{{"windows", "arm64"}, {"linux", "386"}, {"android", "arm64"}} {
		if _, err := camoufoxAssetFor(bad[0], bad[1]); err == nil {
			t.Errorf("%s/%s: expected unsupported-platform error, got nil", bad[0], bad[1])
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
