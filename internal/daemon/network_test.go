package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uexeduck/camodisc/internal/discord"
)

func newTestServerOpts(t *testing.T, opts Options, ops Ops) (*Server, *httptest.Server) {
	t.Helper()
	if opts.CredsPath == "" {
		opts.CredsPath = "creds.txt"
	}
	opts.AuditLogDisabled = true
	srv, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if ops != nil {
		srv.ops = ops
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		srv.Close()
	})
	return srv, ts
}

func TestDebugNetworkDisabledShapeAndAuth(t *testing.T) {
	srv, ts := newTestServer(t, &fakeOps{})
	if srv.Telemetry != nil {
		t.Fatal("Telemetry should be nil when TraceNetwork is false")
	}
	resp, _ := doJSON(t, ts, http.MethodGet, "/debug/network", "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status without token = %d, want 401", resp.StatusCode)
	}
	resp, out := doJSON(t, ts, http.MethodGet, "/debug/network", srv.Token(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if enabled, ok := out["enabled"].(bool); !ok || enabled {
		t.Fatalf("body = %v, want enabled:false", out)
	}
	if len(out) != 1 {
		t.Fatalf("disabled body should only carry enabled:false, got %v", out)
	}
}

func TestDebugNetworkEnabledSummary(t *testing.T) {
	srv, ts := newTestServerOpts(t, Options{TraceNetwork: true}, &fakeOps{})
	if srv.Telemetry == nil {
		t.Fatal("Telemetry is nil with TraceNetwork")
	}
	if loginOptionsFor(Options{TraceNetwork: true}, srv.Telemetry).Launch.Telemetry != srv.Telemetry {
		t.Fatal("loginOptionsFor did not plumb Telemetry into LaunchOptions")
	}
	end := srv.Telemetry.BeginPhase("seed")
	srv.Telemetry.RecordRequest("GET", "https://discord.com/api/v9/channels/1111111111111111111/messages?limit=2", "xhr")
	srv.Telemetry.RecordResponse("GET", "https://discord.com/api/v9/channels/1111111111111111111/messages?limit=2", 200)
	srv.Telemetry.RecordPost("POST", "https://discord.com/api/v9/channels/1111111111111111111/typing", 0)
	end()

	resp, out := doJSON(t, ts, http.MethodGet, "/debug/network", srv.Token(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if enabled, _ := out["enabled"].(bool); !enabled {
		t.Fatalf("enabled = %v, want true", out["enabled"])
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), "limit=2") || strings.Contains(string(raw), "token") {
		t.Fatalf("summary leaked raw query or token field: %s", raw)
	}
	endpoints, _ := out["endpoints"].([]any)
	foundMessages := false
	for _, item := range endpoints {
		ep, _ := item.(map[string]any)
		if ep["method"] == "GET" && ep["path"] == "/api/v9/channels/1111111111111111111/messages" {
			if ep["host"] != "discord.com" || ep["count"] != float64(1) {
				t.Fatalf("messages endpoint = %v", ep)
			}
			foundMessages = true
		}
	}
	if !foundMessages {
		t.Fatalf("GET messages endpoint missing: %v", endpoints)
	}
	posts, _ := out["posts"].([]any)
	if len(posts) != 1 {
		t.Fatalf("posts = %v, want 1", posts)
	}
	post, _ := posts[0].(map[string]any)
	if post["phase"] != "seed" || post["path"] != "/api/v9/channels/1111111111111111111/typing" {
		t.Fatalf("post = %v", post)
	}
	phases, _ := out["phases"].([]any)
	if len(phases) != 1 {
		t.Fatalf("phases = %v, want 1", phases)
	}
	phase, _ := phases[0].(map[string]any)
	if phase["name"] != "seed" || phase["posts"] != float64(1) || phase["requests"] != float64(2) {
		t.Fatalf("phase = %v", phase)
	}
	if _, ok := phase["elapsedMs"].(float64); !ok {
		t.Fatalf("phase elapsedMs missing: %v", phase)
	}
}

func TestDebugNetworkHandlerPhaseWrapping(t *testing.T) {
	srv, ts := newTestServerOpts(t, Options{TraceNetwork: true}, &fakeOps{
		readMsgs: []discord.Message{{ID: "1", Author: "a", Content: "hi"}},
	})
	resp, out := doJSON(t, ts, http.MethodPost, "/read", srv.Token(), map[string]any{
		"url": "https://discord.com/channels/1/2", "limit": 1,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("read status = %d: %v", resp.StatusCode, out)
	}
	sum := srv.Telemetry.Summary()
	if len(sum.Phases) != 1 || sum.Phases[0].Name != "read" {
		t.Fatalf("phases = %+v, want one read phase", sum.Phases)
	}
}
