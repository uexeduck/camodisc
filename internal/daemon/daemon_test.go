package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/uexeduck/camodisc/internal/browser"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/export"
	"github.com/uexeduck/camodisc/internal/messaging"
	"github.com/uexeduck/camodisc/internal/slash"
)

// fakeOps is the minimal test seam: it satisfies Ops without touching a page.
type fakeOps struct {
	user          discord.CurrentUser
	readMsgs      []discord.Message
	deleted       int
	exportContent string
	exportMeta    export.Meta
	slashReply    *slash.Reply
	watchFn       func(ctx context.Context, emit func(WatchEvent)) error
	deleteCalls   int
	unreactCalls  int
	unreactURL    string
	unreactMsg    string
	unreactEmoji  string

	createdSpec  messaging.PollSpec
	createdMsg   *discord.Message
	voteCalls    int
	voteMessage  string
	voteAnswers  []int
	pollObj      *discord.Poll
	voters       []messaging.PollVoter
	votersAnswer int
	pinCalls     int
	pinAction    string
	pinMessage   string
	pins         []discord.Message

	guilds              []discord.Guild
	channels            []discord.Channel
	channelGuild        string
	searchTotal         int
	searchMsgs          []discord.Message
	searchGuild         string
	searchQuery         string
	searchLimit         int
	dmUser              string
	dmText              string
	dmMsg               *discord.Message
	groupRecips         []string
	groupID             string
	stickerURL          string
	stickerIDs          []string
	stickerMsg          *discord.Message
	presence            string
	presenceCalls       int
	threadURL           string
	threadName          string
	threadArchive       int
	createdThread       *discord.Thread
	createdChanID       string
	threadFromURL       string
	threadFromMessageID string
	threadFromName      string
	threadFromID        string
	threads             []discord.Thread
	threadsURL          string
	joinThreadID        string
	attachURL           string
	attachPaths         []string
	attachOK            *bool
	exportSource        string
}

func (f *fakeOps) WhoAmI(ctx context.Context) (discord.CurrentUser, error) {
	return f.user, nil
}

func (f *fakeOps) Read(ctx context.Context, url string, limit *int, api bool) ([]discord.Message, error) {
	return f.readMsgs, nil
}

func (f *fakeOps) Latest(ctx context.Context, url string) (*discord.Message, error) {
	if len(f.readMsgs) == 0 {
		return nil, nil
	}
	m := f.readMsgs[len(f.readMsgs)-1]
	return &m, nil
}

func (f *fakeOps) Send(ctx context.Context, url, text string) (*discord.Message, error) {
	return &discord.Message{ID: "1", Content: text}, nil
}

func (f *fakeOps) Typing(ctx context.Context, url string) (bool, error) {
	return true, nil
}

func (f *fakeOps) Delete(ctx context.Context, url string, ids []string) (int, error) {
	f.deleteCalls++
	if f.deleted == 0 {
		return len(ids), nil
	}
	return f.deleted, nil
}

func (f *fakeOps) React(ctx context.Context, url, messageID, emoji string) (bool, error) {
	return true, nil
}

func (f *fakeOps) Unreact(ctx context.Context, url, messageID, emoji string) error {
	f.unreactCalls++
	f.unreactURL = url
	f.unreactMsg = messageID
	f.unreactEmoji = emoji
	return nil
}

func (f *fakeOps) Edit(ctx context.Context, url, messageID, text string) (*discord.Message, error) {
	return &discord.Message{ID: messageID, Content: text}, nil
}

func (f *fakeOps) Reply(ctx context.Context, url, messageID, text string) (*discord.Message, error) {
	return &discord.Message{ID: "2", Content: text}, nil
}

func (f *fakeOps) CreatePoll(ctx context.Context, url string, spec messaging.PollSpec) (*discord.Message, error) {
	f.createdSpec = spec
	if f.createdMsg != nil {
		return f.createdMsg, nil
	}
	answers := make([]discord.PollAnswer, 0, len(spec.Answers))
	for i, a := range spec.Answers {
		media := discord.PollMedia{Text: a.Text}
		if a.Emoji != "" {
			media.Emoji = &discord.PollEmoji{Name: a.Emoji}
		}
		answers = append(answers, discord.PollAnswer{AnswerID: i + 1, PollMedia: media})
	}
	return &discord.Message{
		ID:      "777",
		Author:  "me",
		Content: spec.Content,
		Source:  "api",
		Poll: &discord.Poll{
			Question:         discord.PollQuestion{Text: spec.Question},
			Answers:          answers,
			AllowMultiselect: spec.AllowMultiselect,
			LayoutType:       1,
		},
	}, nil
}

