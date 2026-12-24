// Package discord ports Discord's REST API layer and message types.
//
// Reads need server truth rather than whatever happens to be on screen, and the
// UI routes for editing and deleting depend on hover menus that are far more
// brittle, so those go through the API too. Rate limits are honoured via
// `retry_after`.
package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/utils"
)

const (
	apiBaseURL     = "https://discord.com/api/v9"
	apiTimeout     = 20 * time.Second
	defaultRetries = 3
	rateLimitCap   = 10.0
	rateLimitPad   = 0.25
	retrySleep     = time.Second
)

// Client is a Discord REST client decoupled from the browser: the session token
// is data on the client rather than something read from a live Playwright page.
//
// HTTP may be nil, in which case a client with a 20s per-request timeout is
// used. A nil Token behaves like Python's "no session token" failure.
type Client struct {
	Token string
	HTTP  *http.Client
}

// CurrentUser is the logged-in account, straight from Discord's /users/@me.
// DisplayName mirrors Python's `display_name`: global_name falling back to
// username.
type CurrentUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	GlobalName  string `json:"global_name"`
	DisplayName string `json:"display_name"`
	Bot         bool   `json:"bot"`
	Email       string `json:"email"`
}

// Request calls Discord's REST API with the client's token.
//
// `path` is relative to https://discord.com/api/v9 (a leading slash is
// optional) and may include a query string. A non-nil `body` is JSON-encoded;
// []byte and json.RawMessage are sent as-is.
//
// Returns the HTTP status, raw JSON response bytes and an error. On failure the
// error is a short human-readable reason rather than an exception, because
// almost every failure here is something a caller wants to report rather than
// crash on (no token, forbidden, 404).
//
// Rate limits are handled rather than raised: on a 429 the response says how
// long to wait, so it waits and retries, up to retries times (3 by default,
// matching api_request).
func (c *Client) Request(ctx context.Context, method, path string, body any) (int, json.RawMessage, error) {
	return c.request(ctx, method, path, body, defaultRetries)
}

func (c *Client) request(ctx context.Context, method, path string, body any, retries int) (int, json.RawMessage, error) {
	if c.Token == "" {
		return 0, nil, errors.New("no session token (not logged in -- run `--login` or check creds.txt)")
	}

	var payload []byte
	if body != nil {
		switch b := body.(type) {
		case []byte:
			payload = b
		case json.RawMessage:
			payload = b
		default:
			encoded, err := json.Marshal(body)
			if err != nil {
				return 0, nil, fmt.Errorf("encode request body: %w", err)
			}
			payload = encoded
		}
	}

	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	endpoint := apiBaseURL + path

	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = &http.Client{Timeout: apiTimeout}
	}

	attempts := retries
	if attempts < 1 {
		attempts = 1
	}
	lastStatus := 0

	for attempt := 0; attempt < attempts; attempt++ {
		reqCtx, cancel := context.WithTimeout(ctx, apiTimeout)
		var bodyReader io.Reader
		if payload != nil {
			bodyReader = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(reqCtx, method, endpoint, bodyReader)
		if err != nil {
			cancel()
			return 0, nil, fmt.Errorf("request failed: %w", err)
		}
		req.Header.Set("Authorization", c.Token)
		req.Header.Set("Content-Type", "application/json")

		resp, err := httpClient.Do(req)
		if err != nil {
			cancel()
			if attempt+1 >= attempts || ctx.Err() != nil {
				return 0, nil, fmt.Errorf("request failed: %w", err)
			}
			// network hiccup, DNS, timeout
			if !sleepCtx(ctx, retrySleep) {
				return 0, nil, fmt.Errorf("request failed: %w", ctx.Err())
			}
			continue
		}
		raw, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		if readErr != nil {
			if attempt+1 >= attempts || ctx.Err() != nil {
				return 0, nil, fmt.Errorf("request failed: %w", readErr)
			}
			if !sleepCtx(ctx, retrySleep) {
				return 0, nil, fmt.Errorf("request failed: %w", ctx.Err())
			}
			continue
		}
		lastStatus = resp.StatusCode

		if resp.StatusCode == http.StatusTooManyRequests {
			// Discord rate limits per route; backing off is the only option.
			wait := 1.0
			var rl struct {
				RetryAfter *float64 `json:"retry_after"`
			}
			if json.Unmarshal(raw, &rl) == nil && rl.RetryAfter != nil {
				wait = *rl.RetryAfter
			}
			if wait > rateLimitCap {
				wait = rateLimitCap
			}
			if !sleepCtx(ctx, time.Duration((wait+rateLimitPad)*float64(time.Second))) {
				return lastStatus, nil, fmt.Errorf("request failed: %w", ctx.Err())
			}
			continue
		}

		if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusNoContent {
			if len(bytes.TrimSpace(raw)) == 0 {
				return resp.StatusCode, nil, nil
			}
			return resp.StatusCode, json.RawMessage(raw), nil
		}

		reason := strings.TrimSpace(truncateRunes(string(raw), 200))
		switch resp.StatusCode {
		case http.StatusUnauthorized:
			reason = "not authorised (session expired?)"
		case http.StatusForbidden:
			reason = "forbidden (missing permissions for this channel)"
		case http.StatusNotFound:
			reason = "not found (unknown channel or message)"
		}
		return resp.StatusCode, nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, reason)
	}

	return lastStatus, nil, errors.New("gave up after repeated rate limiting")
}

