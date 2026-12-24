package daemon

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/browser"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/export"
	"github.com/uexeduck/camodisc/internal/messaging"
	"github.com/uexeduck/camodisc/internal/reading"
	"github.com/uexeduck/camodisc/internal/slash"
	"github.com/uexeduck/camodisc/internal/utils"
	"github.com/uexeduck/camodisc/internal/watcher"
)

// WatchEvent is one SSE payload from /watch. Message is a discord.Message for
// "message" and "edit" events, and an error string for "error" events.
type WatchEvent struct {
	Type    string           `json:"type"`
	Message any              `json:"message"`
	Before  *discord.Message `json:"before,omitempty"`
}

// Ops is the page-backed operation surface used by the HTTP handlers. The
// production implementation wraps the active *browser.Session; tests inject a
// fake so HTTP validation/auth behavior can be exercised without a browser.
//
// Each channel has its own pooled page and its own mutex, so operations on
// different channels run concurrently. Operations on the same channel remain
// serialized because a Playwright page is not safe for concurrent use. Watch
// holds only its channel's lock for the whole stream duration.
type Ops interface {
	WhoAmI(ctx context.Context) (discord.CurrentUser, error)
	Read(ctx context.Context, url string, limit *int, api bool) ([]discord.Message, error)
	Latest(ctx context.Context, url string) (*discord.Message, error)
	Send(ctx context.Context, url, text string) (*discord.Message, error)
	Typing(ctx context.Context, url string) (bool, error)
	Delete(ctx context.Context, url string, ids []string) (int, error)
	React(ctx context.Context, url, messageID, emoji string) (bool, error)
	Unreact(ctx context.Context, url, messageID, emoji string) error
	Edit(ctx context.Context, url, messageID, text string) (*discord.Message, error)
	Reply(ctx context.Context, url, messageID, text string) (*discord.Message, error)
	CreatePoll(ctx context.Context, url string, spec messaging.PollSpec) (*discord.Message, error)
	VotePoll(ctx context.Context, url, messageID string, answerIDs []int) error
	PollResults(ctx context.Context, url, messageID string) (*discord.Poll, error)
	PollVoters(ctx context.Context, url, messageID string, answerID int) ([]messaging.PollVoter, error)
	Pin(ctx context.Context, url, messageID string) error
	Unpin(ctx context.Context, url, messageID string) error
	ListPins(ctx context.Context, url string) ([]discord.Message, error)
	Slash(ctx context.Context, url, command string, args []string) (*slash.Reply, error)
	ListGuilds(ctx context.Context) ([]discord.Guild, error)
	ListChannels(ctx context.Context, guildID string) ([]discord.Channel, error)
	SearchMessages(ctx context.Context, guildID, query string, limit int) (int, []discord.Message, error)
	SendDM(ctx context.Context, userID, text string) (*discord.Message, error)
	CreateGroupDM(ctx context.Context, recipientIDs []string) (string, error)
	SendSticker(ctx context.Context, url string, stickerIDs []string) (*discord.Message, error)
	SetPresence(ctx context.Context, status string) error
	CreateThread(ctx context.Context, url, name string, autoArchiveMinutes int) (*discord.Thread, string, error)
	ListThreads(ctx context.Context, url string) ([]discord.Thread, error)
	JoinThread(ctx context.Context, threadID string) error
	Attach(ctx context.Context, url string, paths []string) (bool, error)
	Export(ctx context.Context, url, format string, limit *int, source string) (string, export.Meta, error)
	Watch(ctx context.Context, url, source string, interval time.Duration, emit func(WatchEvent)) error
}

// maxPooledPages caps the number of channel pages kept open. When the cap is
// reached, acquire evicts the least-recently-used idle page and closes it. If
// every page is busy, the pool temporarily exceeds the cap rather than failing
// a request or closing a page another operation is still using.
const maxPooledPages = 8

// DefaultIdlePageTTL is how long an unused pooled page may sit before an
// acquire sweep closes it. Server.Options.IdlePageTTL overrides it; a
// negative value disables idle eviction.
const DefaultIdlePageTTL = 5 * time.Minute

var (
	errPoolClosed = errors.New("page pool is closed")
	errPageClosed = errors.New("channel page is closed")
)

// pageEntry is one channel page in the pool. Its mu serializes every operation
// on that page: Playwright page objects are not safe for concurrent use.
//
// Different entries are different pages in the same BrowserContext and may be
// used concurrently. playwright-go serializes its driver wire calls internally,
// so the per-page mu is the correctness mechanism, not a global lock.
type pageEntry struct {
	key      string
	page     playwright.Page
	mu       sync.Mutex
	lastUsed time.Time
	closed   bool // guarded by mu

	// Guarded by pagePool.mu.
	refs      int
	creating  bool
	ready     chan struct{}
	createErr error
	closeFn   func() error
}

func (e *pageEntry) closePage() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.closePageLocked()
}

// closePageLocked closes the underlying page. The caller must hold e.mu.
func (e *pageEntry) closePageLocked() error {
	if e.closed {
		return nil
	}
	e.closed = true
	if e.closeFn != nil {
		return e.closeFn()
	}
	if e.page != nil {
		return e.page.Close()
	}
	return nil
}

// pageFactory builds a ready channel page. Production uses liveOps.newPageEntry;
// tests inject a fake so the pool can be exercised without a browser.
type pageFactory func(ctx context.Context, channelURL string) (*pageEntry, error)

