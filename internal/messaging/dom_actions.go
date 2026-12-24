package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/composer"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/reading"
	"github.com/uexeduck/camodisc/internal/utils"
)

// The *DOM functions below drive Discord's rendered UI. They exist for dom-mode:
// no direct REST mutation calls are made; all verification readbacks via the
// API are read-only.

const (
	domDefaultTimeoutS       = 45
	domMutationVerifyTimeout = 15 * time.Second
	domMenuWaitMs            = 10000
	domPollIntervalMs        = 500
	domRowWaitMs             = 15000
)

// emojiShortcodes maps a unicode emoji to Discord's picker search shortcode.
// Discord's emoji picker search matches names/shortcodes, not unicode
// characters, so ReactDOM resolves unicode input through this table (or the
// caller can pass a shortcode/name directly).
var emojiShortcodes = []struct {
	unicode string
	name    string
}{
	{"🔥", "fire"},
	{"😂", "joy"},
	{"😭", "sob"},
	{"✅", "white_check_mark"},
	{"👍", "thumbsup"},
	{"👎", "thumbsdown"},
	{"❤️", "heart"},
	{"🎉", "tada"},
	{"💯", "100"},
	{"❌", "x"},
	{"🚀", "rocket"},
	{"👀", "eyes"},
	{"🤔", "thinking"},
	{"👏", "clap"},
	{"🙏", "pray"},
	{"💀", "skull"},
	{"😀", "grinning"},
	{"😃", "smiley"},
	{"😄", "smile"},
	{"😁", "grin"},
	{"😆", "laughing"},
	{"😅", "sweat_smile"},
	{"🤣", "rofl"},
	{"😊", "blush"},
	{"😇", "innocent"},
	{"🙂", "slight_smile"},
	{"🙃", "upside_down"},
	{"😉", "wink"},
	{"😌", "relieved"},
	{"😍", "heart_eyes"},
	{"🥰", "smiling_face_with_three_hearts"},
	{"😘", "kissing_heart"},
	{"😋", "yum"},
	{"😛", "stuck_out_tongue"},
	{"😜", "stuck_out_tongue_winking_eye"},
	{"🤪", "zany_face"},
	{"🤗", "hugging"},
	{"🤓", "nerd"},
	{"😎", "sunglasses"},
	{"🥳", "partying_face"},
	{"😏", "smirk"},
	{"😒", "unamused"},
	{"😞", "disappointed"},
	{"😔", "pensive"},
	{"😟", "worried"},
	{"😕", "confused"},
	{"🙁", "slight_frown"},
	{"☹️", "frowning"},
	{"😫", "tired_face"},
	{"🥺", "pleading_face"},
	{"😢", "cry"},
	{"😤", "triumph"},
	{"😠", "angry"},
	{"😡", "rage"},
	{"🤯", "exploding_head"},
	{"😳", "flushed"},
	{"😱", "scream"},
	{"😨", "fearful"},
	{"😰", "cold_sweat"},
	{"😴", "sleeping"},
	{"😷", "mask"},
	{"🤢", "nauseated"},
	{"🤮", "vomiting"},
	{"🤧", "sneezing"},
	{"🤠", "cowboy"},
	{"🤝", "handshake"},
	{"💪", "muscle"},
	{"👋", "wave"},
	{"👌", "ok_hand"},
	{"☝️", "point_up"},
	{"👉", "point_right"},
	{"👈", "point_left"},
	{"👇", "point_down"},
	{"🙌", "raised_hands"},
	{"✌️", "v"},
	{"🤞", "crossed_fingers"},
	{"🤘", "metal"},
	{"🖕", "middle_finger"},
	{"👊", "punch"},
	{"✊", "fist"},
	{"👏", "clapping"},
	{"💔", "broken_heart"},
	{"💖", "sparkling_heart"},
	{"⭐", "star"},
	{"✨", "sparkles"},
	{"⚡", "zap"},
	{"💥", "boom"},
	{"🎊", "confetti_ball"},
	{"🎁", "gift"},
	{"🏆", "trophy"},
	{"🥇", "first_place_medal"},
	{"📌", "pushpin"},
	{"📎", "paperclip"},
	{"🗑️", "wastebasket"},
	{"👑", "crown"},
	{"💩", "poop"},
	{"🤡", "clown_face"},
	{"👻", "ghost"},
	{"🤖", "robot"},
	{"🧠", "brain"},
	{"🫡", "saluting_face"},
}

var (
	unicodeEmojiToName = make(map[string]string, len(emojiShortcodes))
	emojiNameToUnicode = make(map[string]string, len(emojiShortcodes))
)

func init() {
	for _, pair := range emojiShortcodes {
		if _, exists := unicodeEmojiToName[pair.unicode]; !exists {
			unicodeEmojiToName[pair.unicode] = pair.name
		}
		if _, exists := emojiNameToUnicode[pair.name]; !exists {
			emojiNameToUnicode[pair.name] = pair.unicode
		}
	}
}

