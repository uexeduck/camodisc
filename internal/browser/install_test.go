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

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