// pagePool holds one page per channel, keyed by normalized channel URL (or by
// channel id when the URL parses). The pool guarantees at most one page per
// key is being created or reused at a time and that an entry returned by
// acquire is pinned against eviction until release.
type pagePool struct {
	mu      sync.Mutex
	entries map[string]*pageEntry
	closed  bool
	factory pageFactory
	now     func() time.Time

	// idleTTL bounds how long an unused page (refs==0, page mutex free) may
	// sit before an acquire sweep closes and removes it. Zero or negative
	// disables idle eviction. Defaults to DefaultIdlePageTTL.
	idleTTL time.Duration
}

func newPagePool(factory pageFactory) *pagePool {
	return &pagePool{
		entries: make(map[string]*pageEntry),
		factory: factory,
		now:     time.Now,
		idleTTL: DefaultIdlePageTTL,
	}
}

func poolKey(channelURL string) string {
	trimmed := strings.TrimSpace(channelURL)
	if ref, ok := utils.ParseChannelURL(trimmed); ok && ref.ChannelID != "" {
		return ref.ChannelID
	}
	return trimmed
}

// acquire returns the entry for channelURL with entry.mu already locked and one
// reference held. The caller must call release when the operation finishes.
// The factory runs outside the pool lock so opening a slow page never blocks
// operations on other channels.
//
// Before enforcing the LRU cap for a new page, acquire opportunistically sweeps
// idle entries older than idleTTL (when enabled): unused, unlocked pages are
// closed and removed. Busy entries (refs>0, being created, or page mutex held)
// and recent entries are never swept.
func (p *pagePool) acquire(ctx context.Context, channelURL string) (*pageEntry, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := poolKey(channelURL)

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, errPoolClosed
	}
	if e, ok := p.entries[key]; ok {
		e.refs++
		e.lastUsed = p.now()
		creating := e.creating
		ready := e.ready
		p.mu.Unlock()
		if creating {
			<-ready
			if e.createErr != nil {
				p.mu.Lock()
				e.refs--
				p.mu.Unlock()
				return nil, e.createErr
			}
		}
		e.mu.Lock()
		if e.closed {
			e.mu.Unlock()
			p.mu.Lock()
			e.refs--
			p.mu.Unlock()
			return nil, errPageClosed
		}
		return e, nil
	}

	var victims []*pageEntry
	if p.idleTTL > 0 {
		now := p.now()
		for key, e := range p.entries {
			if e.creating || e.refs > 0 || now.Sub(e.lastUsed) <= p.idleTTL {
				continue
			}
			if !e.mu.TryLock() {
				continue
			}
			e.mu.Unlock()
			delete(p.entries, key)
			victims = append(victims, e)
		}
	}
	for len(p.entries) >= maxPooledPages {
		victim := p.evictOneLocked()
		if victim == nil {
			break
		}
		victims = append(victims, victim)
	}
	e := &pageEntry{
		key:      key,
		refs:     1,
		creating: true,
		ready:    make(chan struct{}),
		lastUsed: p.now(),
	}
	p.entries[key] = e
	p.mu.Unlock()

	for _, victim := range victims {
		_ = victim.closePage()
	}

	created, err := p.factory(ctx, channelURL)
	if err != nil {
		p.mu.Lock()
		if p.entries[key] == e {
			delete(p.entries, key)
		}
		e.createErr = err
		e.creating = false
		close(e.ready)
		p.mu.Unlock()
		return nil, err
	}

	p.mu.Lock()
	if p.closed || p.entries[key] != e {
		p.mu.Unlock()
		if created != nil {
			_ = created.closePage()
		}
		p.mu.Lock()
		e.createErr = errPoolClosed
		e.creating = false
		close(e.ready)
		p.mu.Unlock()
		return nil, errPoolClosed
	}
	e.page = created.page
	e.closeFn = created.closeFn
	e.creating = false
	close(e.ready)
	p.mu.Unlock()

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		p.mu.Lock()
		e.refs--
		p.mu.Unlock()
		return nil, errPageClosed
	}
	return e, nil
}

// release unlocks the entry and drops the acquire reference.
func (p *pagePool) release(e *pageEntry) {
	if e == nil {
		return
	}
	e.mu.Unlock()
	p.mu.Lock()
	if e.refs > 0 {
		e.refs--
	}
	e.lastUsed = p.now()
	p.mu.Unlock()
}

// evictOneLocked removes and returns the least-recently-used idle entry. The
// caller must hold p.mu. Entries with active callers (refs > 0) or whose page
// mutex is held are never chosen.
func (p *pagePool) evictOneLocked() *pageEntry {
	var victim *pageEntry
	for key, e := range p.entries {
		if e.creating || e.refs > 0 {
			continue
		}
		if !e.mu.TryLock() {
			continue
		}
		e.mu.Unlock()
		if victim == nil || e.lastUsed.Before(victim.lastUsed) ||
			(e.lastUsed.Equal(victim.lastUsed) && key < victim.key) {
			victim = e
		}
	}
	if victim == nil {
		return nil
	}
	delete(p.entries, victim.key)
	return victim
}

// count returns the number of entries currently tracked by the pool.
func (p *pagePool) count() int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.entries)
}

