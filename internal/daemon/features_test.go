package daemon

import (
	"net/http"
	"testing"

	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/export"
)

func TestFeatureEndpointsRequireAuth(t *testing.T) {
	_, ts := newTestServer(t, &fakeOps{})
	for _, path := range []string{
		"/guilds", "/channels", "/search", "/dm",
		"/threads", "/threads/list", "/threads/join", "/attach", "/export",
	} {
		resp, out := doJSON(t, ts, http.MethodPost, path, "", map[string]any{})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s status = %d, want 401", path, resp.StatusCode)
		}
		if msg, _ := out["error"].(string); msg == "" {
			t.Errorf("%s expected {error:...}, got %v", path, out)
		}
	}
}

func TestFeatureValidationErrors(t *testing.T) {
	srv, ts := newTestServer(t, &fakeOps{})
	token := srv.Token()
	cases := []struct {
		name string
		path string
		body any
	}{
		{"guilds malformed json", "/guilds", "{"},
		{"channels missing guildId", "/channels", map[string]any{}},
		{"search missing guildId", "/search", map[string]any{"query": "probe"}},
		{"search missing query", "/search", map[string]any{"guildId": "1"}},
		{"search negative limit", "/search", map[string]any{"guildId": "1", "query": "p", "limit": -1}},
		{"dm missing userId", "/dm", map[string]any{"text": "hi"}},
		{"dm missing text", "/dm", map[string]any{"userId": "1"}},
		{"threads missing url", "/threads", map[string]any{"name": "n"}},
		{"threads missing name", "/threads", map[string]any{"url": "https://discord.com/channels/1/2"}},
		{"threads negative archive", "/threads", map[string]any{"url": "u", "name": "n", "autoArchiveMinutes": -1}},
		{"threads list missing url", "/threads/list", map[string]any{}},
		{"threads join missing threadId", "/threads/join", map[string]any{}},
		{"attach missing url", "/attach", map[string]any{"paths": []string{"a"}}},
		{"attach missing paths", "/attach", map[string]any{"url": "https://discord.com/channels/1/2"}},
		{"attach empty path", "/attach", map[string]any{"url": "u", "paths": []string{"a", "  "}}},
		{"export bad source", "/export", map[string]any{"url": "u", "format": "json", "source": "xml"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, out := doJSON(t, ts, http.MethodPost, tc.path, token, tc.body)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %v)", resp.StatusCode, out)
			}
			if msg, _ := out["error"].(string); msg == "" {
				t.Fatalf("expected {error:...}, got %v", out)
			}
		})
	}
}

