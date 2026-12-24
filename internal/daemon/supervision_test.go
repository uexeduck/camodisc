package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/uexeduck/camodisc/internal/browser"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/export"
	"github.com/uexeduck/camodisc/internal/messaging"
	"github.com/uexeduck/camodisc/internal/slash"
)

// supervisedFake is an Ops backend whose liveness is controlled by the test.
// It also counts Close and Send calls so supervision tests can prove the dead
// session was closed and a mutation was never invoked.
type supervisedFake struct {
	alive      atomic.Bool
	closeCalls atomic.Int32
	readCalls  atomic.Int32
	sendCalls  atomic.Int32
}

func (f *supervisedFake) sessionAlive() bool { return f.alive.Load() }

func (f *supervisedFake) Close() { f.closeCalls.Add(1) }

func (f *supervisedFake) WhoAmI(ctx context.Context) (discord.CurrentUser, error) {
	return discord.CurrentUser{}, nil
}

func (f *supervisedFake) Read(ctx context.Context, url string, limit *int, api bool) ([]discord.Message, error) {
	f.readCalls.Add(1)
	return []discord.Message{{ID: "fresh", Content: "ok"}}, nil
}

func (f *supervisedFake) Latest(ctx context.Context, url string) (*discord.Message, error) {
	return &discord.Message{ID: "fresh"}, nil
}

func (f *supervisedFake) Send(ctx context.Context, url, text string) (*discord.Message, error) {
	f.sendCalls.Add(1)
	return &discord.Message{ID: "sent-1", Content: text}, nil
}

func (f *supervisedFake) Typing(ctx context.Context, url string) (bool, error) { return true, nil }

func (f *supervisedFake) Delete(ctx context.Context, url string, ids []string) (int, error) {
	return len(ids), nil
}

func (f *supervisedFake) React(ctx context.Context, url, messageID, emoji string) (bool, error) {
	return true, nil
}

func (f *supervisedFake) Unreact(ctx context.Context, url, messageID, emoji string) error {
	return nil
}

func (f *supervisedFake) Edit(ctx context.Context, url, messageID, text string) (*discord.Message, error) {
	return &discord.Message{ID: messageID}, nil
}

func (f *supervisedFake) Reply(ctx context.Context, url, messageID, text string) (*discord.Message, error) {
	return &discord.Message{ID: "reply-1"}, nil
}

func (f *supervisedFake) CreatePoll(ctx context.Context, url string, spec messaging.PollSpec) (*discord.Message, error) {
	return &discord.Message{ID: "poll-1"}, nil
}

func (f *supervisedFake) VotePoll(ctx context.Context, url, messageID string, answerIDs []int) error {
	return nil
}

func (f *supervisedFake) PollResults(ctx context.Context, url, messageID string) (*discord.Poll, error) {
	return &discord.Poll{}, nil
}

func (f *supervisedFake) PollVoters(ctx context.Context, url, messageID string, answerID int) ([]messaging.PollVoter, error) {
	return []messaging.PollVoter{}, nil
}

func (f *supervisedFake) Pin(ctx context.Context, url, messageID string) error   { return nil }
func (f *supervisedFake) Unpin(ctx context.Context, url, messageID string) error { return nil }
func (f *supervisedFake) ListPins(ctx context.Context, url string) ([]discord.Message, error) {
	return []discord.Message{}, nil
}

func (f *supervisedFake) Slash(ctx context.Context, url, command string, args []string) (*slash.Reply, error) {
	return &slash.Reply{Match: "interaction"}, nil
}

func (f *supervisedFake) ListGuilds(ctx context.Context) ([]discord.Guild, error) {
	return []discord.Guild{}, nil
}

func (f *supervisedFake) ListChannels(ctx context.Context, guildID string) ([]discord.Channel, error) {
	return []discord.Channel{}, nil
}