// poolEntrySnapshot is a non-blocking point-in-time view of one pooled entry.
type poolEntrySnapshot struct {
	key    string
	entry  *pageEntry
	idle   time.Duration
	locked bool
}

// snapshot returns non-blocking state for every tracked entry plus the pool's
// idle TTL. An entry is reported locked when it has active references, is being
// created, or its page mutex is held (probed with TryLock, never waited on).
func (p *pagePool) snapshot() ([]poolEntrySnapshot, time.Duration) {
	if p == nil {
		return nil, 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	snaps := make([]poolEntrySnapshot, 0, len(p.entries))
	for key, e := range p.entries {
		locked := e.creating || e.refs > 0
		if !locked {
			if !e.mu.TryLock() {
				locked = true
			} else {
				e.mu.Unlock()
			}
		}
		idle := now.Sub(e.lastUsed)
		if idle < 0 {
			idle = 0
		}
		snaps = append(snaps, poolEntrySnapshot{
			key:    key,
			entry:  e,
			idle:   idle,
			locked: locked,
		})
	}
	return snaps, p.idleTTL
}

// reset closes every pooled page and marks the pool unusable. It waits for
// in-flight operations to release their page locks, matching the old
// Server.mu behavior on login and Close.
func (p *pagePool) reset() {
	p.mu.Lock()
	p.closed = true
	entries := make([]*pageEntry, 0, len(p.entries))
	for _, e := range p.entries {
		entries = append(entries, e)
	}
	p.entries = make(map[string]*pageEntry)
	p.mu.Unlock()

	for _, e := range entries {
		p.mu.Lock()
		creating := e.creating
		ready := e.ready
		p.mu.Unlock()
		if creating {
			// The creator notices the pool is closed and closes the page it
			// built before signaling ready.
			<-ready
			continue
		}
		_ = e.closePage()
	}
}

// liveOps implements Ops against a real browser session.
type liveOps struct {
	session *browser.Session
	pool    *pagePool
	ledger  *AuditLedger

	// sessionPageMu serializes short reads of session.Page (the Discord token
	// lookup). Channel operations use pooled pages and never touch this lock.
	sessionPageMu sync.Mutex
	closed        bool

	// measurePage measures one unlocked pooled page for GET /debug/memory.
	// Production uses evaluatePageMemory; tests replace it with a canned
	// value so attribution logic can be exercised without a browser.
	measurePage func(*pageEntry) PageMemory
}

func newLiveOps(session *browser.Session, ledger *AuditLedger) Ops {
	return newLiveOpsWithIdleTTL(session, ledger, 0)
}

// newLiveOpsWithIdleTTL builds liveOps with the configured idle page TTL:
// zero keeps DefaultIdlePageTTL, negative disables idle eviction.
func newLiveOpsWithIdleTTL(session *browser.Session, ledger *AuditLedger, idleTTL time.Duration) Ops {
	o := &liveOps{session: session, ledger: ledger}
	o.pool = newPagePool(o.newPageEntry)
	switch {
	case idleTTL < 0:
		o.pool.idleTTL = 0
	case idleTTL > 0:
		o.pool.idleTTL = idleTTL
	}
	o.measurePage = evaluatePageMemory
	return o
}

// sessionPingTimeout bounds the dead-session liveness ping. A browser whose
// driver stopped answering must not stall the ensure path for long.
const sessionPingTimeout = 2 * time.Second

// sessionAlive pings session.Page with a short timeout and treats a panic
// (for example on a closed driver) as a dead session. Server.ensureLocked
// uses this through the narrow supervisedOps interface to decide whether the
// session needs recovery before a request runs.
func (o *liveOps) sessionAlive() bool {
	if o == nil {
		return false
	}
	o.sessionPageMu.Lock()
	defer o.sessionPageMu.Unlock()
	if o.closed || o.session == nil || o.session.Page == nil {
		return false
	}
	page := o.session.Page
	done := make(chan bool, 1)
	go func() {
		alive := false
		defer func() {
			_ = recover()
			done <- alive
		}()
		if _, err := page.Title(); err == nil {
			alive = true
		}
	}()
	select {
	case alive := <-done:
		return alive
	case <-time.After(sessionPingTimeout):
		return false
	}
}

// record appends one send-side audit entry. Ledger failures are swallowed so
// auditing can never fail the operation itself.
func (o *liveOps) record(op, channelURL, messageID string, err error) {
	if o == nil || o.ledger == nil {
		return
	}
	entry := AuditEntry{
		Op:         op,
		ChannelURL: channelURL,
		MessageID:  messageID,
		OK:         err == nil,
		Via:        "daemon",
	}
	if err != nil {
		entry.Error = err.Error()
	}
	o.ledger.Record(entry)
}

var _ Ops = (*liveOps)(nil)

// newPageEntry opens a fresh page in the shared context and navigates it to
// channelURL. Read tolerance (RequireComposer=false) matches the old Read,
// Latest and Export behavior so read-only channels still open; write helpers
// re-check for the composer themselves.
func (o *liveOps) newPageEntry(ctx context.Context, channelURL string) (*pageEntry, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if o.session == nil || o.session.Ctx == nil {
		return nil, errors.New("browser context is not available")
	}
	page, err := o.session.Ctx.NewPage()
	if err != nil {
		return nil, fmt.Errorf("open channel page: %w", err)
	}
	if o.session.Telemetry != nil {
		o.session.Telemetry.Attach(page)
	}
	noComposer := false
	if err := reading.GotoChannel(page, channelURL, reading.GotoChannelOptions{RequireComposer: &noComposer}); err != nil {
		_ = page.Close()
		return nil, err
	}
	return &pageEntry{
		page:    page,
		closeFn: func() error { return page.Close() },
	}, nil
}

// Close resets the page pool, closing every pooled channel page and waiting
// for in-flight page operations to finish. It does not close the browser
// session itself.
func (o *liveOps) Close() {
	o.pool.reset()
	o.sessionPageMu.Lock()
	o.closed = true
	o.sessionPageMu.Unlock()
}

// PooledPages reports how many channel pages the pool currently tracks,
// including pages still being created. It is used by GET /debug/memory.
func (o *liveOps) PooledPages() int {
	if o == nil || o.pool == nil {
		return 0
	}
	return o.pool.count()
}

// PageMemories returns per-page memory attribution sorted by DOMHTMLBytes
// descending plus the count of idle pages currently eligible for eviction.
// Metadata (key, URL, idle age, locked) comes from pool state; the DOM/image/
// resource measurements come from one guarded page.Evaluate on each unlocked
// page. Locked or unreadable pages report zero measurements rather than
// blocking the endpoint.
func (o *liveOps) PageMemories() ([]PageMemory, int) {
	if o == nil || o.pool == nil {
		return []PageMemory{}, 0
	}
	snaps, ttl := o.pool.snapshot()
	pages := make([]PageMemory, 0, len(snaps))
	evictable := 0
	for _, snap := range snaps {
		pm := PageMemory{
			Key:         snap.key,
			URL:         safePageURL(snap.entry.page),
			IdleSeconds: snap.idle.Seconds(),
			Locked:      snap.locked,
		}
		if ttl > 0 && !snap.locked && snap.idle > ttl {
			evictable++
		}
		if !snap.locked && o.measurePage != nil {
			m := o.measurePage(snap.entry)
			pm.DOMNodes = m.DOMNodes
			pm.DOMHTMLBytes = m.DOMHTMLBytes
			pm.Images = m.Images
			pm.ImagePixels = m.ImagePixels
			pm.ResourceTransferBytes = m.ResourceTransferBytes
		}
		pages = append(pages, pm)
	}
	sort.Slice(pages, func(i, j int) bool {
		if pages[i].DOMHTMLBytes != pages[j].DOMHTMLBytes {
			return pages[i].DOMHTMLBytes > pages[j].DOMHTMLBytes
		}
		return pages[i].Key < pages[j].Key
	})
	return pages, evictable
}

// pageMemoryEvalTimeout bounds one per-page measurement so a wedged renderer
// cannot stall GET /debug/memory.
const pageMemoryEvalTimeout = 3 * time.Second

// pageMemoryJS computes all per-page measurements in a single round-trip and
// returns only numbers (and booleans/strings from the DOM are never returned).
const pageMemoryJS = `() => {
  let domNodes = 0;
  let domHTMLBytes = 0;
  let images = 0;
  let imagePixels = 0;
  let resourceTransferBytes = 0;
  try {
    const root = document.documentElement;
    if (root) {
      domHTMLBytes = root.outerHTML.length;
    }
    domNodes = document.getElementsByTagName('*').length;
  } catch (e) {}
  try {
    const imgs = document.images || [];
    for (let i = 0; i < imgs.length; i++) {
      const img = imgs[i];
      if (!img) continue;
      images++;
      try {
        const w = img.naturalWidth || 0;
        const h = img.naturalHeight || 0;
        if (img.complete && w > 0 && h > 0) {
          imagePixels += w * h;
        }
      } catch (e) {}
    }
  } catch (e) {}
  try {
    const entries = performance.getEntriesByType('resource') || [];
    for (let i = 0; i < entries.length; i++) {
      const entry = entries[i];
      const size = entry && entry.transferSize;
      if (typeof size === 'number' && size > 0) {
        resourceTransferBytes += size;
      }
    }
  } catch (e) {}
  return { domNodes, domHTMLBytes, images, imagePixels, resourceTransferBytes };
}`

// safePageURL reads page.URL() without letting a nil or panicking page take
// down memory reporting.
func safePageURL(page playwright.Page) (u string) {
	if page == nil {
		return ""
	}
	defer func() { _ = recover() }()
	return page.URL()
}

// evaluatePageMemory measures one pooled page with a single guarded Evaluate.
// It never blocks on a busy page: TryLock failure, Evaluate errors, panics,
// and timeouts all yield zero measurements.
func evaluatePageMemory(e *pageEntry) PageMemory {
	if e == nil || e.page == nil {
		return PageMemory{}
	}
	if !e.mu.TryLock() {
		return PageMemory{}
	}
	done := make(chan PageMemory, 1)
	go func() {
		var out PageMemory
		defer func() {
			_ = recover()
			done <- out
		}()
		defer e.mu.Unlock()
		raw, err := e.page.Evaluate(pageMemoryJS)
		if err != nil {
			return
		}
		fields, ok := raw.(map[string]any)
		if !ok {
			return
		}
		out.DOMNodes = int(jsonInt64(fields["domNodes"]))
		out.DOMHTMLBytes = int(jsonInt64(fields["domHTMLBytes"]))
		out.Images = int(jsonInt64(fields["images"]))
		out.ImagePixels = jsonInt64(fields["imagePixels"])
		out.ResourceTransferBytes = jsonInt64(fields["resourceTransferBytes"])
	}()
	select {
	case out := <-done:
		return out
	case <-time.After(pageMemoryEvalTimeout):
		return PageMemory{}
	}
}

func jsonInt64(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case float32:
		return int64(n)
	case int:
		return int64(n)
	case int64:
		return n
	default:
		return 0
	}
}

