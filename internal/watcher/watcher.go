// Package watcher polls a channel for new and edited messages.
//
// It is a port of discordlib/watcher.py. Playwright pages are not safe for
// concurrent use, so WatchChannel runs its whole poll loop on the calling
// goroutine; cancellation goes through context.Context instead of a worker
// goroutine touching the page.
package watcher

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/constants"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/reading"
	"github.com/uexeduck/camodisc/internal/utils"
)

const (
	defaultInterval        = 2 * time.Second
	defaultPollLimit       = 50
	defaultBaselineTimeout = 5 * time.Second
	defaultGotoTimeoutS    = 45
	maxObserverTick        = 250 * time.Millisecond
)

// Options configures WatchChannel. The zero value is usable: Source defaults
// to "dom", PinToBottom to true, and timing/count limits use Python's defaults.
type Options struct {
	// URL, when non-empty, is navigated to before watching. Source="api"
	// requires a URL (or channel id) that resolves to a channel.
	URL string

	// Source is "dom" (default) or "api".
	Source string

	// Interval is the pause between polls. Defaults to 2s.
	Interval time.Duration

	// Duration, when positive, stops the watch after this long. Zero means no
	// time limit (watch until the context is cancelled).
	Duration time.Duration

	// IncludeExisting also fires OnMessage for the baseline messages.
	IncludeExisting bool

	// PinToBottom scrolls the DOM view to the newest message before each poll
	// so new messages stay rendered. Nil defaults to true.
	PinToBottom *bool

	// UseObserver enables the MutationObserver fast path for Source="dom".
	// Nil defaults to true. When on, the watcher watches the message list for
	// DOM changes and polls early when one lands; the normal Interval poll
	// still runs as a safety fallback, and observer failures silently fall
	// back to pure polling. It has no effect on Source="api".
	UseObserver *bool

	// PollLimit is how many messages one poll considers. Defaults to 50.
	PollLimit int

	// BaselineTimeout bounds how long the baseline waits for the channel to
	// render. Defaults to 5s.
	BaselineTimeout time.Duration

	// Client supplies the REST client for Source="api".
	Client *discord.Client

	// OnMessage fires once per new message, oldest first within a poll.
	OnMessage func(msg discord.Message)

	// OnEdit fires once per edit with the previous and current sightings,
	// oldest first within a poll.
	OnEdit func(before, after discord.Message)

	// OnDelete is present for callback parity with the broader API, but the
	// Python watcher has no deletion signal (a windowed poll cannot tell a
	// deleted message from one that simply scrolled out), so it is never fired.
	OnDelete func(msg discord.Message)

	// OnError receives transient poll failures; the watch keeps running.
	OnError func(err error)
}

// MessageChanged reports whether a message has been edited between two
// sightings.
//
// Content is the obvious signal. The edited timestamp is checked too, because
// it catches edits that leave the text alone (a message whose only content is
// an attachment, say) and is authoritative when the API supplied it.
func MessageChanged(before, after discord.Message) bool {
	if utils.Norm(before.Content) != utils.Norm(after.Content) {
		return true
	}
	if !embedsEqual(before.Embeds, after.Embeds) {
		// A bot editing its embed usually leaves the text alone (there may not
		// be any), so the embed itself is the signal.
		return true
	}
	return after.EditedTimestamp != "" && after.EditedTimestamp != before.EditedTimestamp
}

// embedsEqual compares embeds like Python's `before.get("embeds") !=
// after.get("embeds")`, treating a nil slice and an empty slice as equal.
func embedsEqual(a, b []discord.Embed) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.Title != y.Title ||
			x.Description != y.Description ||
			x.URL != y.URL ||
			x.Type != y.Type ||
			x.Author != y.Author ||
			len(x.Fields) != len(y.Fields) {
			return false
		}
		for j := range x.Fields {
			if x.Fields[j] != y.Fields[j] {
				return false
			}
		}
	}
	return true
}

