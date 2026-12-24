// Package camodisc drives a real logged-in Discord client in a Camoufox browser.
//
// It is a public facade over the internal browser, reading, messaging, REST,
// watcher, and export packages. Callers need only this package: no Playwright
// types appear in its API.
//
// Basic usage:
//
//	ctx := context.Background()
//	client, err := camodisc.Open(ctx, camodisc.Options{
//		SessionPath: "session.json",
//		CredsPath:   "creds.txt",
//	})
//	if err != nil {
//		log.Fatal(err)
//	}
//	defer client.Close()
//
//	const channelURL = "https://discord.com/channels/<guild>/<channel>"
//	msgs, err := client.Read(ctx, channelURL, 10)
//	if err != nil {
//		log.Fatal(err)
//	}
//	sent, err := client.Send(ctx, channelURL, "hello from camodisc")
//	if err != nil {
//		log.Fatal(err)
//	}
//	fmt.Println(len(msgs), sent.ID)
//
// Open reuses a saved session when possible, logs in from the creds file when
// needed, and never waits for interactive input. Operations are safe for
// concurrent use; different channels run on separate pooled pages.
package camodisc

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/browser"
	"github.com/uexeduck/camodisc/internal/constants"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/export"
	"github.com/uexeduck/camodisc/internal/messaging"
	"github.com/uexeduck/camodisc/internal/reading"
	"github.com/uexeduck/camodisc/internal/telemetry"
	"github.com/uexeduck/camodisc/internal/utils"
	"github.com/uexeduck/camodisc/internal/watcher"
)

// ErrLoginRequired is wrapped by Open when no usable saved session exists.
// Match it with errors.Is or IsLoginRequired; run `camodisc -setup`.
var ErrLoginRequired = browser.ErrLoginRequired

// IsLoginRequired reports whether err wraps ErrLoginRequired.
func IsLoginRequired(err error) bool { return browser.IsLoginRequired(err) }

// Options configures Open. The zero value is fully usable: it resolves the
// default session path (CAMODISC_SESSION_PATH, ./session.json when present, or
// $XDG_DATA_HOME/camodisc/session.json), locates the browser through
// environment overrides, XDG install dirs or PATH, and needs no credentials
// file when the saved session is valid.
type Options struct {
	// SessionPath is the Playwright storage-state file used to reuse a saved
	// login. Empty resolves browser.DefaultSessionPath().
	SessionPath string
	// CredsPath is the key=value credentials file used for a fresh login.
	// Empty defaults to "creds.txt".
	CredsPath string
	// ExecutablePath is the Camoufox binary. Empty falls back to the
	// CAMOUFOX_EXECUTABLE_PATH environment variable, then camoufox/camoucat on
	// PATH.
	ExecutablePath string
	// Headless hides the browser window when true. Nil defaults to false (a
	// visible window, matching the browser package default), which also lets
	// an interactive login prompt be answered.
	Headless *bool
	// Humanize moves the mouse and types like a person.
	Humanize bool
	// Profile selects the browser launch preset (ProfileInteractive by
	// default, or ProfileBot to block images).
	Profile Profile
	// TraceNetwork collects request/response timings and redacted network
	// metadata from pages created by this client.
	TraceNetwork bool
	// DomMode routes message mutations through the Discord web UI instead of
	// direct REST calls: Edit, Delete, Reply, React, Unreact, Pin, Unpin,
	// CreatePoll, VotePoll, and CreateThreadFrom (thread creation requires a
	// source message; CreateThread is rejected in dom-mode). Verification
	// readbacks may still use REST reads. These operations remain REST even in
	// dom-mode: guild and channel listing, search, channel management, invites,
	// webhooks, audit log, DM-open (POST /users/@me/channels), and token
	// refresh.
	DomMode bool
}

// resolvedOptions is Options with defaults applied.
type resolvedOptions struct {
	sessionPath    string
	credsPath      string
	executablePath string
	headless       bool
	humanize       bool
	profile        Profile
	traceNetwork   bool
	domMode        bool
}

