// Package telemetry collects production timing and network telemetry for the
// browser and daemon layers.
//
// The collector is deliberately privacy-preserving: request handlers extract
// only the method, host, path, sorted query parameter names, resource type and
// timestamps. Headers, bodies, cookies and tokens are never stored; POST event
// records keep only the body byte count.
package telemetry

import (
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mxschmitt/playwright-go"
)

const (
	maxEndpointRecords = 2000
	maxFailures        = 50
	maxPosts           = 100
	maxPhases          = 100
	maxSummaryTop      = 50
)

// Totals are the collector-wide counters. Started counts every observed
// request (including static ones); Static counts the subset filtered out as
// static assets. Responses and Failed count response/requestfailed events.
type Totals struct {
	Started                 int   `json:"started"`
	Responses               int   `json:"responses"`
	Failed                  int   `json:"failed"`
	Static                  int   `json:"static"`
	WebSocketFramesSent     int64 `json:"webSocketFramesSent"`
	WebSocketFramesReceived int64 `json:"webSocketFramesReceived"`
}

// Endpoint is one aggregated non-static endpoint keyed by method, host and
// path (query values are never part of the key).
type Endpoint struct {
	Method       string      `json:"method"`
	Host         string      `json:"host"`
	Path         string      `json:"path"`
	QueryParams  string      `json:"queryParams,omitempty"`
	ResourceType string      `json:"resourceType,omitempty"`
	Count        int         `json:"count"`
	Failures     int         `json:"failures"`
	Posts        int         `json:"posts"`
	Statuses     map[int]int `json:"statuses,omitempty"`
}

// Failure is one failed request. At is RFC3339Nano UTC.
type Failure struct {
	Method string `json:"method"`
	Host   string `json:"host"`
	Path   string `json:"path"`
	At     string `json:"at"`
}

// PostRecord describes one POST to a discord.com/api endpoint. Bytes is the
// request body size; the body itself is never retained.
type PostRecord struct {
	Method      string `json:"method"`
	Host        string `json:"host"`
	Path        string `json:"path"`
	QueryParams string `json:"queryParams,omitempty"`
	Phase       string `json:"phase"`
	Bytes       int    `json:"bytes"`
}

// Phase is one timed operation. The *AtStart fields snapshot the collector
// counters when the phase began. Requests, Responses, Failures and Posts are
// the deltas observed while the phase was open (they include all traffic, not
// only traffic attributed to the phase by name).
type Phase struct {
	Name         string  `json:"name"`
	StartedAt    string  `json:"startedAt"`
	ElapsedMs    float64 `json:"elapsedMs"`
	ReqAtStart   int     `json:"reqAtStart"`
	RespAtStart  int     `json:"respAtStart"`
	FailAtStart  int     `json:"failAtStart"`
	PostsAtStart int     `json:"postsAtStart"`
	Requests     int     `json:"requests"`
	Responses    int     `json:"responses"`
	Failures     int     `json:"failures"`
	Posts        int     `json:"posts"`
}

// WebSocketStats holds connection and frame counts. Frame payloads are never
// stored.
type WebSocketStats struct {
	Connections    int   `json:"connections"`
	FramesSent     int64 `json:"framesSent"`
	FramesReceived int64 `json:"framesReceived"`
}

// Summary is the JSON-serializable snapshot returned by Collector.Summary and
// GET /debug/network.
type Summary struct {
	Enabled     bool           `json:"enabled"`
	Totals      Totals         `json:"totals"`
	Endpoints   []Endpoint     `json:"endpoints"`
	Failures    []Failure      `json:"failures"`
	Posts       []PostRecord   `json:"posts"`
	Phases      []Phase        `json:"phases"`
	WebSocket   WebSocketStats `json:"webSocket"`
	GeneratedAt string         `json:"generatedAt"`
}

type endpointAgg struct {
	method       string
	host         string
	path         string
	queryParams  string
	resourceType string
	count        int
	failures     int
	posts        int
	statuses     map[int]int
}

type phaseEntry struct {
	name       string
	startedAt  time.Time
	reqStart   int
	respStart  int
	failStart  int
	postsStart int
}

