package browser

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// zipURL is the Camoufox v159.0-beta.52 Linux x86_64 build.
	zipURL = "https://github.com/daijro/camoucat/releases/download/v159.0-beta.52/camoucat-159.0-beta.52-lin.x86_64.zip"
	// camoufoxZipSize is the exact byte length of zipURL.
	camoufoxZipSize int64 = 1736927675
	// downloadChunks is how many parallel Range requests fetch the zip.
	downloadChunks = 64
)

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode().Perm()&0o111 != 0
}

func userHomeDir() string {
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}

// DefaultInstallDir is where DownloadCamoufox installs the binary:
// $XDG_DATA_HOME/camodisc-bin, or ~/.local/share/camodisc-bin.
func DefaultInstallDir() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		return filepath.Join(xdg, "camodisc-bin")
	}
	if home := userHomeDir(); home != "" {
		return filepath.Join(home, ".local", "share", "camodisc-bin")
	}
	return ""
}

// FindBrowserBinaryInfo locates the Camoufox binary and reports which source
// selected it. Resolution order:
//  1. CAMOUFOX_EXECUTABLE_PATH, then CAMOUFOX_BIN (a set but invalid path is
//     an error rather than silently ignored);
//  2. $XDG_DATA_HOME/camodisc-bin/camoucat-bin;
//  3. ~/.local/share/camodisc-bin/camoucat-bin;
//  4. legacy ~/.local/share/camoufox-bin/camoucat-bin;
//  5. camoufox, camoucat, camoufox-bin, camoucat-bin on PATH.
func FindBrowserBinaryInfo() (path, source string, err error) {
	for _, envName := range []string{"CAMOUFOX_EXECUTABLE_PATH", "CAMOUFOX_BIN"} {
		val := strings.TrimSpace(os.Getenv(envName))
		if val == "" {
			continue
		}
		if !isExecutableFile(val) {
			return "", envName, fmt.Errorf("%s=%s is not an executable file", envName, val)
		}
		return val, envName, nil
	}

	var dirs []string
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		dirs = append(dirs, xdg)
	}
	if home := userHomeDir(); home != "" {
		dirs = append(dirs, filepath.Join(home, ".local", "share"))
	}
	seen := make(map[string]bool)
	for _, dir := range dirs {
		for _, rel := range [][]string{
			{"camodisc-bin", "camoucat-bin"},
			{"camoufox-bin", "camoucat-bin"},
		} {
			candidate := filepath.Join(append([]string{dir}, rel...)...)
			if seen[candidate] {
				continue
			}
			seen[candidate] = true
			if isExecutableFile(candidate) {
				return candidate, "XDG:" + candidate, nil
			}
		}
	}

	for _, name := range []string{"camoufox", "camoucat", "camoufox-bin", "camoucat-bin"} {
		if p, lerr := exec.LookPath(name); lerr == nil {
			return p, "PATH:" + name, nil
		}
	}
	return "", "", errors.New("no camoufox/camoucat executable found (set CAMOUFOX_EXECUTABLE_PATH, CAMOUFOX_BIN, or install to " + DefaultInstallDir() + " or PATH)")
}

// FindBrowserBinary locates the browser executable using FindBrowserBinaryInfo.
func FindBrowserBinary() (string, error) {
	p, _, err := FindBrowserBinaryInfo()
	return p, err
}

// byteRange is an inclusive HTTP Range slice.
type byteRange struct {
	Start int64
	End   int64
}

// chunkRanges splits total bytes into parts contiguous inclusive ranges.
// Non-positive inputs return nil; more parts than bytes yields one-byte ranges.
func chunkRanges(total, parts int64) []byteRange {
	if total <= 0 || parts <= 0 {
		return nil
	}
	if parts > total {
		parts = total
	}
	base := total / parts
	rem := total % parts
	ranges := make([]byteRange, 0, parts)
	start := int64(0)
	for i := int64(0); i < parts; i++ {
		size := base
		if i < rem {
			size++
		}
		if size <= 0 {
			continue
		}
		ranges = append(ranges, byteRange{Start: start, End: start + size - 1})
		start += size
	}
	return ranges
}

