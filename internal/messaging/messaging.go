// Package messaging acts on messages by sending, editing, replying, reacting
// and deleting them.
//
// Sending goes through the browser composer so it looks like a real client and
// benefits from the Camoufox fingerprint; the rest use the REST API.
package messaging

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/composer"
	"github.com/uexeduck/camodisc/internal/constants"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/reading"
	"github.com/uexeduck/camodisc/internal/utils"
)

const (
	// apiTokenWait is the default token wait budget for API requests.
	apiTokenWait = 8 * time.Second
	// apiMessagesTokenWait is the default token wait for message reads, in
	// seconds.
	apiMessagesTokenWait = 2.0
	// tokenPoll is the poll interval used while waiting for the token.
	tokenPoll = 400 * time.Millisecond
)

// DeleteMessagesOptions configures DeleteMessages.
type DeleteMessagesOptions struct {
	// DelayS paces successful deletes (default 0.4 seconds).
	DelayS float64
	// NoDelay disables pacing explicitly, since a zero DelayS means "default".
	NoDelay bool
	// OnProgress is called after each attempt. May be nil.
	OnProgress func(index, total int, messageID string, ok bool)
}

// DeleteMessagesResult is what DeleteMessages returns.
type DeleteMessagesResult struct {
	Deleted []string `json:"deleted"`
	Failed  []string `json:"failed"`
}

// EditMessageOptions configures EditMessage.
type EditMessageOptions struct {
	// Verify reads the server's stored copy back and requires an exact match.
	// nil defaults to true.
	Verify *bool
}

// SendMessageOptions configures SendMessage.
type SendMessageOptions struct {
	// TimeoutS bounds navigation and confirmation. <= 0 defaults to 45.
	TimeoutS int
	// DelayMs is forwarded to composer.TypeMessage. <= 0 defaults to 10.
	DelayMs int
	// Confirm waits for the posted message to land. nil defaults to true.
	Confirm *bool
	// Retries retries a send whose confirmation timed out. Defaults to 0:
	// a retry after a send that actually succeeded posts a duplicate.
	Retries int
}

// AttachOptions mirrors attach_file/attach_files' keyword arguments.
type AttachOptions struct {
	// Text is an optional caption sent with the files.
	Text string
	// TimeoutS bounds navigation and confirmation. <= 0 defaults to 60.
	TimeoutS int
	// Confirm waits for the attachment message to land. nil defaults to true.
	Confirm *bool
}

type confirmSentOptions struct {
	timeoutS  int
	excludeID map[string]struct{}
	channelID string
	settleS   float64
}

// SendTyping shows the typing indicator in a channel.
func SendTyping(ctx context.Context, page playwright.Page, channelOrURL any) (bool, error) {
	channelID, err := resolveChannelID(channelOrURL)
	if err != nil {
		return false, err
	}
	ok, _, info := apiRequest(ctx, page, "POST", fmt.Sprintf("/channels/%s/typing", channelID), nil)
	if !ok {
		return false, fmt.Errorf("typing indicator failed: %s", info)
	}
	return true, nil
}

// DeleteMessage deletes one message through Discord's REST API.
func DeleteMessage(ctx context.Context, page playwright.Page, channelOrURL, messageID any) (bool, error) {
	channelID, err := resolveChannelID(channelOrURL)
	if err != nil {
		return false, err
	}
	msgID, err := validateSnowflake(messageID, "messageID")
	if err != nil {
		return false, err
	}
	ok, _, info := apiRequest(
		ctx, page, "DELETE",
		fmt.Sprintf("/channels/%s/messages/%s", channelID, msgID),
		nil,
	)
	if !ok {
		return false, fmt.Errorf("delete %s failed: %s", msgID, info)
	}
	return true, nil
}