type emojiSpec struct {
	Raw        string
	Query      string
	Unicode    string
	CustomName string
	CustomID   string
}

type messageMenu struct {
	page      playwright.Page
	channelID string
	messageID string
	menu      playwright.Locator
}

// messageLiSelector builds the exact <li> id selector for a message row.
// Discord's row id is "chat-messages-<channelID>-<messageID>", and grouped
// messages keep the same row id.
func messageLiSelector(channelID, messageID string) string {
	return fmt.Sprintf(`li[id="chat-messages-%s-%s"]`, channelID, messageID)
}

func normalizeMenuLabel(label string) string {
	return strings.Join(strings.Fields(label), " ")
}

// menuItemLabelMatches compares a rendered menu item label against the wanted
// label exactly after whitespace normalization, case-insensitively. Exactness
// matters: "Unpin Message" contains "Pin Message" as a substring.
func menuItemLabelMatches(got, want string) bool {
	return strings.EqualFold(normalizeMenuLabel(got), normalizeMenuLabel(want))
}

// confirmButtonLabel returns the exact rendered label of the confirmation
// button for a destructive/pin modal.
func confirmButtonLabel(action string) (string, error) {
	switch action {
	case "pin":
		return "Oh yeah. Pin it", nil
	case "unpin":
		return "Remove it please!", nil
	case "delete":
		return "Delete", nil
	default:
		return "", fmt.Errorf("unknown confirm action %q", action)
	}
}

func validateDOMTarget(channelOrURL, messageID any) (string, string, error) {
	channelID, err := resolveChannelID(channelOrURL)
	if err != nil {
		return "", "", err
	}
	msgID, err := validateSnowflake(messageID, "messageID")
	if err != nil {
		return "", "", err
	}
	return channelID, msgID, nil
}

func isEmojiName(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '_' || r == '+' || r == '-':
		default:
			return false
		}
	}
	return true
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// resolveEmoji turns a unicode emoji, a shortcode/name ("fire" or ":fire:"),
// or a custom emoji ("name:id") into the query to type into the picker and
// the values to match in API readbacks / reaction pills.
func resolveEmoji(input string) (emojiSpec, error) {
	raw := strings.TrimSpace(input)
	if raw == "" {
		return emojiSpec{}, errors.New("emoji is required (non-empty)")
	}
	spec := emojiSpec{Raw: raw}

	if strings.Contains(raw, ":") {
		parts := strings.Split(raw, ":")
		if len(parts) >= 2 {
			last := strings.TrimSpace(parts[len(parts)-1])
			prev := strings.TrimSpace(parts[len(parts)-2])
			if isDigits(last) && isEmojiName(prev) {
				spec.CustomName = prev
				spec.CustomID = last
				spec.Query = prev
				return spec, nil
			}
		}
		trimmed := strings.Trim(raw, ":")
		if isEmojiName(trimmed) {
			spec.Query = trimmed
			if u, ok := emojiNameToUnicode[strings.ToLower(trimmed)]; ok {
				spec.Unicode = u
			}
			return spec, nil
		}
	}

	if isEmojiName(raw) {
		spec.Query = raw
		if u, ok := emojiNameToUnicode[strings.ToLower(raw)]; ok {
			spec.Unicode = u
		}
		return spec, nil
	}

	if name, ok := unicodeEmojiToName[raw]; ok {
		spec.Unicode = raw
		spec.Query = name
		return spec, nil
	}
	stripped := strings.ReplaceAll(raw, "\ufe0f", "")
	if name, ok := unicodeEmojiToName[stripped]; ok {
		spec.Unicode = raw
		spec.Query = name
		return spec, nil
	}
	return emojiSpec{}, fmt.Errorf(
		"unsupported unicode emoji %q for picker search (pass a shortcode name such as \"fire\" or custom \"name:id\")",
		raw,
	)
}

func reactionMatchesSpec(r discord.APIReaction, spec emojiSpec) bool {
	if r.Emoji == nil {
		return false
	}
	if spec.CustomName != "" || spec.CustomID != "" {
		if spec.CustomID != "" {
			if r.Emoji.ID != "" {
				return r.Emoji.ID == spec.CustomID
			}
			return strings.EqualFold(r.Emoji.Name, spec.CustomName)
		}
		return strings.EqualFold(r.Emoji.Name, spec.CustomName)
	}
	if spec.Unicode != "" && r.Emoji.Name == spec.Unicode {
		return true
	}
	if r.Emoji.ID == "" && spec.Query != "" && strings.EqualFold(r.Emoji.Name, spec.Query) {
		return true
	}
	return false
}

func ownReactionPillMatches(aria, alt string, spec emojiSpec) bool {
	lowerAria := strings.ToLower(aria)
	if !strings.Contains(lowerAria, "press to remove your reaction") {
		return false
	}
	if spec.Unicode != "" && alt == spec.Unicode {
		return true
	}
	if spec.Raw != "" && strings.EqualFold(alt, spec.Raw) {
		return true
	}
	if spec.Query != "" && strings.Contains(lowerAria, strings.ToLower(spec.Query)) {
		return true
	}
	if spec.Unicode != "" && strings.Contains(aria, spec.Unicode) {
		return true
	}
	return false
}