func (f *fakeOps) VotePoll(ctx context.Context, url, messageID string, answerIDs []int) error {
	f.voteCalls++
	f.voteMessage = messageID
	f.voteAnswers = append([]int(nil), answerIDs...)
	return nil
}

func (f *fakeOps) PollResults(ctx context.Context, url, messageID string) (*discord.Poll, error) {
	if f.pollObj != nil {
		return f.pollObj, nil
	}
	return &discord.Poll{
		Question: discord.PollQuestion{Text: "Q"},
		Answers:  []discord.PollAnswer{{AnswerID: 1, PollMedia: discord.PollMedia{Text: "A"}}},
		Results: &discord.PollResults{
			AnswerCounts: []discord.PollAnswerCount{{ID: 1, Count: 2, MeVoted: true}},
			IsFinalized:  false,
		},
	}, nil
}

func (f *fakeOps) PollVoters(ctx context.Context, url, messageID string, answerID int) ([]messaging.PollVoter, error) {
	f.votersAnswer = answerID
	if f.voters == nil {
		return []messaging.PollVoter{{ID: "9", Username: "me"}}, nil
	}
	return f.voters, nil
}

func (f *fakeOps) Pin(ctx context.Context, url, messageID string) error {
	f.pinCalls++
	f.pinAction = "pin"
	f.pinMessage = messageID
	return nil
}

func (f *fakeOps) Unpin(ctx context.Context, url, messageID string) error {
	f.pinCalls++
	f.pinAction = "unpin"
	f.pinMessage = messageID
	return nil
}

func (f *fakeOps) ListPins(ctx context.Context, url string) ([]discord.Message, error) {
	return f.pins, nil
}

func (f *fakeOps) Slash(ctx context.Context, url, command string, args []string) (*slash.Reply, error) {
	if f.slashReply == nil {
		return &slash.Reply{Match: "interaction"}, nil
	}
	return f.slashReply, nil
}

func (f *fakeOps) ListGuilds(ctx context.Context) ([]discord.Guild, error) {
	return f.guilds, nil
}

func (f *fakeOps) ListChannels(ctx context.Context, guildID string) ([]discord.Channel, error) {
	f.channelGuild = guildID
	return f.channels, nil
}

func (f *fakeOps) SearchMessages(ctx context.Context, guildID, query string, limit int) (int, []discord.Message, error) {
	f.searchGuild = guildID
	f.searchQuery = query
	f.searchLimit = limit
	return f.searchTotal, f.searchMsgs, nil
}

func (f *fakeOps) SendDM(ctx context.Context, userID, text string) (*discord.Message, error) {
	f.dmUser = userID
	f.dmText = text
	if f.dmMsg != nil {
		return f.dmMsg, nil
	}
	return &discord.Message{ID: "dm-1", Author: "me", Content: text}, nil
}

func (f *fakeOps) CreateGroupDM(ctx context.Context, recipientIDs []string) (string, error) {
	f.groupRecips = append([]string(nil), recipientIDs...)
	if f.groupID != "" {
		return f.groupID, nil
	}
	return "group-1", nil
}

func (f *fakeOps) SendSticker(ctx context.Context, url string, stickerIDs []string) (*discord.Message, error) {
	f.stickerURL = url
	f.stickerIDs = append([]string(nil), stickerIDs...)
	if f.stickerMsg != nil {
		return f.stickerMsg, nil
	}
	return &discord.Message{ID: "sticker-1", Author: "me"}, nil
}

func (f *fakeOps) SetPresence(ctx context.Context, status string) error {
	f.presence = status
	f.presenceCalls++
	return nil
}

