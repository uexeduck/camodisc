// Package reading reads a Discord channel: the rendered list, paged history,
// and scrolling.
//
// Discord only renders a window of messages and drops the ones scrolled past,
// so anything that needs the whole channel has to accumulate as it pages
// upward. This is a port of discordlib/reading.py.
package reading

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/constants"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/utils"
)

const readMessagesJS = `
(limits) => {
  const list = document.querySelector('ol[data-list-id="chat-messages"]');
  if (!list) return null;

  const strip = (s) => (s || '').replace(/[\u200b\u200c\u200d\ufeff\u2060]/g, '').trim();

  // innerText is the right basis (it turns block elements into line breaks),
  // but two kinds of node inside the content element corrupt it, and since
  // innerText has to run on an attached node, both are temporarily swapped out
  // and put back rather than read from a clone.
  const textOf = (el) => {
    if (!el) return '';
    const added = [];
    const hidden = [];

    // 1. Emoji render as <img>, and innerText ignores images entirely, so a
    //    message's emoji would silently vanish. Splice the alt in as text.
    el.querySelectorAll('img[alt]').forEach((img) => {
      const alt = img.getAttribute('alt');
      if (!alt || !alt.trim()) return;
      const t = document.createTextNode(alt);
      img.parentNode.insertBefore(t, img);
      added.push(t);
    });

    // 2. An edited message carries an '(edited)' marker and a screen-reader
    //    copy of its timestamp *inside* the content element, which would come
    //    back as part of the text and never match what Discord stores.
    el.querySelectorAll('time, [class*="hiddenVisually"], [class*="edited_"]')
      .forEach((node) => {
        const placeholder = document.createComment('hidden');
        node.parentNode.replaceChild(placeholder, node);
        hidden.push([node, placeholder]);
      });

    const text = strip(el.innerText || el.textContent);

    added.forEach((t) => t.remove());
    hidden.forEach(([node, placeholder]) =>
      placeholder.parentNode.replaceChild(node, placeholder)
    );
    return text;
  };

  const out = [];
  let lastAuthor = null;

  for (const li of list.querySelectorAll('li[id^="chat-messages-"]')) {
    const parts = (li.id || '').split('-');
    const messageId = parts.length >= 4 ? parts[parts.length - 1] : null;

    const userEl = li.querySelector('span[id^="message-username-"] .username_c19a55')
                || li.querySelector('span[id^="message-username-"]');
    let author = lastAuthor;
    if (userEl) {
      author = strip(userEl.getAttribute('data-text') || userEl.textContent);
      lastAuthor = author;
    }

    const contentEl = li.querySelector('div[id^="message-content-"]');
    const timeEl = li.querySelector('time[id^="message-timestamp-"]');
    const avatarEl = li.querySelector('img[class*="avatar"]');
    const avatar = avatarEl ? avatarEl.getAttribute('src') : null;

    // The avatar URL carries the author id: .../avatars/<user id>/<hash>.
    // Grouped messages have no avatar, so this is only known when one exists.
    const avatarId = avatar && avatar.indexOf('/avatars/') !== -1
      ? (avatar.split('/avatars/')[1] || '').split('/')[0] || null
      : null;

    // An edit is marked by an '(edited)' node whose parent <time> holds when it
    // happened. textOf strips these from the text, so read them out here.
    const editedEl = li.querySelector('[class*="edited_"]');
    const editedTimeEl = editedEl ? editedEl.closest('time') : null;

    // Attachments live in a separate container and are links to the CDN. The
    // href is signed, so its last path segment is only the filename once the
    // ?ex=&is=&hm= query string is cut off -- leaving it on yields names like
    // "notes.txt?ex=6ab2..." that match nothing else. Discord also puts the
    // clean name in 'download', which is the safer source of the two.
    const accessories = li.querySelector('div[id^="message-accessories-"]');
    const attachments = [];
    if (accessories) {
      accessories.querySelectorAll('a[href*="/attachments/"]').forEach((a) => {
        const href = a.getAttribute('href') || '';
        const tail = href.split('?')[0].split('/');
        const name = a.getAttribute('download') || tail[tail.length - 1] || '';
        attachments.push({
          filename: decodeURIComponent(name),
          url: href,
        });
      });
    }

    // Embeds. A bot's message is usually an embed with no text of its own, so
    // without this a bot post reads as an empty message -- the content element
    // is genuinely empty and everything useful is in here.
    const embeds = [];
    if (accessories) {
      const embedText = (el) => {
        if (!el) return null;
        const text = strip(el.innerText || el.textContent || '');
        return text || null;
      };
      accessories
        .querySelectorAll('[class*="embedFull"], [class*="embedWrapper"]')
        .forEach((el) => {
          const fields = [];
          el.querySelectorAll('[class*="embedFieldName"]').forEach((nameEl) => {
            // The trailing underscore matters: 'embedFieldName' contains
            // 'embedField', so a looser match finds the name element itself and
            // then searches inside it for a value that is not there.
            const field = nameEl.closest('[class*="embedField_"]');
            const valueEl = field
              ? field.querySelector('[class*="embedFieldValue"]')
              : null;
            fields.push({ name: embedText(nameEl), value: embedText(valueEl) });
          });
          const link = el.querySelector('a[href]');
          embeds.push({
            title: embedText(el.querySelector('[class*="embedTitle"]')),
            description: embedText(el.querySelector('[class*="embedDescription"]')),
            author: embedText(el.querySelector('[class*="embedAuthorName"]')),
            url: link ? link.getAttribute('href') : null,
            fields: fields,
          });
        });
    }

    // A grouped message has no username of its own, and its author cannot be
    // inherited when the message it belongs to is not rendered (which happens
    // at the top edge of the window). Discord still records who it belongs to:
    // aria-labelledby points at the username element of the group's first
    // message, so keep that id to resolve the author later.
    const article = li.querySelector('[role="article"]') || li;
    const ref = (article.getAttribute('aria-labelledby') || '')
      .match(/message-username-(\d+)/);

    out.push({
      id: messageId,
      li_id: li.id,
      author: author,
      author_id: avatarId,
      author_ref: ref ? ref[1] : null,
      content: textOf(contentEl),
      timestamp: timeEl ? timeEl.getAttribute('datetime') : null,
      edited_timestamp: editedTimeEl ? editedTimeEl.getAttribute('datetime') : null,
      avatar: avatar,
      attachments: attachments,
      embeds: embeds,
      // Reactions are not reliably identifiable from the DOM, so this is always
      // empty here; read with source='api' to get them.
      reactions: [],
      source: 'dom',
    });
  }

  return limits && limits.length ? out.slice(-limits[0]) : out;
}
`

