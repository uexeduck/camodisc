package camodisc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/browser"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/reading"
	"github.com/uexeduck/camodisc/internal/telemetry"
	"github.com/uexeduck/camodisc/internal/utils"
)

// Client is a logged-in Discord client backed by one browser session and a
// pool of per-channel pages. It is safe for concurrent use: operations on
// different channels use different pages, while operations on the same channel
// are serialized. Call Close when finished.
type Client struct {
	session   *browser.Session
	pool      *pagePool
	telemetry *telemetry.Collector
	domMode   bool // route message mutations through the Discord web UI

	mu      sync.Mutex // guards closed
	closed  bool
	tokenMu sync.Mutex // guards rest and session.Page token reads
	rest    *discord.Client

	// sessionPageMu serializes operations on session.Page (token reads and
	// SetPresence). Channel operations use pooled pages and never take it.
	sessionPageMu sync.Mutex
}

var errClientClosed = errors.New("client closed")

// newClient wraps a live browser session. It does not open the browser; Open
// does that.
func newClient(session *browser.Session, tel *telemetry.Collector) *Client {
	if tel == nil && session != nil {
		tel = session.Telemetry
	}
	c := &Client{session: session, telemetry: tel}
	c.pool = newPagePool(c.newPageEntry)
	return c
}

// Close closes every pooled channel page and the browser session. It is
// idempotent: calling Close more than once returns nil. Every operation after
// Close fails with an error wrapping "client closed".
func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()

	if c.pool != nil {
		c.pool.reset()
	}
	if c.session != nil {
		c.session.Close()
	}
	return nil
}

// NewPage opens a fresh page in the shared browser context and navigates it to
// channelURL with read tolerance (RequireComposer=false). Write operations
// re-check the composer themselves, exactly as the daemon pool does.
func (c *Client) newPageEntry(ctx context.Context, channelURL string) (*pageEntry, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if c.session == nil || c.session.Ctx == nil {
		return nil, errors.New("browser context is not available")
	}
	page, err := c.session.Ctx.NewPage()
	if err != nil {
		return nil, fmt.Errorf("open channel page: %w", err)
	}
	if c.telemetry != nil {
		c.telemetry.Attach(page)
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

// preflight rejects a nil, closed, session-less, or cancelled client before an
// operation touches the browser.
func (c *Client) preflight(ctx context.Context) error {
	if c == nil {
		return errClientClosed
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return errClientClosed
	}
	if c.session == nil {
		return errors.New("no browser session")
	}
	if c.pool == nil {
		return errors.New("page pool is not initialized")
	}
	return nil
}

// restClient returns the cached REST client, lazily reading the Discord token
// from session.Page on first use.
func (c *Client) restClient() (*discord.Client, error) {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	if c.rest != nil && c.rest.Token != "" {
		return c.rest, nil
	}
	return c.readTokenLocked()
}

// readTokenLocked reads the session token from the session page. The caller
// must hold c.tokenMu.
func (c *Client) readTokenLocked() (*discord.Client, error) {
	c.sessionPageMu.Lock()
	defer c.sessionPageMu.Unlock()
	if c.session == nil || c.session.Page == nil {
		return nil, errors.New("no browser page for Discord token lookup")
	}
	token := discord.WaitForToken(c.session.Page, 8*time.Second, 400*time.Millisecond)
	if token == "" {
		return nil, errors.New("no session token (not logged in)")
	}
	c.rest = &discord.Client{Token: token}
	return c.rest, nil
}

// opError wraps err with the public operation name.
func opError(op string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("camodisc.%s: %w", op, err)
}

// orBackground turns a nil context into context.Background.
func orBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// withPooledPage runs fn with the pooled page for channelURL locked for the
// duration of fn. Errors are wrapped as "camodisc.<op>: <err>".
func withPooledPage[T any](
	c *Client,
	ctx context.Context,
	op, channelURL string,
	fn func(playwright.Page) (T, error),
) (T, error) {
	var zero T
	ctx = orBackground(ctx)
	if err := c.preflight(ctx); err != nil {
		return zero, opError(op, err)
	}
	entry, err := c.pool.acquire(ctx, channelURL)
	if err != nil {
		return zero, opError(op, err)
	}
	defer c.pool.release(entry)
	v, err := fn(entry.page)
	if err != nil {
		return zero, opError(op, err)
	}
	return v, nil
}

// withPooledPageErr is withPooledPage for operations that return only an error.
func withPooledPageErr(
	c *Client,
	ctx context.Context,
	op, channelURL string,
	fn func(playwright.Page) error,
) error {
	_, err := withPooledPage(c, ctx, op, channelURL, func(page playwright.Page) (struct{}, error) {
		return struct{}{}, fn(page)
	})
	return err
}

// --- page pool --------------------------------------------------------------

// maxPooledPages caps how many channel pages stay open at once. At the cap the
// least-recently-used idle page is evicted and closed; if every page is busy
// the pool temporarily exceeds the cap rather than closing a page in use.
const maxPooledPages = 8

var (
	errPoolClosed = errors.New("page pool is closed")
	errPageClosed = errors.New("channel page is closed")
)

// pageEntry is one channel page. Its mu serializes every operation on that
// page: Playwright page objects are not safe for concurrent use. Different
// entries are different pages in one BrowserContext and may run concurrently.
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

// pageFactory builds a ready channel page. Production uses newPageEntry; tests
// inject a fake so the pool can be exercised without a browser.
type pageFactory func(ctx context.Context, channelURL string) (*pageEntry, error)

// pagePool holds one page per channel, keyed by normalized channel URL (or by
// channel id when the URL parses). It ensures at most one page per key is being
// created or reused at a time and pins entries returned by acquire against
// eviction until release.
type pagePool struct {
	mu      sync.Mutex
	entries map[string]*pageEntry
	closed  bool
	factory pageFactory
	now     func() time.Time
}

func newPagePool(factory pageFactory) *pagePool {
	return &pagePool{
		entries: make(map[string]*pageEntry),
		factory: factory,
		now:     time.Now,
	}
}

// poolKey normalizes a channel URL to its channel id when possible, otherwise
// to the trimmed URL.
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

// reset closes the pool and every tracked page. Pages still being created are
// waited on: their creator notices the pool is closed and closes what it built.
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
			<-ready
			continue
		}
		_ = e.closePage()
	}
}