func resolveOptions(opts Options) resolvedOptions {
	r := resolvedOptions{
		sessionPath:    opts.SessionPath,
		credsPath:      opts.CredsPath,
		executablePath: opts.ExecutablePath,
		humanize:       opts.Humanize,
		profile:        opts.Profile,
		traceNetwork:   opts.TraceNetwork,
		domMode:        opts.DomMode,
	}
	if r.sessionPath == "" {
		r.sessionPath = browser.DefaultSessionPath()
	}
	if r.credsPath == "" {
		r.credsPath = browser.DefaultCredsPath()
	}
	r.headless = constants.DefaultHeadless
	if opts.Headless != nil {
		r.headless = *opts.Headless
	}
	return r
}

// Open logs in (reusing a saved session when valid) and returns a ready
// Client. It never waits for interactive input; a missing or invalid session
// returns an error wrapping browser.ErrLoginRequired (check with
// browser.IsLoginRequired / setup camodisc). A valid saved session needs no
// options at all: Open(ctx, camodisc.Options{}).
func Open(ctx context.Context, opts Options) (*Client, error) {
	ctx = orBackground(ctx)
	if err := ctx.Err(); err != nil {
		return nil, opError("Open", err)
	}
	r := resolveOptions(opts)

	var col *telemetry.Collector
	if r.traceNetwork {
		col = telemetry.New()
	}
	loginOpts := browser.LoginOptions{
		CredsPath:   r.credsPath,
		Headless:    r.headless,
		Humanize:    r.humanize,
		SessionPath: r.sessionPath,
		// A library has no stdin prompt to wait on.
		NoWait: true,
		Launch: browser.LaunchOptions{
			Humanize:       r.humanize,
			Profile:        r.profile,
			ExecutablePath: r.executablePath,
			Telemetry:      col,
		},
	}
	session, err := browser.LoginFromCreds(loginOpts)
	if err != nil {
		return nil, opError("Open", err)
	}
	client := newClient(session, col)
	client.domMode = r.domMode
	return client, nil
}

// RefreshToken discards the cached REST token and reads a fresh one from the
// browser session. Call it if the token expires or the account changes.
func (c *Client) RefreshToken(ctx context.Context) error {
	const op = "RefreshToken"
	ctx = orBackground(ctx)
	if err := c.preflight(ctx); err != nil {
		return opError(op, err)
	}
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	c.rest = nil
	if _, err := c.readTokenLocked(); err != nil {
		return opError(op, err)
	}
	return nil
}

// WhoAmI returns the logged-in account from Discord's REST API.
func (c *Client) WhoAmI(ctx context.Context) (User, error) {
	const op = "WhoAmI"
	ctx = orBackground(ctx)
	if err := c.preflight(ctx); err != nil {
		return User{}, opError(op, err)
	}
	client, err := c.restClient()
	if err != nil {
		return User{}, opError(op, err)
	}
	user, ok := client.WhoAmI(ctx)
	if !ok {
		return User{}, opError(op, errors.New("could not read the current user from Discord"))
	}
	return user, nil
}

// Read reads the rendered messages of a channel, oldest first. A limit > 0
// keeps the most recent N messages; limit <= 0 returns everything currently
// rendered. Read-only channels without a composer are usable.
func (c *Client) Read(ctx context.Context, channelURL string, limit int) ([]Message, error) {
	const op = "Read"
	ctx = orBackground(ctx)
	msgs, err := withPooledPage(c, ctx, op, channelURL, func(page playwright.Page) ([]discord.Message, error) {
		noComposer := false
		if err := reading.GotoChannel(page, channelURL, reading.GotoChannelOptions{RequireComposer: &noComposer}); err != nil {
			return nil, err
		}
		var lim *int
		if limit > 0 {
			n := limit
			lim = &n
		}
		return reading.ReadMessages(page, lim)
	})
	if err != nil {
		return nil, err
	}
	if msgs == nil {
		msgs = []discord.Message{}
	}
	return msgs, nil
}

