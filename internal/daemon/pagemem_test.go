package daemon

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func newTTLPool() (*pagePool, *fakePoolStats, *time.Time) {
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
	now := time.Unix(1700000000, 0)
	p.now = func() time.Time { return now }
	return p, st, &now
}

func TestPoolIdleTTLEvictsOldOnAcquire(t *testing.T) {
	p, st, clock := newTTLPool()
	ctx := context.Background()

	old, err := p.acquire(ctx, "old")
	if err != nil {
		t.Fatalf("acquire old: %v", err)
	}
	p.release(old)

	locked, err := p.acquire(ctx, "locked")
	if err != nil {
		t.Fatalf("acquire locked: %v", err)
	}

	mutexHeld, err := p.acquire(ctx, "mutex-held")
	if err != nil {
		t.Fatalf("acquire mutex-held: %v", err)
	}
	p.release(mutexHeld)
	mutexHeld.mu.Lock()
	defer mutexHeld.mu.Unlock()

	// Keep "recent" inside the TTL window when the final acquire sweeps.
	*clock = clock.Add(4 * time.Minute)
	recent, err := p.acquire(ctx, "recent")
	if err != nil {
		t.Fatalf("acquire recent: %v", err)
	}
	p.release(recent)
	if got := st.counts(st.closed, "old"); got != 0 {
		t.Fatalf("closed[old] = %d after 4m, want 0", got)
	}

	*clock = clock.Add(2 * time.Minute)
	trigger, err := p.acquire(ctx, "trigger")
	if err != nil {
		t.Fatalf("acquire trigger: %v", err)
	}
	p.release(trigger)

	if got := st.counts(st.closed, "old"); got != 1 {
		t.Fatalf("closed[old] = %d, want 1 (idle > TTL)", got)
	}
	if got := st.counts(st.closed, "recent"); got != 0 {
		t.Fatalf("closed[recent] = %d, want 0 (within TTL)", got)
	}
	if got := st.counts(st.closed, "locked"); got != 0 {
		t.Fatalf("closed[locked] = %d, want 0 (refs held)", got)
	}
	if got := st.counts(st.closed, "mutex-held"); got != 0 {
		t.Fatalf("closed[mutex-held] = %d, want 0 (page mutex held)", got)
	}

	p.mu.Lock()
	_, oldPresent := p.entries["old"]
	_, lockedPresent := p.entries["locked"]
	_, mutexHeldPresent := p.entries["mutex-held"]
	_, recentPresent := p.entries["recent"]
	p.mu.Unlock()
	if oldPresent {
		t.Fatal("old entry still in pool after idle eviction")
	}
	if !lockedPresent || !mutexHeldPresent || !recentPresent {
		t.Fatalf("unexpected survivor state: locked=%v mutexHeld=%v recent=%v",
			lockedPresent, mutexHeldPresent, recentPresent)
	}

	p.release(locked)
}

func TestPoolIdleTTLDisabledKeepsOldEntries(t *testing.T) {
	p, st, clock := newTTLPool()
	p.idleTTL = 0
	ctx := context.Background()

	old, err := p.acquire(ctx, "old")
	if err != nil {
		t.Fatalf("acquire old: %v", err)
	}
	p.release(old)

	*clock = clock.Add(100 * time.Hour)
	trigger, err := p.acquire(ctx, "trigger")
	if err != nil {
		t.Fatalf("acquire trigger: %v", err)
	}
	p.release(trigger)

	if got := st.counts(st.closed, "old"); got != 0 {
		t.Fatalf("closed[old] = %d with TTL disabled, want 0", got)
	}
	p.mu.Lock()
	_, oldPresent := p.entries["old"]
	p.mu.Unlock()
	if !oldPresent {
		t.Fatal("old entry evicted with TTL disabled")
	}
}

func TestLiveOpsIdleTTLFromOptions(t *testing.T) {
	if DefaultIdlePageTTL != 5*time.Minute {
		t.Fatalf("DefaultIdlePageTTL = %v, want 5m", DefaultIdlePageTTL)
	}
	cases := []struct {
		name string
		in   time.Duration
		want time.Duration
	}{
		{name: "zero-default", in: 0, want: DefaultIdlePageTTL},
		{name: "negative-disabled", in: -time.Second, want: 0},
		{name: "explicit", in: 10 * time.Second, want: 10 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ops := newLiveOpsWithIdleTTL(nil, nil, tc.in).(*liveOps)
			if ops.pool.idleTTL != tc.want {
				t.Fatalf("pool.idleTTL = %v, want %v", ops.pool.idleTTL, tc.want)
			}
		})
	}
}