// APIMessages fetches recent messages straight from Discord's API (read-only).
//
// Returns an error when no token is available or the request fails, so callers
// can fall back to reading the DOM.
//
// A 429 is waited out rather than reported as failure. That distinction
// matters: this is used for polling, and treating a rate limit as "the message
// is not there" turns a transient limit into a permanently blind reader --
// every subsequent poll sees nothing and reports failure for work that actually
// succeeded.
//
// Python's `wait_token_s` indirection lives on the caller side here (see
// WaitForToken / WaitUntilAuthenticated) because the token is decoupled from
// the browser. Retries mirror api_messages: two total attempts.
func (c *Client) APIMessages(ctx context.Context, channelID any, limit int) ([]APIMessage, error) {
	if limit <= 0 {
		limit = 10
	}
	path := fmt.Sprintf("/channels/%v/messages?limit=%d", channelID, limit)
	status, data, err := c.request(ctx, http.MethodGet, path, nil, 2)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", status)
	}
	var msgs []APIMessage
	if err := json.Unmarshal(data, &msgs); err != nil {
		return nil, fmt.Errorf("decode messages: %w", err)
	}
	return msgs, nil
}

// WhoAmI returns the logged-in account, straight from Discord.
//
// Handy for matching messages you sent yourself, since the DOM shows display
// names while the API keys on the account id. The bool is false when the
// request fails or the payload is not a JSON object.
func (c *Client) WhoAmI(ctx context.Context) (CurrentUser, bool) {
	status, data, err := c.Request(ctx, http.MethodGet, "/users/@me", nil)
	if err != nil || status != http.StatusOK || len(data) == 0 {
		return CurrentUser{}, false
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		return CurrentUser{}, false
	}
	str := func(key string) string {
		if v, ok := raw[key].(string); ok {
			return v
		}
		return ""
	}
	username := str("username")
	globalName := str("global_name")
	displayName := globalName
	if displayName == "" {
		displayName = username
	}
	bot, _ := raw["bot"].(bool)
	return CurrentUser{
		ID:          str("id"),
		Username:    username,
		GlobalName:  globalName,
		DisplayName: displayName,
		Bot:         bot,
		Email:       str("email"),
	}, true
}

// MyMessages returns recent messages in a channel that were sent by the
// logged-in account.
//
// Same shape as every other reader -- the API's payload is flattened, so
// `author` is a display name and not a nested object. Invalid channel
// references return an error (Python raises ValueError); API failures collapse
// to an empty slice like Python's `api_messages(...) or []`.
func (c *Client) MyMessages(ctx context.Context, channelOrURL any, limit int) ([]Message, error) {
	channelID, ok := utils.ChannelIDOf(channelOrURL)
	if !ok || channelID == "" {
		return nil, fmt.Errorf("not a channel id or URL: %v", channelOrURL)
	}
	if limit <= 0 {
		limit = 50
	}
	me, ok := c.WhoAmI(ctx)
	if !ok {
		return []Message{}, nil
	}
	raw, err := c.APIMessages(ctx, channelID, limit)
	if err != nil {
		raw = nil
	}
	out := make([]Message, 0)
	for i := range raw {
		if raw[i].Author != nil && raw[i].Author.ID == me.ID {
			out = append(out, FlattenAPIMessage(raw[i]))
		}
	}
	return out, nil
}

