package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func doCheckedJSON(t *testing.T, ts *httptest.Server, method, path, token string, headers map[string]string, body any) (*http.Response, map[string]any) {
	t.Helper()
	var req *http.Request
	var err error
	if body == nil {
		req, err = http.NewRequest(method, ts.URL+path, nil)
	} else {
		data, merr := json.Marshal(body)
		if merr != nil {
			t.Fatalf("marshal body: %v", merr)
		}
		req, err = http.NewRequest(method, ts.URL+path, bytes.NewReader(data))
	}
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp, out
}

func TestWriteToolScopeEnforcement(t *testing.T) {
	srv, ts := newTestServer(t, nil)
	written := 0
	srv.Tools.Register(Tool{
		Name:        "write-thing",
		Description: "writes something",
		Scope:       "write",
		Handler: func(context.Context, json.RawMessage) (any, error) {
			written++
			return map[string]any{"written": true}, nil
		},
	})

	// No confirmation header: 403 with the exact error.
	resp, out := doCheckedJSON(t, ts, http.MethodPost, "/tools/write-thing", srv.Token(), nil, map[string]any{})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("no header status = %d, want 403 (body %v)", resp.StatusCode, out)
	}
	if out["error"] != "write-scope tool requires confirmation" {
		t.Fatalf("error = %v, want write-scope tool requires confirmation", out["error"])
	}
	if written != 0 {
		t.Fatalf("handler ran %d times without confirmation, want 0", written)
	}

	// Header value other than true still refuses.
	resp, _ = doCheckedJSON(t, ts, http.MethodPost, "/tools/write-thing", srv.Token(),
		map[string]string{"X-Camodisc-Allow-Write": "false"}, map[string]any{})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("header false status = %d, want 403", resp.StatusCode)
	}
	if written != 0 {
		t.Fatalf("handler ran %d times with false header, want 0", written)
	}

	// Confirmation header allows it.
	resp, out = doCheckedJSON(t, ts, http.MethodPost, "/tools/write-thing", srv.Token(),
		map[string]string{"X-Camodisc-Allow-Write": "true"}, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("header true status = %d, want 200 (body %v)", resp.StatusCode, out)
	}
	if out["written"] != true || written != 1 {
		t.Fatalf("written = %v calls=%d, want true/1", out["written"], written)
	}

	// Server option allows write tools without the header.
	srv2, err := New(Options{CredsPath: "creds.txt", AuditLogDisabled: true, AllowWriteTools: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv2.Tools.Register(Tool{
		Name:        "write-thing",
		Description: "writes something",
		Scope:       "write",
		Handler: func(context.Context, json.RawMessage) (any, error) {
			return map[string]any{"allowed": true}, nil
		},
	})
	ts2 := httptest.NewServer(srv2.Handler())
	t.Cleanup(func() {
		ts2.Close()
		srv2.Close()
	})
	resp, out = doCheckedJSON(t, ts2, http.MethodPost, "/tools/write-thing", srv2.Token(), nil, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("AllowWriteTools status = %d, want 200 (body %v)", resp.StatusCode, out)
	}
	if out["allowed"] != true {
		t.Fatalf("AllowWriteTools body = %v, want allowed true", out)
	}
}

func TestReadToolsUnaffectedAndScopeListed(t *testing.T) {
	srv, ts := newTestServer(t, nil)
	srv.Tools.Register(Tool{
		Name:        "default-read",
		Description: "empty scope defaults to read",
		Handler: func(context.Context, json.RawMessage) (any, error) {
			return map[string]any{"ok": true}, nil
		},
	})

	// GET /tools advertises scope, with empty treated as read.
	resp, out := doCheckedJSON(t, ts, http.MethodGet, "/tools", srv.Token(), nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /tools status = %d, want 200", resp.StatusCode)
	}
	scopes := map[string]string{}
	tools, _ := out["tools"].([]any)
	for _, item := range tools {
		m, _ := item.(map[string]any)
		name, _ := m["name"].(string)
		scope, _ := m["scope"].(string)
		scopes[name] = scope
	}
	if scopes["default-read"] != "read" {
		t.Fatalf("default-read scope = %q, want read", scopes["default-read"])
	}

	// Empty-scope tool invokes without any confirmation header.
	resp, out = doCheckedJSON(t, ts, http.MethodPost, "/tools/default-read", srv.Token(), nil, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("default-read status = %d, want 200 (body %v)", resp.StatusCode, out)
	}
}