func emojiButtonMatches(text, alt string, spec emojiSpec) bool {
	if spec.Unicode != "" && alt == spec.Unicode {
		return true
	}
	wanted := ":" + strings.ToLower(spec.Query) + ":"
	if spec.Query != "" {
		for _, token := range strings.Fields(text) {
			token = strings.Trim(token, ",.")
			if strings.EqualFold(token, wanted) {
				return true
			}
		}
	}
	if spec.CustomName != "" && strings.Contains(strings.ToLower(text), strings.ToLower(spec.CustomName)) {
		return true
	}
	return false
}

func ctxErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
		return nil
	}
}

func gotoDOMChannel(page playwright.Page, channelURL string, timeoutS int) error {
	_ = page.BringToFront()
	if err := reading.GotoChannel(page, channelURL, reading.GotoChannelOptions{TimeoutS: timeoutS}); err != nil {
		return err
	}
	_ = page.BringToFront()
	return nil
}

func waitVisible(loc playwright.Locator, timeoutMs float64) error {
	t := timeoutMs
	return loc.WaitFor(playwright.LocatorWaitForOptions{
		State:   playwright.WaitForSelectorStateVisible,
		Timeout: &t,
	})
}

func clickLocator(loc playwright.Locator, timeoutMs float64) error {
	t := timeoutMs
	err := loc.Click(playwright.LocatorClickOptions{Timeout: &t})
	if err == nil {
		return nil
	}
	return loc.Click(playwright.LocatorClickOptions{Timeout: &t, Force: playwright.Bool(true)})
}

func hoverMessageRow(page playwright.Page, li playwright.Locator) error {
	if err := li.ScrollIntoViewIfNeeded(); err != nil {
		return fmt.Errorf("scroll message row into view: %w", err)
	}
	// Locator.Hover moves the mouse to the row's centre after actionability
	// checks. A bare Mouse.Move to the centre sometimes failed to mount the
	// hover toolbar for grouped/mid-list rows, so keep it only as a fallback.
	hoverTimeout := 5000.0
	if err := li.Hover(playwright.LocatorHoverOptions{Timeout: &hoverTimeout}); err != nil {
		box, boxErr := li.BoundingBox()
		if boxErr != nil {
			return fmt.Errorf("message row bounding box: %w", boxErr)
		}
		if box == nil {
			return errors.New("message row has no bounding box")
		}
		if moveErr := page.Mouse().Move(box.X+box.Width/2, box.Y+box.Height/2); moveErr != nil {
			return fmt.Errorf("hover message row: %w (locator hover: %v)", moveErr, err)
		}
	}
	page.WaitForTimeout(250)
	return nil
}

// openMessageMenu hovers the message row, clicks the "More" hover-bar button,
// and waits for the message actions menu.
func openMessageMenu(
	ctx context.Context,
	page playwright.Page,
	channelURL, messageID string,
) (*messageMenu, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	channelID, msgID, err := validateDOMTarget(channelURL, messageID)
	if err != nil {
		return nil, err
	}
	if page == nil {
		return nil, errors.New("nil page")
	}
	li := page.Locator(messageLiSelector(channelID, msgID)).First()
	if err := waitVisible(li, domRowWaitMs); err != nil {
		return nil, fmt.Errorf("openMessageMenu: message row %s not visible: %w", msgID, err)
	}
	if err := hoverMessageRow(page, li); err != nil {
		return nil, fmt.Errorf("openMessageMenu: %w", err)
	}
	more := li.Locator(`[role="button"][aria-label="More"]`).First()
	if err := waitVisible(more, 5000); err != nil {
		return nil, fmt.Errorf("openMessageMenu: More button not visible: %w", err)
	}
	if err := clickLocator(more, 5000); err != nil {
		return nil, fmt.Errorf("openMessageMenu: click More: %w", err)
	}
	menu := page.Locator(`[role="menu"]`).First()
	if err := waitVisible(menu, domMenuWaitMs); err != nil {
		return nil, fmt.Errorf("openMessageMenu: message actions menu did not open: %w", err)
	}
	return &messageMenu{
		page:      page,
		channelID: channelID,
		messageID: msgID,
		menu:      menu,
	}, nil
}

