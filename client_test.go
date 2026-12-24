package camodisc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/uexeduck/camodisc/internal/browser"
	"github.com/uexeduck/camodisc/internal/constants"
)

type fakePoolStats struct {
	mu      sync.Mutex
	created map[string]int
	closed  map[string]int
}

func (s *fakePoolStats) counts(m map[string]int, key string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return m[key]
}

func newFakePool() (*pagePool, *fakePoolStats) {
	st := &fakePoolStats{
		created: make(map[string]int),
		closed:  make(map[string]int),
	}
	factory := func(ctx context.Context, channelURL string) (*pageEntry, error) {
		key := poolKey(channelURL)
		st.mu.Lock()
		st.created[key]++
		st.mu.Unlock()
		return &pageEntry{
			closeFn: func() error {
				st.mu.Lock()
				st.closed[key]++
				st.mu.Unlock()
				return nil
			},
		}, nil
	}
	p := newPagePool(factory)
	var tick int64
	p.now = func() time.Time {
		tick++
		return time.Unix(0, tick)
	}
	return p, st
}

func TestPoolKey(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://discord.com/channels/1/222", "222"},
		{"  https://discord.com/channels/9/222  ", "222"},
		{"https://discord.com/channels/@me/333", "333"},
		{" https://discord.com/channels/@me ", "https://discord.com/channels/@me"},
		{"  plain-key  ", "plain-key"},
	}
	for _, tc := range cases {
		if got := poolKey(tc.in); got != tc.want {
			t.Errorf("poolKey(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestPoolGetOrCreateAndReuse(t *testing.T) {
	p, st := newFakePool()
	ctx := context.Background()

	urlA := "https://discord.com/channels/1/222"
	urlB := "  https://discord.com/channels/9/222  "
	e1, err := p.acquire(ctx, urlA)
	if err != nil {
		t.Fatalf("acquire urlA: %v", err)
	}
	if e1.key != "222" {
		t.Fatalf("key = %q, want 222", e1.key)
	}
	p.release(e1)

	e2, err := p.acquire(ctx, urlB)
	if err != nil {
		t.Fatalf("acquire urlB: %v", err)
	}
	if e2 != e1 {
		t.Fatalf("same channel URL variant returned a different entry")
	}
	p.release(e2)

	raw := "https://discord.com/channels/@me"
	d1, err := p.acquire(ctx, raw)
	if err != nil {
		t.Fatalf("acquire raw: %v", err)
	}
	p.release(d1)
	d2, err := p.acquire(ctx, " "+raw+" ")
	if err != nil {
		t.Fatalf("acquire raw again: %v", err)
	}
	if d2 != d1 {
		t.Fatalf("raw URL reuse returned a different entry")
	}
	p.release(d2)

	if got := st.counts(st.created, "222"); got != 1 {
		t.Fatalf("created[222] = %d, want 1", got)
	}
	if got := st.counts(st.created, raw); got != 1 {
		t.Fatalf("created[raw] = %d, want 1", got)
	}
}

func TestPoolEvictsLRUIdleAtCap(t *testing.T) {
	p, st := newFakePool()
	ctx := context.Background()

	keys := make([]string, maxPooledPages)
	entries := make(map[string]*pageEntry, maxPooledPages)
	for i := range keys {
		keys[i] = fmt.Sprintf("key-%d", i)
		e, err := p.acquire(ctx, keys[i])
		if err != nil {
			t.Fatalf("acquire %s: %v", keys[i], err)
		}
		p.release(e)
		entries[keys[i]] = e
	}

	// Touch key-0 so key-1 becomes the least recently used entry.
	e0, err := p.acquire(ctx, keys[0])
	if err != nil {
		t.Fatalf("reacquire key-0: %v", err)
	}
	p.release(e0)

	eNew, err := p.acquire(ctx, "key-new")
	if err != nil {
		t.Fatalf("acquire key-new: %v", err)
	}
	p.release(eNew)

	if got := st.counts(st.closed, keys[1]); got != 1 {
		t.Fatalf("closed[key-1] = %d, want 1 (LRU eviction)", got)
	}
	for _, key := range []string{keys[0], keys[2], keys[maxPooledPages-1]} {
		if got := st.counts(st.closed, key); got != 0 {
			t.Fatalf("closed[%s] = %d, want 0", key, got)
		}
	}
	if got := p.count(); got != maxPooledPages {
		t.Fatalf("pool count = %d, want %d", got, maxPooledPages)
	}

	// The touched entry was not recreated; the evicted one is gone.
	again, err := p.acquire(ctx, keys[0])
	if err != nil {
		t.Fatalf("acquire key-0 after eviction: %v", err)
	}
	if again != entries[keys[0]] {
		t.Fatalf("key-0 entry changed unexpectedly")
	}
	p.release(again)
	if got := st.counts(st.created, keys[0]); got != 1 {
		t.Fatalf("created[key-0] = %d, want 1", got)
	}
}

func TestPoolKeepsBusyEntryAndDoesNotEvict(t *testing.T) {
	p, st := newFakePool()
	ctx := context.Background()

	for i := 0; i < maxPooledPages; i++ {
		key := fmt.Sprintf("busy-%d", i)
		e, err := p.acquire(ctx, key)
		if err != nil {
			t.Fatalf("acquire %s: %v", key, err)
		}
		p.release(e)
	}
	// Hold busy-0 so it cannot be evicted even though it is the oldest.
	busy, err := p.acquire(ctx, "busy-0")
	if err != nil {
		t.Fatalf("acquire busy-0: %v", err)
	}
	defer p.release(busy)

	extra, err := p.acquire(ctx, "extra")
	if err != nil {
		t.Fatalf("acquire extra: %v", err)
	}
	p.release(extra)

	if got := st.counts(st.closed, "busy-0"); got != 0 {
		t.Fatalf("busy-0 was evicted while held")
	}
	if got := st.counts(st.closed, "busy-1"); got != 1 {
		t.Fatalf("closed[busy-1] = %d, want 1", got)
	}
}

func TestPoolResetClosesEntriesAndRejectsAcquire(t *testing.T) {
	p, st := newFakePool()
	ctx := context.Background()

	e, err := p.acquire(ctx, "one")
	if err != nil {
		t.Fatalf("acquire one: %v", err)
	}
	p.release(e)

	p.reset()
	p.reset() // idempotent
	if got := st.counts(st.closed, "one"); got != 1 {
		t.Fatalf("closed[one] = %d, want 1", got)
	}
	if got := p.count(); got != 0 {
		t.Fatalf("count after reset = %d, want 0", got)
	}
	if _, err := p.acquire(ctx, "two"); !errors.Is(err, errPoolClosed) {
		t.Fatalf("acquire after reset = %v, want errPoolClosed", err)
	}
}

func TestCloseIdempotentAndUseAfterClose(t *testing.T) {
	factory := func(ctx context.Context, channelURL string) (*pageEntry, error) {
		return &pageEntry{closeFn: func() error { return nil }}, nil
	}
	c := &Client{pool: newPagePool(factory)}
	if err := c.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}

	ctx := context.Background()
	channelURL := "https://discord.com/channels/1/2"
	ops := map[string]func() error{
		"RefreshToken": func() error { return c.RefreshToken(ctx) },
		"WhoAmI":       func() error { _, err := c.WhoAmI(ctx); return err },
		"Read":         func() error { _, err := c.Read(ctx, channelURL, 1); return err },
		"ReadAPI":      func() error { _, err := c.ReadAPI(ctx, channelURL, 1); return err },
		"Send":         func() error { _, err := c.Send(ctx, channelURL, "hi"); return err },
		"SendDM":       func() error { _, err := c.SendDM(ctx, "42", "hi"); return err },
		"CreateGroupDM": func() error {
			_, err := c.CreateGroupDM(ctx, []string{"42", "43"})
			return err
		},
		"SendSticker": func() error { _, err := c.SendSticker(ctx, channelURL, []string{"1"}); return err },
		"React":       func() error { return c.React(ctx, channelURL, "3", "x") },
		"Unreact":     func() error { return c.Unreact(ctx, channelURL, "3", "x") },
		"Edit":        func() error { _, err := c.Edit(ctx, channelURL, "3", "x"); return err },
		"Reply":       func() error { _, err := c.Reply(ctx, channelURL, "3", "x"); return err },
		"Delete":      func() error { return c.Delete(ctx, channelURL, "3") },
		"CreatePoll":  func() error { _, err := c.CreatePoll(ctx, channelURL, PollSpec{}); return err },
		"VotePoll":    func() error { return c.VotePoll(ctx, channelURL, "3", []int{1}) },
		"PollResults": func() error { _, err := c.PollResults(ctx, channelURL, "3"); return err },
		"Pin":         func() error { return c.Pin(ctx, channelURL, "3") },
		"Unpin":       func() error { return c.Unpin(ctx, channelURL, "3") },
		"ListPins":    func() error { _, err := c.ListPins(ctx, channelURL); return err },
		"SetPresence": func() error { return c.SetPresence(ctx, "idle") },
		"Search":      func() error { _, _, err := c.Search(ctx, "1", "q", 1); return err },
		"Guilds":      func() error { _, err := c.Guilds(ctx); return err },
		"Channels":    func() error { _, err := c.Channels(ctx, "1"); return err },
		"CreateThread": func() error {
			_, err := c.CreateThread(ctx, channelURL, "t")
			return err
		},
		"Watch":  func() error { return c.Watch(ctx, channelURL, WatchHandlers{}) },
		"Export": func() error { _, err := c.Export(ctx, channelURL, "md", 1); return err },
	}
	for name, call := range ops {
		err := call()
		if err == nil {
			t.Errorf("%s after Close returned nil error", name)
			continue
		}
		msg := err.Error()
		if !strings.Contains(msg, "client closed") {
			t.Errorf("%s error = %q, want mention of client closed", name, msg)
		}
		if !strings.HasPrefix(msg, "camodisc."+name+": ") {
			t.Errorf("%s error = %q, want camodisc.%s prefix", name, msg, name)
		}
	}
}

func TestUnopenedClientErrorsAreWrapped(t *testing.T) {
	c := &Client{pool: newPagePool(nil)}
	_, err := c.Read(context.Background(), "https://discord.com/channels/1/2", 1)
	if err == nil {
		t.Fatal("Read on unopened client returned nil error")
	}
	if !strings.HasPrefix(err.Error(), "camodisc.Read: ") {
		t.Fatalf("error = %q, want camodisc.Read prefix", err.Error())
	}
	if !strings.Contains(err.Error(), "no browser session") {
		t.Fatalf("error = %q, want no browser session", err.Error())
	}
}

func TestResolveOptionsDefaults(t *testing.T) {
	r := resolveOptions(Options{})
	if r.sessionPath != browser.DefaultSessionPath() {
		t.Errorf("sessionPath = %q, want %q", r.sessionPath, browser.DefaultSessionPath())
	}
	if r.credsPath != browser.DefaultCredsPath() {
		t.Errorf("credsPath = %q, want %q", r.credsPath, browser.DefaultCredsPath())
	}
	if r.headless != constants.DefaultHeadless {
		t.Errorf("headless = %v, want %v", r.headless, constants.DefaultHeadless)
	}
	if r.headless {
		t.Errorf("default headless = true, want browser default false")
	}
	if r.domMode || r.humanize || r.traceNetwork || r.executablePath != "" {
		t.Errorf("unexpected non-zero defaults: %+v", r)
	}
	if r.profile != ProfileInteractive {
		t.Errorf("profile = %v, want ProfileInteractive", r.profile)
	}

	yes, no := true, false
	r = resolveOptions(Options{
		SessionPath:    "/tmp/s.json",
		CredsPath:      "/tmp/c.txt",
		ExecutablePath: "/bin/camoufox",
		Headless:       &yes,
		Humanize:       true,
		Profile:        ProfileBot,
		TraceNetwork:   true,
		DomMode:        true,
	})
	if r.sessionPath != "/tmp/s.json" || r.credsPath != "/tmp/c.txt" || r.executablePath != "/bin/camoufox" {
		t.Errorf("paths not preserved: %+v", r)
	}
	if !r.headless || !r.humanize || !r.traceNetwork || !r.domMode || r.profile != ProfileBot {
		t.Errorf("explicit options not preserved: %+v", r)
	}

	r = resolveOptions(Options{Headless: &no})
	if r.headless {
		t.Errorf("Headless=&false resolved to true")
	}
}

func TestCreateThreadDomModeRequiresSourceMessage(t *testing.T) {
	c := &Client{domMode: true}
	id, err := c.CreateThread(context.Background(), "https://discord.com/channels/1/2", "probe")
	if err == nil {
		t.Fatal("CreateThread in dom-mode returned nil error")
	}
	if id != "" {
		t.Fatalf("CreateThread returned id %q, want empty", id)
	}
	if !strings.HasPrefix(err.Error(), "camodisc.CreateThread: ") {
		t.Fatalf("error = %q, want camodisc.CreateThread prefix", err.Error())
	}
	if !strings.Contains(err.Error(), "thread creation in dom-mode requires a source message; use CreateThreadFrom") {
		t.Fatalf("error = %q, want CreateThreadFrom directive", err.Error())
	}
}

func TestCreatePollDomModeRejectsCaption(t *testing.T) {
	c := &Client{domMode: true}
	_, err := c.CreatePoll(context.Background(), "https://discord.com/channels/1/2", PollSpec{
		Content:  "caption",
		Question: "Q?",
		Answers:  []PollAnswerSpec{{Text: "Red"}, {Text: "Blue"}},
	})
	if err == nil {
		t.Fatal("CreatePoll with caption in dom-mode returned nil error")
	}
	if !strings.HasPrefix(err.Error(), "camodisc.CreatePoll: ") {
		t.Fatalf("error = %q, want camodisc.CreatePoll prefix", err.Error())
	}
	if !strings.Contains(err.Error(), "poll caption/content is not supported in dom-mode; omit content or disable dom-mode") {
		t.Fatalf("error = %q, want dom-mode caption message", err.Error())
	}
}