// Collector aggregates network and timing telemetry across one or more pages.
// All exported methods are safe for concurrent use and nil-receiver safe.
type Collector struct {
	mu         sync.Mutex
	endpoints  map[string]*endpointAgg
	failures   []Failure
	posts      []PostRecord
	phases     []Phase
	phaseStack []*phaseEntry
	totals     Totals
	postsTotal int

	wsSockets atomic.Int64
	wsSent    atomic.Int64
	wsRecv    atomic.Int64
	attached  sync.Map // playwright.Page -> struct{}
}

// New returns an empty Collector.
func New() *Collector {
	return &Collector{
		endpoints: make(map[string]*endpointAgg),
	}
}

// Attach registers Playwright event handlers on page. It is idempotent per
// page: calling Attach twice for the same page only registers handlers once.
// Only O(1) metadata is extracted synchronously; request bodies are measured
// via the in-memory PostDataBuffer size and never copied or stored. WebSocket
// frame callbacks only increment counters.
func (c *Collector) Attach(page playwright.Page) {
	if c == nil || page == nil {
		return
	}
	if _, loaded := c.attached.LoadOrStore(page, struct{}{}); loaded {
		return
	}
	page.OnRequest(func(req playwright.Request) {
		if req == nil {
			return
		}
		now := time.Now()
		method := req.Method()
		rawURL := req.URL()
		rt := req.ResourceType()
		bodyBytes := 0
		if isPostMethod(method) {
			bodyBytes = postBufferSize(req)
		}
		c.recordRequest(method, rawURL, rt, bodyBytes, now)
	})
	page.OnResponse(func(resp playwright.Response) {
		if resp == nil {
			return
		}
		req := resp.Request()
		if req == nil {
			return
		}
		c.recordResponse(req.Method(), req.URL(), resp.Status(), time.Now())
	})
	page.OnRequestFailed(func(req playwright.Request) {
		if req == nil {
			return
		}
		c.recordFailed(req.Method(), req.URL(), time.Now())
	})
	page.OnWebSocket(func(ws playwright.WebSocket) {
		if ws == nil {
			return
		}
		c.wsSockets.Add(1)
		ws.OnFrameSent(func(payload []byte) {
			_ = payload
			c.wsSent.Add(1)
		})
		ws.OnFrameReceived(func(payload []byte) {
			_ = payload
			c.wsRecv.Add(1)
		})
	})
}

// RecordRequest records one request event without body size. It is the
// low-level core used by Attach and tests.
func (c *Collector) RecordRequest(method, rawURL, resourceType string) {
	if c == nil {
		return
	}
	c.recordRequest(method, rawURL, resourceType, 0, time.Now())
}

// RecordPost records one request event carrying the request body byte count.
// It is equivalent to RecordRequest for POST requests; callers should use one
// or the other, not both, for the same request.
func (c *Collector) RecordPost(method, rawURL string, bodyBytes int) {
	if c == nil {
		return
	}
	c.recordRequest(method, rawURL, "", bodyBytes, time.Now())
}

// RecordResponse records one response event with its HTTP status.
func (c *Collector) RecordResponse(method, rawURL string, status int) {
	if c == nil {
		return
	}
	c.recordResponse(method, rawURL, status, time.Now())
}

// RecordFailed records one failed request event.
func (c *Collector) RecordFailed(method, rawURL string) {
	if c == nil {
		return
	}
	c.recordFailed(method, rawURL, time.Now())
}

