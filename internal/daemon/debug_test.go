package daemon

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDebugMemoryRequiresAuth(t *testing.T) {
	srv, ts := newTestServer(t, &fakeOps{})
	resp, _ := doJSON(t, ts, http.MethodGet, "/debug/memory", "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status without token = %d, want 401", resp.StatusCode)
	}
	resp, _ = doJSON(t, ts, http.MethodGet, "/debug/memory", "wrong-token", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status with wrong token = %d, want 401", resp.StatusCode)
	}
	resp, _ = doJSON(t, ts, http.MethodGet, "/debug/memory", srv.Token(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status with token = %d, want 200", resp.StatusCode)
	}
}

func TestDebugMemoryShape(t *testing.T) {
	srv, ts := newTestServer(t, &fakeOps{})
	resp, out := doJSON(t, ts, http.MethodGet, "/debug/memory", srv.Token(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	for _, key := range []string{
		"timestamp",
		"goHeapAllocBytes",
		"goHeapSysBytes",
		"goTotalAllocBytes",
		"goGCPauseTotalNs",
		"numGC",
		"numGoroutine",
		"numCPU",
		"daemonRSSBytes",
		"browserRSSBytes",
		"browserProcessCount",
		"pooledPages",
	} {
		if _, ok := out[key]; !ok {
			t.Errorf("response missing field %q: %v", key, out)
		}
	}
	tsStr, _ := out["timestamp"].(string)
	if tsStr == "" {
		t.Fatalf("timestamp is empty: %v", out["timestamp"])
	}
	if _, err := time.Parse(time.RFC3339, tsStr); err != nil {
		t.Fatalf("timestamp %q is not RFC3339: %v", tsStr, err)
	}
	if v, _ := out["goHeapAllocBytes"].(float64); v <= 0 {
		t.Errorf("goHeapAllocBytes = %v, want > 0", out["goHeapAllocBytes"])
	}
	if v, _ := out["numGoroutine"].(float64); v <= 0 {
		t.Errorf("numGoroutine = %v, want > 0", out["numGoroutine"])
	}
	if v, _ := out["numCPU"].(float64); v <= 0 {
		t.Errorf("numCPU = %v, want > 0", out["numCPU"])
	}
	if v, ok := out["browserProcessCount"].(float64); !ok || v < 0 {
		t.Errorf("browserProcessCount = %v, want >= 0", out["browserProcessCount"])
	}
}

func TestDebugPprofHeapAuthAndBody(t *testing.T) {
	srv, ts := newTestServer(t, &fakeOps{})

	for _, path := range []string{"/debug/pprof/heap", "/debug/pprof/profile"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("GET %s without token = %d, want 401", path, resp.StatusCode)
		}
	}

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/debug/pprof/heap", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /debug/pprof/heap: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /debug/pprof/heap = %d, want 200", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read heap body: %v", err)
	}
	if len(body) == 0 {
		t.Fatal("heap profile body is empty")
	}
}

func TestDebugPprofDisabled(t *testing.T) {
	srv, err := New(Options{AuditLogDisabled: true, DisablePprof: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv.ops = &fakeOps{}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	for _, path := range []string{"/debug/pprof/heap", "/debug/pprof/profile"} {
		req, err := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		if err != nil {
			t.Fatalf("new request %s: %v", path, err)
		}
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", path, resp.StatusCode)
		}
	}

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/debug/memory", nil)
	if err != nil {
		t.Fatalf("new request /debug/memory: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /debug/memory: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /debug/memory = %d, want 200", resp.StatusCode)
	}
}