// ReadAPI reads messages through Discord's REST API, oldest first. A limit > 0
// requests that many messages; limit <= 0 requests the default 50.
func (c *Client) ReadAPI(ctx context.Context, channelURL string, limit int) ([]Message, error) {
	const op = "ReadAPI"
	ctx = orBackground(ctx)
	if err := c.preflight(ctx); err != nil {
		return nil, opError(op, err)
	}
	channelID, ok := utils.ChannelIDOf(channelURL)
	if !ok || channelID == "" {
		return nil, opError(op, fmt.Errorf("not a channel URL or id: %s", channelURL))
	}
	n := 50
	if limit > 0 {
		n = limit
	}
	client, err := c.restClient()
	if err != nil {
		return nil, opError(op, err)
	}
	raw, err := client.APIMessages(ctx, channelID, n)
	if err != nil {
		return nil, opError(op, err)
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

// Send types text into the channel composer and returns the confirmed message.
func (c *Client) Send(ctx context.Context, channelURL, text string) (Message, error) {
	const op = "Send"
	ctx = orBackground(ctx)
	msg, err := withPooledPage(c, ctx, op, channelURL, func(page playwright.Page) (*discord.Message, error) {
		return messaging.SendMessage(ctx, page, channelURL, text, messaging.SendMessageOptions{})
	})
	if err != nil {
		return Message{}, err
	}
	if msg == nil {
		return Message{}, opError(op, errors.New("message was not placed in the composer; nothing was sent"))
	}
	return *msg, nil
}

// SendDM opens a direct message with userID and sends text.
func (c *Client) SendDM(ctx context.Context, userID, text string) (Message, error) {
	const op = "SendDM"
	ctx = orBackground(ctx)
	if err := c.preflight(ctx); err != nil {
		return Message{}, opError(op, err)
	}
	client, err := c.restClient()
	if err != nil {
		return Message{}, opError(op, err)
	}
	dmID, err := messaging.ResolveDMChannel(ctx, client, userID)
	if err != nil {
		return Message{}, opError(op, err)
	}
	dmURL := messaging.DMChannelURL(dmID)
	msg, err := withPooledPage(c, ctx, op, dmURL, func(page playwright.Page) (*discord.Message, error) {
		return messaging.SendDMToChannel(ctx, page, dmID, text, messaging.SendMessageOptions{})
	})
	if err != nil {
		return Message{}, err
	}
	if msg == nil {
		return Message{}, opError(op, errors.New("message was not placed in the composer; nothing was sent"))
	}
	return *msg, nil
}

// CreateGroupDM creates a group DM with recipientIDs through Discord's Add to
// DM UI flow and returns the new group channel id. At least two recipients are
// required; the REST endpoint is not usable by user tokens.
func (c *Client) CreateGroupDM(ctx context.Context, recipientIDs []string) (string, error) {
	const op = "CreateGroupDM"
	ctx = orBackground(ctx)
	if err := c.preflight(ctx); err != nil {
		return "", opError(op, err)
	}
	if len(recipientIDs) < 2 {
		return "", opError(op, errors.New("at least 2 recipients are required for a group DM"))
	}
	client, err := c.restClient()
	if err != nil {
		return "", opError(op, err)
	}
	dmID, err := messaging.ResolveDMChannel(ctx, client, recipientIDs[0])
	if err != nil {
		return "", opError(op, err)
	}
	dmURL := messaging.DMChannelURL(dmID)
	groupID, err := withPooledPage(c, ctx, op, dmURL, func(page playwright.Page) (string, error) {
		return messaging.CreateGroupDM(ctx, page, recipientIDs)
	})
	if err != nil {
		return "", err
	}
	return groupID, nil
}

// SendSticker sends one to three stickers to a channel and returns the created
// message.
func (c *Client) SendSticker(ctx context.Context, channelURL string, stickerIDs []string) (Message, error) {
	const op = "SendSticker"
	ctx = orBackground(ctx)
	msg, err := withPooledPage(c, ctx, op, channelURL, func(page playwright.Page) (*discord.Message, error) {
		return messaging.SendSticker(ctx, page, channelURL, stickerIDs)
	})
	if err != nil {
		return Message{}, err
	}
	if msg == nil {
		return Message{}, opError(op, errors.New("sticker message was not created"))
	}
	return *msg, nil
}

// React adds an emoji reaction to messageID. emoji is a Unicode emoji or a
// custom emoji as "name:id".
func (c *Client) React(ctx context.Context, channelURL, messageID, emoji string) error {
	const op = "React"
	ctx = orBackground(ctx)
	ok, err := withPooledPage(c, ctx, op, channelURL, func(page playwright.Page) (bool, error) {
		if c.domMode {
			if err := messaging.ReactDOM(ctx, page, channelURL, messageID, emoji); err != nil {
				return false, err
			}
			return true, nil
		}
		return messaging.React(ctx, page, channelURL, messageID, emoji)
	})
	if err != nil {
		return err
	}
	if !ok {
		return opError(op, errors.New("reaction was not accepted"))
	}
	return nil
}

// Unreact removes the logged-in account's emoji reaction from messageID.
func (c *Client) Unreact(ctx context.Context, channelURL, messageID, emoji string) error {
	const op = "Unreact"
	ctx = orBackground(ctx)
	if c.domMode {
		return withPooledPageErr(c, ctx, op, channelURL, func(page playwright.Page) error {
			return messaging.UnreactDOM(ctx, page, channelURL, messageID, emoji)
		})
	}
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		return opError(op, err)
	}
	return withPooledPageErr(c, ctx, op, channelURL, func(page playwright.Page) error {
		return messaging.Unreact(ctx, page, channelID, messageID, emoji)
	})
}

// Edit edits a message you sent and returns the updated message.
func (c *Client) Edit(ctx context.Context, channelURL, messageID, text string) (Message, error) {
	const op = "Edit"
	ctx = orBackground(ctx)
	msg, err := withPooledPage(c, ctx, op, channelURL, func(page playwright.Page) (*discord.Message, error) {
		if c.domMode {
			return messaging.EditMessageDOM(ctx, page, channelURL, messageID, text, messaging.SendMessageOptions{})
		}
		return messaging.EditMessage(ctx, page, channelURL, messageID, text, messaging.EditMessageOptions{})
	})
	if err != nil {
		return Message{}, err
	}
	if msg == nil {
		return Message{}, opError(op, errors.New("edit was not accepted"))
	}
	return *msg, nil
}

// Reply sends text as a reply to messageID.
func (c *Client) Reply(ctx context.Context, channelURL, messageID, text string) (Message, error) {
	const op = "Reply"
	ctx = orBackground(ctx)
	msg, err := withPooledPage(c, ctx, op, channelURL, func(page playwright.Page) (*discord.Message, error) {
		if c.domMode {
			return messaging.ReplyDOM(ctx, page, channelURL, messageID, text, messaging.SendMessageOptions{})
		}
		return messaging.ReplyTo(ctx, page, channelURL, messageID, text)
	})
	if err != nil {
		return Message{}, err
	}
	if msg == nil {
		return Message{}, opError(op, errors.New("reply was not accepted"))
	}
	return *msg, nil
}

// Delete deletes messageID from the channel.
func (c *Client) Delete(ctx context.Context, channelURL, messageID string) error {
	const op = "Delete"
	ctx = orBackground(ctx)
	ok, err := withPooledPage(c, ctx, op, channelURL, func(page playwright.Page) (bool, error) {
		if c.domMode {
			if err := messaging.DeleteMessageDOM(ctx, page, channelURL, messageID); err != nil {
				return false, err
			}
			return true, nil
		}
		return messaging.DeleteMessage(ctx, page, channelURL, messageID)
	})
	if err != nil {
		return err
	}
	if !ok {
		return opError(op, errors.New("message was not deleted"))
	}
	return nil
}

// CreatePoll creates a poll in the channel and returns the created message.
// In dom-mode the poll is created through the web UI, which does not support a
// caption/content; a non-empty spec.Content returns an error.
func (c *Client) CreatePoll(ctx context.Context, channelURL string, spec PollSpec) (Message, error) {
	const op = "CreatePoll"
	ctx = orBackground(ctx)
	if c.domMode && strings.TrimSpace(spec.Content) != "" {
		return Message{}, opError(op, errors.New("poll caption/content is not supported in dom-mode; omit content or disable dom-mode"))
	}
	msg, err := withPooledPage(c, ctx, op, channelURL, func(page playwright.Page) (*discord.Message, error) {
		if c.domMode {
			return messaging.CreatePollUI(ctx, page, channelURL, spec, messaging.PollOptions{})
		}
		return messaging.CreatePoll(ctx, page, channelURL, spec, messaging.PollOptions{})
	})
	if err != nil {
		return Message{}, err
	}
	if msg == nil {
		return Message{}, opError(op, errors.New("poll was not created"))
	}
	return *msg, nil
}

// VotePoll casts the logged-in account's vote for answerIDs on a poll message.
func (c *Client) VotePoll(ctx context.Context, channelURL, messageID string, answerIDs []int) error {
	const op = "VotePoll"
	ctx = orBackground(ctx)
	if c.domMode {
		return withPooledPageErr(c, ctx, op, channelURL, func(page playwright.Page) error {
			return messaging.VotePollDOM(ctx, page, channelURL, messageID, answerIDs)
		})
	}
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		return opError(op, err)
	}
	return withPooledPageErr(c, ctx, op, channelURL, func(page playwright.Page) error {
		return messaging.VotePoll(ctx, page, channelID, messageID, answerIDs)
	})
}