// DeleteMessages deletes many messages, returning which succeeded and which
// did not. Repeated ids are collapsed first, preserving order.
func DeleteMessages[T any](
	ctx context.Context,
	page playwright.Page,
	channelOrURL any,
	messageIDs []T,
	opts DeleteMessagesOptions,
) (DeleteMessagesResult, error) {
	seen := make(map[string]struct{}, len(messageIDs))
	ids := make([]string, 0, len(messageIDs))
	for _, raw := range messageIDs {
		id := fmt.Sprint(raw)
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if _, err := resolveChannelID(channelOrURL); err != nil {
		return DeleteMessagesResult{}, err
	}
	// Validate every id before deleting anything so a typo cannot leave a
	// partially executed batch.
	for _, id := range ids {
		if _, err := validateSnowflake(id, "messageID"); err != nil {
			return DeleteMessagesResult{}, err
		}
	}

	delayS := opts.DelayS
	switch {
	case opts.NoDelay:
		delayS = 0
	case delayS == 0:
		delayS = 0.4
	case delayS < 0:
		delayS = 0
	}

	return deleteBatch(ids, delayS, opts.OnProgress, func(id string) (bool, error) {
		return DeleteMessage(ctx, page, channelOrURL, id)
	})
}

// deleteBatch deletes ids one by one, continuing past individual failures.
// It returns the full partitioned result (deleted and failed ids in order)
// plus the first failure encountered, if any, so callers can report partial
// progress instead of losing it. OnProgress, when non-nil, fires per id
// with its outcome.
func deleteBatch(ids []string, delayS float64, onProgress func(done, total int, id string, ok bool), del func(id string) (bool, error)) (DeleteMessagesResult, error) {
	deleted := make([]string, 0)
	failed := make([]string, 0)
	var firstErr error
	for index, id := range ids {
		ok, err := del(id)
		succeeded := err == nil && ok
		switch {
		case err != nil:
			failed = append(failed, id)
			if firstErr == nil {
				firstErr = fmt.Errorf("delete %s: %w", id, err)
			}
		case ok:
			deleted = append(deleted, id)
		default:
			failed = append(failed, id)
		}
		if onProgress != nil {
			onProgress(index+1, len(ids), id, succeeded)
		}
		if succeeded && index+1 < len(ids) && delayS > 0 {
			time.Sleep(time.Duration(delayS * float64(time.Second)))
		}
	}
	return DeleteMessagesResult{Deleted: deleted, Failed: failed}, firstErr
}

// EditMessage edits a message you sent, returning the updated message.
func EditMessage(
	ctx context.Context,
	page playwright.Page,
	channelOrURL, messageID any,
	text string,
	opts EditMessageOptions,
) (*discord.Message, error) {
	channelID, err := resolveChannelID(channelOrURL)
	if err != nil {
		return nil, err
	}
	msgID, err := validateSnowflake(messageID, "messageID")
	if err != nil {
		return nil, err
	}
	verify := true
	if opts.Verify != nil {
		verify = *opts.Verify
	}

	ok, data, info := apiRequest(
		ctx, page, "PATCH",
		fmt.Sprintf("/channels/%s/messages/%s", channelID, msgID),
		map[string]any{"content": text},
	)
	if !ok {
		return nil, fmt.Errorf("edit %s failed: %s", msgID, info)
	}

	msg, isObj := decodeAPIMessage(data)
	if !isObj {
		return nil, fmt.Errorf("edit %s returned an unexpected response", msgID)
	}
	if verify && utils.Norm(msg.Content) != utils.Norm(text) {
		return nil, fmt.Errorf(
			"edit was accepted but the stored content differs.\n"+
				"  wanted: %s\n  stored: %s",
			reprString(text), reprString(msg.Content),
		)
	}
	return msg, nil
}

// ReplyTo sends text as a reply to messageID through the REST API.
func ReplyTo(
	ctx context.Context,
	page playwright.Page,
	channelOrURL, messageID any,
	text string,
) (*discord.Message, error) {
	channelID, err := resolveChannelID(channelOrURL)
	if err != nil {
		return nil, err
	}
	msgID, err := validateSnowflake(messageID, "messageID")
	if err != nil {
		return nil, err
	}

	ok, data, info := apiRequest(
		ctx, page, "POST",
		fmt.Sprintf("/channels/%s/messages", channelID),
		map[string]any{
			"content":           text,
			"message_reference": map[string]any{"message_id": msgID},
		},
	)
	if !ok {
		return nil, fmt.Errorf("reply failed: %s", info)
	}
	msg, isObj := decodeAPIMessage(data)
	if !isObj {
		return nil, fmt.Errorf("reply returned an unexpected response")
	}
	return msg, nil
}

// React adds a reaction to a message. emoji is the character itself or a
// custom emoji as "name:id". Discord ignores a repeat of the same one.
func React(ctx context.Context, page playwright.Page, channelOrURL, messageID any, emoji string) (bool, error) {
	channelID, err := resolveChannelID(channelOrURL)
	if err != nil {
		return false, err
	}
	msgID, err := validateSnowflake(messageID, "messageID")
	if err != nil {
		return false, err
	}

	ok, _, info := apiRequest(
		ctx, page, "PUT",
		fmt.Sprintf(
			"/channels/%s/messages/%s/reactions/%s/@me",
			channelID, msgID, quoteEmoji(emoji),
		),
		nil,
	)
	if !ok {
		return false, fmt.Errorf("react failed: %s", info)
	}
	return true, nil
}

// Unreact removes the logged-in account's reaction from a message via
// DELETE /channels/{id}/messages/{mid}/reactions/{emoji}/@me.
func Unreact(ctx context.Context, page playwright.Page, channelID, messageID, emoji string) error {
	chID, err := validateSnowflake(channelID, "channelID")
	if err != nil {
		return err
	}
	msgID, err := validateSnowflake(messageID, "messageID")
	if err != nil {
		return err
	}
	emoji = strings.TrimSpace(emoji)
	if emoji == "" {
		return errors.New("emoji is required (non-empty)")
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return err
	}
	path := fmt.Sprintf(
		"/channels/%s/messages/%s/reactions/%s/@me",
		chID, msgID, url.PathEscape(emoji),
	)
	if _, _, err := client.Request(ctx, http.MethodDelete, path, nil); err != nil {
		return fmt.Errorf("unreact failed: %w", err)
	}
	return nil
}

// confirmSent confirms a message really posted.
//
// Discord renders an optimistic node immediately, and its message list is
// virtualized, so reading the DOM is not a dependable signal -- it both misses
// messages that did post and briefly shows ones that never landed. So this
// prefers the REST API (authoritative, server-assigned id) and only falls back
// to the DOM when no token is available, accepting a DOM match only once it
// survives a settle window.
func confirmSent(
	ctx context.Context,
	page playwright.Page,
	text string,
	opts confirmSentOptions,
) *discord.Message {
	target := utils.Norm(text)
	settleS := opts.settleS
	if settleS <= 0 {
		settleS = 2.0
	}
	waited := 0

	excluded := func(id string) bool {
		_, ok := opts.excludeID[id]
		return ok
	}

	domMatches := func() []discord.Message {
		msgs, _ := reading.ReadMessages(page, nil)
		found := make([]discord.Message, 0)
		for i := range msgs {
			m := &msgs[i]
			if utils.Norm(m.Content) == target && !excluded(m.ID) {
				found = append(found, *m)
			}
		}
		return found
	}

	apiMatch := func() *discord.Message {
		if opts.channelID == "" {
			return nil
		}
		// wait_token_s=0: this runs in a loop, so a cold page is retried by
		// the loop itself rather than by a per-poll wait.
		msgs, ok := apiMessages(ctx, page, opts.channelID, 10, 0)
		if !ok {
			return nil
		}
		for i := range msgs {
			m := &msgs[i]
			if excluded(m.ID) {
				continue
			}
			if utils.Norm(m.Content) == target {
				author := ""
				if m.Author != nil {
					author = m.Author.Username
				}
				return &discord.Message{
					ID:        m.ID,
					Author:    author,
					Content:   m.Content,
					Timestamp: m.Timestamp,
					Source:    "api",
				}
			}
		}
		return nil
	}

	domPersists := func() *discord.Message {
		// Accept a DOM match only once it survives a settle window. Discord
		// shows an optimistic node before the server acknowledges, so a single
		// sighting proves nothing.
		found := domMatches()
		if len(found) == 0 {
			return nil
		}
		settled := 0
		for settled < int(settleS*1000) {
			page.WaitForTimeout(400)
			settled += 400
			still := domMatches()
			if len(still) == 0 {
				return nil
			}
			found = still
		}
		msg := found[len(found)-1]
		msg.Source = "dom"
		return &msg
	}

	for waited < opts.timeoutS*1000 {
		// The API is authoritative: real server-assigned id and stored
		// content. It catches text mangled in the composer and, unlike the
		// virtualized DOM, never reports a message that did not land.
		if msg := apiMatch(); msg != nil {
			return msg
		}
		// Fallback for when there is no token (or the API is rate limiting).
		if msg := domPersists(); msg != nil {
			return msg
		}
		page.WaitForTimeout(1500)
		waited += 1500
	}

	return nil
}

// SendMessage sends text to the channel at url.
//
// Types via the composer, verifies the composer holds the exact text, presses
// Enter, then confirms the message via the REST API (falling back to the DOM).
// Returns nil, nil if the text could not be placed in the composer at all, or
// when confirm is false.
func SendMessage(
	ctx context.Context,
	page playwright.Page,
	channelURL, text string,
	opts SendMessageOptions,
) (*discord.Message, error) {
	timeoutS := opts.TimeoutS
	if timeoutS <= 0 {
		timeoutS = 45
	}
	delayMs := opts.DelayMs
	if delayMs <= 0 {
		delayMs = 10
	}
	confirm := true
	if opts.Confirm != nil {
		confirm = *opts.Confirm
	}

	channelID := ""
	if parsed, ok := utils.ParseChannelURL(channelURL); ok {
		channelID = parsed.ChannelID
	}

	beforeIDs := make(map[string]struct{})
	if confirm {
		if channelID != "" {
			if msgs, ok := apiMessages(ctx, page, channelID, 10, apiMessagesTokenWait); ok {
				for i := range msgs {
					beforeIDs[msgs[i].ID] = struct{}{}
				}
			} else {
				msgs, _ := reading.ReadMessages(page, nil)
				for i := range msgs {
					beforeIDs[msgs[i].ID] = struct{}{}
				}
			}
		} else {
			msgs, _ := reading.ReadMessages(page, nil)
			for i := range msgs {
				beforeIDs[msgs[i].ID] = struct{}{}
			}
		}
	}

	if err := reading.GotoChannel(page, channelURL, reading.GotoChannelOptions{TimeoutS: timeoutS}); err != nil {
		return nil, err
	}

	attempts := 1
	if confirm {
		attempts = 1 + opts.Retries
		if attempts < 1 {
			attempts = 1
		}
	}
	for attempt := 0; attempt < attempts; attempt++ {
		if !composer.TypeMessage(page, text, timeoutS, 3, &delayMs) {
			return nil, nil
		}

		if err := pressEnter(page); err != nil {
			return nil, err
		}

		if !confirm {
			return nil, nil
		}

		msg := confirmSent(ctx, page, text, confirmSentOptions{
			timeoutS:  timeoutS,
			excludeID: beforeIDs,
			channelID: channelID,
			settleS:   2.0,
		})
		if msg != nil {
			return msg, nil
		}

		if attempt+1 < attempts {
			fmt.Fprintf(
				os.Stderr,
				"[discordlib] send attempt %d/%d was not confirmed; retrying\n",
				attempt+1, attempts,
			)
		}
		page.WaitForTimeout(1000)
	}

	return nil, errors.New(
		"could not confirm the message posted within the timeout. It may still " +
			"have been sent (confirmation is not guaranteed to catch up in time); " +
			"check the channel before resending to avoid a duplicate",
	)
}

// buildOpenDMBody validates userID and builds the POST /users/@me/channels
// body. Pure function so the wire shape and validation can be tested without a
// browser.
func buildOpenDMBody(userID any) (map[string]string, error) {
	id, err := validateSnowflake(userID, "userID")
	if err != nil {
		return nil, err
	}
	return map[string]string{"recipient_id": id}, nil
}

// DMChannelURL returns the Discord channel URL for a DM channel id.
func DMChannelURL(dmID string) string {
	return "https://discord.com/channels/@me/" + dmID
}

// ResolveDMChannel validates userID and opens (or reopens) the DM channel via
// POST /users/@me/channels, returning the DM channel id.
//
// The channel is resolved this way because a /channels/@me/<userID> URL is not
// a valid channel link: the composer only accepts the returned channel id.
// Discord's 50007 refusal (for example a self-DM) is reported as a clear error
// instead of a generic 404 page failure.
func ResolveDMChannel(ctx context.Context, client *discord.Client, userID any) (string, error) {
	body, err := buildOpenDMBody(userID)
	if err != nil {
		return "", err
	}
	userIDStr := body["recipient_id"]
	if client == nil {
		return "", errors.New("no Discord client available")
	}
	status, data, err := client.Request(ctx, http.MethodPost, "/users/@me/channels", body)
	if err != nil {
		if status == http.StatusBadRequest &&
			(strings.Contains(err.Error(), "50007") ||
				strings.Contains(err.Error(), "Cannot send messages to this user")) {
			return "", fmt.Errorf(
				"cannot open DM with user %s: Discord rejected it (50007: cannot send messages to this user)",
				userIDStr,
			)
		}
		return "", fmt.Errorf("open DM failed: %w", err)
	}
	var opened struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data, &opened); err != nil {
		return "", fmt.Errorf("open DM returned an unexpected response: %w", err)
	}
	dmID, err := validateSnowflake(opened.ID, "DM channelID")
	if err != nil {
		return "", err
	}
	return dmID, nil
}

