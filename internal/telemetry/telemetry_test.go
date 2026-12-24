package telemetry

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestEndpointAggregationAndFailures(t *testing.T) {
	c := New()
	c.RecordRequest("GET", "https://discord.com/api/v9/users/@me?b=2&a=1", "xhr")
	c.RecordRequest("GET", "https://discord.com/api/v9/users/@me?token=secret-value", "fetch")
	c.RecordResponse("GET", "https://discord.com/api/v9/users/@me?b=2&a=1", 200)
	c.RecordResponse("GET", "https://discord.com/api/v9/users/@me?token=secret-value", 200)
	c.RecordRequest("GET", "https://discord.com/api/v9/channels/1/messages", "xhr")
	c.RecordFailed("GET", "https://discord.com/api/v9/channels/1/messages")

	sum := c.Summary()
	if !sum.Enabled {
		t.Fatal("summary not enabled")
	}
	if sum.Totals.Started != 3 || sum.Totals.Responses != 2 || sum.Totals.Failed != 1 || sum.Totals.Static != 0 {
		t.Fatalf("totals = %+v", sum.Totals)
	}
	if len(sum.Endpoints) != 2 {
		t.Fatalf("endpoints = %+v, want 2", sum.Endpoints)
	}
	var users, msgs *Endpoint
	for i := range sum.Endpoints {
		switch sum.Endpoints[i].Path {
		case "/api/v9/users/@me":
			users = &sum.Endpoints[i]
		case "/api/v9/channels/1/messages":
			msgs = &sum.Endpoints[i]
		}
	}
	if users == nil || msgs == nil {
		t.Fatalf("missing endpoints: %+v", sum.Endpoints)
	}
	if users.Host != "discord.com" || users.Count != 2 || users.Statuses[200] != 2 || users.QueryParams != "a,b" {
		t.Fatalf("users endpoint = %+v", users)
	}
	if msgs.Count != 1 || msgs.Failures != 1 {
		t.Fatalf("messages endpoint = %+v", msgs)
	}
	if len(sum.Failures) != 1 || sum.Failures[0].Path != "/api/v9/channels/1/messages" || sum.Failures[0].At == "" {
		t.Fatalf("failures = %+v", sum.Failures)
	}
	raw, err := json.Marshal(sum)
	if err != nil {
		t.Fatalf("marshal summary: %v", err)
	}
	if strings.Contains(string(raw), "secret-value") {
		t.Fatal("summary leaked a query value")
	}
}

func TestStaticFiltering(t *testing.T) {
	c := New()
	c.RecordRequest("GET", "https://discord.com/assets/app.js", "script")
	c.RecordRequest("GET", "https://cdn.discordapp.com/avatars/1/2.png", "image")
	c.RecordRequest("GET", "https://discord.com/cdn-cgi/trace", "fetch")
	c.RecordResponse("GET", "https://discord.com/assets/app.js", 200)
	c.RecordFailed("GET", "https://cdn.discordapp.com/avatars/1/2.png")
	sum := c.Summary()
	if sum.Totals.Started != 3 || sum.Totals.Static != 3 || sum.Totals.Responses != 1 || sum.Totals.Failed != 1 {
		t.Fatalf("totals = %+v", sum.Totals)
	}
	if len(sum.Endpoints) != 0 || len(sum.Failures) != 0 || len(sum.Posts) != 0 {
		t.Fatalf("static filtered records leaked: endpoints=%v failures=%v posts=%v", sum.Endpoints, sum.Failures, sum.Posts)
	}
}

func TestPostRecordsCapAndFiltering(t *testing.T) {
	c := New()
	for i := 0; i < 120; i++ {
		c.RecordPost("POST", "https://discord.com/api/v9/channels/1/messages?z=9&a=1", i+1)
	}
	c.RecordPost("POST", "https://example.com/api/v9/channels/1/messages", 10)
	c.RecordPost("POST", "https://discord.com/other", 10)
	sum := c.Summary()
	if len(sum.Posts) != maxPosts {
		t.Fatalf("posts len = %d, want %d", len(sum.Posts), maxPosts)
	}
	if sum.Posts[0].Bytes != 1 || sum.Posts[0].QueryParams != "a,z" || sum.Posts[0].Host != "discord.com" {
		t.Fatalf("first post = %+v", sum.Posts[0])
	}
	if sum.Posts[0].Path != "/api/v9/channels/1/messages" || sum.Totals.Started != 122 {
		t.Fatalf("unexpected post summary: first=%+v totals=%+v", sum.Posts[0], sum.Totals)
	}
	for _, ep := range sum.Endpoints {
		if ep.Host == "example.com" || ep.Path == "/other" {
			if ep.Posts != 0 {
				t.Fatalf("non-discord-api POST endpoint counted as post: %+v", ep)
			}
		}
		if ep.Host == "discord.com" && ep.Path == "/api/v9/channels/1/messages" {
			if ep.Posts != 120 || ep.Count != 120 {
				t.Fatalf("messages endpoint = %+v, want count/posts 120", ep)
			}
		}
	}
	for _, p := range sum.Posts {
		if p.Host != "discord.com" || !strings.HasPrefix(p.Path, "/api/") {
			t.Fatalf("post record outside discord.com/api: %+v", p)
		}
	}
	if c.postsTotal != 120 {
		t.Fatalf("postsTotal = %d, want 120", c.postsTotal)
	}
}

