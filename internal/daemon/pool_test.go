package daemon

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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
	if got := st.counts(st.closed, keys[0]); got != 0 {
		t.Fatalf("closed[key-0] = %d, want 0 (recently used)", got)
	}

	p.mu.Lock()
	_, evictedStillPresent := p.entries[keys[1]]
	_, recentPresent := p.entries[keys[0]]
	n := len(p.entries)
	p.mu.Unlock()
	if evictedStillPresent {
		t.Fatalf("evicted key-1 still in pool")
	}
	if !recentPresent {
		t.Fatalf("recent key-0 missing from pool")
	}
	if n != maxPooledPages {
		t.Fatalf("pool size = %d, want %d", n, maxPooledPages)
	}

	// Reusing the evicted key creates a fresh page.
	eAgain, err := p.acquire(ctx, keys[1])
	if err != nil {
		t.Fatalf("reacquire key-1: %v", err)
	}
	if eAgain == entries[keys[1]] {
		t.Fatalf("evicted key-1 returned old entry")
	}
	p.release(eAgain)
	if got := st.counts(st.created, keys[1]); got != 2 {
		t.Fatalf("created[key-1] = %d, want 2", got)
	}
}

func TestPoolDoesNotEvictLockedEntry(t *testing.T) {
	p, st := newFakePool()
	ctx := context.Background()

	// Hold this entry's page lock for the whole test.
	locked, err := p.acquire(ctx, "key-locked")
	if err != nil {
		t.Fatalf("acquire locked: %v", err)
	}
	for i := 0; i < maxPooledPages-1; i++ {
		key := fmt.Sprintf("idle-%d", i)
		e, err := p.acquire(ctx, key)
		if err != nil {
			t.Fatalf("acquire %s: %v", key, err)
		}
		p.release(e)
	}

	eNew, err := p.acquire(ctx, "key-new")
	if err != nil {
		t.Fatalf("acquire key-new: %v", err)
	}
	p.release(eNew)

	if got := st.counts(st.closed, "key-locked"); got != 0 {
		t.Fatalf("closed[key-locked] = %d, want 0 (entry was locked)", got)
	}
	p.mu.Lock()
	got, ok := p.entries["key-locked"]
	n := len(p.entries)
	p.mu.Unlock()
	if !ok || got != locked {
		t.Fatalf("locked entry was evicted from the pool")
	}
	if n != maxPooledPages {
		t.Fatalf("pool size = %d, want %d", n, maxPooledPages)
	}
	if got := st.counts(st.closed, "idle-0"); got != 1 {
		t.Fatalf("closed[idle-0] = %d, want 1 (LRU idle entry)", got)
	}
	p.release(locked)
}

func TestPoolConcurrentSameKeyCreatesOnePage(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	releaseFactory := make(chan struct{})
	var startOnce sync.Once
	p := newPagePool(func(ctx context.Context, channelURL string) (*pageEntry, error) {
		calls.Add(1)
		startOnce.Do(func() { close(started) })
		<-releaseFactory
		return &pageEntry{closeFn: func() error { return nil }}, nil
	})

	var wg sync.WaitGroup
	entries := make(chan *pageEntry, 2)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e, err := p.acquire(context.Background(), "https://discord.com/channels/1/333")
			if err != nil {
				errs <- err
				return
			}
			entries <- e
		}()
	}
	<-started
	close(releaseFactory)

	var got []*pageEntry
	for i := 0; i < 2; i++ {
		select {
		case err := <-errs:
			t.Fatalf("acquire: %v", err)
		case e := <-entries:
			got = append(got, e)
			p.release(e)
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for pooled page")
		}
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("factory calls = %d, want 1", calls.Load())
	}
	if got[0] != got[1] {
		t.Fatalf("concurrent acquires returned different entries")
	}
}

func TestPoolResetClosesAllPages(t *testing.T) {
	p, st := newFakePool()
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		key := fmt.Sprintf("reset-%d", i)
		e, err := p.acquire(ctx, key)
		if err != nil {
			t.Fatalf("acquire %s: %v", key, err)
		}
		p.release(e)
	}
	p.reset()

	for i := 0; i < 3; i++ {
		key := fmt.Sprintf("reset-%d", i)
		if got := st.counts(st.closed, key); got != 1 {
			t.Fatalf("closed[%s] = %d, want 1", key, got)
		}
	}
	if _, err := p.acquire(ctx, "reset-0"); err != errPoolClosed {
		t.Fatalf("acquire after reset err = %v, want %v", err, errPoolClosed)
	}
	p.mu.Lock()
	n := len(p.entries)
	p.mu.Unlock()
	if n != 0 {
		t.Fatalf("pool entries after reset = %d, want 0", n)
	}
}

func TestPoolResetWaitsForActiveEntry(t *testing.T) {
	p, st := newFakePool()
	ctx := context.Background()
	e, err := p.acquire(ctx, "active")
	if err != nil {
		t.Fatalf("acquire active: %v", err)
	}

	done := make(chan struct{})
	go func() {
		p.reset()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("reset returned while an entry was still locked")
	case <-time.After(20 * time.Millisecond):
	}
	p.release(e)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("reset did not finish after the entry was released")
	}
	if got := st.counts(st.closed, "active"); got != 1 {
		t.Fatalf("closed[active] = %d, want 1", got)
	}
}