// PollResults returns the poll attached to messageID, including its current
// vote counts.
func (c *Client) PollResults(ctx context.Context, channelURL, messageID string) (*Poll, error) {
	const op = "PollResults"
	ctx = orBackground(ctx)
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		return nil, opError(op, err)
	}
	poll, err := withPooledPage(c, ctx, op, channelURL, func(page playwright.Page) (*discord.Poll, error) {
		return messaging.PollResults(ctx, page, channelID, messageID)
	})
	if err != nil {
		return nil, err
	}
	return poll, nil
}

// Pin pins messageID in the channel.
func (c *Client) Pin(ctx context.Context, channelURL, messageID string) error {
	const op = "Pin"
	ctx = orBackground(ctx)
	if c.domMode {
		return withPooledPageErr(c, ctx, op, channelURL, func(page playwright.Page) error {
			return messaging.PinMessageDOM(ctx, page, channelURL, messageID)
		})
	}
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		return opError(op, err)
	}
	return withPooledPageErr(c, ctx, op, channelURL, func(page playwright.Page) error {
		return messaging.PinMessage(ctx, page, channelID, messageID)
	})
}

// Unpin unpins messageID from the channel.
func (c *Client) Unpin(ctx context.Context, channelURL, messageID string) error {
	const op = "Unpin"
	ctx = orBackground(ctx)
	if c.domMode {
		return withPooledPageErr(c, ctx, op, channelURL, func(page playwright.Page) error {
			return messaging.UnpinMessageDOM(ctx, page, channelURL, messageID)
		})
	}
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		return opError(op, err)
	}
	return withPooledPageErr(c, ctx, op, channelURL, func(page playwright.Page) error {
		return messaging.UnpinMessage(ctx, page, channelID, messageID)
	})
}