func TestFeatureEndpointShapes(t *testing.T) {
	ops := &fakeOps{
		guilds:        []discord.Guild{{ID: "1111111111111111111", Name: "example-guild", Icon: "iconhash"}},
		channels:      []discord.Channel{{ID: "2222222222222222222", Name: "g9", Type: 0, ParentID: "10", NSFW: true, Topic: "probe"}},
		searchTotal:   3,
		searchMsgs:    []discord.Message{{ID: "900", Author: "alice", Content: "probe one"}},
		threads:       []discord.Thread{{ID: "th-9", Name: "camodisc probe", ParentID: "2222222222222222222", Archived: false}},
		exportContent: "# meta",
		exportMeta:    export.Meta{Count: 1},
	}
	srv, ts := newTestServer(t, ops)
	token := srv.Token()

	resp, out := doJSON(t, ts, http.MethodPost, "/guilds", token, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("guilds status = %d (%v)", resp.StatusCode, out)
	}
	guilds, _ := out["guilds"].([]any)
	if len(guilds) != 1 {
		t.Fatalf("guilds = %v", out["guilds"])
	}
	g0 := guilds[0].(map[string]any)
	if g0["id"] != "1111111111111111111" || g0["name"] != "example-guild" || g0["icon"] != "iconhash" {
		t.Fatalf("guild = %v", g0)
	}

	resp, out = doJSON(t, ts, http.MethodPost, "/channels", token, map[string]any{"guildId": "1111111111111111111"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("channels status = %d (%v)", resp.StatusCode, out)
	}
	if ops.channelGuild != "1111111111111111111" {
		t.Fatalf("channelGuild = %q", ops.channelGuild)
	}
	channels, _ := out["channels"].([]any)
	ch0, _ := channels[0].(map[string]any)
	if len(channels) != 1 || ch0["id"] != "2222222222222222222" || ch0["name"] != "g9" ||
		ch0["type"] != float64(0) || ch0["parentId"] != "10" || ch0["nsfw"] != true || ch0["topic"] != "probe" {
		t.Fatalf("channels = %v", out["channels"])
	}
	if _, has := ch0["parent_id"]; has {
		t.Fatalf("channels used parent_id instead of parentId: %v", ch0)
	}

	resp, out = doJSON(t, ts, http.MethodPost, "/search", token, map[string]any{
		"guildId": "1111111111111111111", "query": "probe", "limit": 5,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("search status = %d (%v)", resp.StatusCode, out)
	}
	if ops.searchGuild != "1111111111111111111" || ops.searchQuery != "probe" || ops.searchLimit != 5 {
		t.Fatalf("search args = %q %q %d", ops.searchGuild, ops.searchQuery, ops.searchLimit)
	}
	if out["total"] != float64(3) {
		t.Fatalf("search total = %v", out["total"])
	}
	if msgs, _ := out["messages"].([]any); len(msgs) != 1 {
		t.Fatalf("search messages = %v", out["messages"])
	}

	resp, out = doJSON(t, ts, http.MethodPost, "/dm", token, map[string]any{"userId": "4444444444444444444", "text": "hi"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dm status = %d (%v)", resp.StatusCode, out)
	}
	if ops.dmUser != "4444444444444444444" || ops.dmText != "hi" {
		t.Fatalf("dm args = %q %q", ops.dmUser, ops.dmText)
	}
	if msg, _ := out["message"].(map[string]any); msg == nil || msg["id"] != "dm-1" || msg["content"] != "hi" {
		t.Fatalf("dm message = %v", out["message"])
	}

	resp, out = doJSON(t, ts, http.MethodPost, "/threads", token, map[string]any{
		"url": "https://discord.com/channels/1/2222222222222222222", "name": "wiring", "autoArchiveMinutes": 1440,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("threads create status = %d (%v)", resp.StatusCode, out)
	}
	if ops.threadURL != "https://discord.com/channels/1/2222222222222222222" || ops.threadName != "wiring" || ops.threadArchive != 1440 {
		t.Fatalf("thread args = %q %q %d", ops.threadURL, ops.threadName, ops.threadArchive)
	}
	thread, _ := out["thread"].(map[string]any)
	if thread == nil || thread["id"] != "th-1" || out["channelId"] != "chan-1" {
		t.Fatalf("thread response = %v", out)
	}

	resp, out = doJSON(t, ts, http.MethodPost, "/threads/list", token, map[string]any{
		"url": "https://discord.com/channels/1/2222222222222222222",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("threads list status = %d (%v)", resp.StatusCode, out)
	}
	if ops.threadsURL != "https://discord.com/channels/1/2222222222222222222" {
		t.Fatalf("threadsURL = %q", ops.threadsURL)
	}
	if threads, _ := out["threads"].([]any); len(threads) != 1 {
		t.Fatalf("threads = %v", out["threads"])
	}

	resp, out = doJSON(t, ts, http.MethodPost, "/threads/join", token, map[string]any{"threadId": "th-9"})
	if resp.StatusCode != http.StatusOK || out["ok"] != true {
		t.Fatalf("threads join status = %d body = %v", resp.StatusCode, out)
	}
	if ops.joinThreadID != "th-9" {
		t.Fatalf("joinThreadID = %q", ops.joinThreadID)
	}

	resp, out = doJSON(t, ts, http.MethodPost, "/attach", token, map[string]any{
		"url": "https://discord.com/channels/1/2222222222222222222", "paths": []string{"a.txt", "b.txt"},
	})
	if resp.StatusCode != http.StatusOK || out["ok"] != true {
		t.Fatalf("attach status = %d body = %v", resp.StatusCode, out)
	}
	if ops.attachURL != "https://discord.com/channels/1/2222222222222222222" ||
		len(ops.attachPaths) != 2 || ops.attachPaths[0] != "a.txt" || ops.attachPaths[1] != "b.txt" {
		t.Fatalf("attach args = %q %v", ops.attachURL, ops.attachPaths)
	}

	resp, out = doJSON(t, ts, http.MethodPost, "/export", token, map[string]any{
		"url": "https://discord.com/channels/1/2", "format": "md",
	})
	if resp.StatusCode != http.StatusOK || ops.exportSource != "dom" {
		t.Fatalf("export default source: status=%d source=%q body=%v", resp.StatusCode, ops.exportSource, out)
	}
	resp, out = doJSON(t, ts, http.MethodPost, "/export", token, map[string]any{
		"url": "https://discord.com/channels/1/2", "format": "md", "source": "API",
	})
	if resp.StatusCode != http.StatusOK || ops.exportSource != "api" {
		t.Fatalf("export api source: status=%d source=%q body=%v", resp.StatusCode, ops.exportSource, out)
	}
}

func TestAttachUnconfirmedIsError(t *testing.T) {
	ok := false
	ops := &fakeOps{attachOK: &ok}
	srv, ts := newTestServer(t, ops)
	resp, out := doJSON(t, ts, http.MethodPost, "/attach", srv.Token(), map[string]any{
		"url": "https://discord.com/channels/1/2", "paths": []string{"a.txt"},
	})
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (body %v)", resp.StatusCode, out)
	}
}

func TestSupervisionNewEndpointsClassification(t *testing.T) {
	t.Run("guilds retryable", func(t *testing.T) {
		srv, ts, logins, _ := supervisedServer(t, nil)
		resp, out := doJSON(t, ts, http.MethodPost, "/guilds", srv.Token(), map[string]any{})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("guilds status = %d, want 200 (body %v)", resp.StatusCode, out)
		}
		if *logins != 2 {
			t.Fatalf("logins = %d, want 2", *logins)
		}
	})
	t.Run("dm mutation not retried", func(t *testing.T) {
		srv, ts, logins, _ := supervisedServer(t, nil)
		resp, out := doJSON(t, ts, http.MethodPost, "/dm", srv.Token(), map[string]any{
			"userId": "1", "text": "hi",
		})
		if resp.StatusCode != http.StatusInternalServerError || out["error"] != "session recovered; retry request" {
			t.Fatalf("dm status = %d body = %v", resp.StatusCode, out)
		}
		if *logins != 2 {
			t.Fatalf("logins = %d, want 2", *logins)
		}
	})
}