func (f *fakeOps) CreateThread(ctx context.Context, url, name string, autoArchiveMinutes int) (*discord.Thread, string, error) {
	f.threadURL = url
	f.threadName = name
	f.threadArchive = autoArchiveMinutes
	thread := f.createdThread
	if thread == nil {
		thread = &discord.Thread{ID: "th-1", Name: name, ParentID: "chan-1"}
	}
	chanID := f.createdChanID
	if chanID == "" {
		chanID = "chan-1"
	}
	return thread, chanID, nil
}

func (f *fakeOps) CreateThreadFrom(ctx context.Context, url, messageID, name string) (string, error) {
	f.threadFromURL = url
	f.threadFromMessageID = messageID
	f.threadFromName = name
	if f.threadFromID != "" {
		return f.threadFromID, nil
	}
	return "th-from-1", nil
}

func (f *fakeOps) ListThreads(ctx context.Context, url string) ([]discord.Thread, error) {
	f.threadsURL = url
	return f.threads, nil
}

func (f *fakeOps) JoinThread(ctx context.Context, threadID string) error {
	f.joinThreadID = threadID
	return nil
}

func (f *fakeOps) Attach(ctx context.Context, url string, paths []string) (*discord.Message, error) {
	f.attachURL = url
	f.attachPaths = append([]string(nil), paths...)
	if f.attachOK != nil && !*f.attachOK {
		return nil, nil
	}
	return &discord.Message{ID: "fake-attach-id"}, nil
}

func (f *fakeOps) Export(ctx context.Context, url, format string, limit *int, source string) (string, export.Meta, error) {
	f.exportSource = source
	return f.exportContent, f.exportMeta, nil
}

func (f *fakeOps) Watch(ctx context.Context, url, source string, interval time.Duration, emit func(WatchEvent)) error {
	if f.watchFn != nil {
		return f.watchFn(ctx, emit)
	}
	return nil
}