// The scrollable element is an ancestor of the message list, not the list
// itself, and Discord churns its class names constantly -- so find it by
// computed overflow and actual scroll range instead of by selector.
const scrollerJS = `
(dir) => {
  const list = document.querySelector('ol[data-list-id="chat-messages"]');
  let el = list && list.parentElement;
  while (el && el !== document.body) {
    const s = getComputedStyle(el);
    const scrollable = el.scrollHeight > el.clientHeight + 5;
    if (scrollable && (s.overflowY === 'auto' || s.overflowY === 'scroll')) {
      if (dir) el.scrollTop = dir === 'top' ? 0 : el.scrollHeight;
      return {
        scrollTop: Math.round(el.scrollTop),
        scrollHeight: el.scrollHeight,
        clientHeight: el.clientHeight,
        atTop: el.scrollTop <= 2,
        atBottom: el.scrollTop + el.clientHeight >= el.scrollHeight - 2,
      };
    }
    el = el.parentElement;
  }
  return null;
}
`

// An ephemeral answer ("Only you can see this") is delivered to this client
// only, and Discord never returns it from the channel endpoint -- GET
// /channels/<id>/messages has no record of it. The DOM is the only place it
// exists, which is why reading it back needs its own pass. Detection is by the
// footer text rather than a class name, since the class is hashed per build.
const ephemeralJS = `
() => {
  const list = document.querySelector('ol[data-list-id="chat-messages"]');
  if (!list) return [];

  const strip = (s) => (s || '').replace(/[\u200b\u200c\u200d\ufeff\u2060]/g, '').trim();
  const out = [];

  for (const li of list.querySelectorAll('li[id^="chat-messages-"]')) {
    const parts = (li.id || '').split('-');
    const messageId = parts.length >= 4 ? parts[parts.length - 1] : null;
    if (!messageId) continue;

    const contentEl = li.querySelector('div[id^="message-content-"]');
    const local = strip(contentEl ? (contentEl.innerText || contentEl.textContent) : '');
    const whole = strip(li.innerText || li.textContent);
    // The marker is a sibling of the content, so a message whose own text says
    // it (an app explaining ephemerals) does not count as one.
    const rest = whole.slice(local.length);
    if (!/only you can see this/i.test(rest)) continue;

    out.push({
      id: messageId,
      li_id: li.id,
      content: local,
      // "<text> Only you can see this - Dismiss message", with the footer kept
      // so a caller can show what Discord said about it.
      text: whole,
      source: 'dom',
    });
  }

  return out;
}
`

// Discord answers a channel deep link with an "app detected" page when the
// desktop client is installed: the document is not a client at all, just a
// section reading "Discord App Detected / Do you want to open this link in your
// Discord app?" with two buttons. Nothing renders until "Continue in Browser" is
// chosen, so every wait after it runs out on a page that was never going to
// paint -- which reads exactly like a session that is not logged in. It comes and
// goes per launch, so it has to be handled rather than worked around.
const appPromptJS = `
(click) => {
  const text = (document.body && (document.body.innerText || '')) || '';
  const present = /discord app detected|open this link in your discord app/i.test(text);
  if (!present) return null;
  if (click) {
    const wanted = /continue in browser|open in browser/i;
    for (const button of document.querySelectorAll('button, [role="button"]')) {
      const label = ((button.innerText || button.textContent) || '').trim();
      if (wanted.test(label)) {
        button.click();
        return label;
      }
    }
  }
  return '';
}
`

const clientRenderedJS = `() => {
  const root = document.querySelector('#app-mount');
  const body = document.body;
  const text = body ? (body.innerText || '').trim() : '';
  const painted = root ? root.children.length > 0 : false;
  return painted || text.length > 0;
}`