func (f *supervisedFake) SearchMessages(ctx context.Context, guildID, query string, limit int) (int, []discord.Message, error) {
	return 0, []discord.Message{}, nil
}

func (f *supervisedFake) SendDM(ctx context.Context, userID, text string) (*discord.Message, error) {
	return &discord.Message{ID: "dm-1", Content: text}, nil
}

func (f *supervisedFake) CreateGroupDM(ctx context.Context, recipientIDs []string) (string, error) {
	return "group-1", nil
}

func (f *supervisedFake) SendSticker(ctx context.Context, url string, stickerIDs []string) (*discord.Message, error) {
	return &discord.Message{ID: "sticker-1"}, nil
}

func (f *supervisedFake) SetPresence(ctx context.Context, status string) error {
	return nil
}

func (f *supervisedFake) CreateThread(ctx context.Context, url, name string, autoArchiveMinutes int) (*discord.Thread, string, error) {
	return &discord.Thread{ID: "th-1", Name: name}, "chan-1", nil
}

func (f *supervisedFake) CreateThreadFrom(ctx context.Context, url, messageID, name string) (string, error) {
	return "th-from-1", nil
}

func (f *supervisedFake) ListThreads(ctx context.Context, url string) ([]discord.Thread, error) {
	return []discord.Thread{}, nil
}

func (f *supervisedFake) JoinThread(ctx context.Context, threadID string) error { return nil }

func (f *supervisedFake) Attach(ctx context.Context, url string, paths []string) (*discord.Message, error) {
	return &discord.Message{ID: "fake-attach-id"}, nil
}

func (f *supervisedFake) Export(ctx context.Context, url, format string, limit *int, source string) (string, export.Meta, error) {
	return "content", export.Meta{}, nil
}

func (f *supervisedFake) Watch(ctx context.Context, url, source string, interval time.Duration, emit func(WatchEvent)) error {
	return nil
}