func (o *liveOps) token() string {
	o.sessionPageMu.Lock()
	defer o.sessionPageMu.Unlock()
	if o.closed || o.session == nil {
		return ""
	}
	return discord.WaitForToken(o.session.Page, 8*time.Second, 400*time.Millisecond)
}

func (o *liveOps) client() *discord.Client {
	return &discord.Client{Token: o.token()}
}

// withPooledPage runs fn with channelURL's page locked for fn's duration.
// Operations on other channels proceed concurrently.
func withPooledPage[T any](ctx context.Context, o *liveOps, channelURL string, fn func(playwright.Page) (T, error)) (T, error) {
	var zero T
	entry, err := o.pool.acquire(ctx, channelURL)
	if err != nil {
		return zero, err
	}
	defer o.pool.release(entry)
	return fn(entry.page)
}

func (o *liveOps) WhoAmI(ctx context.Context) (discord.CurrentUser, error) {
	user, ok := o.client().WhoAmI(ctx)
	if !ok {
		return discord.CurrentUser{}, errors.New("could not read the current user from Discord")
	}
	return user, nil
}

func (o *liveOps) Read(ctx context.Context, channelURL string, limit *int, api bool) ([]discord.Message, error) {
	if api {
		channelID, ok := utils.ChannelIDOf(channelURL)
		if !ok || channelID == "" {
			return nil, fmt.Errorf("not a channel URL or id: %s", channelURL)
		}
		n := 50
		if limit != nil && *limit > 0 {
			n = *limit
		} else if limit != nil && *limit == 0 {
			return []discord.Message{}, nil
		}
		raw, err := o.client().APIMessages(ctx, channelID, n)
		if err != nil {
			return nil, err
		}
		msgs := make([]discord.Message, 0, len(raw))
		for i := range raw {
			msgs = append(msgs, discord.FlattenAPIMessage(raw[i]))
		}
		sort.SliceStable(msgs, func(i, j int) bool {
			return snowflake(msgs[i].ID) < snowflake(msgs[j].ID)
		})
		return msgs, nil
	}
	return withPooledPage(ctx, o, channelURL, func(page playwright.Page) ([]discord.Message, error) {
		noComposer := false
		if err := reading.GotoChannel(page, channelURL, reading.GotoChannelOptions{RequireComposer: &noComposer}); err != nil {
			return nil, err
		}
		return reading.ReadMessages(page, limit)
	})
}