// WatchChannel watches a channel and calls back on every new and edited
// message, returning the final map of message id to last seen message.
//
// Both callbacks are invoked on the calling goroutine, oldest first within a
// poll, so a burst of messages arrives in the order it was sent.
//
// Source decides how messages are read:
//
//   - "dom" (default) reads the rendered message list. Free and instant, with
//     no API quota to burn, and it sees edits because Discord re-renders the
//     text. It only sees rendered messages, which is why PinToBottom defaults
//     to true.
//   - "api" polls Discord's REST API. Slower and rate limited (handled, not
//     raised), but it is server truth: nothing scrolls past it between polls,
//     and it reports edits accurately via the edited timestamp.
//
// The baseline is taken before events start firing, waiting up to
// BaselineTimeout for the channel to render. OnMessage then only fires for ids
// newer than the newest one seen at baseline, so older history mounted by the
// DOM as it scrolls is not reported as new. IncludeExisting is unaffected: it
// fires for the baseline itself.
//
// The loop runs on the calling goroutine until ctx is cancelled, Duration
// elapses, or the page/client fails on the baseline. Playwright's sync API is
// not thread safe, so do not call this from another goroutine while driving
// the page elsewhere; cancel the context instead of stopping from outside.
func WatchChannel(ctx context.Context, page playwright.Page, opts Options) (map[string]discord.Message, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	source := opts.Source
	if source == "" {
		source = "dom"
	}
	if source != "dom" && source != "api" {
		return nil, fmt.Errorf("source must be 'dom' or 'api', not %q", source)
	}

	interval := opts.Interval
	if interval <= 0 {
		interval = defaultInterval
	}
	pollLimit := opts.PollLimit
	if pollLimit <= 0 {
		pollLimit = defaultPollLimit
	}
	baselineTimeout := opts.BaselineTimeout
	if baselineTimeout <= 0 {
		baselineTimeout = defaultBaselineTimeout
	}
	pinToBottom := opts.PinToBottom == nil || *opts.PinToBottom

	if opts.URL != "" {
		if err := reading.GotoChannel(page, opts.URL, reading.GotoChannelOptions{TimeoutS: defaultGotoTimeoutS}); err != nil {
			return nil, err
		}
	}
	var channelID string
	if opts.URL != "" {
		channelID, _ = utils.ChannelIDOf(opts.URL)
	}
	if source == "api" && channelID == "" {
		return nil, errors.New("source='api' needs a channel URL (or channel id)")
	}
	if source == "api" && opts.Client == nil {
		return nil, errors.New("source='api' needs a discord.Client")
	}

	poll := func() ([]discord.Message, error) {
		if source == "api" {
			// Polling, so the interval itself is the retry (Python wait_token_s=0).
			msgs, err := opts.Client.APIMessages(ctx, channelID, pollLimit)
			if err != nil {
				return nil, err
			}
			flat := make([]discord.Message, 0, len(msgs))
			for i := range msgs {
				flat = append(flat, discord.FlattenAPIMessage(msgs[i]))
			}
			sort.SliceStable(flat, func(i, j int) bool {
				return parseID(flat[i].ID) < parseID(flat[j].ID)
			})
			return flat, nil
		}
		if pinToBottom {
			// Keeping the newest messages rendered is what makes a DOM watcher
			// reliable; otherwise a scrolled-up view misses them entirely.
			if _, err := reading.ScrollMessagesToBottom(page); err != nil {
				return nil, err
			}
		}
		return reading.ReadMessages(page, &pollLimit)
	}

	seen := make(map[string]discord.Message)

	// Seed the baseline. A single poll is not enough: straight after a
	// navigation the rendered list is frequently still empty, which would make
	// every existing message look new on the next poll. So wait for the channel
	// to actually render -- if it is genuinely empty, the deadline just expires.
	deadline := time.Now().Add(baselineTimeout)
	var existing []discord.Message
	for {
		msgs, err := poll()
		if err != nil {
			return seen, err
		}
		existing = msgs
		if len(existing) > 0 || !time.Now().Before(deadline) {
			break
		}
		if err := sleepCtx(ctx, interval); err != nil {
			return seen, err
		}
	}

	// Ids are snowflakes, so the newest one at baseline is a clean watermark:
	// anything at or below it was already history when the watch began.
	var baselineNewest int64
	for i := range existing {
		msg := &existing[i]
		if msg.ID == "" {
			continue
		}
		seen[msg.ID] = *msg
		if id := parseID(msg.ID); id > baselineNewest {
			baselineNewest = id
		}
		if opts.IncludeExisting && opts.OnMessage != nil {
			opts.OnMessage(*msg)
		}
	}

	// Fast path: a MutationObserver on the rendered message list flips a
	// window flag on DOM changes, so the wait below can poll early instead of
	// sitting out the full interval. It is only a latency optimization: the
	// normal interval poll still runs, and any observer failure silently
	// leaves the loop in pure-poll mode.
	useObserver := source == "dom" && (opts.UseObserver == nil || *opts.UseObserver)
	observerActive := false
	observerDisabled := false
	if useObserver {
		defer func() { _ = disconnectObserver(page) }()
		if installed, err := installObserver(page); err != nil {
			observerDisabled = true
		} else if installed {
			observerActive = true
		}
	}
	tick := observerTick(interval)

	started := time.Now()
	for {
		if err := ctx.Err(); err != nil {
			return seen, err
		}
		if opts.Duration > 0 && time.Since(started) >= opts.Duration {
			break
		}

		if observerActive {
			remaining := interval
			dirty := false
			for {
				decision := waitTick(remaining, dirty, tick)
				if decision.pollNow {
					break
				}
				if err := sleepCtx(ctx, decision.sleep); err != nil {
					return seen, err
				}
				remaining -= decision.sleep
				// A failed dirty read is ignored: the interval poll below is
				// still the source of truth.
				dirty, _ = readAndClearDirty(page)
			}
		} else {
			if err := sleepCtx(ctx, interval); err != nil {
				return seen, err
			}
		}

		// The selector may not be rendered yet on the first attempt; retry
		// installing the observer on each poll until it appears.
		if useObserver && !observerActive && !observerDisabled {
			if installed, err := installObserver(page); err != nil {
				observerDisabled = true
			} else if installed {
				observerActive = true
			}
		}

		current, err := poll()
		if err != nil {
			// A transient read failure must not kill the watch.
			if opts.OnError != nil {
				opts.OnError(err)
			}
			continue
		}

		for i := range current {
			msg := &current[i]
			if msg.ID == "" {
				continue
			}
			before, ok := seen[msg.ID]
			if !ok {
				seen[msg.ID] = *msg
				if parseID(msg.ID) <= baselineNewest {
					// Older than everything present at baseline, so it is
					// history that only just got rendered (the DOM mounts more
					// of the channel as you scroll). Not a new message.
					continue
				}
				if opts.OnMessage != nil {
					opts.OnMessage(*msg)
				}
			} else {
				if opts.OnEdit != nil && MessageChanged(before, *msg) {
					opts.OnEdit(before, *msg)
				}
				seen[msg.ID] = *msg
			}
		}
	}

	return seen, nil
}