// SendDMToChannel sends text to an already-resolved DM channel id.
func SendDMToChannel(
	ctx context.Context,
	page playwright.Page,
	dmID, text string,
	opts SendMessageOptions,
) (*discord.Message, error) {
	id, err := validateSnowflake(dmID, "DM channelID")
	if err != nil {
		return nil, err
	}
	return SendMessage(ctx, page, DMChannelURL(id), text, opts)
}

// SendDM opens a DM with userID and sends text.
func SendDM(
	ctx context.Context,
	page playwright.Page,
	userID any,
	text string,
	opts SendMessageOptions,
) (*discord.Message, error) {
	client, err := featureTokenClient(page)
	if err != nil {
		return nil, err
	}
	dmID, err := ResolveDMChannel(ctx, client, userID)
	if err != nil {
		return nil, err
	}
	return SendDMToChannel(ctx, page, dmID, text, opts)
}

// newestID returns the highest message id in the channel right now, 0 if it
// cannot be read. The API is authoritative; the rendered list is consulted
// only when the API is blind and only when the open page really is the channel.
func newestID(ctx context.Context, page playwright.Page, channelID string) int64 {
	ids := []int64{0}
	if channelID != "" {
		if msgs, ok := apiMessages(ctx, page, channelID, 5, apiMessagesTokenWait); ok {
			for i := range msgs {
				if n, err := parseInt64(msgs[i].ID); err == nil {
					ids = append(ids, n)
				}
			}
		}
	}

	currentURL := ""
	if page != nil {
		currentURL = page.URL()
	}
	if len(ids) == 1 && channelID != "" && strings.Contains(currentURL, channelID) {
		msgs, _ := reading.ReadMessages(page, nil)
		for i := range msgs {
			m := &msgs[i]
			if m.ID == "" {
				continue
			}
			if n, err := parseInt64(m.ID); err == nil {
				ids = append(ids, n)
			}
		}
	}

	maxID := int64(0)
	for _, id := range ids {
		if id > maxID {
			maxID = id
		}
	}
	return maxID
}