func snowflake(id string) int64 {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func (o *liveOps) Latest(ctx context.Context, channelURL string) (*discord.Message, error) {
	return withPooledPage(ctx, o, channelURL, func(page playwright.Page) (*discord.Message, error) {
		return reading.ReadLatest(page, channelURL)
	})
}

func (o *liveOps) Send(ctx context.Context, channelURL, text string) (*discord.Message, error) {
	msg, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (*discord.Message, error) {
		return messaging.SendMessage(ctx, page, channelURL, text, messaging.SendMessageOptions{})
	})
	if err != nil {
		o.record("send", channelURL, "", err)
		return nil, err
	}
	if msg == nil {
		err := errors.New("message was not placed in the composer; nothing was sent")
		o.record("send", channelURL, "", err)
		return nil, err
	}
	o.record("send", channelURL, msg.ID, nil)
	return msg, nil
}

func (o *liveOps) Typing(ctx context.Context, channelURL string) (bool, error) {
	ok, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (bool, error) {
		return messaging.SendTyping(ctx, page, channelURL)
	})
	if err != nil {
		o.record("typing", channelURL, "", err)
		return ok, err
	}
	if !ok {
		o.record("typing", channelURL, "", errors.New("typing indicator was not shown"))
		return ok, nil
	}
	o.record("typing", channelURL, "", nil)
	return ok, nil
}

func (o *liveOps) Delete(ctx context.Context, channelURL string, ids []string) (int, error) {
	target := strings.Join(ids, ",")
	result, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (messaging.DeleteMessagesResult, error) {
		return messaging.DeleteMessages(ctx, page, channelURL, ids, messaging.DeleteMessagesOptions{})
	})
	if err != nil {
		o.record("delete", channelURL, target, err)
		return 0, err
	}
	o.record("delete", channelURL, target, nil)
	return len(result.Deleted), nil
}

func (o *liveOps) React(ctx context.Context, channelURL, messageID, emoji string) (bool, error) {
	ok, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (bool, error) {
		return messaging.React(ctx, page, channelURL, messageID, emoji)
	})
	if err != nil {
		o.record("react", channelURL, messageID, err)
		return ok, err
	}
	if !ok {
		o.record("react", channelURL, messageID, errors.New("reaction was not accepted"))
		return ok, nil
	}
	o.record("react", channelURL, messageID, nil)
	return ok, nil
}

