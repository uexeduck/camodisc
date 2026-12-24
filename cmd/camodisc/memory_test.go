package main

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestMemoryActionDaemonStub(t *testing.T) {
	stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
		"/debug/memory": jsonReply(`{"timestamp":"2026-12-24T00:00:00Z","goHeapAllocBytes":1234,"goHeapSysBytes":2345,"goTotalAllocBytes":3456,"goGCPauseTotalNs":456,"numGC":7,"numGoroutine":8,"numCPU":9,"daemonRSSBytes":10000,"browserRSSBytes":20000,"browserProcessCount":2,"pooledPages":3}`),
	})
	code, out, errOut := runCLI(t, "--memory", "--state", state)
	if code != 0 || errOut != "" {
		t.Fatalf("code=%d err=%q out=%q", code, errOut, out)
	}
	for _, want := range []string{
		"Memory (daemon):",
		"timestamp: 2026-12-24T00:00:00Z",
		"goHeapAllocBytes: 1234",
		"goHeapSysBytes: 2345",
		"goTotalAllocBytes: 3456",
		"goGCPauseTotalNs: 456",
		"numGC: 7",
		"numGoroutine: 8",
		"numCPU: 9",
		"daemonRSSBytes: 10000",
		"browserRSSBytes: 20000",
		"browserProcessCount: 2",
		"pooledPages: 3",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q\nfull output:\n%s", want, out)
		}
	}
	reqs := stub.find("/debug/memory")
	if len(reqs) != 1 {
		t.Fatalf("/debug/memory calls = %d, want 1", len(reqs))
	}
	if reqs[0].Method != http.MethodGet || reqs[0].Auth != "Bearer tok" {
		t.Fatalf("request = %+v, want authenticated GET", reqs[0])
	}
}

func TestMemoryActionDirectFallback(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "camodiscd.json")
	code, out, errOut := runCLI(t, "--memory", "--state", missing)
	if code != 0 || errOut != "" {
		t.Fatalf("code=%d err=%q out=%q", code, errOut, out)
	}
	for _, want := range []string{
		"daemon not running",
		"timestamp: ",
		"goHeapAllocBytes: ",
		"numGoroutine: ",
		"numCPU: ",
		"pooledPages: 0",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q\nfull output:\n%s", want, out)
		}
	}
}

func TestMemoryActionDaemonError(t *testing.T) {
	_, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
		"/debug/memory": func(w http.ResponseWriter, r *http.Request, _ []byte) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
		},
	})
	code, out, errOut := runCLI(t, "--memory", "--state", state)
	if code != 1 || out != "" || errOut != "boom\n" {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestMemoryFlagAndRegistry(t *testing.T) {
	o, err := parseArgs([]string{"--memory"})
	if err != nil {
		t.Fatalf("parseArgs --memory: %v", err)
	}
	if !o.memory {
		t.Fatalf("memory flag not parsed: %+v", o)
	}
	cmd, ok := defaultRegistry().Resolve(o)
	if !ok || cmd.Name != "memory" {
		t.Fatalf("resolve --memory = (%q, %v), want memory", cmd.Name, ok)
	}
}