func TestEndpointRecordCap(t *testing.T) {
	c := New()
	for i := 0; i < maxEndpointRecords+5; i++ {
		c.RecordRequest("GET", fmt.Sprintf("https://discord.com/api/v9/x/%d", i), "xhr")
	}
	if len(c.endpoints) != maxEndpointRecords {
		t.Fatalf("endpoint map len = %d, want %d", len(c.endpoints), maxEndpointRecords)
	}
	sum := c.Summary()
	if len(sum.Endpoints) != maxSummaryTop {
		t.Fatalf("summary endpoints = %d, want %d", len(sum.Endpoints), maxSummaryTop)
	}
	if sum.Totals.Started != maxEndpointRecords+5 {
		t.Fatalf("Started = %d, want %d", sum.Totals.Started, maxEndpointRecords+5)
	}
	if len(c.failures) != 0 || len(c.posts) != 0 {
		t.Fatalf("unexpected lists")
	}
}

func TestPhaseAttributionAndStack(t *testing.T) {
	c := New()
	c.RecordPost("POST", "https://discord.com/api/v9/outside", 1)
	endRead := c.BeginPhase("read")
	c.RecordPost("POST", "https://discord.com/api/v9/read", 2)
	endInner := c.BeginPhase("inner")
	c.RecordPost("POST", "https://discord.com/api/v9/inner", 3)
	c.RecordResponse("GET", "https://discord.com/api/v9/inner", 204)
	endInner()
	c.RecordPost("POST", "https://discord.com/api/v9/read2", 4)
	endRead()
	endRead() // idempotent
	c.RecordPost("POST", "https://discord.com/api/v9/after", 5)

	sum := c.Summary()
	if len(sum.Posts) != 5 {
		t.Fatalf("posts = %d, want 5", len(sum.Posts))
	}
	wantPhases := []string{"", "read", "inner", "read", ""}
	for i, want := range wantPhases {
		if sum.Posts[i].Phase != want {
			t.Errorf("post[%d].Phase = %q, want %q", i, sum.Posts[i].Phase, want)
		}
	}
	if len(sum.Phases) != 2 {
		t.Fatalf("phases = %+v, want 2", sum.Phases)
	}
	if sum.Phases[0].Name != "inner" || sum.Phases[0].Posts != 1 || sum.Phases[0].Requests != 1 {
		t.Fatalf("inner phase = %+v", sum.Phases[0])
	}
	if sum.Phases[1].Name != "read" || sum.Phases[1].Posts != 3 || sum.Phases[1].Requests != 3 {
		t.Fatalf("read phase = %+v", sum.Phases[1])
	}
	if sum.Phases[1].PostsAtStart != 1 || sum.Phases[1].ReqAtStart != 1 {
		t.Fatalf("read phase start snapshot = %+v", sum.Phases[1])
	}
	if sum.Phases[0].ElapsedMs < 0 || sum.Phases[0].StartedAt == "" {
		t.Fatalf("phase timing = %+v", sum.Phases[0])
	}
}

func TestCapFailuresAndPhases(t *testing.T) {
	c := New()
	for i := 0; i < maxFailures+10; i++ {
		url := fmt.Sprintf("https://discord.com/api/v9/f/%d", i)
		c.RecordRequest("GET", url, "xhr")
		c.RecordFailed("GET", url)
	}
	for i := 0; i < maxPhases+5; i++ {
		end := c.BeginPhase(fmt.Sprintf("p%d", i))
		end()
	}
	sum := c.Summary()
	if len(sum.Failures) != maxFailures {
		t.Fatalf("failures = %d, want %d", len(sum.Failures), maxFailures)
	}
	if len(sum.Phases) != maxPhases {
		t.Fatalf("phases = %d, want %d", len(sum.Phases), maxPhases)
	}
}

func TestWebSocketCountersAndSummaryShape(t *testing.T) {
	c := New()
	c.wsSockets.Add(2)
	c.noteWebSocketFrame(true)
	c.noteWebSocketFrame(true)
	c.noteWebSocketFrame(false)
	sum := c.Summary()
	if sum.WebSocket.Connections != 2 || sum.WebSocket.FramesSent != 2 || sum.WebSocket.FramesReceived != 1 {
		t.Fatalf("websocket stats = %+v", sum.WebSocket)
	}
	if sum.Totals.WebSocketFramesSent != 2 || sum.Totals.WebSocketFramesReceived != 1 {
		t.Fatalf("totals websocket = %+v", sum.Totals)
	}
	raw, err := json.Marshal(sum)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, key := range []string{"enabled", "totals", "endpoints", "failures", "posts", "phases", "webSocket", "generatedAt"} {
		if _, ok := obj[key]; !ok {
			t.Errorf("summary missing JSON key %q: %s", key, raw)
		}
	}
	totals, _ := obj["totals"].(map[string]any)
	for _, key := range []string{"started", "responses", "failed", "static", "webSocketFramesSent", "webSocketFramesReceived"} {
		if _, ok := totals[key]; !ok {
			t.Errorf("totals missing JSON key %q", key)
		}
	}
}

func TestNilCollectorSafe(t *testing.T) {
	var c *Collector
	c.RecordRequest("GET", "https://discord.com/api/v9/x", "xhr")
	c.RecordPost("POST", "https://discord.com/api/v9/x", 1)
	c.RecordResponse("GET", "https://discord.com/api/v9/x", 200)
	c.RecordFailed("GET", "https://discord.com/api/v9/x")
	end := c.BeginPhase("x")
	end()
	_ = c.Summary()
	c.Attach(nil)
}