// ListPins returns the pinned messages in the channel.
func (c *Client) ListPins(ctx context.Context, channelURL string) ([]Message, error) {
	const op = "ListPins"
	ctx = orBackground(ctx)
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		return nil, opError(op, err)
	}
	msgs, err := withPooledPage(c, ctx, op, channelURL, func(page playwright.Page) ([]discord.Message, error) {
		return messaging.ListPins(ctx, page, channelID)
	})
	if err != nil {
		return nil, err
	}
	if msgs == nil {
		msgs = []discord.Message{}
	}
	return msgs, nil
}

// SetPresence switches the logged-in account's status via the account popout.
// status is one of "online", "idle", "dnd", or "invisible".
func (c *Client) SetPresence(ctx context.Context, status string) error {
	const op = "SetPresence"
	ctx = orBackground(ctx)
	if err := c.preflight(ctx); err != nil {
		return opError(op, err)
	}
	c.sessionPageMu.Lock()
	defer c.sessionPageMu.Unlock()
	if c.session == nil || c.session.Page == nil {
		return opError(op, errors.New("no browser page for presence"))
	}
	if err := messaging.SetPresence(ctx, c.session.Page, status); err != nil {
		return opError(op, err)
	}
	return nil
}

// Search searches guildID for messages matching query. It returns Discord's
// total result count and the flattened matching messages. limit <= 0 uses the
// REST default of 25.
func (c *Client) Search(ctx context.Context, guildID, query string, limit int) (int, []Message, error) {
	const op = "Search"
	ctx = orBackground(ctx)
	if err := c.preflight(ctx); err != nil {
		return 0, nil, opError(op, err)
	}
	client, err := c.restClient()
	if err != nil {
		return 0, nil, opError(op, err)
	}
	total, msgs, err := client.SearchMessages(ctx, guildID, query, limit)
	if err != nil {
		return 0, nil, opError(op, err)
	}
	if msgs == nil {
		msgs = []discord.Message{}
	}
	return total, msgs, nil
}