// installObserverScript attaches one MutationObserver to the message list and
// sets window.__camodiscDirty (plus a counter) on any subtree mutation. Installing
// is idempotent: an existing window.__camodiscObserver is reused. It returns
// true when the observer is installed, false when the selector is not in the
// DOM yet.
const installObserverScript = `sel => {
  if (window.__camodiscObserver) return true;
  const el = document.querySelector(sel);
  if (!el) return false;
  window.__camodiscDirty = false;
  window.__camodiscDirtyCount = 0;
  const obs = new MutationObserver(() => {
    window.__camodiscDirty = true;
    window.__camodiscDirtyCount = (window.__camodiscDirtyCount || 0) + 1;
  });
  obs.observe(el, {subtree: true, childList: true, characterData: true});
  window.__camodiscObserver = obs;
  return true;
}`

const readDirtyScript = `() => {
  if (!window.__camodiscDirty) return false;
  window.__camodiscDirty = false;
  return true;
}`

const disconnectObserverScript = `() => {
  if (window.__camodiscObserver) {
    try { window.__camodiscObserver.disconnect(); } catch (e) {}
    window.__camodiscObserver = null;
  }
  window.__camodiscDirty = false;
  return true;
}`

// installObserver installs the page-side MutationObserver. An evaluate error is
// returned so the caller can disable the fast path; a missing selector is
// reported as (false, nil) so the caller can retry on later polls.
func installObserver(page playwright.Page) (bool, error) {
	v, err := page.Evaluate(installObserverScript, constants.MessageListSelector)
	if err != nil {
		return false, err
	}
	installed, _ := v.(bool)
	return installed, nil
}

// readAndClearDirty reads and clears the observer's dirty flag. Any error is
// returned for the caller to ignore; pure polling remains authoritative.
func readAndClearDirty(page playwright.Page) (bool, error) {
	v, err := page.Evaluate(readDirtyScript)
	if err != nil {
		return false, err
	}
	dirty, _ := v.(bool)
	return dirty, nil
}

// disconnectObserver detaches the page-side observer on watch exit.
func disconnectObserver(page playwright.Page) error {
	_, err := page.Evaluate(disconnectObserverScript)
	return err
}

// observerTick returns the short wait used between observer dirty checks:
// min(interval/4, 250ms).
func observerTick(interval time.Duration) time.Duration {
	t := interval / 4
	if t > maxObserverTick {
		t = maxObserverTick
	}
	if t <= 0 {
		return interval
	}
	return t
}

// tickDecision is the outcome of one observer wait tick.
type tickDecision struct {
	pollNow bool
	sleep   time.Duration
}

// waitTick decides how the observer wait loop proceeds. remaining is the time
// left until the next scheduled interval poll and dirty is the observer flag.
// A dirty flag or an expired interval polls immediately; otherwise the loop
// sleeps one more short tick (never past the interval).
func waitTick(remaining time.Duration, dirty bool, tick time.Duration) tickDecision {
	if dirty || remaining <= 0 {
		return tickDecision{pollNow: true}
	}
	sleep := tick
	if sleep <= 0 || sleep > remaining {
		sleep = remaining
	}
	return tickDecision{sleep: sleep}
}

// sleepCtx waits d or until ctx is done, without touching the page.
func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// parseID parses a snowflake id, returning 0 for non-numeric input.
func parseID(id string) int64 {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return 0
	}
	return n
}