func (o *liveOps) Unreact(ctx context.Context, channelURL, messageID, emoji string) error {
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		o.record("unreact", channelURL, messageID, err)
		return err
	}
	err = withPooledPageErr(ctx, o, channelURL, func(page playwright.Page) error {
		return messaging.Unreact(ctx, page, channelID, messageID, emoji)
	})
	o.record("unreact", channelURL, messageID, err)
	return err
}

func (o *liveOps) Edit(ctx context.Context, channelURL, messageID, text string) (*discord.Message, error) {
	msg, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (*discord.Message, error) {
		return messaging.EditMessage(ctx, page, channelURL, messageID, text, messaging.EditMessageOptions{})
	})
	if err != nil {
		o.record("edit", channelURL, messageID, err)
		return nil, err
	}
	if msg == nil {
		err := errors.New("edit was not accepted")
		o.record("edit", channelURL, messageID, err)
		return nil, err
	}
	editedID := msg.ID
	if editedID == "" {
		editedID = messageID
	}
	o.record("edit", channelURL, editedID, nil)
	return msg, nil
}

func (o *liveOps) Reply(ctx context.Context, channelURL, messageID, text string) (*discord.Message, error) {
	msg, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (*discord.Message, error) {
		return messaging.ReplyTo(ctx, page, channelURL, messageID, text)
	})
	if err != nil {
		o.record("reply", channelURL, messageID, err)
		return nil, err
	}
	if msg == nil {
		err := errors.New("reply was not accepted")
		o.record("reply", channelURL, messageID, err)
		return nil, err
	}
	o.record("reply", channelURL, msg.ID, nil)
	return msg, nil
}

// channelIDForURL resolves a channel URL or id for messaging poll/pin calls,
// which take a channel snowflake rather than a URL.
func channelIDForURL(channelURL string) (string, error) {
	channelID, ok := utils.ChannelIDOf(channelURL)
	if !ok || channelID == "" {
		return "", fmt.Errorf("not a channel id or URL: %v", channelURL)
	}
	return channelID, nil
}

func (o *liveOps) CreatePoll(ctx context.Context, channelURL string, spec messaging.PollSpec) (*discord.Message, error) {
	msg, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (*discord.Message, error) {
		return messaging.CreatePoll(ctx, page, channelURL, spec, messaging.PollOptions{})
	})
	if err != nil {
		o.record("poll_create", channelURL, "", err)
		return nil, err
	}
	if msg == nil {
		err := errors.New("poll was not created")
		o.record("poll_create", channelURL, "", err)
		return nil, err
	}
	o.record("poll_create", channelURL, msg.ID, nil)
	return msg, nil
}

func (o *liveOps) VotePoll(ctx context.Context, channelURL, messageID string, answerIDs []int) error {
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		o.record("poll_vote", channelURL, messageID, err)
		return err
	}
	err = withPooledPageErr(ctx, o, channelURL, func(page playwright.Page) error {
		return messaging.VotePoll(ctx, page, channelID, messageID, answerIDs)
	})
	o.record("poll_vote", channelURL, messageID, err)
	return err
}

func (o *liveOps) PollResults(ctx context.Context, channelURL, messageID string) (*discord.Poll, error) {
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		return nil, err
	}
	return withPooledPage(ctx, o, channelURL, func(page playwright.Page) (*discord.Poll, error) {
		return messaging.PollResults(ctx, page, channelID, messageID)
	})
}

func (o *liveOps) PollVoters(ctx context.Context, channelURL, messageID string, answerID int) ([]messaging.PollVoter, error) {
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		return nil, err
	}
	return withPooledPage(ctx, o, channelURL, func(page playwright.Page) ([]messaging.PollVoter, error) {
		return messaging.PollVoters(ctx, page, channelID, messageID, answerID)
	})
}

func (o *liveOps) Pin(ctx context.Context, channelURL, messageID string) error {
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		o.record("pin", channelURL, messageID, err)
		return err
	}
	err = withPooledPageErr(ctx, o, channelURL, func(page playwright.Page) error {
		return messaging.PinMessage(ctx, page, channelID, messageID)
	})
	o.record("pin", channelURL, messageID, err)
	return err
}

func (o *liveOps) Unpin(ctx context.Context, channelURL, messageID string) error {
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		o.record("unpin", channelURL, messageID, err)
		return err
	}
	err = withPooledPageErr(ctx, o, channelURL, func(page playwright.Page) error {
		return messaging.UnpinMessage(ctx, page, channelID, messageID)
	})
	o.record("unpin", channelURL, messageID, err)
	return err
}

func (o *liveOps) ListPins(ctx context.Context, channelURL string) ([]discord.Message, error) {
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		return nil, err
	}
	return withPooledPage(ctx, o, channelURL, func(page playwright.Page) ([]discord.Message, error) {
		return messaging.ListPins(ctx, page, channelID)
	})
}

func (o *liveOps) ListGuilds(ctx context.Context) ([]discord.Guild, error) {
	guilds, err := o.client().ListGuilds(ctx)
	if err != nil {
		return nil, err
	}
	if guilds == nil {
		guilds = []discord.Guild{}
	}
	return guilds, nil
}

func (o *liveOps) ListChannels(ctx context.Context, guildID string) ([]discord.Channel, error) {
	channels, err := o.client().ListChannels(ctx, guildID)
	if err != nil {
		return nil, err
	}
	if channels == nil {
		channels = []discord.Channel{}
	}
	return channels, nil
}