// Guilds lists the guilds the logged-in account belongs to.
func (c *Client) Guilds(ctx context.Context) ([]Guild, error) {
	const op = "Guilds"
	ctx = orBackground(ctx)
	if err := c.preflight(ctx); err != nil {
		return nil, opError(op, err)
	}
	client, err := c.restClient()
	if err != nil {
		return nil, opError(op, err)
	}
	guilds, err := client.ListGuilds(ctx)
	if err != nil {
		return nil, opError(op, err)
	}
	if guilds == nil {
		guilds = []discord.Guild{}
	}
	return guilds, nil
}

// Channels lists the channels of guildID.
func (c *Client) Channels(ctx context.Context, guildID string) ([]Channel, error) {
	const op = "Channels"
	ctx = orBackground(ctx)
	if err := c.preflight(ctx); err != nil {
		return nil, opError(op, err)
	}
	client, err := c.restClient()
	if err != nil {
		return nil, opError(op, err)
	}
	channels, err := client.ListChannels(ctx, guildID)
	if err != nil {
		return nil, opError(op, err)
	}
	if channels == nil {
		channels = []discord.Channel{}
	}
	return channels, nil
}

// CreateThread creates a public thread named name in channelURL, joins it, and
// returns the new thread id. In dom-mode thread creation must start from a
// source message; use CreateThreadFrom instead.
func (c *Client) CreateThread(ctx context.Context, channelURL, name string) (string, error) {
	const op = "CreateThread"
	ctx = orBackground(ctx)
	if c.domMode {
		return "", opError(op, errors.New("thread creation in dom-mode requires a source message; use CreateThreadFrom"))
	}
	threadID, err := withPooledPage(c, ctx, op, channelURL, func(page playwright.Page) (string, error) {
		thread, _, err := messaging.CreateThreadIn(ctx, page, channelURL, name)
		if err != nil {
			return "", err
		}
		if thread == nil || thread.ID == "" {
			return "", errors.New("thread was not created")
		}
		return thread.ID, nil
	})
	if err != nil {
		return "", err
	}
	return threadID, nil
}

// CreateThreadFrom creates a thread named name from messageID in channelURL and
// returns the new thread id. In dom-mode it creates the thread through the
// message's UI action; otherwise it creates a channel thread via REST, where
// messageID is not used.
func (c *Client) CreateThreadFrom(ctx context.Context, channelURL, messageID, name string) (string, error) {
	const op = "CreateThreadFrom"
	ctx = orBackground(ctx)
	if c.domMode {
		return withPooledPage(c, ctx, op, channelURL, func(page playwright.Page) (string, error) {
			threadID, err := messaging.CreateThreadUI(ctx, page, channelURL, messageID, name)
			if err != nil {
				return "", err
			}
			if threadID == "" {
				return "", errors.New("thread was not created")
			}
			return threadID, nil
		})
	}
	return withPooledPage(c, ctx, op, channelURL, func(page playwright.Page) (string, error) {
		thread, _, err := messaging.CreateThreadIn(ctx, page, channelURL, name)
		if err != nil {
			return "", err
		}
		if thread == nil || thread.ID == "" {
			return "", errors.New("thread was not created")
		}
		return thread.ID, nil
	})
}