func (m *messageMenu) clickItem(ctx context.Context, label string) error {
	deadline := time.Now().Add(8 * time.Second)
	var available []string
	for {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		items := m.menu.Locator(`[role="menuitem"]`)
		labels, err := items.AllInnerTexts()
		if err == nil {
			available = labels
			for i, text := range labels {
				if menuItemLabelMatches(text, label) {
					item := items.Nth(i)
					if err := clickLocator(item, 5000); err != nil {
						return fmt.Errorf("click menu item %q: %w", label, err)
					}
					m.page.WaitForTimeout(150)
					return nil
				}
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("menu item %q not found (available: %v)", label, available)
		}
		m.page.WaitForTimeout(150)
	}
}

func clickHoverAction(page playwright.Page, li playwright.Locator, ariaLabel string) error {
	if err := hoverMessageRow(page, li); err != nil {
		return err
	}
	btn := li.Locator(fmt.Sprintf(`[role="button"][aria-label=%q]`, ariaLabel)).First()
	if err := waitVisible(btn, 5000); err != nil {
		return fmt.Errorf("%s button not visible: %w", ariaLabel, err)
	}
	if err := clickLocator(btn, 5000); err != nil {
		return fmt.Errorf("click %s button: %w", ariaLabel, err)
	}
	return nil
}

func clickVisibleButtonByExactText(
	ctx context.Context,
	page playwright.Page,
	label string,
	timeoutMs float64,
) error {
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	var seen []string
	for {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		buttons := page.Locator(`button`)
		count, err := buttons.Count()
		if err == nil {
			seen = seen[:0]
			for i := 0; i < count; i++ {
				btn := buttons.Nth(i)
				visible, visErr := btn.IsVisible()
				if visErr != nil || !visible {
					continue
				}
				text, txtErr := btn.InnerText()
				if txtErr != nil {
					continue
				}
				normalized := normalizeMenuLabel(text)
				seen = append(seen, normalized)
				if menuItemLabelMatches(normalized, label) {
					if err := clickLocator(btn, 5000); err != nil {
						return fmt.Errorf("click button %q: %w", label, err)
					}
					return nil
				}
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("button %q not found (visible buttons: %v)", label, seen)
		}
		page.WaitForTimeout(150)
	}
}

func waitEditBoxState(page playwright.Page, wantOpen bool, timeoutMs float64) error {
	sel := `li[id^="chat-messages-"] div[role="textbox"][data-slate-editor="true"]`
	var js string
	if wantOpen {
		js = `() => !!document.querySelector('` + sel + `')`
	} else {
		js = `() => !document.querySelector('` + sel + `')`
	}
	t := timeoutMs
	_, err := page.WaitForFunction(js, nil, playwright.PageWaitForFunctionOptions{Timeout: &t})
	return err
}

// readbackMessage looks messageID up in a read-only channel messages listing.
// GET /channels/{id}/messages/{mid} answers 403 for this account, so both a
// narrow "around" query and a recent-window query are used. A successful
// response without the id returns (nil, status, nil): the message is absent.
func readbackMessage(
	ctx context.Context,
	client *discord.Client,
	channelID, messageID string,
) (*discord.APIMessage, int, error) {
	paths := []string{
		fmt.Sprintf("/channels/%s/messages?around=%s&limit=10", channelID, messageID),
		fmt.Sprintf("/channels/%s/messages?limit=50", channelID),
	}
	responseOK := false
	lastStatus := 0
	var lastErr error
	for _, path := range paths {
		status, data, err := client.Request(ctx, http.MethodGet, path, nil)
		lastStatus = status
		if err != nil {
			lastErr = err
			continue
		}
		var msgs []discord.APIMessage
		if err := json.Unmarshal(data, &msgs); err != nil {
			lastErr = fmt.Errorf("decode messages for readback of %s: %w", messageID, err)
			continue
		}
		responseOK = true
		lastErr = nil
		for i := range msgs {
			if msgs[i].ID == messageID {
				return &msgs[i], status, nil
			}
		}
	}
	if responseOK {
		return nil, lastStatus, nil
	}
	return nil, lastStatus, lastErr
}

func fetchDOMClient(page playwright.Page) (*discord.Client, error) {
	client, err := featureTokenClient(page)
	if err != nil {
		return nil, fmt.Errorf("API readback token: %w", err)
	}
	return client, nil
}

// EditMessageDOM edits messageID through the message actions menu and inline
// Slate edit box, then confirms the stored content and edited_timestamp via a
// read-only API readback.
func EditMessageDOM(
	ctx context.Context,
	page playwright.Page,
	channelURL, messageID, text string,
	opts SendMessageOptions,
) (*discord.Message, error) {
	timeoutS := opts.TimeoutS
	if timeoutS <= 0 {
		timeoutS = domDefaultTimeoutS
	}
	delayMs := opts.DelayMs
	if delayMs <= 0 {
		delayMs = 10
	}
	channelID, msgID, err := validateDOMTarget(channelURL, messageID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("EditMessageDOM: text is required (non-empty)")
	}
	if page == nil {
		return nil, errors.New("EditMessageDOM: nil page")
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if err := gotoDOMChannel(page, channelURL, timeoutS); err != nil {
		return nil, fmt.Errorf("EditMessageDOM: goto channel: %w", err)
	}
	menu, err := openMessageMenu(ctx, page, channelURL, msgID)
	if err != nil {
		return nil, fmt.Errorf("EditMessageDOM: %w", err)
	}
	if err := menu.clickItem(ctx, "Edit Message"); err != nil {
		return nil, fmt.Errorf("EditMessageDOM: %w", err)
	}
	if err := waitEditBoxState(page, true, float64(timeoutS*1000)); err != nil {
		return nil, fmt.Errorf("EditMessageDOM: edit box did not open: %w", err)
	}
	_ = page.BringToFront()
	if !composer.ClearComposer(page, 4) {
		return nil, errors.New("EditMessageDOM: could not clear the edit box")
	}
	if !composer.TypeMessage(page, text, timeoutS, 3, &delayMs) {
		return nil, errors.New("EditMessageDOM: could not place the edited text in the edit box")
	}
	if err := pressEnter(page); err != nil {
		return nil, fmt.Errorf("EditMessageDOM: press Enter: %w", err)
	}
	if err := waitEditBoxState(page, false, float64(minInt(timeoutS, 10)*1000)); err != nil {
		return nil, fmt.Errorf("EditMessageDOM: edit box did not close: %w", err)
	}

	client, err := fetchDOMClient(page)
	if err != nil {
		return nil, fmt.Errorf("EditMessageDOM: %w", err)
	}
	deadline := time.Now().Add(time.Duration(timeoutS) * time.Second)
	var lastRaw *discord.APIMessage
	var lastErr error
	for {
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		raw, _, err := readbackMessage(ctx, client, channelID, msgID)
		switch {
		case err == nil && raw != nil:
			lastRaw = raw
			lastErr = nil
			if utils.Norm(raw.Content) == utils.Norm(text) && strings.TrimSpace(raw.EditedTimestamp) != "" {
				msg := discord.FlattenAPIMessage(*raw)
				return &msg, nil
			}
		case err != nil:
			lastErr = err
		default:
			lastErr = fmt.Errorf("message %s not found in readback", msgID)
		}
		if time.Now().After(deadline) {
			break
		}
		page.WaitForTimeout(domPollIntervalMs)
	}
	if lastRaw != nil {
		return nil, fmt.Errorf(
			"EditMessageDOM: edit was not confirmed within %ds (wanted: %s, stored: %s, edited_timestamp: %q)",
			timeoutS, reprString(text), reprString(lastRaw.Content), lastRaw.EditedTimestamp,
		)
	}
	return nil, fmt.Errorf("EditMessageDOM: API readback failed within %ds: %v", timeoutS, lastErr)
}

// DeleteMessageDOM deletes messageID through the message actions menu and the
// confirmation modal, then confirms absence via a read-only API readback.
func DeleteMessageDOM(
	ctx context.Context,
	page playwright.Page,
	channelURL, messageID string,
) error {
	channelID, msgID, err := validateDOMTarget(channelURL, messageID)
	if err != nil {
		return err
	}
	if page == nil {
		return errors.New("DeleteMessageDOM: nil page")
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if err := gotoDOMChannel(page, channelURL, domDefaultTimeoutS); err != nil {
		return fmt.Errorf("DeleteMessageDOM: goto channel: %w", err)
	}
	menu, err := openMessageMenu(ctx, page, channelURL, msgID)
	if err != nil {
		return fmt.Errorf("DeleteMessageDOM: %w", err)
	}
	if err := menu.clickItem(ctx, "Delete Message"); err != nil {
		return fmt.Errorf("DeleteMessageDOM: %w", err)
	}
	confirmLabel, err := confirmButtonLabel("delete")
	if err != nil {
		return err
	}
	if err := clickVisibleButtonByExactText(ctx, page, confirmLabel, domMenuWaitMs); err != nil {
		return fmt.Errorf("DeleteMessageDOM: confirm modal: %w", err)
	}

	client, err := fetchDOMClient(page)
	if err != nil {
		return fmt.Errorf("DeleteMessageDOM: %w", err)
	}
	deadline := time.Now().Add(domMutationVerifyTimeout)
	var lastStatus int
	var lastErr error
	for {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		_, status, err := readbackMessage(ctx, client, channelID, msgID)
		if err == nil {
			// The read-only messages listing succeeded and did not contain
			// the id: the message is gone.
			return nil
		}
		lastStatus = status
		lastErr = err
		if time.Now().After(deadline) {
			break
		}
		page.WaitForTimeout(domPollIntervalMs)
	}
	return fmt.Errorf(
		"DeleteMessageDOM: message %s still present after %s (last HTTP status %d, err: %v)",
		msgID, domMutationVerifyTimeout, lastStatus, lastErr,
	)
}

func replyReferences(raw *discord.APIMessage, targetID string) bool {
	if raw == nil {
		return false
	}
	if raw.MessageReference != nil && raw.MessageReference.MessageID == targetID {
		return true
	}
	return raw.ReferencedMessage != nil && raw.ReferencedMessage.ID == targetID
}

// ReplyDOM starts a reply to messageID through the message actions menu,
// types through the composer, and confirms the posted message references
// messageID via a read-only API readback.
func ReplyDOM(
	ctx context.Context,
	page playwright.Page,
	channelURL, messageID, text string,
	opts SendMessageOptions,
) (*discord.Message, error) {
	timeoutS := opts.TimeoutS
	if timeoutS <= 0 {
		timeoutS = domDefaultTimeoutS
	}
	delayMs := opts.DelayMs
	if delayMs <= 0 {
		delayMs = 10
	}
	channelID, msgID, err := validateDOMTarget(channelURL, messageID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("ReplyDOM: text is required (non-empty)")
	}
	if page == nil {
		return nil, errors.New("ReplyDOM: nil page")
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if err := gotoDOMChannel(page, channelURL, timeoutS); err != nil {
		return nil, fmt.Errorf("ReplyDOM: goto channel: %w", err)
	}

	beforeIDs := make(map[string]struct{})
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

	menu, err := openMessageMenu(ctx, page, channelURL, msgID)
	if err != nil {
		return nil, fmt.Errorf("ReplyDOM: %w", err)
	}
	if err := menu.clickItem(ctx, "Reply"); err != nil {
		return nil, fmt.Errorf("ReplyDOM: %w", err)
	}
	chip := page.Locator(`[role="button"][aria-label="Cancel reply"]`).First()
	if err := waitVisible(chip, 10000); err != nil {
		return nil, fmt.Errorf("ReplyDOM: reply reference chip did not appear: %w", err)
	}
	_ = page.BringToFront()
	if !composer.TypeMessage(page, text, timeoutS, 3, &delayMs) {
		return nil, errors.New("ReplyDOM: could not place the reply text in the composer")
	}
	if err := pressEnter(page); err != nil {
		return nil, fmt.Errorf("ReplyDOM: press Enter: %w", err)
	}
	confirmed := confirmSent(ctx, page, text, confirmSentOptions{
		timeoutS:  timeoutS,
		excludeID: beforeIDs,
		channelID: channelID,
		settleS:   2.0,
	})
	if confirmed == nil {
		return nil, fmt.Errorf(
			"ReplyDOM: could not confirm the reply posted within %ds; it may still have been sent",
			timeoutS,
		)
	}

	client, err := fetchDOMClient(page)
	if err != nil {
		return nil, fmt.Errorf("ReplyDOM: %w", err)
	}
	deadline := time.Now().Add(time.Duration(timeoutS) * time.Second)
	var lastErr error
	for {
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		raw, _, err := readbackMessage(ctx, client, channelID, confirmed.ID)
		switch {
		case err == nil && raw != nil:
			lastErr = nil
			if replyReferences(raw, msgID) {
				msg := discord.FlattenAPIMessage(*raw)
				return &msg, nil
			}
		case err != nil:
			lastErr = err
		default:
			lastErr = fmt.Errorf("message %s not found in readback", confirmed.ID)
		}
		if time.Now().After(deadline) {
			break
		}
		page.WaitForTimeout(domPollIntervalMs)
	}
	return nil, fmt.Errorf(
		"ReplyDOM: reply %s did not confirm a reference to %s within %ds (last err: %v)",
		confirmed.ID, msgID, timeoutS, lastErr,
	)
}

func fillEmojiSearch(page playwright.Page, search playwright.Locator, query string) error {
	// Give the picker's search handler a beat to attach after the dialog
	// first paints; filling the same tick it becomes visible can leave the
	// grid unfiltered.
	page.WaitForTimeout(350)
	for attempt := 0; attempt < 2; attempt++ {
		if err := search.Fill(query); err != nil {
			return err
		}
		page.WaitForTimeout(250)
		val, err := search.InputValue()
		if err == nil && strings.TrimSpace(val) == query {
			return nil
		}
	}
	val, _ := search.InputValue()
	return fmt.Errorf("search input holds %q, want %q", val, query)
}

func closeEmojiPicker(page playwright.Page) {
	_ = page.Keyboard().Press("Escape")
	page.WaitForTimeout(250)
}

func closeEmojiPickerIfOpen(page playwright.Page) {
	search := page.Locator(`[role="dialog"] input[role="combobox"]`)
	if count, err := search.Count(); err == nil && count > 0 {
		_ = page.Keyboard().Press("Escape")
		page.WaitForTimeout(250)
	}
}

func clickEmojiResult(
	ctx context.Context,
	page playwright.Page,
	spec emojiSpec,
	timeoutMs float64,
) error {
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	var lastCount int
	for {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		buttons := page.Locator(`[role="dialog"] button`)
		count, err := buttons.Count()
		if err == nil {
			lastCount = count
			for i := 0; i < count; i++ {
				btn := buttons.Nth(i)
				visible, visErr := btn.IsVisible()
				if visErr != nil || !visible {
					continue
				}
				text, _ := btn.InnerText()
				alt := ""
				img := btn.Locator(`img`).First()
				if imgCount, imgErr := img.Count(); imgErr == nil && imgCount > 0 {
					alt, _ = img.GetAttribute("alt")
				}
				if emojiButtonMatches(text, alt, spec) {
					if err := clickLocator(btn, 5000); err != nil {
						return fmt.Errorf("click emoji result: %w", err)
					}
					return nil
				}
			}
		}
		if time.Now().After(deadline) {
			break
		}
		page.WaitForTimeout(200)
	}
	return fmt.Errorf("no picker result matched %q (%d dialog buttons)", spec.Query, lastCount)
}

// ReactDOM adds a reaction through the hover toolbar's "Add Reaction" picker
// and verifies the reaction is present with me=true via a read-only API
// readback.
func ReactDOM(
	ctx context.Context,
	page playwright.Page,
	channelURL, messageID, emoji string,
) error {
	channelID, msgID, err := validateDOMTarget(channelURL, messageID)
	if err != nil {
		return err
	}
	spec, err := resolveEmoji(emoji)
	if err != nil {
		return err
	}
	if page == nil {
		return errors.New("ReactDOM: nil page")
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if err := gotoDOMChannel(page, channelURL, domDefaultTimeoutS); err != nil {
		return fmt.Errorf("ReactDOM: goto channel: %w", err)
	}
	_ = page.BringToFront()
	li := page.Locator(messageLiSelector(channelID, msgID)).First()
	if err := waitVisible(li, domRowWaitMs); err != nil {
		return fmt.Errorf("ReactDOM: message row %s not visible: %w", msgID, err)
	}
	if err := clickHoverAction(page, li, "Add Reaction"); err != nil {
		menu, menuErr := openMessageMenu(ctx, page, channelURL, msgID)
		if menuErr != nil {
			return fmt.Errorf("ReactDOM: open Add Reaction: %w (fallback menu: %v)", err, menuErr)
		}
		if itemErr := menu.clickItem(ctx, "Add Reaction"); itemErr != nil {
			return fmt.Errorf("ReactDOM: open Add Reaction: %w (fallback menu: %v)", err, itemErr)
		}
	}
	search := page.Locator(`[role="dialog"] input[role="combobox"]`).First()
	if err := waitVisible(search, 8000); err != nil {
		return fmt.Errorf("ReactDOM: emoji picker did not open: %w", err)
	}
	if err := fillEmojiSearch(page, search, spec.Query); err != nil {
		closeEmojiPicker(page)
		return fmt.Errorf("ReactDOM: fill emoji search %q: %w", spec.Query, err)
	}
	if err := clickEmojiResult(ctx, page, spec, 8000); err != nil {
		closeEmojiPicker(page)
		return fmt.Errorf("ReactDOM: select emoji %q: %w", emoji, err)
	}
	// Discord can leave the reaction picker open after choosing an emoji;
	// close it so the page is left clean for follow-up actions (e.g. UnreactDOM).
	closeEmojiPickerIfOpen(page)

	client, err := fetchDOMClient(page)
	if err != nil {
		return fmt.Errorf("ReactDOM: %w", err)
	}
	deadline := time.Now().Add(domMutationVerifyTimeout)
	var lastErr error
	for {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		raw, _, err := readbackMessage(ctx, client, channelID, msgID)
		switch {
		case err == nil && raw != nil:
			lastErr = nil
			for _, r := range raw.Reactions {
				if r.Me && reactionMatchesSpec(r, spec) {
					return nil
				}
			}
		case err != nil:
			lastErr = err
		default:
			lastErr = fmt.Errorf("message %s not found in readback", msgID)
		}
		if time.Now().After(deadline) {
			break
		}
		page.WaitForTimeout(domPollIntervalMs)
	}
	return fmt.Errorf(
		"ReactDOM: reaction %q not confirmed with me=true within %s (last err: %v)",
		emoji, domMutationVerifyTimeout, lastErr,
	)
}

func findOwnReactionPill(
	ctx context.Context,
	page playwright.Page,
	li playwright.Locator,
	spec emojiSpec,
	timeoutMs float64,
) (playwright.Locator, error) {
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	for {
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		pills := li.Locator(`[role="button"][aria-label*="press to remove your reaction"]`)
		count, err := pills.Count()
		if err == nil {
			for i := 0; i < count; i++ {
				pill := pills.Nth(i)
				aria, _ := pill.GetAttribute("aria-label")
				alt := ""
				img := pill.Locator(`img`).First()
				if imgCount, imgErr := img.Count(); imgErr == nil && imgCount > 0 {
					alt, _ = img.GetAttribute("alt")
				}
				if ownReactionPillMatches(aria, alt, spec) {
					return pill, nil
				}
			}
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("own reaction pill for %q not found", spec.Raw)
		}
		page.WaitForTimeout(200)
	}
}

// UnreactDOM removes the account's own reaction by clicking its reaction
// pill, then confirms me is absent/false via a read-only API readback.
func UnreactDOM(
	ctx context.Context,
	page playwright.Page,
	channelURL, messageID, emoji string,
) error {
	channelID, msgID, err := validateDOMTarget(channelURL, messageID)
	if err != nil {
		return err
	}
	spec, err := resolveEmoji(emoji)
	if err != nil {
		return err
	}
	if page == nil {
		return errors.New("UnreactDOM: nil page")
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if err := gotoDOMChannel(page, channelURL, domDefaultTimeoutS); err != nil {
		return fmt.Errorf("UnreactDOM: goto channel: %w", err)
	}
	li := page.Locator(messageLiSelector(channelID, msgID)).First()
	if err := waitVisible(li, domRowWaitMs); err != nil {
		return fmt.Errorf("UnreactDOM: message row %s not visible: %w", msgID, err)
	}
	pill, err := findOwnReactionPill(ctx, page, li, spec, 10000)
	if err != nil {
		// A reaction just added on this page can briefly leave the rendered
		// row stale; one forced re-goto is an idempotent mount recovery.
		force := reading.GotoChannelOptions{TimeoutS: domDefaultTimeoutS, Force: true}
		if gotoErr := reading.GotoChannel(page, channelURL, force); gotoErr == nil {
			li = page.Locator(messageLiSelector(channelID, msgID)).First()
			if waitErr := waitVisible(li, domRowWaitMs); waitErr == nil {
				pill, err = findOwnReactionPill(ctx, page, li, spec, 10000)
			}
		}
		if err != nil {
			return fmt.Errorf("UnreactDOM: %w", err)
		}
	}
	if err := clickLocator(pill, 5000); err != nil {
		return fmt.Errorf("UnreactDOM: click own reaction pill: %w", err)
	}

	client, err := fetchDOMClient(page)
	if err != nil {
		return fmt.Errorf("UnreactDOM: %w", err)
	}
	deadline := time.Now().Add(domMutationVerifyTimeout)
	var lastErr error
	for {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		raw, _, err := readbackMessage(ctx, client, channelID, msgID)
		switch {
		case err == nil && raw != nil:
			lastErr = nil
			stillMine := false
			for _, r := range raw.Reactions {
				if r.Me && reactionMatchesSpec(r, spec) {
					stillMine = true
					break
				}
			}
			if !stillMine {
				return nil
			}
		case err != nil:
			lastErr = err
		default:
			lastErr = fmt.Errorf("message %s not found in readback", msgID)
		}
		if time.Now().After(deadline) {
			break
		}
		page.WaitForTimeout(domPollIntervalMs)
	}
	return fmt.Errorf(
		"UnreactDOM: reaction %q still present with me within %s (last err: %v)",
		emoji, domMutationVerifyTimeout, lastErr,
	)
}

func setPinnedDOM(
	ctx context.Context,
	page playwright.Page,
	channelURL, messageID string,
	pinned bool,
) error {
	op := "PinMessageDOM"
	itemLabel := "Pin Message"
	action := "pin"
	if !pinned {
		op = "UnpinMessageDOM"
		itemLabel = "Unpin Message"
		action = "unpin"
	}
	channelID, msgID, err := validateDOMTarget(channelURL, messageID)
	if err != nil {
		return err
	}
	if page == nil {
		return fmt.Errorf("%s: nil page", op)
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if err := gotoDOMChannel(page, channelURL, domDefaultTimeoutS); err != nil {
		return fmt.Errorf("%s: goto channel: %w", op, err)
	}
	menu, err := openMessageMenu(ctx, page, channelURL, msgID)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if err := menu.clickItem(ctx, itemLabel); err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	confirmLabel, err := confirmButtonLabel(action)
	if err != nil {
		return err
	}
	if err := clickVisibleButtonByExactText(ctx, page, confirmLabel, domMenuWaitMs); err != nil {
		return fmt.Errorf("%s: confirm modal: %w", op, err)
	}

	deadline := time.Now().Add(domMutationVerifyTimeout)
	var lastErr error
	for {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		pins, err := ListPins(ctx, page, channelID)
		if err == nil {
			lastErr = nil
			found := false
			for i := range pins {
				if pins[i].ID == msgID {
					found = true
					break
				}
			}
			if found == pinned {
				return nil
			}
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			break
		}
		page.WaitForTimeout(domPollIntervalMs)
	}
	return fmt.Errorf(
		"%s: pin state for %s was not confirmed via ListPins within %s (want pinned=%v, last err: %v)",
		op, msgID, domMutationVerifyTimeout, pinned, lastErr,
	)
}

// PinMessageDOM pins messageID through the message actions menu and its
// confirmation modal, then verifies the pin via a read-only ListPins readback.
func PinMessageDOM(
	ctx context.Context,
	page playwright.Page,
	channelURL, messageID string,
) error {
	return setPinnedDOM(ctx, page, channelURL, messageID, true)
}

// UnpinMessageDOM unpins messageID through the message actions menu and its
// confirmation modal, then verifies the pin is gone via a read-only ListPins
// readback.
func UnpinMessageDOM(
	ctx context.Context,
	page playwright.Page,
	channelURL, messageID string,
) error {
	return setPinnedDOM(ctx, page, channelURL, messageID, false)
}
