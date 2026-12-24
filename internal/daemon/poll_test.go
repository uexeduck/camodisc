package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/messaging"
)

func TestPollPinEndpointsRequireAuth(t *testing.T) {
	srv, ts := newTestServer(t, &fakeOps{})
	_ = srv
	for _, path := range []string{
		"/poll", "/poll/vote", "/poll/results", "/poll/voters", "/pin", "/pins",
	} {
		resp, out := doJSON(t, ts, http.MethodPost, path, "", map[string]any{})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s unauth status = %d, want 401", path, resp.StatusCode)
		}
		if msg, _ := out["error"].(string); msg == "" {
			t.Errorf("%s unauth body = %v, want error", path, out)
		}
	}
}

func TestPollEndpointsWithFakeOps(t *testing.T) {
	ops := &fakeOps{}
	srv, ts := newTestServer(t, ops)
	token := srv.Token()
	url := "https://discord.com/channels/1/2"

	// Poll create.
	resp, out := doJSON(t, ts, http.MethodPost, "/poll", token, map[string]any{
		"url":      url,
		"content":  "pick one",
		"question": "Q?",
		"answers": []map[string]any{
			{"text": "Red", "emoji": "🔴"},
			{"text": "Blue"},
		},
		"durationHours":    1,
		"allowMultiselect": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("poll status = %d, body %v", resp.StatusCode, out)
	}
	msg, _ := out["message"].(map[string]any)
	if msg == nil || msg["id"] != "777" || msg["content"] != "pick one" {
		t.Fatalf("poll message = %v", out["message"])
	}
	poll, _ := msg["poll"].(map[string]any)
	if poll == nil || poll["question"].(map[string]any)["text"] != "Q?" || poll["allow_multiselect"] != true {
		t.Fatalf("poll = %v", msg["poll"])
	}
	if ops.createdSpec.Question != "Q?" || ops.createdSpec.Content != "pick one" ||
		ops.createdSpec.DurationHours != 1 || !ops.createdSpec.AllowMultiselect ||
		len(ops.createdSpec.Answers) != 2 ||
		ops.createdSpec.Answers[0].Text != "Red" || ops.createdSpec.Answers[0].Emoji != "🔴" ||
		ops.createdSpec.Answers[1].Text != "Blue" || ops.createdSpec.Answers[1].Emoji != "" {
		t.Fatalf("createdSpec = %+v", ops.createdSpec)
	}

	// Vote.
	resp, out = doJSON(t, ts, http.MethodPost, "/poll/vote", token, map[string]any{
		"url":       url,
		"messageId": "777",
		"answerIds": []int{1, 2},
	})
	if resp.StatusCode != http.StatusOK || out["ok"] != true {
		t.Fatalf("vote status = %d body %v", resp.StatusCode, out)
	}
	if ops.voteCalls != 1 || ops.voteMessage != "777" || len(ops.voteAnswers) != 2 ||
		ops.voteAnswers[0] != 1 || ops.voteAnswers[1] != 2 {
		t.Fatalf("vote capture calls=%d msg=%q answers=%v", ops.voteCalls, ops.voteMessage, ops.voteAnswers)
	}

	// Results.
	resp, out = doJSON(t, ts, http.MethodPost, "/poll/results", token, map[string]any{
		"url":       url,
		"messageId": "777",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("results status = %d body %v", resp.StatusCode, out)
	}
	pollObj, _ := out["poll"].(map[string]any)
	if pollObj == nil {
		t.Fatalf("results missing poll: %v", out)
	}
	results, _ := pollObj["results"].(map[string]any)
	counts, _ := results["answer_counts"].([]any)
	if len(counts) != 1 || counts[0].(map[string]any)["count"] != float64(2) ||
		counts[0].(map[string]any)["me_voted"] != true {
		t.Fatalf("results = %v", results)
	}

	// Voters.
	resp, out = doJSON(t, ts, http.MethodPost, "/poll/voters", token, map[string]any{
		"url":       url,
		"messageId": "777",
		"answerId":  1,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("voters status = %d body %v", resp.StatusCode, out)
	}
	users, _ := out["users"].([]any)
	if len(users) != 1 || users[0].(map[string]any)["username"] != "me" || ops.votersAnswer != 1 {
		t.Fatalf("users = %v answer=%d", out["users"], ops.votersAnswer)
	}

	// Pin / unpin.
	resp, out = doJSON(t, ts, http.MethodPost, "/pin", token, map[string]any{
		"url": url, "messageId": "777", "action": "pin",
	})
	if resp.StatusCode != http.StatusOK || out["ok"] != true {
		t.Fatalf("pin status = %d body %v", resp.StatusCode, out)
	}
	if ops.pinCalls != 1 || ops.pinAction != "pin" || ops.pinMessage != "777" {
		t.Fatalf("pin capture calls=%d action=%q msg=%q", ops.pinCalls, ops.pinAction, ops.pinMessage)
	}
	resp, out = doJSON(t, ts, http.MethodPost, "/pin", token, map[string]any{
		"url": url, "messageId": "777", "action": "unpin",
	})
	if resp.StatusCode != http.StatusOK || out["ok"] != true {
		t.Fatalf("unpin status = %d body %v", resp.StatusCode, out)
	}
	if ops.pinCalls != 2 || ops.pinAction != "unpin" {
		t.Fatalf("unpin capture calls=%d action=%q", ops.pinCalls, ops.pinAction)
	}

	// Pins list.
	ops.pins = []discord.Message{{ID: "555", Author: "me", Content: "pinned"}}
	resp, out = doJSON(t, ts, http.MethodPost, "/pins", token, map[string]any{"url": url})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pins status = %d body %v", resp.StatusCode, out)
	}
	pins, _ := out["pins"].([]any)
	if len(pins) != 1 || pins[0].(map[string]any)["id"] != "555" {
		t.Fatalf("pins = %v", out["pins"])
	}
}

func TestPollPinValidationErrors(t *testing.T) {
	srv, ts := newTestServer(t, &fakeOps{})
	token := srv.Token()
	url := "https://discord.com/channels/1/2"
	eleven := make([]map[string]any, 11)
	for i := range eleven {
		eleven[i] = map[string]any{"text": "A"}
	}

	cases := []struct {
		name string
		path string
		body any
	}{
		{"poll missing url", "/poll", map[string]any{"question": "Q", "answers": []map[string]any{{"text": "A"}}}},
		{"poll missing question", "/poll", map[string]any{"url": url, "answers": []map[string]any{{"text": "A"}}}},
		{"poll missing answers", "/poll", map[string]any{"url": url, "question": "Q"}},
		{"poll empty answer text", "/poll", map[string]any{"url": url, "question": "Q", "answers": []map[string]any{{"text": "  "}}}},
		{"poll too many answers", "/poll", map[string]any{"url": url, "question": "Q", "answers": eleven}},
		{"vote missing url", "/poll/vote", map[string]any{"messageId": "1", "answerIds": []int{1}}},
		{"vote missing messageId", "/poll/vote", map[string]any{"url": url, "answerIds": []int{1}}},
		{"vote missing answerIds", "/poll/vote", map[string]any{"url": url, "messageId": "1"}},
		{"vote non-positive answerId", "/poll/vote", map[string]any{"url": url, "messageId": "1", "answerIds": []int{0}}},
		{"results missing url", "/poll/results", map[string]any{"messageId": "1"}},
		{"results missing messageId", "/poll/results", map[string]any{"url": url}},
		{"voters missing url", "/poll/voters", map[string]any{"messageId": "1", "answerId": 1}},
		{"voters missing answerId", "/poll/voters", map[string]any{"url": url, "messageId": "1"}},
		{"pin missing url", "/pin", map[string]any{"messageId": "1", "action": "pin"}},
		{"pin missing messageId", "/pin", map[string]any{"url": url, "action": "pin"}},
		{"pin bad action", "/pin", map[string]any{"url": url, "messageId": "1", "action": "toggle"}},
		{"pins missing url", "/pins", map[string]any{}},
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

func TestLiveOpsPollAndPinLedgerRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	srv, err := New(Options{CredsPath: "creds.txt", AuditLogPath: path})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ops := newLiveOps(nil, srv.Ledger)
	ctx := context.Background()
	url := "https://discord.com/channels/1/2"

	if _, err := ops.CreatePoll(ctx, url, messaging.PollSpec{
		Question: "Q?", Answers: []messaging.PollAnswerSpec{{Text: "A"}},
	}); err == nil {
		t.Fatal("CreatePoll with nil session succeeded, want error")
	}
	if err := ops.VotePoll(ctx, url, "777", []int{1}); err == nil {
		t.Fatal("VotePoll with nil session succeeded, want error")
	}
	if err := ops.Pin(ctx, url, "777"); err == nil {
		t.Fatal("Pin with nil session succeeded, want error")
	}
	if err := ops.Unpin(ctx, url, "777"); err == nil {
		t.Fatal("Unpin with nil session succeeded, want error")
	}

	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer f.Close()
	var entries []AuditEntry
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e AuditEntry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatalf("ledger line invalid JSON: %v", err)
		}
		entries = append(entries, e)
	}
	if len(entries) != 4 {
		t.Fatalf("ledger entries = %d (%+v), want 4", len(entries), entries)
	}
	wantOps := []string{"poll_create", "poll_vote", "pin", "unpin"}
	for i, want := range wantOps {
		if entries[i].Op != want || entries[i].OK || entries[i].ChannelURL != url {
			t.Errorf("entry %d = %+v, want failed op %s", i, entries[i], want)
		}
	}
	if entries[1].MessageID != "777" || entries[2].MessageID != "777" || entries[3].MessageID != "777" {
		t.Errorf("ledger message ids = %q/%q/%q, want 777", entries[1].MessageID, entries[2].MessageID, entries[3].MessageID)
	}
}