type progressReader struct {
	r   io.Reader
	add func(int64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 && p.add != nil {
		p.add(int64(n))
	}
	return n, err
}

// DownloadCamoufox downloads the pinned Camoufox zip with parallel Range
// requests, verifies its exact size, extracts it into destDir and marks the
// camoucat-bin executable runnable. progress, when non-nil, receives fractions
// from 0 to 1.
func DownloadCamoufox(ctx context.Context, destDir string, progress func(frac float64)) error {
	if strings.TrimSpace(destDir) == "" {
		return errors.New("download camoufox: empty destination directory")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return fmt.Errorf("create install directory %s: %w", destDir, err)
	}
	tmp, err := os.CreateTemp(destDir, ".camoufox-download-*.zip")
	if err != nil {
		return fmt.Errorf("create temp zip: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Truncate(camoufoxZipSize); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("size temp zip: %w", err)
	}

	var done atomic.Int64
	var progMu sync.Mutex
	lastFrac := -1.0
	report := func(frac float64) {
		if progress == nil {
			return
		}
		if frac < 0 {
			frac = 0
		}
		if frac > 1 {
			frac = 1
		}
		progMu.Lock()
		if frac <= lastFrac {
			progMu.Unlock()
			return
		}
		lastFrac = frac
		progMu.Unlock()
		progress(frac)
	}
	report(0)

	client := &http.Client{Transport: &http.Transport{
		MaxIdleConns:        128,
		MaxIdleConnsPerHost: 128,
		MaxConnsPerHost:     128,
	}}
	ranges := chunkRanges(camoufoxZipSize, downloadChunks)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var wg sync.WaitGroup
	errCh := make(chan error, 1)
	fail := func(err error) {
		select {
		case errCh <- err:
			cancel()
		default:
		}
	}

	for _, br := range ranges {
		wg.Add(1)
		go func(br byteRange) {
			defer wg.Done()
			length := br.End - br.Start + 1
			const maxAttempts = 4
			var lastErr error
			for attempt := 0; attempt < maxAttempts; attempt++ {
				if ctx.Err() != nil {
					lastErr = ctx.Err()
					break
				}
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, zipURL, http.NoBody)
				if err != nil {
					lastErr = err
					break
				}
				req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", br.Start, br.End))
				resp, err := client.Do(req)
				if err != nil {
					lastErr = err
					time.Sleep(time.Duration(attempt+1) * 500 * time.Millisecond)
					continue
				}
				if resp.StatusCode != http.StatusPartialContent {
					_ = resp.Body.Close()
					lastErr = fmt.Errorf("chunk %d-%d: HTTP %d, want 206", br.Start, br.End, resp.StatusCode)
					time.Sleep(time.Duration(attempt+1) * 500 * time.Millisecond)
					continue
				}
				var copied int64
				ow := io.NewOffsetWriter(tmp, br.Start)
				pr := &progressReader{r: io.LimitReader(resp.Body, length), add: func(n int64) {
					copied += n
					done.Add(n)
					report(float64(done.Load()) / float64(camoufoxZipSize))
				}}
				n, cerr := io.Copy(ow, pr)
				closeErr := resp.Body.Close()
				if cerr == nil {
					cerr = closeErr
				}
				if cerr == nil && n != length {
					cerr = fmt.Errorf("short chunk: got %d bytes, want %d", n, length)
				}
				if cerr == nil {
					return
				}
				done.Add(-copied)
				lastErr = cerr
				time.Sleep(time.Duration(attempt+1) * 500 * time.Millisecond)
			}
			fail(fmt.Errorf("download chunk %d-%d failed: %w", br.Start, br.End, lastErr))
		}(br)
	}

	waitDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
	case <-ctx.Done():
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync zip: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close zip: %w", err)
	}
	select {
	case err := <-errCh:
		return err
	default:
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Stat(tmpPath)
	if err != nil {
		return fmt.Errorf("stat downloaded zip: %w", err)
	}
	if info.Size() != camoufoxZipSize {
		return fmt.Errorf("downloaded zip size = %d, want %d", info.Size(), camoufoxZipSize)
	}
	if err := extractZip(tmpPath, destDir); err != nil {
		return fmt.Errorf("extract camoufox zip: %w", err)
	}
	report(1)
	return nil
}

func extractZip(zipPath, destDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	// Strip a single common top-level directory if every entry shares one.
	prefix := ""
	for _, f := range zr.File {
		name := strings.TrimPrefix(strings.ReplaceAll(f.Name, "\\", "/"), "./")
		seg, _, hasSlash := strings.Cut(name, "/")
		if !hasSlash {
			prefix = ""
			break
		}
		if prefix == "" {
			prefix = seg
		} else if prefix != seg {
			prefix = ""
			break
		}
	}

	for _, f := range zr.File {
		name := strings.TrimPrefix(strings.ReplaceAll(f.Name, "\\", "/"), "./")
		if prefix != "" {
			name = strings.TrimPrefix(name, prefix+"/")
		}
		if name == "" || name == "." {
			continue
		}
		clean := filepath.Clean(filepath.FromSlash(name))
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("unsafe zip entry %q", f.Name)
		}
		target := filepath.Join(destDir, clean)
		mode := f.Mode().Perm()
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if mode == 0 {
			mode = 0o644
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, rc)
		closeErr := out.Close()
		_ = rc.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		_ = os.Chmod(target, mode)
	}

	found := false
	err = filepath.WalkDir(destDir, func(path string, d os.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.IsDir() {
			return nil
		}
		if d.Name() == "camoucat-bin" {
			if cerr := os.Chmod(path, 0o755); cerr != nil {
				return cerr
			}
			found = true
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !found {
		return errors.New("camoucat-bin not found in archive")
	}
	return nil
}
