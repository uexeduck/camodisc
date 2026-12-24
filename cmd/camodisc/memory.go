package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// pageMemory is the CLI-side mirror of one daemon PageMemory entry.
type pageMemory struct {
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

// memoryStats is the CLI-side mirror of the daemon's GET /debug/memory JSON
// payload. It doubles as the shape printed in direct mode.
type memoryStats struct {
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
	Pages               []pageMemory `json:"pages"`
	IdleEvictable       int          `json:"idleEvictable"`
}

// runMemory prints daemon memory stats when a daemon is reachable, otherwise
// prints this process's own runtime subset with a note that no daemon is
// running.
func (a *app) runMemory(ctx context.Context) error {
	if a.daemon != nil {
		st, err := a.daemon.Memory(ctx)
		if err != nil {
			return err
		}
		fmt.Fprintln(a.out, "Memory (daemon):")
		printMemoryStats(a.out, st)
		return nil
	}
	fmt.Fprintln(a.out, "Memory (direct; daemon not running):")
	printMemoryStats(a.out, collectLocalMemoryStats())
	return nil
}

func printMemoryStats(w io.Writer, st memoryStats) {
	fmt.Fprintf(w, "  timestamp: %s\n", st.Timestamp)
	fmt.Fprintf(w, "  goHeapAllocBytes: %d\n", st.GoHeapAllocBytes)
	fmt.Fprintf(w, "  goHeapSysBytes: %d\n", st.GoHeapSysBytes)
	fmt.Fprintf(w, "  goTotalAllocBytes: %d\n", st.GoTotalAllocBytes)
	fmt.Fprintf(w, "  goGCPauseTotalNs: %d\n", st.GoGCPauseTotalNs)
	fmt.Fprintf(w, "  numGC: %d\n", st.NumGC)
	fmt.Fprintf(w, "  numGoroutine: %d\n", st.NumGoroutine)
	fmt.Fprintf(w, "  numCPU: %d\n", st.NumCPU)
	fmt.Fprintf(w, "  daemonRSSBytes: %d\n", st.DaemonRSSBytes)
	fmt.Fprintf(w, "  browserRSSBytes: %d\n", st.BrowserRSSBytes)
	fmt.Fprintf(w, "  browserProcessCount: %d\n", st.BrowserProcessCount)
	fmt.Fprintf(w, "  pooledPages: %d\n", st.PooledPages)
	fmt.Fprintf(w, "  idleEvictable: %d\n", st.IdleEvictable)
	if len(st.Pages) == 0 {
		return
	}
	pages := append([]pageMemory(nil), st.Pages...)
	sort.SliceStable(pages, func(i, j int) bool {
		if pages[i].DOMHTMLBytes != pages[j].DOMHTMLBytes {
			return pages[i].DOMHTMLBytes > pages[j].DOMHTMLBytes
		}
		return pages[i].Key < pages[j].Key
	})
	for _, p := range pages {
		fmt.Fprintf(w, "  page %s idle=%.1fs domNodes=%d domKB=%.1f imgs=%d transferKB=%.1f\n",
			p.Key, p.IdleSeconds, p.DOMNodes, float64(p.DOMHTMLBytes)/1024.0,
			p.Images, float64(p.ResourceTransferBytes)/1024.0)
	}
}

// collectLocalMemoryStats builds the direct-mode stats from runtime.MemStats
// plus this process's /proc VmRSS when available.
func collectLocalMemoryStats() memoryStats {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return memoryStats{
		Timestamp:         time.Now().UTC().Format(time.RFC3339),
		GoHeapAllocBytes:  ms.HeapAlloc,
		GoHeapSysBytes:    ms.HeapSys,
		GoTotalAllocBytes: ms.TotalAlloc,
		GoGCPauseTotalNs:  ms.PauseTotalNs,
		NumGC:             uint64(ms.NumGC),
		NumGoroutine:      runtime.NumGoroutine(),
		NumCPU:            runtime.NumCPU(),
		DaemonRSSBytes:    readSelfRSS(),
	}
}

// readSelfRSS returns this process's VmRSS in bytes from /proc/self/status,
// or 0 on non-Linux hosts and unreadable files.
func readSelfRSS() int64 {
	raw, err := os.ReadFile("/proc/self/status")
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