// confirmAttachments waits until a message carrying filenames really lands in
// the channel. Returns the message, or nil when it has not appeared yet.
func confirmAttachments(
	ctx context.Context,
	page playwright.Page,
	channelID string,
	filenames []string,
	sinceID int64,
	timeoutS float64,
	pollMs int,
) *discord.Message {
	if timeoutS <= 0 {
		timeoutS = 25.0
	}
	if pollMs <= 0 {
		pollMs = 1500
	}
	wanted := make(map[string]struct{}, len(filenames))
	for _, name := range filenames {
		wanted[name] = struct{}{}
	}
	covers := func(names []string) bool {
		have := make(map[string]struct{}, len(names))
		for _, n := range names {
			have[n] = struct{}{}
		}
		for name := range wanted {
			if _, ok := have[name]; !ok {
				return false
			}
		}
		return true
	}

	apiMatch := func() *discord.Message {
		if channelID == "" {
			return nil
		}
		msgs, ok := apiMessages(ctx, page, channelID, 10, 0)
		if !ok {
			return nil
		}
		for i := range msgs {
			msg := &msgs[i]
			if msg.ID == "" {
				continue
			}
			mid, err := parseInt64(msg.ID)
			if err != nil || mid <= sinceID {
				continue
			}
			names := make([]string, 0, len(msg.Attachments))
			for _, a := range msg.Attachments {
				names = append(names, a.Filename)
			}
			if !covers(names) {
				continue
			}
			author := ""
			if msg.Author != nil {
				author = msg.Author.Username
			}
			attachments := make([]discord.Attachment, len(names))
			for i, name := range names {
				attachments[i] = discord.Attachment{Filename: name}
			}
			return &discord.Message{
				ID:          msg.ID,
				Author:      author,
				Content:     msg.Content,
				Timestamp:   msg.Timestamp,
				Attachments: attachments,
				Source:      "api",
			}
		}
		return nil
	}

	domMatch := func() *discord.Message {
		msgs, _ := reading.ReadMessages(page, nil)
		for i := len(msgs) - 1; i >= 0; i-- {
			msg := msgs[i]
			if msg.ID == "" {
				continue
			}
			mid, err := parseInt64(msg.ID)
			if err != nil || mid <= sinceID {
				continue
			}
			names := make([]string, 0, len(msg.Attachments))
			for _, a := range msg.Attachments {
				names = append(names, a.Filename)
			}
			if covers(names) {
				copyMsg := msg
				return &copyMsg
			}
		}
		return nil
	}

	waited := 0.0
	for {
		// The API carries the server's own record (real id, real filenames).
		if landed := apiMatch(); landed != nil {
			return landed
		}

		// Discord also paints an optimistic node while the upload is in
		// flight, so a DOM sighting is only believed once it survives a short
		// settle.
		if found := domMatch(); found != nil {
			page.WaitForTimeout(700)
			if again := domMatch(); again != nil && again.ID == found.ID {
				found.Source = "dom"
				return found
			}
		}

		if waited >= timeoutS*1000 {
			return nil
		}
		// Spacing the polls out is what keeps the API answer honest.
		page.WaitForTimeout(float64(pollMs))
		waited += float64(pollMs)
	}
}