// BeginPhase starts a timed phase named name and returns a function that ends
// it and records the elapsed time and counter deltas. Calling the returned
// function more than once is safe (only the first call records).
//
// Nested phases use a stack: the most recently begun phase is the current
// phase and attributes POST records; ending it restores the enclosing phase.
// With no active phase, requests still count in totals and POST records carry
// an empty Phase.
func (c *Collector) BeginPhase(name string) func() {
	if c == nil {
		return func() {}
	}
	entry := &phaseEntry{name: strings.TrimSpace(name), startedAt: time.Now()}
	c.mu.Lock()
	entry.reqStart = c.totals.Started
	entry.respStart = c.totals.Responses
	entry.failStart = c.totals.Failed
	entry.postsStart = c.postsTotal
	c.phaseStack = append(c.phaseStack, entry)
	c.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			end := time.Now()
			c.mu.Lock()
			defer c.mu.Unlock()
			for i := len(c.phaseStack) - 1; i >= 0; i-- {
				if c.phaseStack[i] == entry {
					c.phaseStack = append(c.phaseStack[:i], c.phaseStack[i+1:]...)
					break
				}
			}
			elapsed := float64(end.Sub(entry.startedAt).Microseconds()) / 1000.0
			rec := Phase{
				Name:         entry.name,
				StartedAt:    entry.startedAt.UTC().Format(time.RFC3339Nano),
				ElapsedMs:    elapsed,
				ReqAtStart:   entry.reqStart,
				RespAtStart:  entry.respStart,
				FailAtStart:  entry.failStart,
				PostsAtStart: entry.postsStart,
				Requests:     c.totals.Started - entry.reqStart,
				Responses:    c.totals.Responses - entry.respStart,
				Failures:     c.totals.Failed - entry.failStart,
				Posts:        c.postsTotal - entry.postsStart,
			}
			if len(c.phases) < maxPhases {
				c.phases = append(c.phases, rec)
			}
		})
	}
}