func (o *liveOps) SearchMessages(ctx context.Context, guildID, query string, limit int) (int, []discord.Message, error) {
	total, msgs, err := o.client().SearchMessages(ctx, guildID, query, limit)
	if err != nil {
		return 0, nil, err
	}
	if msgs == nil {
		msgs = []discord.Message{}
	}
	return total, msgs, nil
}

func (o *liveOps) SendDM(ctx context.Context, userID, text string) (*discord.Message, error) {
	// Resolve the DM channel before pooling so the pool key is the real DM
	// channel and newPageEntry navigates straight to a channel page with a
	// composer. Pooling on /channels/@me parked the page on the friends home,
	// which has neither composer nor message list, so opening it timed out
	// before SendDM ever ran.
	dmURL := "https://discord.com/channels/@me"
	dmID, err := messaging.ResolveDMChannel(ctx, o.client(), userID)
	if err != nil {
		o.record("dm", dmURL, "", err)
		return nil, err
	}
	dmURL = messaging.DMChannelURL(dmID)
	msg, err := withPooledPage(ctx, o, dmURL, func(page playwright.Page) (*discord.Message, error) {
		return messaging.SendDMToChannel(ctx, page, dmID, text, messaging.SendMessageOptions{})
	})
	if err != nil {
		o.record("dm", dmURL, "", err)
		return nil, err
	}
	if msg == nil {
		err := errors.New("message was not placed in the composer; nothing was sent")
		o.record("dm", dmURL, "", err)
		return nil, err
	}
	o.record("dm", dmURL, msg.ID, nil)
	return msg, nil
}

// CreateGroupDM creates a group DM with recipientIDs through the Add to DM UI
// flow. Like SendDM, it resolves the first recipient's real DM channel before
// pooling so the page opens directly on a DM with a composer and the Add to
// DM control in the header.
func (o *liveOps) CreateGroupDM(ctx context.Context, recipientIDs []string) (string, error) {
	dmURL := "https://discord.com/channels/@me"
	if len(recipientIDs) < 2 {
		err := errors.New("at least 2 recipients are required for a group DM")
		o.record("group_dm_create", dmURL, "", err)
		return "", err
	}
	dmID, err := messaging.ResolveDMChannel(ctx, o.client(), recipientIDs[0])
	if err != nil {
		o.record("group_dm_create", dmURL, "", err)
		return "", err
	}
	dmURL = messaging.DMChannelURL(dmID)
	groupID, err := withPooledPage(ctx, o, dmURL, func(page playwright.Page) (string, error) {
		return messaging.CreateGroupDM(ctx, page, recipientIDs)
	})
	if err != nil {
		o.record("group_dm_create", dmURL, "", err)
		return "", err
	}
	o.record("group_dm_create", dmURL, groupID, nil)
	return groupID, nil
}

// SendSticker sends one to three stickers to channelURL through a pooled
// channel page and records the result in the audit ledger.
func (o *liveOps) SendSticker(ctx context.Context, channelURL string, stickerIDs []string) (*discord.Message, error) {
	msg, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (*discord.Message, error) {
		return messaging.SendSticker(ctx, page, channelURL, stickerIDs)
	})
	if err != nil {
		o.record("sticker", channelURL, "", err)
		return nil, err
	}
	if msg == nil {
		err := errors.New("sticker send returned no message")
		o.record("sticker", channelURL, "", err)
		return nil, err
	}
	o.record("sticker", channelURL, msg.ID, nil)
	return msg, nil
}

// SetPresence changes the account presence on the session page, not a pooled
// channel page, serialized with the other session-page readers.
func (o *liveOps) SetPresence(ctx context.Context, status string) error {
	o.sessionPageMu.Lock()
	defer o.sessionPageMu.Unlock()
	if o.closed || o.session == nil || o.session.Page == nil {
		err := errors.New("browser session is not available")
		o.record("presence", "", "", err)
		return err
	}
	err := messaging.SetPresence(ctx, o.session.Page, status)
	o.record("presence", "", "", err)
	return err
}

func (o *liveOps) CreateThread(ctx context.Context, channelURL, name string, autoArchiveMinutes int) (*discord.Thread, string, error) {
	var (
		thread    *discord.Thread
		channelID string
		err       error
	)
	if autoArchiveMinutes <= 0 || autoArchiveMinutes == 60 {
		entry, acquireErr := o.pool.acquire(ctx, channelURL)
		if acquireErr != nil {
			err = acquireErr
		} else {
			thread, channelID, err = messaging.CreateThreadIn(ctx, entry.page, channelURL, name)
			o.pool.release(entry)
		}
	} else {
		channelID, err = channelIDForURL(channelURL)
		if err == nil {
			client := o.client()
			thread, err = client.CreateThread(ctx, channelID, name, autoArchiveMinutes)
			if err == nil {
				if joinErr := client.JoinThread(ctx, thread.ID); joinErr != nil {
					err = fmt.Errorf("join thread %s failed: %w", thread.ID, joinErr)
				}
			}
		}
	}
	if err != nil {
		id := ""
		if thread != nil {
			id = thread.ID
		}
		o.record("thread_create", channelURL, id, err)
		return thread, channelID, err
	}
	if thread == nil {
		err = errors.New("thread was not created")
		o.record("thread_create", channelURL, "", err)
		return nil, channelID, err
	}
	o.record("thread_create", channelURL, thread.ID, nil)
	return thread, channelID, nil
}