// supervisedServer wires a Server with fake loginFn/opsFactory: the first
// login produces a dead backend, the second a live one (unless loginErr2 is
// set). It returns the server and the per-session backends.
func supervisedServer(t *testing.T, loginErr2 error) (*Server, *httptest.Server, *int, *[]*supervisedFake) {
	t.Helper()
	srv, err := New(Options{CredsPath: "creds.txt", AuditLogDisabled: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var logins int
	var created []*supervisedFake
	bySession := map[*browser.Session]*supervisedFake{}
	srv.loginFn = func(opts browser.LoginOptions) (*browser.Session, error) {
		logins++
		if logins >= 2 && loginErr2 != nil {
			return nil, loginErr2
		}
		sess := &browser.Session{}
		ops := &supervisedFake{}
		// First session is dead; recovered session is alive.
		ops.alive.Store(logins >= 2)
		created = append(created, ops)
		bySession[sess] = ops
		return sess, nil
	}
	srv.opsFactory = func(sess *browser.Session) Ops {
		return bySession[sess]
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		srv.Close()
	})
	return srv, ts, &logins, &created
}

func TestSupervisionRecoversDeadSessionAndRetriesRead(t *testing.T) {
	srv, ts, logins, createdPtr := supervisedServer(t, nil)

	resp, out := doJSON(t, ts, http.MethodPost, "/read", srv.Token(), map[string]any{
		"url": "https://discord.com/channels/1/2",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("read status = %d, want 200 (body %v)", resp.StatusCode, out)
	}
	if *logins != 2 {
		t.Fatalf("loginFn calls = %d, want 2 (initial + one recovery)", *logins)
	}
	if len(*createdPtr) != 2 {
		t.Fatalf("backends created = %d, want 2", len(*createdPtr))
	}
	if got := (*createdPtr)[0].closeCalls.Load(); got != 1 {
		t.Fatalf("dead backend Close calls = %d, want 1", got)
	}
	if got := (*createdPtr)[0].readCalls.Load(); got != 0 {
		t.Fatalf("dead backend Read calls = %d, want 0", got)
	}
	if got := (*createdPtr)[1].readCalls.Load(); got != 1 {
		t.Fatalf("recovered backend Read calls = %d, want 1", got)
	}
	msgs, _ := out["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("messages = %v, want 1 from recovered session", out["messages"])
	}

	// A second read against the now-live session does not log in again.
	resp, _ = doJSON(t, ts, http.MethodPost, "/read", srv.Token(), map[string]any{
		"url": "https://discord.com/channels/1/2",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second read status = %d, want 200", resp.StatusCode)
	}
	if *logins != 2 {
		t.Fatalf("loginFn calls after second read = %d, want 2", *logins)
	}
	if got := (*createdPtr)[1].readCalls.Load(); got != 2 {
		t.Fatalf("recovered backend Read calls = %d, want 2", got)
	}
}

func TestSupervisionDoesNotRetrySendMutation(t *testing.T) {
	srv, ts, logins, createdPtr := supervisedServer(t, nil)

	resp, out := doJSON(t, ts, http.MethodPost, "/send", srv.Token(), map[string]any{
		"url":  "https://discord.com/channels/1/2",
		"text": "hello",
	})
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("send status = %d, want 500 (body %v)", resp.StatusCode, out)
	}
	if out["error"] != "session recovered; retry request" {
		t.Fatalf("error = %v, want session recovered; retry request", out["error"])
	}
	if *logins != 2 {
		t.Fatalf("loginFn calls = %d, want 2 (recovery still happens)", *logins)
	}
	if len(*createdPtr) != 2 {
		t.Fatalf("backends created = %d, want 2", len(*createdPtr))
	}
	if got := (*createdPtr)[0].sendCalls.Load(); got != 0 {
		t.Fatalf("dead backend Send calls = %d, want 0", got)
	}
	if got := (*createdPtr)[1].sendCalls.Load(); got != 0 {
		t.Fatalf("recovered backend Send calls = %d, want 0 (no auto-retry)", got)
	}

	// The caller retries explicitly; the session is now alive, so it sends once.
	resp, out = doJSON(t, ts, http.MethodPost, "/send", srv.Token(), map[string]any{
		"url":  "https://discord.com/channels/1/2",
		"text": "hello",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retried send status = %d, want 200 (body %v)", resp.StatusCode, out)
	}
	if got := (*createdPtr)[1].sendCalls.Load(); got != 1 {
		t.Fatalf("recovered backend Send calls = %d, want 1 after explicit retry", got)
	}
	if *logins != 2 {
		t.Fatalf("loginFn calls after explicit retry = %d, want 2", *logins)
	}
}

func TestSupervisionRecoveryLoginFailure(t *testing.T) {
	srv, ts, logins, createdPtr := supervisedServer(t, errTestLogin)
	resp, out := doJSON(t, ts, http.MethodPost, "/whoami", srv.Token(), nil)
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("whoami status = %d, want 500 (body %v)", resp.StatusCode, out)
	}
	if msg, _ := out["error"].(string); !strings.Contains(msg, "recover dead session") {
		t.Fatalf("error = %q, want recover dead session failure", msg)
	}
	if *logins != 2 {
		t.Fatalf("loginFn calls = %d, want 2", *logins)
	}
	if got := (*createdPtr)[0].closeCalls.Load(); got != 1 {
		t.Fatalf("dead backend Close calls = %d, want 1", got)
	}
}

var errTestLogin = testError("login refused")

type testError string

func (e testError) Error() string { return string(e) }

func TestLiveOpsSessionAliveWithoutSessionIsFalse(t *testing.T) {
	o := &liveOps{}
	if o.sessionAlive() {
		t.Fatal("liveOps with nil session reported alive")
	}
	var nilOps *liveOps
	if nilOps.sessionAlive() {
		t.Fatal("nil liveOps reported alive")
	}
}