// APIHistory walks a channel's history through the API, oldest first.
//
// Discord returns at most 100 messages per request and pages backwards from
// an id, so this walks `before` until it has `limit` messages or runs out.
// Pagination is paced (default delay 0.6s, matching delay_s) to stay clear of
// rate limits. pageSize <= 0 defaults to 100; delay < 0 defaults to 600ms, while
// delay == 0 means no sleep.
//
// Unlike the DOM reader this is not bounded by what has been rendered, and
// each message carries what the API records (attachments, reactions, edited
// timestamps, raw mention markup).
func (c *Client) APIHistory(ctx context.Context, channelOrURL any, limit, pageSize int, delay time.Duration) ([]Message, error) {
	channelID, ok := utils.ChannelIDOf(channelOrURL)
	if !ok || channelID == "" {
		return nil, fmt.Errorf("not a channel id or URL: %v", channelOrURL)
	}
	if limit <= 0 {
		return []Message{}, nil
	}
	if pageSize <= 0 {
		pageSize = 100
	}
	if delay < 0 {
		delay = 600 * time.Millisecond
	}

	collected := make([]Message, 0)
	before := ""

	for len(collected) < limit {
		want := pageSize
		if remaining := limit - len(collected); remaining < want {
			want = remaining
		}
		params := url.Values{}
		params.Set("limit", strconv.Itoa(want))
		if before != "" {
			params.Set("before", before)
		}
		path := fmt.Sprintf("/channels/%s/messages?%s", channelID, params.Encode())

		status, data, err := c.Request(ctx, http.MethodGet, path, nil)
		if err != nil || status != http.StatusOK || len(data) == 0 {
			break
		}
		var raw []APIMessage
		if err := json.Unmarshal(data, &raw); err != nil || len(raw) == 0 {
			break
		}

		for i := range raw {
			collected = append(collected, FlattenAPIMessage(raw[i]))
		}
		if len(raw) < want {
			break
		}

		before = raw[len(raw)-1].ID
		if before == "" {
			break
		}
		if delay > 0 && !sleepCtx(ctx, delay) {
			return collected, ctx.Err()
		}
	}

	// Python: collected.sort(key=lambda m: int(m["id"]))
	sort.SliceStable(collected, func(i, j int) bool {
		return parseID(collected[i].ID) < parseID(collected[j].ID)
	})
	return collected, nil
}

// LocalToken reads Discord's auth token from the page's localStorage, if
// present.
//
// Retried briefly, because a single sample is unreliable: `page.Evaluate`
// throws while the page is mid-navigation, and the token only exists once the
// client has hydrated. One failed read would otherwise be reported as "not
// logged in", and callers act on that (refusing to edit or delete a message,
// for instance).
func LocalToken(page playwright.Page) string {
	const (
		attempts = 3
		delayMs  = 250
	)
	if page == nil {
		return ""
	}
	for attempt := 0; attempt < attempts; attempt++ {
		raw, err := page.Evaluate("() => localStorage.getItem('token')")
		if err == nil && raw != nil {
			if s, ok := raw.(string); ok {
				// Python: str(raw).strip('"')
				if token := strings.Trim(s, "\""); token != "" {
					return token
				}
			}
		}
		if attempt+1 < attempts {
			page.WaitForTimeout(delayMs)
		}
	}
	return ""
}

// WaitForToken waits for the token to reach localStorage, rather than sampling
// once.
//
// The client is authenticated by cookie *before* it is authenticated by
// token: right after a navigation the session is genuinely usable -- the
// channel renders and the composer takes text -- but the token has not been
// written yet. A single read therefore reports "not logged in" for a session
// that is perfectly fine, and everything built on the API (editing, deleting,
// reacting, whoami) fails with a login error that does not exist.
//
// Returns "" only once the budget is spent, so a caller can still tell a real
// login problem from a slow one.
func WaitForToken(page playwright.Page, timeout, poll time.Duration) string {
	if poll <= 0 {
		poll = 400 * time.Millisecond
	}
	var waited time.Duration
	for {
		if token := LocalToken(page); token != "" {
			return token
		}
		if waited >= timeout {
			return ""
		}
		if page == nil {
			return ""
		}
		page.WaitForTimeout(float64(poll.Milliseconds()))
		waited += poll
	}
}

// WaitUntilAuthenticated waits until the session's token actually works, not
// merely exists.
//
// A restored session carries a token that Discord has since rotated, and it
// sits in localStorage before the client refreshes it. So `has_token` can be
// true while nothing is usable yet, and trusting it means navigating to a
// channel that never renders. An API call is the only honest check.
//
// poll defaults to 800ms when <= 0. The token is re-read on each probe because
// Discord rotates it after the page hydrates.
func WaitUntilAuthenticated(ctx context.Context, page playwright.Page, timeout, poll time.Duration) bool {
	if poll <= 0 {
		poll = 800 * time.Millisecond
	}
	var waited time.Duration
	for {
		if ctx.Err() != nil {
			return false
		}
		if token := LocalToken(page); token != "" {
			c := &Client{Token: token}
			if _, ok := c.WhoAmI(ctx); ok {
				return true
			}
		}
		if waited >= timeout {
			return false
		}
		if page == nil {
			return false
		}
		page.WaitForTimeout(float64(poll.Milliseconds()))
		waited += poll
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func parseID(id string) int64 {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return 0
	}
	return n
}
