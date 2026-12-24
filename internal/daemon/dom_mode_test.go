package daemon

import (
	"net/http"
	"testing"
)

func TestDomModePollCaptionRejected(t *testing.T) {
	ops := &fakeOps{}
	srv, ts := newTestServerOpts(t, Options{DomMode: true}, ops)
	if !srv.DomMode {
		t.Fatal("Server.DomMode = false, want true from Options")
	}
	token := srv.Token()
	url := "https://discord.com/channels/1/2"

	resp, out := doJSON(t, ts, http.MethodPost, "/poll", token, map[string]any{
		"url":      url,
		"content":  "caption text",
		"question": "Q?",
		"answers":  []map[string]any{{"text": "Red"}, {"text": "Blue"}},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("dom-mode poll with caption status = %d, want 400 (body %v)", resp.StatusCode, out)
	}
	const wantErr = "poll caption/content is not supported in dom-mode; omit content or disable dom-mode"
	if msg, _ := out["error"].(string); msg != wantErr {
		t.Fatalf("error = %q, want %q", msg, wantErr)
	}

	resp, out = doJSON(t, ts, http.MethodPost, "/poll", token, map[string]any{
		"url":      url,
		"question": "Q?",
		"answers":  []map[string]any{{"text": "Red"}, {"text": "Blue"}},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dom-mode poll without caption status = %d, body %v", resp.StatusCode, out)
	}
	if ops.createdSpec.Content != "" || ops.createdSpec.Question != "Q?" {
		t.Fatalf("createdSpec = %+v", ops.createdSpec)
	}
}

func TestThreadFromEndpoint(t *testing.T) {
	ops := &fakeOps{threadFromID: "th-from-9"}
	srv, ts := newTestServerOpts(t, Options{DomMode: true}, ops)
	token := srv.Token()
	url := "https://discord.com/channels/1/2"

	resp, out := doJSON(t, ts, http.MethodPost, "/threads/from", token, map[string]any{
		"url":       url,
		"messageId": "777",
		"name":      "probe thread",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("threads/from status = %d, body %v", resp.StatusCode, out)
	}
	if out["threadId"] != "th-from-9" {
		t.Fatalf("threads/from body = %v, want threadId th-from-9", out)
	}
	if ops.threadFromURL != url || ops.threadFromMessageID != "777" || ops.threadFromName != "probe thread" {
		t.Fatalf("threadFrom capture url=%q msg=%q name=%q", ops.threadFromURL, ops.threadFromMessageID, ops.threadFromName)
	}

	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"missing url", map[string]any{"messageId": "777", "name": "t"}},
		{"missing messageId", map[string]any{"url": url, "name": "t"}},
		{"missing name", map[string]any{"url": url, "messageId": "777"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, out := doJSON(t, ts, http.MethodPost, "/threads/from", token, tc.body)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %v)", resp.StatusCode, out)
			}
		})
	}
}