func TestDebugMemoryPagesEndpointAuthAndShape(t *testing.T) {
	srv, ts := newTestServer(t, &fakeOps{})

	resp, _ := doJSON(t, ts, http.MethodGet, "/debug/memory", "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status without token = %d, want 401", resp.StatusCode)
	}
	resp, _ = doJSON(t, ts, http.MethodGet, "/debug/memory", "wrong-token", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status with wrong token = %d, want 401", resp.StatusCode)
	}

	resp, out := doJSON(t, ts, http.MethodGet, "/debug/memory", srv.Token(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status with token = %d, want 200", resp.StatusCode)
	}
	pages, ok := out["pages"].([]any)
	if !ok {
		t.Fatalf("pages = %#v, want array", out["pages"])
	}
	if len(pages) != 0 {
		t.Fatalf("pages length = %d, want 0 for fake ops", len(pages))
	}
	if v, ok := out["idleEvictable"].(float64); !ok || v != 0 {
		t.Fatalf("idleEvictable = %#v, want 0", out["idleEvictable"])
	}
}

func TestDebugMemoryPagesFromMeasurerSeam(t *testing.T) {
	ops := newLiveOpsWithIdleTTL(nil, nil, 0).(*liveOps)
	ops.pool.factory = func(ctx context.Context, channelURL string) (*pageEntry, error) {
		return &pageEntry{closeFn: func() error { return nil }}, nil
	}
	clock := time.Unix(1700000000, 0)
	ops.pool.now = func() time.Time { return clock }
	ctx := context.Background()

	measure := func(key string) (*pageEntry, error) {
		e, err := ops.pool.acquire(ctx, key)
		if err != nil {
			t.Fatalf("acquire %s: %v", key, err)
		}
		return e, nil
	}
	eSmall, err := measure("small")
	if err != nil {
		t.Fatal(err)
	}
	ops.pool.release(eSmall)
	eBig, err := measure("big")
	if err != nil {
		t.Fatal(err)
	}
	ops.pool.release(eBig)
	locked, err := measure("locked")
	if err != nil {
		t.Fatal(err)
	}

	clock = clock.Add(10 * time.Minute)

	calls := 0
	ops.measurePage = func(e *pageEntry) PageMemory {
		calls++
		switch e.key {
		case "small":
			return PageMemory{
				DOMNodes:              10,
				DOMHTMLBytes:          1024,
				Images:                1,
				ImagePixels:           640 * 480,
				ResourceTransferBytes: 2048,
			}
		case "big":
			return PageMemory{
				DOMNodes:              100,
				DOMHTMLBytes:          8192,
				Images:                4,
				ImagePixels:           4000000,
				ResourceTransferBytes: 4096,
			}
		}
		return PageMemory{}
	}

	srv, ts := newTestServer(t, ops)
	resp, out := doJSON(t, ts, http.MethodGet, "/debug/memory", srv.Token(), nil)
	ops.pool.release(locked)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if calls != 2 {
		t.Fatalf("measure calls = %d, want 2 (locked page skipped)", calls)
	}

	pages, ok := out["pages"].([]any)
	if !ok || len(pages) != 3 {
		t.Fatalf("pages = %#v, want 3 entries", out["pages"])
	}
	first, _ := pages[0].(map[string]any)
	if first["key"] != "big" {
		t.Fatalf("pages[0].key = %v, want big (sorted by DOMHTMLBytes desc)", first["key"])
	}
	if v, _ := first["domHTMLBytes"].(float64); v != 8192 {
		t.Fatalf("pages[0].domHTMLBytes = %v, want 8192", first["domHTMLBytes"])
	}
	for _, key := range []string{
		"key",
		"url",
		"idleSeconds",
		"domNodes",
		"domHTMLBytes",
		"images",
		"imagePixels",
		"resourceTransferBytes",
		"locked",
	} {
		if _, ok := first[key]; !ok {
			t.Errorf("page entry missing field %q: %v", key, first)
		}
	}
	if v, _ := first["idleSeconds"].(float64); v < 599 || v > 601 {
		t.Fatalf("pages[0].idleSeconds = %v, want ~600", first["idleSeconds"])
	}
	if lockedVal, _ := first["locked"].(bool); lockedVal {
		t.Fatalf("pages[0].locked = true, want false")
	}

	second, _ := pages[1].(map[string]any)
	if second["key"] != "small" {
		t.Fatalf("pages[1].key = %v, want small", second["key"])
	}
	last, _ := pages[2].(map[string]any)
	if last["key"] != "locked" {
		t.Fatalf("pages[2].key = %v, want locked", last["key"])
	}
	if lockedVal, _ := last["locked"].(bool); !lockedVal {
		t.Fatalf("pages[2].locked = false, want true")
	}
	if v, _ := last["domHTMLBytes"].(float64); v != 0 {
		t.Fatalf("locked page domHTMLBytes = %v, want 0", last["domHTMLBytes"])
	}
	if v, _ := out["idleEvictable"].(float64); v != 2 {
		t.Fatalf("idleEvictable = %v, want 2", out["idleEvictable"])
	}
	if v, _ := out["pooledPages"].(float64); v != 3 {
		t.Fatalf("pooledPages = %v, want 3", out["pooledPages"])
	}
}
