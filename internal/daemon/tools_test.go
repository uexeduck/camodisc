package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func TestToolRegistryRegisterGetList(t *testing.T) {
	reg := NewToolRegistry()
	reg.Register(Tool{Name: "beta", Description: "second", Handler: func(context.Context, json.RawMessage) (any, error) { return "b", nil }})
	reg.Register(Tool{Name: "alpha", Description: "first", Handler: func(context.Context, json.RawMessage) (any, error) { return "a", nil }})
	reg.Register(Tool{Name: "alpha", Description: "first-updated", Handler: func(context.Context, json.RawMessage) (any, error) { return "a2", nil }})
	reg.Register(Tool{Name: ""})

	tool, ok := reg.Get("alpha")
	if !ok {
		t.Fatal("Get(alpha) = not found, want found")
	}
	if tool.Description != "first-updated" {
		t.Fatalf("alpha description = %q, want overwritten value", tool.Description)
	}
	res, err := tool.Handler(context.Background(), nil)
	if err != nil || res != "a2" {
		t.Fatalf("alpha handler = (%v, %v), want (a2, nil)", res, err)
	}
	if _, ok := reg.Get("missing"); ok {
		t.Fatal("Get(missing) = found, want not found")
	}

	list := reg.List()
	if len(list) != 2 {
		t.Fatalf("List len = %d, want 2", len(list))
	}
	if list[0].Name != "alpha" || list[1].Name != "beta" {
		t.Fatalf("List order = %v, want sorted alpha,beta", list)
	}
	if list[0].Description != "first-updated" || list[1].Description != "second" {
		t.Fatalf("List descriptions = %v", list)
	}
}

func TestToolRegistryConcurrentAccess(t *testing.T) {
	reg := NewToolRegistry()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			reg.Register(Tool{Name: "x", Description: "d", Handler: func(context.Context, json.RawMessage) (any, error) { return nil, nil }})
			_, _ = reg.Get("x")
			_ = reg.List()
		}()
	}
	wg.Wait()
	if _, ok := reg.Get("x"); !ok {
		t.Fatal("Get(x) missing after concurrent registration")
	}
}

func registerEchoTool(srv *Server) {
	srv.Tools.Register(Tool{
		Name:        "echo",
		Description: "echoes text input",
		Scope:       "read",
		Handler: func(_ context.Context, input json.RawMessage) (any, error) {
			var in struct {
				Text *string  `json:"text"`
				Args []string `json:"args"`
			}
			if err := json.Unmarshal(input, &in); err != nil {
				return nil, err
			}
			text := ""
			if in.Text != nil {
				text = *in.Text
			} else {
				text = strings.Join(in.Args, " ")
			}
			return map[string]any{"echo": text}, nil
		},
	})
}

func TestToolsListEndpoint(t *testing.T) {
	srv, ts := newTestServer(t, nil)
	registerEchoTool(srv)

	resp, out := doJSON(t, ts, http.MethodGet, "/tools", srv.Token(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %v)", resp.StatusCode, out)
	}
	tools, ok := out["tools"].([]any)
	if !ok || len(tools) == 0 {
		t.Fatalf("body = %v, want non-empty tools array", out)
	}
	found := false
	for _, item := range tools {
		m, _ := item.(map[string]any)
		if m["name"] == "echo" {
			found = true
			if m["description"] == "" {
				t.Errorf("echo description is empty")
			}
		}
	}
	if !found {
		t.Fatalf("tools = %v, want echo", tools)
	}
}

func TestToolInvokeEcho(t *testing.T) {
	srv, ts := newTestServer(t, nil)
	registerEchoTool(srv)

	tests := []struct {
		name     string
		body     any
		wantEcho string
	}{
		{"text shape", map[string]any{"text": "hello"}, "hello"},
		{"args shape", map[string]any{"args": []string{"hello", "there"}}, "hello there"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp, out := doJSON(t, ts, http.MethodPost, "/tools/echo", srv.Token(), tc.body)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body %v)", resp.StatusCode, out)
			}
			echo, _ := out["echo"].(string)
			if echo != tc.wantEcho {
				t.Fatalf("echo = %q, want %q", echo, tc.wantEcho)
			}
		})
	}
}

func TestToolUnknownIs404(t *testing.T) {
	srv, ts := newTestServer(t, nil)
	resp, out := doJSON(t, ts, http.MethodPost, "/tools/no-such-tool", srv.Token(), map[string]any{"args": []string{}})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
	if out["error"] != "unknown tool: no-such-tool" {
		t.Fatalf("error = %v, want unknown tool: no-such-tool", out["error"])
	}
}

func TestToolHandlerErrorIs500(t *testing.T) {
	srv, ts := newTestServer(t, nil)
	srv.Tools.Register(Tool{
		Name:        "boom",
		Description: "always fails",
		Handler: func(context.Context, json.RawMessage) (any, error) {
			return nil, errors.New("kaboom")
		},
	})
	resp, out := doJSON(t, ts, http.MethodPost, "/tools/boom", srv.Token(), map[string]any{})
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", resp.StatusCode)
	}
	if out["error"] != "kaboom" {
		t.Fatalf("error = %v, want kaboom", out["error"])
	}
}

func TestToolsAuthRequired(t *testing.T) {
	srv, ts := newTestServer(t, nil)
	registerEchoTool(srv)

	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/tools", nil},
		{http.MethodPost, "/tools/echo", map[string]any{"text": "kys"}},
	} {
		resp, out := doJSON(t, ts, tc.method, tc.path, "", tc.body)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s: status = %d, want 401", tc.method, tc.path, resp.StatusCode)
		}
		if msg, _ := out["error"].(string); msg == "" {
			t.Errorf("%s %s: expected {error:...}, got %v", tc.method, tc.path, out)
		}
	}
}

func TestNilRegistryIsEmpty(t *testing.T) {
	srv, ts := newTestServer(t, nil)
	srv.Tools = nil

	resp, out := doJSON(t, ts, http.MethodGet, "/tools", srv.Token(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /tools status = %d, want 200", resp.StatusCode)
	}
	if tools, ok := out["tools"].([]any); !ok || len(tools) != 0 {
		t.Fatalf("GET /tools body = %v, want empty tools array", out)
	}
	resp, out = doJSON(t, ts, http.MethodPost, "/tools/echo", srv.Token(), map[string]any{"text": "x"})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("POST status = %d, want 404", resp.StatusCode)
	}
	if out["error"] != "unknown tool: echo" {
		t.Fatalf("error = %v, want unknown tool: echo", out["error"])
	}
}