// WatchHandlers are the callbacks for Client.Watch. Callbacks may be nil.
type WatchHandlers struct {
	// OnMessage fires once per new message, oldest first within a poll.
	OnMessage func(msg Message)
	// OnEdit fires once per edit with the previous and current sightings.
	OnEdit func(before, after Message)
	// OnError receives transient poll failures; the watch keeps running.
	OnError func(err error)

	// Source selects "dom" (default) or "api" polling.
	Source string
	// Interval is the pause between polls. Zero defaults to 2 seconds.
	Interval time.Duration
	// IncludeExisting also fires OnMessage for the baseline messages.
	IncludeExisting bool
	// PollLimit is how many messages one poll considers. Zero defaults to 50.
	PollLimit int
}

// Watch blocks until ctx is cancelled, invoking handlers for new and edited
// messages in channelURL. It holds that channel's pooled page for the whole
// stream; other channels keep working concurrently. Context cancellation is a
// normal stop and returns nil.
func (c *Client) Watch(ctx context.Context, channelURL string, handlers WatchHandlers) error {
	const op = "Watch"
	ctx = orBackground(ctx)
	err := withPooledPageErr(c, ctx, op, channelURL, func(page playwright.Page) error {
		opts := watcher.Options{
			URL:             channelURL,
			Source:          handlers.Source,
			Interval:        handlers.Interval,
			IncludeExisting: handlers.IncludeExisting,
			PollLimit:       handlers.PollLimit,
			OnMessage: func(msg discord.Message) {
				if handlers.OnMessage != nil {
					handlers.OnMessage(msg)
				}
			},
			OnEdit: func(before, after discord.Message) {
				if handlers.OnEdit != nil {
					handlers.OnEdit(before, after)
				}
			},
			OnError: func(err error) {
				if handlers.OnError != nil {
					handlers.OnError(err)
				}
			},
		}
		if handlers.Source == "api" {
			client, err := c.restClient()
			if err != nil {
				return err
			}
			opts.Client = client
		}
		_, err := watcher.WatchChannel(ctx, page, opts)
		return err
	})
	if err == nil {
		return nil
	}
	if ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return nil
	}
	return err
}

// Export renders the most recent messages of channelURL as a JSON or Markdown
// string using the DOM reader. format is "md" (default when empty) or "json";
// limit <= 0 exports the whole readable history.
func (c *Client) Export(ctx context.Context, channelURL, format string, limit int) (string, error) {
	const op = "Export"
	ctx = orBackground(ctx)
	return withPooledPage(c, ctx, op, channelURL, func(page playwright.Page) (string, error) {
		var lim *int
		if limit > 0 {
			n := limit
			lim = &n
		}
		msgs, err := reading.ReadHistory(page, &channelURL, lim)
		if err != nil {
			return "", err
		}
		if msgs == nil {
			msgs = []discord.Message{}
		}
		title := reading.ChannelTitle(page)
		if title == "" {
			title = channelURL
		}
		meta := export.ExportMeta(msgs, &title, &channelURL)
		switch strings.ToLower(strings.TrimSpace(format)) {
		case "", "md", "markdown", "mdown":
			return export.MessagesToMarkdown(msgs, &meta), nil
		case "json":
			content, err := export.MessagesToJSON(msgs, meta)
			if err != nil {
				return "", err
			}
			return content, nil
		default:
			return "", fmt.Errorf("format must be 'md' or 'json', got %q", format)
		}
	})
}

// channelIDForURL resolves a channel URL or id for helpers that take a channel
// snowflake.
func channelIDForURL(channelOrURL string) (string, error) {
	channelID, ok := utils.ChannelIDOf(channelOrURL)
	if !ok || channelID == "" {
		return "", fmt.Errorf("not a channel id or URL: %s", channelOrURL)
	}
	return channelID, nil
}

// snowflake parses a Discord id for chronological sorting, returning 0 for
// non-numeric input.
func snowflake(id string) int64 {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return 0
	}
	return n
}