func newTestServer(t *testing.T, ops Ops) (*Server, *httptest.Server) {
	t.Helper()
	srv, err := New(Options{CredsPath: "creds.txt"})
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

func doJSON(t *testing.T, ts *httptest.Server, method, path, token string, body any) (*http.Response, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		switch b := body.(type) {
		case string:
			reader = strings.NewReader(b)
		default:
			data, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}
			reader = bytes.NewReader(data)
		}
	}
	req, err := http.NewRequest(method, ts.URL+path, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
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

func TestHealthNeedsNoAuth(t *testing.T) {
	_, ts := newTestServer(t, nil)
	resp, out := doJSON(t, ts, http.MethodGet, "/health", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if out["ok"] != true {
		t.Fatalf("body = %v, want ok:true", out)
	}
}

func TestAuthRequired(t *testing.T) {
	srv, ts := newTestServer(t, &fakeOps{user: discord.CurrentUser{ID: "9", Username: "me"}})

	for _, tc := range []struct {
		name  string
		path  string
		token string
		want  int
	}{
		{"missing token", "/session-info", "", http.StatusUnauthorized},
		{"wrong token", "/whoami", "nope", http.StatusUnauthorized},
		{"missing token on whoami", "/whoami", "", http.StatusUnauthorized},
	} {
		resp, out := doJSON(t, ts, http.MethodPost, tc.path, tc.token, map[string]any{})
		if tc.path == "/session-info" {
			resp, out = doJSON(t, ts, http.MethodGet, tc.path, tc.token, nil)
		}
		if resp.StatusCode != tc.want {
			t.Errorf("%s: status = %d, want %d", tc.name, resp.StatusCode, tc.want)
		}
		if out["error"] == "" {
			t.Errorf("%s: expected {error:...}, got %v", tc.name, out)
		}
	}

	resp, out := doJSON(t, ts, http.MethodPost, "/whoami", srv.Token(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authorized whoami status = %d, want 200", resp.StatusCode)
	}
	if out["username"] != "me" {
		t.Fatalf("whoami body = %v, want username me", out)
	}
}

func TestValidationErrors(t *testing.T) {
	srv, ts := newTestServer(t, &fakeOps{})
	token := srv.Token()

	cases := []struct {
		name string
		path string
		body any
	}{
		{"read missing url", "/read", map[string]any{}},
		{"read negative limit", "/read", map[string]any{"url": "https://discord.com/channels/1/2", "limit": -1}},
		{"read malformed json", "/read", "{"},
		{"latest missing url", "/latest", map[string]any{}},
		{"send missing url", "/send", map[string]any{"text": "hi"}},
		{"send missing text", "/send", map[string]any{"url": "https://discord.com/channels/1/2"}},
		{"typing missing url", "/typing", map[string]any{}},
		{"delete missing ids", "/delete", map[string]any{"url": "https://discord.com/channels/1/2", "yes": true}},
		{"delete missing url", "/delete", map[string]any{"ids": []string{"1"}, "yes": true}},
		{"react missing messageId", "/react", map[string]any{"url": "u", "emoji": "x"}},
		{"react missing emoji", "/react", map[string]any{"url": "u", "messageId": "1"}},
		{"unreact missing url", "/unreact", map[string]any{"messageId": "1", "emoji": "x"}},
		{"unreact missing messageId", "/unreact", map[string]any{"url": "u", "emoji": "x"}},
		{"unreact missing emoji", "/unreact", map[string]any{"url": "u", "messageId": "1"}},
		{"edit missing text", "/edit", map[string]any{"url": "u", "messageId": "1"}},
		{"reply missing messageId", "/reply", map[string]any{"url": "u", "text": "x"}},
		{"slash missing command", "/slash", map[string]any{"url": "u"}},
		{"export missing url", "/export", map[string]any{"format": "json"}},
		{"export missing format", "/export", map[string]any{"url": "u"}},
		{"export bad format", "/export", map[string]any{"url": "u", "format": "xml"}},
		{"export negative limit", "/export", map[string]any{"url": "u", "format": "json", "limit": -2}},
		{"watch missing url", "/watch", map[string]any{}},
		{"watch bad source", "/watch", map[string]any{"url": "u", "source": "nope"}},
		{"watch negative interval", "/watch", map[string]any{"url": "u", "intervalMs": -1}},
		{"login malformed json", "/login", "{"},
		{"group dm missing recipientIds", "/dm/group", map[string]any{}},
		{"group dm one recipient", "/dm/group", map[string]any{"recipientIds": []string{"1"}}},
		{"group dm duplicate recipients", "/dm/group", map[string]any{"recipientIds": []string{"1", "1"}}},
		{"group dm non-numeric recipient", "/dm/group", map[string]any{"recipientIds": []string{"1", "abc"}}},
		{"sticker missing url", "/sticker", map[string]any{"stickerIds": []string{"1"}}},
		{"sticker missing stickerIds", "/sticker", map[string]any{"url": "u"}},
		{"sticker too many", "/sticker", map[string]any{"url": "u", "stickerIds": []string{"1", "2", "3", "4"}}},
		{"sticker non-numeric", "/sticker", map[string]any{"url": "u", "stickerIds": []string{"abc"}}},
		{"presence missing status", "/presence", map[string]any{}},
		{"presence invalid status", "/presence", map[string]any{"status": "away"}},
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

func TestDeleteWithoutYesIs409(t *testing.T) {
	ops := &fakeOps{}
	srv, ts := newTestServer(t, ops)
	resp, out := doJSON(t, ts, http.MethodPost, "/delete", srv.Token(), map[string]any{
		"url": "https://discord.com/channels/1/2",
		"ids": []string{"100", "101"},
		"yes": false,
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d, want 409", resp.StatusCode)
	}
	if msg, _ := out["error"].(string); msg == "" {
		t.Fatalf("expected {error:...}, got %v", out)
	}
	if ops.deleteCalls != 0 {
		t.Fatalf("delete op called %d times, want 0", ops.deleteCalls)
	}

	resp, out = doJSON(t, ts, http.MethodPost, "/delete", srv.Token(), map[string]any{
		"url": "https://discord.com/channels/1/2",
		"ids": []string{"100", "101"},
		"yes": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("with yes: status = %d, want 200", resp.StatusCode)
	}
	if got := out["deleted"]; got != float64(2) {
		t.Fatalf("deleted = %v, want 2", got)
	}
	if ops.deleteCalls != 1 {
		t.Fatalf("delete op called %d times, want 1", ops.deleteCalls)
	}
}

func TestGroupDMStickerPresenceEndpointAuthAndShape(t *testing.T) {
	ops := &fakeOps{groupID: "6666666666666666666"}
	srv, ts := newTestServer(t, ops)
	url := "https://discord.com/channels/1/2"

	// Auth is required on all three endpoints and never invokes the op.
	for _, path := range []string{"/dm/group", "/sticker", "/presence"} {
		resp, out := doJSON(t, ts, http.MethodPost, path, "", map[string]any{})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s auth: status = %d, want 401 (body %v)", path, resp.StatusCode, out)
		}
	}
	if len(ops.groupRecips) != 0 || ops.stickerURL != "" || ops.presenceCalls != 0 {
		t.Fatalf("unauthenticated requests invoked ops: %+v", ops)
	}

	resp, out := doJSON(t, ts, http.MethodPost, "/dm/group", srv.Token(), map[string]any{
		"recipientIds": []string{"3333333333333333333", "5555555555555555555", "3333333333333333333"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("group dm status = %d, want 200 (body %v)", resp.StatusCode, out)
	}
	if out["groupId"] != "6666666666666666666" {
		t.Fatalf("groupId = %v, want 6666666666666666666", out["groupId"])
	}
	if len(ops.groupRecips) != 2 || ops.groupRecips[0] != "3333333333333333333" || ops.groupRecips[1] != "5555555555555555555" {
		t.Fatalf("group recips = %v, want deduped pair", ops.groupRecips)
	}

	resp, out = doJSON(t, ts, http.MethodPost, "/sticker", srv.Token(), map[string]any{
		"url": url, "stickerIds": []string{"9999999999999999999"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sticker status = %d, want 200 (body %v)", resp.StatusCode, out)
	}
	msg, _ := out["message"].(map[string]any)
	if msg == nil || msg["id"] != "sticker-1" {
		t.Fatalf("sticker message = %v, want message id sticker-1", out["message"])
	}
	if ops.stickerURL != url || len(ops.stickerIDs) != 1 || ops.stickerIDs[0] != "9999999999999999999" {
		t.Fatalf("sticker args = url=%q ids=%v", ops.stickerURL, ops.stickerIDs)
	}

	resp, out = doJSON(t, ts, http.MethodPost, "/presence", srv.Token(), map[string]any{"status": "IDLE"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("presence status = %d, want 200 (body %v)", resp.StatusCode, out)
	}
	if out["ok"] != true {
		t.Fatalf("presence body = %v, want ok:true", out)
	}
	if ops.presence != "idle" || ops.presenceCalls != 1 {
		t.Fatalf("presence args = %q calls=%d, want idle/1", ops.presence, ops.presenceCalls)
	}
}

func TestUnreactEndpointAuthAndShape(t *testing.T) {
	ops := &fakeOps{}
	srv, ts := newTestServer(t, ops)
	url := "https://discord.com/channels/1/2"

	resp, out := doJSON(t, ts, http.MethodPost, "/unreact", "", map[string]any{"url": url, "messageId": "42", "emoji": "+1"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("auth missing: status = %d, want 401 (body %v)", resp.StatusCode, out)
	}
	if ops.unreactCalls != 0 {
		t.Fatalf("unauthenticated unreact called op %d times, want 0", ops.unreactCalls)
	}

	resp, out = doJSON(t, ts, http.MethodPost, "/unreact", srv.Token(), map[string]any{
		"url": url, "messageId": "42", "emoji": "🔥",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %v)", resp.StatusCode, out)
	}
	if out["ok"] != true {
		t.Fatalf("body = %v, want ok:true", out)
	}
	if ops.unreactCalls != 1 || ops.unreactURL != url || ops.unreactMsg != "42" || ops.unreactEmoji != "🔥" {
		t.Fatalf("unreact args = calls=%d url=%q msg=%q emoji=%q", ops.unreactCalls, ops.unreactURL, ops.unreactMsg, ops.unreactEmoji)
	}
}

func TestReadAndExportShapesWithFakeOps(t *testing.T) {
	ops := &fakeOps{
		readMsgs:      []discord.Message{{ID: "1", Author: "A", Content: "hello"}},
		exportContent: "# meta",
		exportMeta:    export.Meta{Count: 1},
	}
	srv, ts := newTestServer(t, ops)

	resp, out := doJSON(t, ts, http.MethodPost, "/read", srv.Token(), map[string]any{
		"url": "https://discord.com/channels/1/2",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("read status = %d, want 200", resp.StatusCode)
	}
	msgs, _ := out["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("messages = %v, want 1", out["messages"])
	}

	resp, out = doJSON(t, ts, http.MethodPost, "/export", srv.Token(), map[string]any{
		"url":    "https://discord.com/channels/1/2",
		"format": "md",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export status = %d, want 200", resp.StatusCode)
	}
	if out["content"] != "# meta" {
		t.Fatalf("content = %v, want # meta", out["content"])
	}
	if meta, _ := out["meta"].(map[string]any); meta == nil {
		t.Fatalf("expected meta object, got %v", out)
	}
}

func TestWatchStreamsSSE(t *testing.T) {
	ops := &fakeOps{
		watchFn: func(ctx context.Context, emit func(WatchEvent)) error {
			emit(WatchEvent{Type: "message", Message: discord.Message{ID: "10", Content: "new"}})
			before := discord.Message{ID: "10", Content: "old"}
			emit(WatchEvent{Type: "edit", Message: discord.Message{ID: "10", Content: "newer"}, Before: &before})
			emit(WatchEvent{Type: "error", Message: "transient"})
			return nil
		},
	}
	srv, ts := newTestServer(t, ops)
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/watch", strings.NewReader(`{"url":"https://discord.com/channels/1/2"}`))
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("watch: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}
	body, _ := io.ReadAll(resp.Body)
	text := string(body)
	for _, want := range []string{`"type":"message"`, `"type":"edit"`, `"before"`, `"type":"error"`, `"message":"transient"`} {
		if !strings.Contains(text, want) {
			t.Errorf("SSE body missing %s; body:\n%s", want, text)
		}
	}
	if !strings.Contains(text, "data: ") {
		t.Errorf("SSE body missing data: prefix; body:\n%s", text)
	}
}

func TestLoginPassesStoredOptions(t *testing.T) {
	var got browser.LoginOptions
	srv, err := New(Options{CredsPath: "old.txt"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv.loginFn = func(opts browser.LoginOptions) (*browser.Session, error) {
		got = opts
		return &browser.Session{}, nil
	}
	srv.opsFactory = func(*browser.Session) Ops { return &fakeOps{} }
	ts := httptest.NewServer(srv.Handler())
	defer func() {
		ts.Close()
		srv.Close()
	}()

	resp, out := doJSON(t, ts, http.MethodPost, "/login", srv.Token(), map[string]any{
		"credsPath": "new.txt",
		"headless":  true,
		"humanize":  true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d (%v), want 200", resp.StatusCode, out)
	}
	if got.CredsPath != "new.txt" || !got.Headless || !got.Humanize {
		t.Fatalf("login opts = %+v, want stored overrides", got)
	}
	if !got.NoWait {
		t.Fatalf("login opts NoWait = false, want true (daemon must not block on stdin)")
	}
}

func TestSessionInfo(t *testing.T) {
	dir := t.TempDir()
	sessPath := filepath.Join(dir, "missing-session.json")
	srv, err := New(Options{CredsPath: "creds.txt", SessionPath: sessPath})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	resp, out := doJSON(t, ts, http.MethodGet, "/session-info", srv.Token(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if out["exists"] != false {
		t.Fatalf("exists = %v, want false", out["exists"])
	}
	if out["path"] != sessPath {
		t.Fatalf("path = %v, want %s", out["path"], sessPath)
	}
}

func TestWriteAndRemoveState(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "camodiscd.json")
	st := State{Port: 41234, PID: 99, Token: "abc123"}
	if err := WriteState(path, st); err != nil {
		t.Fatalf("WriteState: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat state: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("state mode = %o, want 600", perm)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	var got State
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	if got != st {
		t.Fatalf("state = %+v, want %+v", got, st)
	}
	RemoveState(path)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("state still exists after RemoveState: %v", err)
	}
}