// ScrollerPosition is the position of the message scroller, mirroring the
// Python scroller_info dict keys.
type ScrollerPosition struct {
	ScrollTop    int  `json:"scrollTop"`
	ScrollHeight int  `json:"scrollHeight"`
	ClientHeight int  `json:"clientHeight"`
	AtTop        bool `json:"atTop"`
	AtBottom     bool `json:"atBottom"`
}

// EphemeralMessage is an ephemeral message currently rendered in the channel.
// Python returns these as dicts with id/li_id/content/text/source; they do not
// have the full discord.Message shape (no author, timestamp, embeds, ...).
type EphemeralMessage struct {
	ID      string `json:"id"`
	LiID    string `json:"li_id"`
	Content string `json:"content"`
	Text    string `json:"text"`
	Source  string `json:"source"`
}

// ReadHistoryOptions are the keyword arguments of Python's read_history.
type ReadHistoryOptions struct {
	// MaxPages caps the number of pages fetched (default 60).
	MaxPages int
	// PageTimeoutS is how long one page gets to arrive, in seconds (default 4).
	PageTimeoutS float64
	// SettleMs is the pause between polls, in milliseconds (default 300).
	SettleMs int
	// BackToBottom leaves the view at the newest message when done. nil
	// defaults to true.
	BackToBottom *bool
}

// ReadMessagesOptions are the keyword arguments of Python's read_messages.
// The history knobs are forwarded to ReadHistory when Full is set.
type ReadMessagesOptions struct {
	Full         bool
	MaxPages     int
	PageTimeoutS float64
	SettleMs     int
	BackToBottom *bool
}

// GotoChannelOptions are the keyword arguments of Python's goto_channel.
type GotoChannelOptions struct {
	// TimeoutS is the overall budget seed in seconds (default 45).
	TimeoutS int
	// Force reloads even when the page is already on the channel.
	Force bool
	// RequireComposer makes the composer the readiness proof (default when
	// nil, matching Python). Read-only/locked channels render the message list
	// with no composer, so DOM readers should set this to false to accept a
	// rendered message list on the channel instead.
	RequireComposer *bool
}

// WaitForMessageOptions are the keyword arguments of Python's wait_for_message.
type WaitForMessageOptions struct {
	// TimeoutS is how long to wait, in seconds (default 20).
	TimeoutS int
	// ExcludeIDs are message ids that must not match.
	ExcludeIDs map[string]struct{}
}

// domMessage is the full DOM row, including the fields (li_id, author_ref)
// that discord.Message does not carry but _resolve_authors needs.
type domMessage struct {
	ID              string               `json:"id"`
	LiID            string               `json:"li_id"`
	Author          string               `json:"author"`
	AuthorID        string               `json:"author_id"`
	AuthorRef       string               `json:"author_ref"`
	Content         string               `json:"content"`
	Timestamp       string               `json:"timestamp"`
	EditedTimestamp string               `json:"edited_timestamp"`
	Avatar          string               `json:"avatar"`
	Attachments     []discord.Attachment `json:"attachments"`
	Embeds          []discord.Embed      `json:"embeds"`
	Reactions       []discord.Reaction   `json:"reactions"`
	Source          string               `json:"source"`
}

// ScrollerInfo returns the position of the message scroller, or nil when the
// list fits on screen. It does not scroll.
func ScrollerInfo(page playwright.Page) (*ScrollerPosition, error) {
	return evalScroller(page, nil)
}

// ScrollMessagesToTop scrolls the message list to its oldest end, which prompts
// Discord to fetch the previous page of history.
func ScrollMessagesToTop(page playwright.Page) (*ScrollerPosition, error) {
	return evalScroller(page, "top")
}

// ScrollMessagesToBottom scrolls the message list back to the newest message.
func ScrollMessagesToBottom(page playwright.Page) (*ScrollerPosition, error) {
	return evalScroller(page, "bottom")
}

func evalScroller(page playwright.Page, dir any) (*ScrollerPosition, error) {
	if page == nil {
		return nil, errors.New("nil page")
	}
	value, err := page.Evaluate(scrollerJS, dir)
	if err != nil {
		return nil, fmt.Errorf("scroller: %w", err)
	}
	if value == nil {
		return nil, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode scroller result: %w", err)
	}
	var pos ScrollerPosition
	if err := json.Unmarshal(raw, &pos); err != nil {
		return nil, fmt.Errorf("decode scroller result: %w", err)
	}
	return &pos, nil
}

// normalizeChannelTitle collapses whitespace and strips Discord's "Message "
// composer label prefix, mirroring the string handling in channel_title.
func normalizeChannelTitle(label string) string {
	text := strings.Join(strings.Fields(label), " ")
	if strings.HasPrefix(strings.ToLower(text), "message ") {
		text = strings.TrimSpace(text[len("message "):])
	}
	return text
}

// ChannelTitle returns the best-effort channel name for a readable export
// title, or "" when it is not identifiable.
//
// Discord labels the composer `Message #notes`, which is the cheapest stable
// place to get the name without an API round trip.
func ChannelTitle(page playwright.Page) string {
	if page == nil {
		return ""
	}
	label, err := page.Locator(constants.ComposerSelector).First().GetAttribute("aria-label")
	if err != nil {
		return ""
	}
	if label == "" {
		return ""
	}
	return normalizeChannelTitle(label)
}

