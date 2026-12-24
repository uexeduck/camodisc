package daemon

import (
	"fmt"
	"net/http"
	netpprof "net/http/pprof"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// PageMemory is the per-pooled-page attribution entry in GET /debug/memory.
// Measurements come from one guarded page.Evaluate on each unlocked page; a
// locked or unreadable page reports zero measurement fields and never fails
// the endpoint.
type PageMemory struct {
	Key                   string  `json:"key"`
	URL                   string  `json:"url"`
	IdleSeconds           float64 `json:"idleSeconds"`
	DOMNodes              int     `json:"domNodes"`
	DOMHTMLBytes          int     `json:"domHTMLBytes"`
	Images                int     `json:"images"`
	ImagePixels           int64   `json:"imagePixels"`
	ResourceTransferBytes int64   `json:"resourceTransferBytes"`
	Locked                bool    `json:"locked"`
}

// MemoryStats is the JSON payload returned by GET /debug/memory. Unavailable
// platform-specific fields (for example RSS on non-Linux hosts) are zero.
// Pages is sorted by DOMHTMLBytes descending; IdleEvictable counts unlocked
// idle pages older than the pool's idle TTL.
type MemoryStats struct {
	Timestamp           string       `json:"timestamp"`
	GoHeapAllocBytes    uint64       `json:"goHeapAllocBytes"`
	GoHeapSysBytes      uint64       `json:"goHeapSysBytes"`
	GoTotalAllocBytes   uint64       `json:"goTotalAllocBytes"`
	GoGCPauseTotalNs    uint64       `json:"goGCPauseTotalNs"`
	NumGC               uint64       `json:"numGC"`
	NumGoroutine        int          `json:"numGoroutine"`
	NumCPU              int          `json:"numCPU"`
	DaemonRSSBytes      int64        `json:"daemonRSSBytes"`
	BrowserRSSBytes     int64        `json:"browserRSSBytes"`
	BrowserProcessCount int          `json:"browserProcessCount"`
	PooledPages         int          `json:"pooledPages"`
	Pages               []PageMemory `json:"pages"`
	IdleEvictable       int          `json:"idleEvictable"`
}

// MemoryStats collects a point-in-time memory snapshot of the daemon process
// and, on Linux, any camoufox/camoucat browser processes visible in /proc.
func (s *Server) MemoryStats() MemoryStats {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	st := MemoryStats{
		Timestamp:         time.Now().UTC().Format(time.RFC3339),
		GoHeapAllocBytes:  ms.HeapAlloc,
		GoHeapSysBytes:    ms.HeapSys,
		GoTotalAllocBytes: ms.TotalAlloc,
		GoGCPauseTotalNs:  ms.PauseTotalNs,
		NumGC:             uint64(ms.NumGC),
		NumGoroutine:      runtime.NumGoroutine(),
		NumCPU:            runtime.NumCPU(),
		DaemonRSSBytes:    readProcRSS(os.Getpid()),
		Pages:             []PageMemory{},
	}
	st.BrowserRSSBytes, st.BrowserProcessCount = scanBrowserProcesses()

	s.mu.Lock()
	ops := s.ops
	s.mu.Unlock()
	if p, ok := ops.(interface{ PooledPages() int }); ok {
		st.PooledPages = p.PooledPages()
	}
	if src, ok := ops.(interface {
		PageMemories() ([]PageMemory, int)
	}); ok {
		st.Pages, st.IdleEvictable = src.PageMemories()
		if st.Pages == nil {
			st.Pages = []PageMemory{}
		}
	}
	return st
}

// handleMemory serves GET /debug/memory. It never fails hard; fields that
// cannot be read from the OS are reported as zero.
func (s *Server) handleMemory(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.MemoryStats())
}

// handleNetwork serves GET /debug/network. When telemetry is disabled it
// returns {"enabled":false}; otherwise the Collector summary JSON.
func (s *Server) handleNetwork(w http.ResponseWriter, r *http.Request) {
	if s.Telemetry == nil {
		writeJSON(w, http.StatusOK, map[string]bool{"enabled": false})
		return
	}
	writeJSON(w, http.StatusOK, s.Telemetry.Summary())
}

// beginPhase starts a telemetry phase when tracing is enabled and returns its
// end function (a no-op when telemetry is nil). Handlers use
// defer s.beginPhase("read")().
func (s *Server) beginPhase(name string) func() {
	if s == nil || s.Telemetry == nil {
		return func() {}
	}
	return s.Telemetry.BeginPhase(name)
}

// readProcRSS returns VmRSS in bytes for pid from /proc/<pid>/status, or 0 on
// non-Linux hosts and for unreadable or unparseable files.
func readProcRSS(pid int) int64 {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "VmRSS:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0
		}
		kb, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || kb < 0 {
			return 0
		}
		return kb * 1024
	}
	return 0
}

// scanBrowserProcesses scans /proc for processes whose cmdline contains
// "camoufox" or "camoucat" and returns their summed VmRSS and process count.
// It is Linux-only and best-effort: scanning problems yield zeros.
func scanBrowserProcesses() (rssBytes int64, count int) {
	if runtime.GOOS != "linux" {
		return 0, 0
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, 0
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		raw, err := os.ReadFile("/proc/" + entry.Name() + "/cmdline")
		if err != nil || len(raw) == 0 {
			continue
		}
		cmd := strings.ToLower(string(raw))
		if !strings.Contains(cmd, "camoufox") && !strings.Contains(cmd, "camoucat") {
			continue
		}
		count++
		rssBytes += readProcRSS(pid)
	}
	return rssBytes, count
}

// pprofHandlers returns the direct net/http/pprof handlers used by Handler.
// They are registered explicitly on the daemon's own mux (never the default
// mux) so the existing bearer-auth wrapper covers them.
func pprofHandlers() (heap, profile http.Handler) {
	return netpprof.Handler("heap"), netpprof.Handler("profile")
}