func (o *liveOps) ListThreads(ctx context.Context, channelURL string) ([]discord.Thread, error) {
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		return nil, err
	}
	threads, err := o.client().ListActiveThreads(ctx, channelID)
	if err != nil {
		return nil, err
	}
	if threads == nil {
		threads = []discord.Thread{}
	}
	return threads, nil
}

func (o *liveOps) JoinThread(ctx context.Context, threadID string) error {
	err := o.client().JoinThread(ctx, threadID)
	o.record("thread_join", threadID, "", err)
	return err
}

func (o *liveOps) Attach(ctx context.Context, channelURL string, paths []string) (bool, error) {
	ok, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (bool, error) {
		return messaging.AttachFiles(ctx, page, channelURL, paths, messaging.AttachOptions{})
	})
	if err != nil {
		o.record("attach", channelURL, "", err)
		return ok, err
	}
	if !ok {
		o.record("attach", channelURL, "", errors.New("upload was not confirmed in the channel"))
		return false, nil
	}
	o.record("attach", channelURL, "", nil)
	return true, nil
}

// withPooledPageErr is withPooledPage for operations that return only error.
func withPooledPageErr(ctx context.Context, o *liveOps, channelURL string, fn func(playwright.Page) error) error {
	entry, err := o.pool.acquire(ctx, channelURL)
	if err != nil {
		return err
	}
	defer o.pool.release(entry)
	return fn(entry.page)
}

func (o *liveOps) Slash(ctx context.Context, channelURL, command string, args []string) (*slash.Reply, error) {
	reply, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (*slash.Reply, error) {
		return slash.SendSlash(page, channelURL, command, args, slash.SendSlashOptions{})
	})
	if err != nil {
		o.record("slash", channelURL, "", err)
		return nil, err
	}
	if reply == nil {
		err := errors.New("command was not sent or no reply received")
		o.record("slash", channelURL, "", err)
		return nil, err
	}
	o.record("slash", channelURL, reply.ID, nil)
	return reply, nil
}

// exportSource adapts the page-backed readers to export.Source.
type exportSource struct {
	ctx  context.Context
	ops  *liveOps
	page playwright.Page
}

var _ export.Source = (*exportSource)(nil)

func (s *exportSource) ReadHistory(url *string, limit *int) ([]discord.Message, error) {
	return reading.ReadHistory(s.page, url, limit)
}

func (s *exportSource) APIHistory(channelOrURL string, limit int) ([]discord.Message, error) {
	return s.ops.client().APIHistory(s.ctx, channelOrURL, limit, 0, -1)
}

func (s *exportSource) ChannelTitle() string {
	return reading.ChannelTitle(s.page)
}

// Export reads the channel through exportSource and renders it with
// internal/export's formatters. ExportChannel itself is not called because it
// writes to a file and does not return the Meta object the /export response
// must carry; the same Source interface and ExportMeta/MessagesTo* functions
// are used instead.
func (o *liveOps) Export(ctx context.Context, channelURL, format string, limit *int, source string) (string, export.Meta, error) {
	entry, err := o.pool.acquire(ctx, channelURL)
	if err != nil {
		return "", export.Meta{}, err
	}
	defer o.pool.release(entry)

	src := &exportSource{ctx: ctx, ops: o, page: entry.page}
	var msgs []discord.Message
	if source == "api" {
		if limit != nil && *limit <= 0 {
			msgs = []discord.Message{}
		} else {
			n := 1000
			if limit != nil {
				n = *limit
			}
			msgs, err = src.APIHistory(channelURL, n)
			if err != nil {
				return "", export.Meta{}, err
			}
		}
	} else {
		msgs, err = src.ReadHistory(&channelURL, limit)
		if err != nil {
			return "", export.Meta{}, err
		}
	}
	if msgs == nil {
		msgs = []discord.Message{}
	}
	title := src.ChannelTitle()
	if title == "" {
		title = channelURL
	}
	meta := export.ExportMeta(msgs, &title, &channelURL)
	var content string
	if format == "md" {
		content = export.MessagesToMarkdown(msgs, &meta)
	} else {
		content, err = export.MessagesToJSON(msgs, meta)
		if err != nil {
			return "", export.Meta{}, err
		}
	}
	return content, meta, nil
}

// Watch streams watcher events for one channel. It holds that channel's page
// lock for the whole stream duration; other channels keep working concurrently.
func (o *liveOps) Watch(ctx context.Context, channelURL, source string, interval time.Duration, emit func(WatchEvent)) error {
	entry, err := o.pool.acquire(ctx, channelURL)
	if err != nil {
		return err
	}
	defer o.pool.release(entry)

	opts := watcher.Options{
		URL:      channelURL,
		Source:   source,
		Interval: interval,
		OnMessage: func(msg discord.Message) {
			emit(WatchEvent{Type: "message", Message: msg})
		},
		OnEdit: func(before, after discord.Message) {
			b := before
			emit(WatchEvent{Type: "edit", Message: after, Before: &b})
		},
		OnError: func(err error) {
			emit(WatchEvent{Type: "error", Message: err.Error()})
		},
	}
	if source == "api" {
		opts.Client = o.client()
	}
	_, err = watcher.WatchChannel(ctx, entry.page, opts)
	return err
}