// AttachFile sends a message to url with one file attached (and optional
// caption). True means the message is on the server when confirm is enabled.
func AttachFile(
	ctx context.Context,
	page playwright.Page,
	channelURL, filePath string,
	opts AttachOptions,
) (bool, error) {
	path, err := resolveFile(filePath)
	if err != nil {
		return false, err
	}

	timeoutS := opts.TimeoutS
	if timeoutS <= 0 {
		timeoutS = 60
	}
	confirm := true
	if opts.Confirm != nil {
		confirm = *opts.Confirm
	}

	channelID, _ := utils.ChannelIDOf(channelURL)
	var since int64
	if confirm {
		since = newestID(ctx, page, channelID)
	}

	if err := reading.GotoChannel(page, channelURL, reading.GotoChannelOptions{TimeoutS: timeoutS}); err != nil {
		return false, err
	}
	if err := page.Locator(constants.FileInputSelector).First().SetInputFiles(path); err != nil {
		return false, err
	}
	page.WaitForTimeout(750)

	if opts.Text != "" && !composer.TypeMessage(page, opts.Text, timeoutS, 3, nil) {
		return false, nil
	}

	if err := pressEnter(page); err != nil {
		return false, err
	}

	if !confirm {
		return true, nil
	}

	landed := confirmAttachments(
		ctx, page, channelID, []string{filepath.Base(path)}, since, float64(timeoutS), 1500,
	)
	if landed == nil {
		fmt.Fprintf(
			os.Stderr,
			"[discordlib] %s had not appeared in the channel after %ds; the upload may still be pending\n",
			filepath.Base(path), timeoutS,
		)
		return false, nil
	}
	return true, nil
}