// Summary returns a JSON-marshalable snapshot. Endpoints are the top 50 by
// count (ties broken by method, host, path).
func (c *Collector) Summary() Summary {
	if c == nil {
		return Summary{Enabled: false, GeneratedAt: time.Now().UTC().Format(time.RFC3339Nano), Endpoints: []Endpoint{}, Failures: []Failure{}, Posts: []PostRecord{}, Phases: []Phase{}}
	}
	c.mu.Lock()
	sum := Summary{
		Enabled:   true,
		Totals:    c.totals,
		Endpoints: make([]Endpoint, 0, len(c.endpoints)),
		Failures:  append([]Failure{}, c.failures...),
		Posts:     append([]PostRecord{}, c.posts...),
		Phases:    append([]Phase{}, c.phases...),
		WebSocket: WebSocketStats{
			Connections:    int(c.wsSockets.Load()),
			FramesSent:     c.wsSent.Load(),
			FramesReceived: c.wsRecv.Load(),
		},
		GeneratedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
	sum.Totals.WebSocketFramesSent = sum.WebSocket.FramesSent
	sum.Totals.WebSocketFramesReceived = sum.WebSocket.FramesReceived
	for _, ep := range c.endpoints {
		e := Endpoint{
			Method:       ep.method,
			Host:         ep.host,
			Path:         ep.path,
			QueryParams:  ep.queryParams,
			ResourceType: ep.resourceType,
			Count:        ep.count,
			Failures:     ep.failures,
			Posts:        ep.posts,
		}
		if len(ep.statuses) > 0 {
			e.Statuses = make(map[int]int, len(ep.statuses))
			for code, n := range ep.statuses {
				e.Statuses[code] = n
			}
		}
		sum.Endpoints = append(sum.Endpoints, e)
	}
	c.mu.Unlock()

	sort.Slice(sum.Endpoints, func(i, j int) bool {
		a, b := sum.Endpoints[i], sum.Endpoints[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		if a.Method != b.Method {
			return a.Method < b.Method
		}
		if a.Host != b.Host {
			return a.Host < b.Host
		}
		return a.Path < b.Path
	})
	if len(sum.Endpoints) > maxSummaryTop {
		sum.Endpoints = sum.Endpoints[:maxSummaryTop]
	}
	if sum.Endpoints == nil {
		sum.Endpoints = []Endpoint{}
	}
	return sum
}

func (c *Collector) recordRequest(method, rawURL, resourceType string, bodyBytes int, at time.Time) {
	info := parseURL(rawURL)
	method = normalizeMethod(method)
	static := isStatic(info.host, info.path)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.totals.Started++
	if static {
		c.totals.Static++
		return
	}
	key := endpointKey(method, info.host, info.path)
	ep, ok := c.endpoints[key]
	if !ok {
		if len(c.endpoints) >= maxEndpointRecords {
			return
		}
		ep = &endpointAgg{
			method:       method,
			host:         info.host,
			path:         info.path,
			queryParams:  info.queryParams,
			resourceType: resourceType,
			statuses:     make(map[int]int),
		}
		c.endpoints[key] = ep
	}
	if ep.resourceType == "" && resourceType != "" {
		ep.resourceType = resourceType
	}
	ep.count++
	if isPostMethod(method) && isDiscordAPI(info.host, info.path) {
		ep.posts++
		c.postsTotal++
		if len(c.posts) < maxPosts {
			c.posts = append(c.posts, PostRecord{
				Method:      method,
				Host:        info.host,
				Path:        info.path,
				QueryParams: info.queryParams,
				Phase:       c.currentPhaseLocked(),
				Bytes:       bodyBytes,
			})
		}
	}
	_ = at
}

func (c *Collector) recordResponse(method, rawURL string, status int, at time.Time) {
	info := parseURL(rawURL)
	method = normalizeMethod(method)
	static := isStatic(info.host, info.path)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.totals.Responses++
	if static {
		return
	}
	if ep, ok := c.endpoints[endpointKey(method, info.host, info.path)]; ok {
		ep.statuses[status]++
	}
	_ = at
}

func (c *Collector) recordFailed(method, rawURL string, at time.Time) {
	info := parseURL(rawURL)
	method = normalizeMethod(method)
	static := isStatic(info.host, info.path)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.totals.Failed++
	if static {
		return
	}
	if ep, ok := c.endpoints[endpointKey(method, info.host, info.path)]; ok {
		ep.failures++
	}
	if len(c.failures) < maxFailures {
		c.failures = append(c.failures, Failure{
			Method: method,
			Host:   info.host,
			Path:   info.path,
			At:     at.UTC().Format(time.RFC3339Nano),
		})
	}
}

func (c *Collector) currentPhaseLocked() string {
	if len(c.phaseStack) == 0 {
		return ""
	}
	return c.phaseStack[len(c.phaseStack)-1].name
}

// noteWebSocketFrame is the counter-only test seam for frame events.
func (c *Collector) noteWebSocketFrame(sent bool) {
	if c == nil {
		return
	}
	if sent {
		c.wsSent.Add(1)
		return
	}
	c.wsRecv.Add(1)
}

type urlInfo struct {
	host        string
	path        string
	queryParams string
}

// parseURL extracts host, path and sorted query parameter names only. The
// raw query string (and therefore every query value) is discarded.
func parseURL(raw string) urlInfo {
	u, err := url.Parse(raw)
	if err != nil {
		p := raw
		if i := strings.IndexAny(p, "?#"); i >= 0 {
			p = p[:i]
		}
		return urlInfo{path: p}
	}
	host := u.Host
	path := u.Path
	if path == "" && u.Opaque != "" {
		path = u.Opaque
	}
	keys := make([]string, 0, len(u.Query()))
	for k := range u.Query() {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return urlInfo{
		host:        host,
		path:        path,
		queryParams: strings.Join(keys, ","),
	}
}

func normalizeMethod(method string) string {
	m := strings.ToUpper(strings.TrimSpace(method))
	if m == "" {
		return "GET"
	}
	return m
}

func isPostMethod(method string) bool {
	return strings.EqualFold(strings.TrimSpace(method), "POST")
}

func endpointKey(method, host, path string) string {
	return method + "\x00" + host + "\x00" + path
}

func isStatic(host, path string) bool {
	if strings.Contains(path, "/assets/") || strings.Contains(path, "/cdn-cgi/") {
		return true
	}
	return host == "cdn.discordapp.com" || strings.HasPrefix(host, "cdn.discordapp.com:")
}

func isDiscordAPI(host, path string) bool {
	if !strings.HasPrefix(path, "/api/") {
		return false
	}
	return host == "discord.com" || strings.HasSuffix(host, ".discord.com")
}

func postBufferSize(req playwright.Request) (n int) {
	defer func() {
		if recover() != nil {
			n = 0
		}
	}()
	b, err := req.PostDataBuffer()
	if err != nil {
		return 0
	}
	return len(b)
}