// resolveAuthors fills in missing authors from the group a message belongs to.
//
// A grouped message carries no username, and the reader can only inherit it
// from the message above. When that message is not rendered -- the usual case
// at the top edge of the window, and after paging -- the author would be
// missing. Each such message records author_ref, the id of its group's first
// message, so any author that is known gets shared across the group.
//
// Runs over a few passes and walks newest-first, because a group's start is
// always newer than its continuations (so it is resolved before them).
func resolveAuthors(msgs []domMessage) []domMessage {
	if len(msgs) == 0 {
		return msgs
	}
	byID := make(map[string]int, len(msgs))
	for i := range msgs {
		if msgs[i].ID != "" {
			byID[msgs[i].ID] = i
		}
	}

	for pass := 0; pass < 3; pass++ {
		changed := false
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Author != "" {
				continue
			}
			sourceIdx, ok := byID[msgs[i].AuthorRef]
			if ok && msgs[sourceIdx].Author != "" {
				msgs[i].Author = msgs[sourceIdx].Author
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	return msgs
}

func domToMessage(d domMessage) discord.Message {
	attachments := make([]discord.Attachment, len(d.Attachments))
	copy(attachments, d.Attachments)
	reactions := make([]discord.Reaction, len(d.Reactions))
	copy(reactions, d.Reactions)
	embeds := make([]discord.Embed, len(d.Embeds))
	for i, e := range d.Embeds {
		if e.Fields == nil {
			e.Fields = make([]discord.EmbedField, 0)
		}
		embeds[i] = e
	}
	source := d.Source
	if source == "" {
		source = "dom"
	}
	return discord.Message{
		ID:              d.ID,
		Author:          d.Author,
		AuthorID:        d.AuthorID,
		Content:         d.Content,
		Timestamp:       d.Timestamp,
		EditedTimestamp: d.EditedTimestamp,
		Avatar:          d.Avatar,
		Attachments:     attachments,
		Embeds:          embeds,
		Reactions:       reactions,
		Source:          source,
	}
}

func domToMessages(doms []domMessage) []discord.Message {
	out := make([]discord.Message, 0, len(doms))
	for i := range doms {
		out = append(out, domToMessage(doms[i]))
	}
	return out
}

// readMessagesDOM returns messages in the channel, oldest first, with the
// internal DOM-only fields still attached so callers can resolve authors
// across pages.
func readMessagesDOM(page playwright.Page, limit *int) ([]domMessage, error) {
	if page == nil {
		return nil, errors.New("nil page")
	}
	var arg any = []any{}
	if limit != nil && *limit != 0 {
		arg = []any{*limit}
	}
	value, err := page.Evaluate(readMessagesJS, arg)
	if err != nil {
		return nil, fmt.Errorf("read messages: %w", err)
	}
	if value == nil {
		return []domMessage{}, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode read messages result: %w", err)
	}
	var doms []domMessage
	if err := json.Unmarshal(raw, &doms); err != nil {
		return nil, fmt.Errorf("decode read messages result: %w", err)
	}
	if doms == nil {
		doms = []domMessage{}
	}
	return resolveAuthors(doms), nil
}

// ReadMessages returns the messages in the channel, oldest first.
//
// By default this reads only what Discord has rendered, which is fast and is
// what you want after navigating to a channel. Pass Full to page back through
// the channel's history instead (see ReadHistory); the history knobs are
// forwarded to it.
//
// Each entry has the same keys the API source produces; source is "dom".
func ReadMessages(page playwright.Page, limit *int, opts ...ReadMessagesOptions) ([]discord.Message, error) {
	var opt ReadMessagesOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	if opt.Full {
		return ReadHistory(page, nil, limit, ReadHistoryOptions{
			MaxPages:     opt.MaxPages,
			PageTimeoutS: opt.PageTimeoutS,
			SettleMs:     opt.SettleMs,
			BackToBottom: opt.BackToBottom,
		})
	}
	doms, err := readMessagesDOM(page, limit)
	if err != nil {
		return nil, err
	}
	return domToMessages(doms), nil
}

// EphemeralMessages returns the ephemeral messages currently rendered in the
// channel.
//
// These are the answers only this account can see -- a cooldown refusal, a
// permission error, an "only you" confirmation. Discord keeps them out of the
// channel endpoint entirely, so the rendered list is the only source.
func EphemeralMessages(page playwright.Page) ([]EphemeralMessage, error) {
	if page == nil {
		return nil, errors.New("nil page")
	}
	value, err := page.Evaluate(ephemeralJS)
	if err != nil {
		return nil, fmt.Errorf("read ephemeral messages: %w", err)
	}
	if value == nil {
		return []EphemeralMessage{}, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode ephemeral result: %w", err)
	}
	var out []EphemeralMessage
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode ephemeral result: %w", err)
	}
	if out == nil {
		out = []EphemeralMessage{}
	}
	return out, nil
}

// ReadLatest returns the most recent message, optionally navigating to
// channelURL first when a non-empty URL is supplied. It returns nil when the
// channel has no rendered messages.
func ReadLatest(page playwright.Page, channelURL ...string) (*discord.Message, error) {
	if len(channelURL) > 0 && channelURL[0] != "" {
		// Reading the latest message works on read-only channels too.
		noComposer := false
		if err := GotoChannel(page, channelURL[0], GotoChannelOptions{RequireComposer: &noComposer}); err != nil {
			return nil, err
		}
	}
	msgs, err := ReadMessages(page, nil)
	if err != nil {
		return nil, err
	}
	if len(msgs) == 0 {
		return nil, nil
	}
	msg := msgs[len(msgs)-1]
	return &msg, nil
}

func parseSnowflake(id string) int64 {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// tailLimit mirrors Python slicing msgs[-limit:].
func tailLimit[T any](items []T, limit int) []T {
	if limit > 0 {
		if len(items) <= limit {
			return items
		}
		return items[len(items)-limit:]
	}
	if limit < 0 {
		skip := -limit
		if skip >= len(items) {
			return items[:0]
		}
		return items[skip:]
	}
	return items
}

// ReadHistory pages back through a channel and returns its messages, oldest
// first.
//
// Discord only renders a window of messages and loads older ones as the list is
// scrolled up, dropping the ones scrolled past. So this walks upward
// accumulating by message id until the history stops growing, which is what
// makes a channel longer than one screen readable.
//
// Escapes from the loop, so a channel that never stops loading cannot hang the
// caller: MaxPages caps the number of pages fetched, and two consecutive pages
// that yield nothing new count as the top of the channel. A page is given up to
// PageTimeoutS to arrive, polled every SettleMs.
//
// limit returns the most recent N and stops paging as soon as it has them. The
// view is left at the newest message unless BackToBottom is false.
func ReadHistory(page playwright.Page, url *string, limit *int, opts ...ReadHistoryOptions) ([]discord.Message, error) {
	if url != nil && *url != "" {
		// History only reads the rendered list, so read-only channels with no
		// composer are usable.
		noComposer := false
		if err := GotoChannel(page, *url, GotoChannelOptions{RequireComposer: &noComposer}); err != nil {
			return nil, err
		}
	}

	opt := ReadHistoryOptions{}
	if len(opts) > 0 {
		opt = opts[0]
	}
	maxPages := opt.MaxPages
	if maxPages <= 0 {
		maxPages = 60
	}
	pageTimeoutS := opt.PageTimeoutS
	if pageTimeoutS <= 0 {
		pageTimeoutS = 4.0
	}
	settleMs := opt.SettleMs
	if settleMs <= 0 {
		settleMs = 300
	}
	backToBottom := true
	if opt.BackToBottom != nil {
		backToBottom = *opt.BackToBottom
	}

	collected := make(map[string]domMessage)
	order := make([]string, 0)

	absorb := func() (int, error) {
		added := 0
		msgs, err := readMessagesDOM(page, nil)
		if err != nil {
			return added, err
		}
		for i := range msgs {
			msg := &msgs[i]
			if msg.ID != "" {
				if _, ok := collected[msg.ID]; !ok {
					collected[msg.ID] = *msg
					order = append(order, msg.ID)
					added++
				}
			}
		}
		return added, nil
	}

	if _, err := absorb(); err != nil {
		return nil, err
	}
	barren := 0

	for pageIdx := 0; pageIdx < maxPages; pageIdx++ {
		if limit != nil && *limit != 0 && len(collected) >= *limit {
			break
		}

		info, err := ScrollerInfo(page)
		if err != nil {
			return nil, err
		}
		if info == nil {
			// Nothing to scroll: the whole channel already fits on screen.
			break
		}
		if info.AtTop && barren != 0 {
			// Already at the oldest message and the last attempt found nothing.
			break
		}

		if _, err := ScrollMessagesToTop(page); err != nil {
			return nil, err
		}

		// Older messages arrive over the websocket, so poll rather than guess.
		waited := 0
		grew := false
		for float64(waited) < pageTimeoutS*1000 {
			page.WaitForTimeout(float64(settleMs))
			waited += settleMs
			added, err := absorb()
			if err != nil {
				return nil, err
			}
			if added > 0 {
				grew = true
				break
			}
		}

		if grew {
			barren = 0
		} else {
			barren++
			if barren >= 2 {
				break
			}
		}
	}

	// Resolving authors only once everything is collected is what lets the
	// topmost message of each page inherit from the group above it, which was
	// never on screen at the same time.
	doms := make([]domMessage, 0, len(collected))
	for _, id := range order {
		doms = append(doms, collected[id])
	}
	sort.SliceStable(doms, func(i, j int) bool {
		return parseSnowflake(doms[i].ID) < parseSnowflake(doms[j].ID)
	})
	doms = resolveAuthors(doms)
	if limit != nil && *limit != 0 {
		doms = tailLimit(doms, *limit)
	}

	if backToBottom {
		if _, err := ScrollMessagesToBottom(page); err != nil {
			return nil, err
		}
		// The list repaints the newest window asynchronously, so wait for the
		// newest message that was read to actually be back on screen rather
		// than sleeping a fixed interval and hoping. Bounded, so a view that
		// will not reach it cannot hang the call.
		newest := ""
		if len(doms) > 0 {
			newest = doms[len(doms)-1].ID
		}
		waited := settleMs
		page.WaitForTimeout(float64(settleMs))
		for newest != "" && waited < 3000 {
			msgs, err := ReadMessages(page, nil)
			if err != nil {
				return nil, err
			}
			found := false
			for i := range msgs {
				if msgs[i].ID == newest {
					found = true
					break
				}
			}
			if found {
				break
			}
			page.WaitForTimeout(250)
			waited += 250
		}
	}

	return domToMessages(doms), nil
}

// onChannelURLs reports whether the page URL is already showing the channel in
// url. Compared by ids rather than by string, because the client rewrites its
// own address as you move around.
func onChannelURLs(current, url string) bool {
	want, wantOK := utils.ParseChannelURL(url)
	have, haveOK := utils.ParseChannelURL(current)
	if wantOK && haveOK {
		return want.ChannelID == have.ChannelID && want.ServerID == have.ServerID
	}
	trim := func(s string) string {
		if i := strings.Index(s, "?"); i >= 0 {
			s = s[:i]
		}
		return strings.TrimRight(s, "/")
	}
	return trim(current) == trim(url)
}

func onChannel(page playwright.Page, url string) bool {
	if page == nil {
		return false
	}
	return onChannelURLs(page.URL(), url)
}

// AppPrompt returns nil when Discord's "app detected" page is not up, else what
// happened.
//
// A pointer to "" means the page is there but no "Continue in Browser" button
// was found; a pointer to a label means it was clicked. Read-only otherwise.
func AppPrompt(page playwright.Page) *string {
	return appPromptEval(page, false)
}

// DismissAppPrompt chooses "Continue in Browser" when Discord is asking about
// the app. It returns a pointer to the button's label when it was clicked,
// matching Python's Optional[str] (nil on absence or error).
func DismissAppPrompt(page playwright.Page) *string {
	return appPromptEval(page, true)
}

func appPromptEval(page playwright.Page, click bool) *string {
	if page == nil {
		return nil
	}
	value, err := page.Evaluate(appPromptJS, click)
	if err != nil {
		return nil
	}
	if value == nil {
		return nil
	}
	label, ok := value.(string)
	if !ok {
		return nil
	}
	return &label
}

// ClientRendered reports whether the document holds a live Discord client.
//
// A page can be left blank -- parked on /login after the client logged itself
// out mid-load, or with the app root never painted -- while its localStorage
// still carries a working token. This is the check that tells the difference,
// and it costs one evaluate. A local page (a test fixture) has body text and
// counts as rendered.
func ClientRendered(page playwright.Page) bool {
	if page == nil {
		return false
	}
	value, err := page.Evaluate(clientRenderedJS)
	if err != nil {
		return false
	}
	rendered, ok := value.(bool)
	return ok && rendered
}

// ClientReady reports whether the page is a usable, logged-in client.
//
// Stronger than ClientRendered: a restored session that lands on the login
// screen is authenticated (the token is there, API calls work) but useless as a
// client, so reusing it hands out a page that has to navigate somewhere else
// before anything can happen.
func ClientReady(page playwright.Page) bool {
	if page == nil {
		return false
	}
	if strings.Contains(page.URL(), "/login") {
		return false
	}
	if AppPrompt(page) != nil {
		// On the right URL, but showing the app prompt: not a client, and every
		// wait on it is wasted. Treated like /login -- rebuild it.
		return false
	}
	return ClientRendered(page)
}

// readyForRead reports whether the page is ready for a caller with the given
// composer requirement. With requireComposer set, only the composer proves the
// client is usable. Read-only/locked channels render the message list with no
// composer, so with requireComposer false a rendered message list on the right
// channel is enough.
func readyForRead(composerPresent, listPresent, rendered, onChannel, requireComposer bool) bool {
	if requireComposer {
		return composerPresent
	}
	return composerPresent || (listPresent && rendered && onChannel)
}

// postGotoComposerWait returns how many more milliseconds the composer may
// take after the post-navigation goto. A page that has rendered the client and
// is on the requested channel is progressing rather than wedged, so its
// composer wait is extended to 30s total since goto (capped by the remaining
// budget). A blank/login/wrong-URL page gets 0, keeping the fast wedge path.
func postGotoComposerWait(rendered, onChannel bool, elapsedMs, leftMs int) int {
	if !rendered || !onChannel {
		return 0
	}
	ms := 30000 - elapsedMs
	if ms > leftMs {
		ms = leftMs
	}
	if ms < 0 {
		return 0
	}
	return ms
}

// selectorPresent reports whether selector currently matches a node.
func selectorPresent(page playwright.Page, selector string) bool {
	count, err := page.Locator(selector).First().Count()
	return err == nil && count > 0
}

// GotoChannel makes sure the channel at url is open, reloading it only if
// needed.
//
// The client is a heavy SPA, and a deep link sometimes lands before it has
// finished booting: the URL is right, the token is there, and the channel never
// renders. If a second navigation does not fix it the page is not booting, it
// is wedged -- blank, or left on /login after the client logged itself out
// mid-load -- so the retry is a reload, which rebuilds the client rather than
// reusing the same broken document.
//
// A read-only or locked channel renders its message list without a composer.
// Readiness normally means the composer is present, but callers that only read
// pass RequireComposer=false so a rendered message list on the channel also
// counts and the channel is not mistaken for a wedged client.
//
// Being already on the channel is the common case, and reloading then costs
// several seconds and throws away everything the page was holding: composer
// contents, the upload chip, the scroll position, and any in-flight request.
// So an existing page on the right channel is used as it is, and Force is there
// for the rare caller that really does want a fresh load.
func GotoChannel(page playwright.Page, url string, opts ...GotoChannelOptions) error {
	if page == nil {
		return errors.New("nil page")
	}
	opt := GotoChannelOptions{}
	if len(opts) > 0 {
		opt = opts[0]
	}
	timeoutS := opt.TimeoutS
	if timeoutS <= 0 {
		timeoutS = 45
	}
	force := opt.Force
	requireComposer := true
	if opt.RequireComposer != nil {
		requireComposer = *opt.RequireComposer
	}
	timeoutF := float64(timeoutS)

	// One budget for the whole call, not one per attempt. The recovery below
	// can otherwise chain three full waits (navigate, reload, navigate again),
	// and on a client that will not boot at all that is minutes of silence
	// before the caller hears anything.
	started := time.Now()
	// A phase that needs its own time (the prompt detour, rebuilding a wedged
	// client) gets it -- but never past ceiling, so a page that is wrong in
	// every way cannot chain phases into minutes of silence before the caller
	// hears anything.
	ceiling := started.Add(time.Duration(timeoutF * 2.5 * float64(time.Second)))
	budget := started.Add(time.Duration(timeoutF * 1.5 * float64(time.Second)))

	renew := func(seconds float64) {
		candidate := time.Now().Add(time.Duration(seconds * float64(time.Second)))
		if candidate.Before(ceiling) {
			budget = candidate
		} else {
			budget = ceiling
		}
	}

	leftMs := func() int {
		ms := int(time.Until(budget).Seconds() * 1000)
		if ms < 2000 {
			return 2000
		}
		return ms
	}

	waitComposer := func(ms int) error {
		timeout := float64(ms)
		_, err := page.WaitForSelector(constants.ComposerSelector, playwright.PageWaitForSelectorOptions{
			Timeout: &timeout,
		})
		return err
	}

	// waitForItems gives the message rows time to hydrate after the list itself
	// has painted. Discord paints the chat-messages <ol> before its
	// li[id^="chat-messages-"] rows are populated, so accepting on the list
	// alone can hand the caller a "ready" page whose DOM reader then extracts
	// zero messages. The wait is bounded by the caller's allowance and its
	// timeout is deliberately ignored: an empty channel legitimately never
	// renders an item, and waiting out the bound there is an accepted tradeoff
	// rather than a failure.
	waitForItems := func(ms int) {
		timeout := float64(ms)
		_, _ = page.WaitForSelector(constants.MessageItemSelector, playwright.PageWaitForSelectorOptions{
			Timeout: &timeout,
		})
	}

	// acceptReadOnly accepts the read-only readiness proof: a rendered message
	// list on the channel, with no composer. The list gets a short bounded wait
	// so a load that is still hydrating is not rejected too early; once the
	// predicate passes, the message items get their own bounded wait so the
	// caller can read straight away.
	acceptReadOnly := func(ms int) bool {
		if requireComposer {
			return false
		}
		composerPresent := selectorPresent(page, constants.ComposerSelector)
		listPresent := selectorPresent(page, constants.MessageListSelector)
		if !listPresent && !composerPresent {
			timeout := float64(ms)
			_, err := page.WaitForSelector(constants.MessageListSelector, playwright.PageWaitForSelectorOptions{
				Timeout: &timeout,
			})
			listPresent = err == nil
		}
		ready := readyForRead(composerPresent, listPresent, ClientRendered(page), onChannel(page, url), requireComposer)
		if ready {
			waitForItems(min(8000, leftMs()))
		}
		return ready
	}

	clearPrompt := func() bool {
		label := DismissAppPrompt(page)
		if label == nil || *label == "" {
			return false
		}
		renew(timeoutF * 0.5)
		t := float64(leftMs())
		_, _ = page.Goto(url, playwright.PageGotoOptions{
			WaitUntil: playwright.WaitUntilStateDomcontentloaded,
			Timeout:   &t,
		})
		return true
	}

	if !force && onChannel(page, url) {
		if err := waitComposer(5000); err == nil {
			// Let the list hydrate too, so a caller reading straight after this
			// sees messages rather than an empty <ol>. Not fatal when the
			// channel is empty or the list has not painted yet.
			twoK := 2000.0
			_, _ = page.WaitForSelector(constants.MessageListSelector, playwright.PageWaitForSelectorOptions{
				Timeout: &twoK,
			})
			// The list can paint before its items hydrate; wait for rows so an
			// immediate read does not extract zero messages.
			waitForItems(min(8000, leftMs()))
			return nil
		}
		// A read-only/locked channel has no composer but is still readable once
		// its message list has rendered. Only reload when that is not the case.
		if acceptReadOnly(2000) {
			return nil
		}
		// On the right channel but with no composer: the client is wedged (a
		// killed run leaves exactly this). Navigating again reuses the same
		// broken document and every wait below then runs to its full timeout, so
		// rebuild the client first.
		t := float64(leftMs())
		_, _ = page.Reload(playwright.PageReloadOptions{
			WaitUntil: playwright.WaitUntilStateDomcontentloaded,
			Timeout:   &t,
		})
	}

	// A wedged document does not recover by navigating -- the same broken page
	// is reused and the navigation hangs until the composer timeout expires.
	// Rebuilding it first is what makes attaching to a long-lived browser
	// survivable, since the wedge is exactly what a killed run leaves behind.
	if !ClientRendered(page) {
		t := float64(leftMs())
		_, _ = page.Reload(playwright.PageReloadOptions{
			WaitUntil: playwright.WaitUntilStateDomcontentloaded,
			Timeout:   &t,
		})
	}

	t := float64(leftMs())
	if _, err := page.Goto(url, playwright.PageGotoOptions{
		WaitUntil: playwright.WaitUntilStateDomcontentloaded,
		Timeout:   &t,
	}); err != nil {
		return err
	}
	postGoto := time.Now()
	// A short first wait, not the full timeout: a healthy load shows the
	// composer in a few seconds, so anything slower is the wedge below and
	// waiting the whole timeout just delays rebuilding the page.
	firstWait := leftMs()
	if firstWait > 8000 {
		firstWait = 8000
	}
	if err := waitComposer(firstWait); err == nil {
		return nil
	}
	if acceptReadOnly(2000) {
		return nil
	}

	// Slow mount, not a wedge: when the client has painted and the URL is
	// the right channel, the page is progressing and the composer may still
	// be on its way. A cold headless client was observed mounting it 22.2s
	// after goto; reloading at 8s threw that load away and the recovery
	// cycle then timed out at ~25s. Give a progressing page up to 30s total
	// after goto (bounded by the remaining budget) before prompt dismissal
	// and wedge recovery run.
	slowWait := postGotoComposerWait(
		ClientRendered(page), onChannel(page, url),
		int(time.Since(postGoto).Milliseconds()), leftMs(),
	)
	if slowWait > 0 {
		if err := waitComposer(slowWait); err == nil {
			return nil
		}
		if acceptReadOnly(2000) {
			return nil
		}
	}

	// That wait can also have been spent behind Discord's "app detected" prompt,
	// which has to be dismissed before the client will boot at all.
	if clearPrompt() {
		if err := waitComposer(leftMs()); err == nil {
			return nil
		}
		if acceptReadOnly(2000) {
			return nil
		}
	}

	// Recovery. A page can end up wedged: blank, or parked on /login after the
	// client logged itself out mid-load. Navigating again does not help there,
	// because it reuses the same broken document -- only a reload rebuilds the
	// client.
	//
	// A fresh budget, not what is left of the first attempt's: rebuilding the
	// client is a different strategy rather than more of the same.
	renew(timeoutF * 0.6)
	t = float64(leftMs())
	_, _ = page.Reload(playwright.PageReloadOptions{
		WaitUntil: playwright.WaitUntilStateDomcontentloaded,
		Timeout:   &t,
	})

	t = float64(leftMs())
	if _, err := page.Goto(url, playwright.PageGotoOptions{
		WaitUntil: playwright.WaitUntilStateDomcontentloaded,
		Timeout:   &t,
	}); err != nil {
		return err
	}
	if err := waitComposer(leftMs()); err != nil {
		if acceptReadOnly(2000) {
			return nil
		}
		if !clearPrompt() {
			return err
		}
		if err := waitComposer(leftMs()); err != nil {
			if acceptReadOnly(2000) {
				return nil
			}
			return err
		}
	}
	// Let the message list finish hydrating before anyone types into it.
	finalWait := leftMs()
	if finalWait > 15000 {
		finalWait = 15000
	}
	if err := waitComposerList(finalWait, page); err == nil {
		page.WaitForTimeout(1200)
	}
	return nil
}

func waitComposerList(ms int, page playwright.Page) error {
	timeout := float64(ms)
	_, err := page.WaitForSelector(constants.MessageListSelector, playwright.PageWaitForSelectorOptions{
		Timeout: &timeout,
	})
	return err
}

// WaitForMessage waits for a message with matching content to appear in the
// channel. Comparison is normalised (whitespace and zero-width characters
// ignored). It returns nil when the timeout expires without a match.
func WaitForMessage(page playwright.Page, text string, opts ...WaitForMessageOptions) (*discord.Message, error) {
	if page == nil {
		return nil, errors.New("nil page")
	}
	opt := WaitForMessageOptions{}
	if len(opts) > 0 {
		opt = opts[0]
	}
	timeoutS := opt.TimeoutS
	if timeoutS <= 0 {
		timeoutS = 20
	}
	excludeIDs := opt.ExcludeIDs
	if excludeIDs == nil {
		excludeIDs = map[string]struct{}{}
	}

	target := utils.Norm(text)
	deadline := timeoutS * 1000
	waited := 0
	for waited < deadline {
		msgs, err := ReadMessages(page, nil)
		if err != nil {
			return nil, err
		}
		for i := len(msgs) - 1; i >= 0; i-- {
			msg := msgs[i]
			if _, excluded := excludeIDs[msg.ID]; excluded {
				continue
			}
			if utils.Norm(msg.Content) == target {
				found := msg
				return &found, nil
			}
		}
		page.WaitForTimeout(400)
		waited += 400
	}
	return nil, nil
}