// AttachFiles sends a message to url with multiple files attached.
func AttachFiles(
	ctx context.Context,
	page playwright.Page,
	channelURL string,
	files []string,
	opts AttachOptions,
) (bool, error) {
	_, ok, err := attachFiles(ctx, page, channelURL, files, opts)
	return ok, err
}

// AttachFilesDetailed is AttachFiles plus the confirmed message: it returns
// the landed message when confirmation succeeds, or (nil, nil) when the
// upload was not confirmed (including when confirmation is disabled).
func AttachFilesDetailed(
	ctx context.Context,
	page playwright.Page,
	channelURL string,
	files []string,
	opts AttachOptions,
) (*discord.Message, error) {
	msg, ok, err := attachFiles(ctx, page, channelURL, files, opts)
	if err != nil || !ok {
		return nil, err
	}
	return msg, nil
}

func attachFiles(
	ctx context.Context,
	page playwright.Page,
	channelURL string,
	files []string,
	opts AttachOptions,
) (*discord.Message, bool, error) {
	paths := make([]string, 0, len(files))
	for _, f := range files {
		path, err := resolveFile(f)
		if err != nil {
			return nil, false, err
		}
		paths = append(paths, path)
	}

	timeoutS := opts.TimeoutS
	if timeoutS <= 0 {
		timeoutS = 60
	}
	confirm := true
	if opts.Confirm != nil {
		confirm = *opts.Confirm
	}

	channelID, _ := utils.ChannelIDOf(channelURL)
	var since int64
	if confirm {
		since = newestID(ctx, page, channelID)
	}

	if err := reading.GotoChannel(page, channelURL, reading.GotoChannelOptions{TimeoutS: timeoutS}); err != nil {
		return nil, false, err
	}
	if err := page.Locator(constants.FileInputSelector).First().SetInputFiles(paths); err != nil {
		return nil, false, err
	}
	page.WaitForTimeout(750)

	if opts.Text != "" && !composer.TypeMessage(page, opts.Text, timeoutS, 3, nil) {
		return nil, false, nil
	}

	if err := pressEnter(page); err != nil {
		return nil, false, err
	}

	if !confirm {
		return nil, true, nil
	}

	names := make([]string, len(paths))
	for i, p := range paths {
		names[i] = filepath.Base(p)
	}
	landed := confirmAttachments(
		ctx, page, channelID, names, since, float64(timeoutS), 1500,
	)
	if landed == nil {
		fmt.Fprintf(
			os.Stderr,
			"[discordlib] %v had not appeared in the channel after %ds; the upload may still be pending\n",
			names, timeoutS,
		)
		return nil, false, nil
	}
	return landed, true, nil
}

// apiRequest calls Discord's REST API with the page's session token. It
// mirrors api_request's contract: ok=false with a short reason on failure.
func apiRequest(
	ctx context.Context,
	page playwright.Page,
	method, path string,
	body any,
) (bool, json.RawMessage, string) {
	return apiRequestWait(ctx, page, method, path, body, apiTokenWait)
}

func apiRequestWait(
	ctx context.Context,
	page playwright.Page,
	method, path string,
	body any,
	wait time.Duration,
) (bool, json.RawMessage, string) {
	token := discord.WaitForToken(page, wait, tokenPoll)
	if token == "" {
		return false, nil, "no session token (not logged in -- run `--login` or check creds.txt)"
	}
	client := &discord.Client{Token: token}
	_, data, err := client.Request(ctx, method, path, body)
	if err != nil {
		return false, nil, err.Error()
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return true, nil, ""
	}
	return true, data, ""
}

// resolveChannelID extracts a numeric channel snowflake from a channel id or
// URL, returning a descriptive error when none can be derived.
func resolveChannelID(channelOrURL any) (string, error) {
	channelID, ok := utils.ChannelIDOf(channelOrURL)
	if !ok || channelID == "" {
		return "", fmt.Errorf("not a channel id or URL: %v", channelOrURL)
	}
	if _, err := validateSnowflake(channelID, "channelID"); err != nil {
		return "", err
	}
	return channelID, nil
}

// validateSnowflake requires a non-empty, all-digit snowflake value before any
// API or DOM call is attempted. fmt.Sprint keeps accepting the historical
// `any` message-id arguments without changing signatures.
func validateSnowflake(value any, name string) (string, error) {
	s := strings.TrimSpace(fmt.Sprint(value))
	if s == "" || s == "<nil>" {
		return "", fmt.Errorf("%s is required (non-empty numeric snowflake)", name)
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return "", fmt.Errorf("%s must be a numeric snowflake, got %q", name, s)
		}
	}
	return s, nil
}

// apiMessages reads recent messages through the API: the bool is false when no
// token is available or the request fails, so callers can fall back to the DOM.
// A successful empty response is (empty slice, true).
func apiMessages(
	ctx context.Context,
	page playwright.Page,
	channelID string,
	limit int,
	waitTokenS float64,
) ([]discord.APIMessage, bool) {
	var token string
	if waitTokenS > 0 {
		token = discord.WaitForToken(
			page,
			time.Duration(waitTokenS*float64(time.Second)),
			tokenPoll,
		)
	} else {
		token = discord.LocalToken(page)
	}
	if token == "" {
		return nil, false
	}
	client := &discord.Client{Token: token}
	msgs, err := client.APIMessages(ctx, channelID, limit)
	if err != nil {
		return nil, false
	}
	return msgs, true
}

func pressEnter(page playwright.Page) error {
	return page.Locator(constants.ComposerSelector).First().Press("Enter")
}

func decodeAPIMessage(data json.RawMessage) (*discord.Message, bool) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var raw discord.APIMessage
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return nil, false
	}
	msg := discord.FlattenAPIMessage(raw)
	return &msg, true
}

func resolveFile(filePath string) (string, error) {
	info, err := os.Stat(filePath)
	if err != nil || info.IsDir() {
		return "", fmt.Errorf("%s: %w", filePath, os.ErrNotExist)
	}
	abs, err := filepath.Abs(filePath)
	if err != nil {
		return "", err
	}
	return abs, nil
}

func parseInt64(id string) (int64, error) {
	return strconv.ParseInt(id, 10, 64)
}

// quoteEmoji percent-encodes s as a URL path segment, leaving ASCII letters,
// digits, '-', '_', '.', '~' and '/' unchanged.
func quoteEmoji(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' || c == '/' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&0x0F])
	}
	return b.String()
}

// reprString formats a string as a single-quoted literal for the error
// messages that include one.
func reprString(s string) string {
	escaped := strings.ReplaceAll(s, "\\", "\\\\")
	escaped = strings.ReplaceAll(escaped, "'", "\\'")
	escaped = strings.ReplaceAll(escaped, "\n", "\\n")
	return "'" + escaped + "'"
}
