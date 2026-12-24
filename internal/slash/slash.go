// Package slash runs slash commands the way the client does.
//
// A user account cannot register commands or receive interactions -- those need
// a bot application. It can invoke a command an app in the channel exposes, and
// it can do that through the browser: type `/name` into the composer, pick the
// entry Discord offers, and send. No gateway, no hand-built `POST /interactions`
// payload -- the same three steps the client takes.
//
// The composer is also the only dependable signal that a command is armed.
// Picking a row replaces the plain text with an `applicationCommand` node
// holding the command's own name, so ComposerCommand reads back exactly what is
// about to be sent, and Enter is never pressed on a half-typed query -- which
// would post `/coin` as ordinary text.
//
// Everything here is keyboard- and JS-driven, with no Playwright clicks on the
// composer itself. That is a speed decision as much as a robustness one:
// Playwright waits for an element to stop moving and to actually receive the
// pointer before clicking, and the command listbox sitting over the composer
// makes that wait last as long as its timeout. Typing into a focused editor has
// no such wait.
//
// Two things to know:
//
//   - The command list comes from the channel's own autocomplete, so this only
//     sees what the account can already use there. A name Discord does not
//     offer is refused where it is typed, with the close matches in the error.
//   - An app can answer ephemerally. Those replies exist only for the invoker
//     and never appear in the channel, so they are read back from the rendered
//     list instead, and come through as match="ephemeral". Silence is not the
//     only shape a refusal takes: an app on cooldown says so in an ephemeral.
//
// This is a port of discordlib/slash.py. Composer focus/clear/read operations
// are delegated to internal/composer; the slash-specific pieces (reading the
// applicationCommand node, listbox picking, the send flow, and ephemeral
// readback) live here.
package slash

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/composer"
	"github.com/uexeduck/camodisc/internal/constants"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/reading"
	"github.com/uexeduck/camodisc/internal/utils"
)

// CommandRow is one entry in the slash-command autocomplete listbox. The JSON
// tags match the Python dict keys.
type CommandRow struct {
	Command     string `json:"command"`
	Description string `json:"description"`
	App         string `json:"app"`
	Icon        string `json:"icon"`
	ID          string `json:"id"`
	ListID      string `json:"list_id"`
	Selected    bool   `json:"selected"`
}

// Interaction is Discord's interaction block on a message: the command name
// and the invoking interaction's id.
type Interaction struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

// Reply is the message returned by SendSlash. It is the shared message contract
// plus the fields a slash answer adds: Match, and for interaction replies the
// interaction block; for ephemeral replies Ephemeral and Text (the whole
// rendered line, footer included).
type Reply struct {
	discord.Message
	Match       string       `json:"match"`
	Interaction *Interaction `json:"interaction,omitempty"`
	Ephemeral   bool         `json:"ephemeral,omitempty"`
	Text        string       `json:"text,omitempty"`
}

// SlashCommandsOptions are the keyword arguments of Python's slash_commands.
type SlashCommandsOptions struct {
	// TimeoutS is how long to wait for the listbox to settle (default 6).
	TimeoutS float64
}

// SendSlashOptions are the keyword arguments of Python's send_slash.
type SendSlashOptions struct {
	// App names the application ("Carl-bot") as a preference when two apps
	// offer the same command path; empty means the first matching row wins.
	App string
	// TimeoutS bounds navigation and awaiting the answer (default 60).
	TimeoutS int
	// Confirm waits for the app's reply; nil defaults to true.
	Confirm *bool
}

// Read the command list out of the listbox Discord renders under the composer.
// Everything is attribute- or prefix-hooked: Discord's hashed suffixes change
// between builds, and autocompleteRowHeading is the one it has kept. The
// selector is substituted rather than written twice, so the constant in
// constants stays the single source of truth.
const listboxJSTemplate = `
() => {
  const box = document.querySelector('__LISTBOX__');
  if (!box) return null;
  const strip = (s) => (s || '').replace(/[\u200b\u200c\u200d\ufeff]/g, '').trim();
  const rows = [...box.querySelectorAll('[role="option"]')].map((el) => {
    const pick = (sel) => {
      const node = el.querySelector(sel);
      return node ? strip(node.innerText || node.textContent) : null;
    };
    const img = el.querySelector('img');
    return {
      command: pick('[class*="autocompleteRowHeading"]'),
      description: pick('[class*="autocompleteRowSubheading"]'),
      app: pick('[class*="autocompleteRowContentSecondary"]'),
      icon: img ? img.getAttribute('src') : null,
      id: el.id || null,
      list_id: el.getAttribute('data-list-item-id'),
      selected: el.getAttribute('aria-selected') === 'true',
    };
  });
  const title = box.querySelector('[id$="-title"]');
  return { title: title ? strip(title.innerText || title.textContent) : null, rows: rows };
}
`

var listboxJS = strings.ReplaceAll(listboxJSTemplate, "__LISTBOX__", constants.CommandListboxSelector)

const composerCommandJS = `(sel) => {
  const composer = document.querySelector('div[role="textbox"][data-slate-editor="true"]');
  if (!composer) return null;
  const node = composer.querySelector(sel);
  if (!node) return null;
  const name = node.querySelector('[class*="commandName"]');
  const text = (name ? name.innerText : node.innerText) || '';
  return text.replace(/\s+/g, ' ').trim() || null;
}`

const composerRawJS = `(sel) => { const el = document.querySelector(sel); return el ? (el.innerText || '') : null; }`

// Slate rewrites emoji to shortcodes and pads them with newlines, so the shape
// comparison below mirrors composer.py's _skeleton. internal/composer keeps its
// skeleton helper unexported, and ComposerMatches only checks whole-text
// equality -- _append_text needs prefix/contains checks, hence this local copy.
var emojiRE = regexp.MustCompile(
	`[\x{1f000}-\x{1faff}\x{2600}-\x{27bf}` +
		`\x{2190}-\x{21ff}\x{2b00}-\x{2bff}\x{fe0f}]+`,
)

var shortcodeRE = regexp.MustCompile(`:[a-zA-Z0-9_+-]+:`)

func skeleton(text string, shortcodes bool) string {
	if shortcodes {
		text = shortcodeRE.ReplaceAllString(text, "")
	} else {
		text = emojiRE.ReplaceAllString(text, "")
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f) {
			return -1
		}
		return r
	}, text)
}

type listboxData struct {
	Title string       `json:"title"`
	Rows  []CommandRow `json:"rows"`
}

// ComposerCommand returns the slash command currently armed in the composer, or
// nil.
//
// A picked command stops being text: Discord swaps it for an
// applicationCommand node whose own label is the command path. That node is
// the proof that the next Enter sends an interaction rather than a message
// starting with a slash, and reading it back is what lets SendSlash say which
// command it actually ran.
func ComposerCommand(page playwright.Page) *string {
	if page == nil {
		return nil
	}
	value, err := page.Evaluate(composerCommandJS, constants.CommandNodeSelector)
	if err != nil {
		return nil
	}
	if value == nil {
		return nil
	}
	text, ok := value.(string)
	if !ok {
		text = fmt.Sprint(value)
	}
	text = utils.Norm(text)
	if text == "" {
		return nil
	}
	return &text
}

// composerRaw returns the composer's text exactly as Slate renders it
// (whitespace included).
func composerRaw(page playwright.Page) string {
	if page == nil {
		return ""
	}
	value, err := page.Evaluate(composerRawJS, constants.ComposerSelector)
	if err != nil || value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// composerEmpty reports whether the composer holds nothing at all. An armed
// command counts as content even when its label does not come back through
// innerText.
func composerEmpty(page playwright.Page) bool {
	if ComposerCommand(page) != nil {
		return false
	}
	text, err := composer.ComposerText(page)
	if err != nil {
		return false
	}
	return utils.Norm(text) == ""
}

// resetComposer leaves the composer empty. True when it is.
//
// Escape comes first: while the autocomplete is open the listbox owns the
// keyboard, so a Backspace goes to it rather than to the text. The actual
// focus/clear work is delegated to composer.FocusComposer/ClearComposer.
// ClearComposer checks only the rendered text, though, and an armed command
// node can have no innerText; when one is still present after ClearComposer,
// the node is removed with the editor's own keys.
func resetComposer(page playwright.Page) bool {
	if page == nil {
		return false
	}
	_ = page.Keyboard().Press("Escape")
	page.WaitForTimeout(80)
	if composerEmpty(page) {
		return true
	}

	if composer.ClearComposer(page, 4) && composerEmpty(page) {
		return true
	}

	if ComposerCommand(page) != nil {
		if err := page.Keyboard().Press("End"); err == nil {
			_ = page.Keyboard().Press("Shift+Home")
			_ = page.Keyboard().Press("Backspace")
			page.WaitForTimeout(100)
			if composerEmpty(page) {
				return true
			}
		}
		count := utf8.RuneCountInString(composerRaw(page)) + 4
		for i := 0; i < count; i++ {
			if err := page.Keyboard().Press("Backspace"); err != nil {
				return false
			}
		}
		page.WaitForTimeout(100)
	}
	return composerEmpty(page)
}

// typeText types text as real keystrokes, from the end of the composer.
//
// Real keystrokes rather than one atomic insert: against an editor holding a
// command node or a restored draft an insert lands alongside the text instead of
// replacing it, and the autocomplete only responds to key events anyway. The
// cost is dropped characters under a fast burst, which is why the caller
// verifies and retries. A 20ms delay is clear of where characters get lost.
func typeText(page playwright.Page, text string, delayMs int) bool {
	if page == nil {
		return false
	}
	if !composer.FocusComposer(page, true) {
		return false
	}
	if err := page.Keyboard().Press("Control+End"); err != nil {
		return false
	}
	delay := float64(delayMs)
	if err := page.Keyboard().Type(text, playwright.KeyboardTypeOptions{Delay: &delay}); err != nil {
		return false
	}
	page.WaitForTimeout(120)
	return true
}

// typeQuery replaces whatever the composer holds with text, verified.
//
// Empty it first, then type with no selection at all. Both halves matter: an
// insert over a live selection lands twice in this editor, and typing into a
// draft appends to it. Retried because opening a channel lets the client pull
// the channel's synced draft, which can land after the query and merge with it.
func typeQuery(page playwright.Page, text string, attempts int) bool {
	wanted := utils.Norm(text)
	for attempt := 1; attempt <= attempts; attempt++ {
		if !resetComposer(page) {
			fmt.Fprintln(os.Stderr, "[discordlib] could not empty the composer; not typing")
			return false
		}
		if !typeText(page, text, 45*attempt) {
			fmt.Fprintln(os.Stderr, "[discordlib] could not type into the composer")
			return false
		}

		typed, _ := composer.ComposerText(page)
		if utils.Norm(typed) == wanted || composer.ComposerMatches(text, typed, false) {
			return true
		}

		fmt.Fprintf(
			os.Stderr,
			"[discordlib] composer mismatch on attempt %d/%d (the editor drops or reorders the occasional keystroke).\n"+
				"  wanted: %s\n  typed : %s\n",
			attempt, attempts, pyRepr(text), pyRepr(typed),
		)
	}

	resetComposer(page)
	return false
}

func readListbox(page playwright.Page) *listboxData {
	if page == nil {
		return nil
	}
	value, err := page.Evaluate(listboxJS)
	if err != nil || value == nil {
		return nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var data listboxData
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil
	}
	if data.Rows == nil {
		data.Rows = []CommandRow{}
	}
	return &data
}

func rowsOf(data *listboxData) []CommandRow {
	if data == nil || data.Rows == nil {
		return []CommandRow{}
	}
	return data.Rows
}

// rowPath is a row's command path, normalised for comparison ('/about credits').
func rowPath(row CommandRow) string {
	return strings.ToLower(utils.Norm(row.Command))
}

// sameCommand is loose path equality: leading slashes and case do not matter.
func sameCommand(a, b string) bool {
	left := strings.ToLower(strings.TrimLeft(utils.Norm(a), "/"))
	right := strings.ToLower(strings.TrimLeft(utils.Norm(b), "/"))
	return left == right
}

func rowSignature(rows []CommandRow) string {
	var b strings.Builder
	for _, row := range rows {
		fmt.Fprintf(&b, "%d:%s|", len(row.ID), row.ID)
	}
	return b.String()
}

// settledRows returns the listbox rows once the list has looked the same twice
// in a row.
//
// Discord mounts rows over a beat after the query changes, so the first
// non-empty read can be a fragment. Waiting for two identical reads costs one
// interval and removes that.
func settledRows(page playwright.Page, timeoutS float64, settleMs int) []CommandRow {
	waited := 0.0
	hasPrevious := false
	previous := ""
	latest := []CommandRow{}

	for waited < timeoutS*1000 {
		data := readListbox(page)
		if data != nil {
			latest = rowsOf(data)
			signature := rowSignature(latest)
			if len(latest) > 0 && hasPrevious && signature == previous {
				return latest
			}
			previous = signature
			hasPrevious = true
		}
		if page != nil {
			page.WaitForTimeout(float64(settleMs))
		}
		waited += float64(settleMs)
	}

	return latest
}

// SlashCommands returns the commands Discord offers for query, in the order it
// lists them.
//
// Reads the channel's own autocomplete, so the result is what the logged-in
// account can actually use in this channel right now -- including per-app
// subcommands, each of which is its own row. This has to type into the composer
// to get an answer, because the list only exists while a query is in it, and it
// leaves the composer empty afterwards. The list is the visible page of
// results, so narrow the query ('/co') rather than expecting the whole
// catalogue. Returns an empty list when Discord shows no list at all (no
// matches, or the page is not on a channel).
func SlashCommands(page playwright.Page, query string, opts ...SlashCommandsOptions) []CommandRow {
	timeoutS := 6.0
	if len(opts) > 0 && opts[0].TimeoutS > 0 {
		timeoutS = opts[0].TimeoutS
	}
	if !typeQuery(page, query, 3) {
		return []CommandRow{}
	}
	rows := settledRows(page, timeoutS, 250)
	resetComposer(page)
	return rows
}

// bestRow returns the row whose command path is path, preferring the named app.
// An app name is a preference, not a filter: fall through to the unfiltered
// match rather than refusing a command that is right there.
func bestRow(rows []CommandRow, path, app string) *CommandRow {
	matches := make([]CommandRow, 0)
	for _, row := range rows {
		if sameCommand(rowPath(row), path) {
			matches = append(matches, row)
		}
	}
	if app != "" {
		narrowed := make([]CommandRow, 0)
		wantedApp := strings.ToLower(strings.TrimSpace(app))
		for _, row := range matches {
			if strings.ToLower(strings.TrimSpace(row.App)) == wantedApp {
				narrowed = append(narrowed, row)
			}
		}
		if len(narrowed) > 0 {
			matches = narrowed
		}
	}
	if len(matches) == 0 {
		return nil
	}
	row := matches[0]
	return &row
}

// clickRow clicks a listbox row. False when both handles were stale or covered.
// This is the fallback to highlightRow, not the main route: the listbox renders
// just above the composer, so in a window shorter than the layout it is
// off-screen and cannot be clicked at all.
func clickRow(page playwright.Page, row CommandRow) bool {
	selectors := make([]string, 0, 2)
	if row.ID != "" {
		selectors = append(selectors, "#"+row.ID)
	}
	if row.ListID != "" {
		selectors = append(selectors, fmt.Sprintf(`[data-list-item-id=%q]`, row.ListID))
	}
	for _, selector := range selectors {
		timeout := 1500.0
		if err := page.Locator(selector).First().Click(playwright.LocatorClickOptions{Timeout: &timeout}); err == nil {
			return true
		}
	}
	return false
}

// selectedRow returns the row the listbox has highlighted, i.e. the one Enter
// would choose.
func selectedRow(page playwright.Page) *CommandRow {
	data := readListbox(page)
	if data == nil {
		return nil
	}
	for _, row := range rowsOf(data) {
		if row.Selected {
			copyRow := row
			return &copyRow
		}
	}
	return nil
}

// highlightRow moves the listbox highlight onto target using the arrow keys.
//
// Arrow keys rather than clicking, because the highlight is what Enter and Tab
// act on and the list is often off-screen. The final position is read back
// rather than assumed: Discord clamps the highlight at the ends of the list, so
// an overshoot would otherwise go unnoticed.
func highlightRow(page playwright.Page, target CommandRow, rows []CommandRow) bool {
	index := -1
	for i, row := range rows {
		if row.ID == target.ID {
			index = i
			break
		}
	}
	if index < 0 {
		return false
	}

	listed := readListbox(page)
	if listed == nil {
		return false
	}
	current := -1
	for i, row := range rowsOf(listed) {
		if row.Selected {
			current = i
			break
		}
	}
	if current < 0 {
		return false
	}

	key := "ArrowUp"
	if index > current {
		key = "ArrowDown"
	}
	steps := index - current
	if steps < 0 {
		steps = -steps
	}
	if steps > 25 {
		steps = 25
	}
	for i := 0; i < steps; i++ {
		_ = page.Keyboard().Press(key)
		page.WaitForTimeout(50)
	}

	highlighted := selectedRow(page)
	return highlighted != nil && sameCommand(rowPath(*highlighted), rowPath(target))
}

// armRow gets the listbox to arm row. Never sends anything.
//
// With the list open, Enter chooses the highlighted entry and does not send --
// the client wants a second Enter for that. What it must never do is press Enter
// once the list has closed: that Enter goes to the composer, and a composer
// holding the plain text '/about' posts '/about' into the channel. So the list
// is checked between attempts, and the loop stops the moment it is gone without
// having armed anything.
func armRow(page playwright.Page, row CommandRow, rows []CommandRow) bool {
	if !highlightRow(page, row, rows) {
		return false
	}

	for _, key := range []string{"Enter", "Tab"} {
		_ = page.Keyboard().Press(key)
		page.WaitForTimeout(250)
		armed := ComposerCommand(page)
		if armed != nil && sameCommand(*armed, rowPath(row)) {
			return true
		}
		if readListbox(page) == nil {
			break
		}
	}

	// Last resort: the row itself. Needs it to be clickable, which an off-screen
	// listbox is not, so this is a backstop rather than a route.
	if clickRow(page, row) {
		page.WaitForTimeout(250)
		armed := ComposerCommand(page)
		if armed != nil && sameCommand(*armed, rowPath(row)) {
			return true
		}
	}
	return false
}

// pickCommand types path, arms the row that matches it, and returns that row.
// None when Discord never offers path, or offers it without arming it.
func pickCommand(page playwright.Page, path, app string, timeoutS float64, settleMs int) *CommandRow {
	query := "/" + strings.TrimLeft(path, "/")
	if !typeQuery(page, query, 3) {
		return nil
	}

	waited := 0.0
	hasPrevious := false
	previous := ""
	for waited < timeoutS*1000 {
		data := readListbox(page)
		rows := rowsOf(data)
		signature := rowSignature(rows)

		if len(rows) > 0 && hasPrevious && signature == previous {
			row := bestRow(rows, path, app)
			if row == nil {
				return nil // the list has settled and does not offer this
			}
			if armRow(page, *row, rows) {
				return row
			}
			// Not armed: retype, which reopens a fresh list. The composer is
			// left as it was, so nothing can reach the channel by accident.
			resetComposer(page)
			if !typeQuery(page, query, 3) {
				return nil
			}
		}

		previous = signature
		hasPrevious = true
		page.WaitForTimeout(float64(settleMs))
		waited += float64(settleMs)
	}

	return nil
}

// appendText types text after an armed command, keeping the command node
// intact.
//
// Verified by shape rather than by equality: the text must have grown on the
// end we appended (the command is still armed) and must contain what was asked
// for. An exact comparison is not achievable here -- Slate rewrites emoji to
// shortcodes and pads them with newlines.
func appendText(page playwright.Page, text string) bool {
	before := composerRaw(page)
	if before != "" && !strings.HasSuffix(before, " ") && !strings.HasSuffix(before, "\n") {
		typeText(page, " ", 20)
	}
	if !typeText(page, text, 20) {
		return false
	}

	after := strings.ToLower(skeleton(composerRaw(page), true))
	return strings.Contains(after, strings.ToLower(skeleton(text, false))) &&
		strings.HasPrefix(after, strings.ToLower(skeleton(before, true)))
}

type rawAPIMessage struct {
	discord.APIMessage
	Interaction map[string]any `json:"interaction"`
}

// apiClient returns a Discord REST client for the page's session token, or nil
// when no token is available within waitTokenS seconds (zero reads it once
// without waiting).
func apiClient(page playwright.Page, waitTokenS float64) *discord.Client {
	var token string
	if waitTokenS > 0 {
		token = discord.WaitForToken(
			page,
			time.Duration(waitTokenS*float64(time.Second)),
			400*time.Millisecond,
		)
	} else {
		token = discord.LocalToken(page)
	}
	if token == "" {
		return nil
	}
	return &discord.Client{Token: token}
}

// apiMessages fetches recent messages through the shared Discord API reader.
// The bool is false when no token is available or the request fails.
func apiMessages(page playwright.Page, channelID string, limit int, waitTokenS float64) ([]discord.APIMessage, bool) {
	if page == nil || channelID == "" {
		return nil, false
	}
	client := apiClient(page, waitTokenS)
	if client == nil {
		return nil, false
	}
	msgs, err := client.APIMessages(context.Background(), channelID, limit)
	if err != nil {
		return nil, false
	}
	if msgs == nil {
		msgs = []discord.APIMessage{}
	}
	return msgs, true
}

// apiMessagesRaw is apiMessages with the raw interaction block kept: the shared
// APIMessage does not model it, and it is the honest way to identify the app's
// answer.
func apiMessagesRaw(page playwright.Page, channelID string, limit int, waitTokenS float64) ([]rawAPIMessage, bool) {
	if page == nil || channelID == "" {
		return nil, false
	}
	if limit <= 0 {
		limit = 10
	}
	client := apiClient(page, waitTokenS)
	if client == nil {
		return nil, false
	}
	path := fmt.Sprintf("/channels/%s/messages?limit=%d", channelID, limit)
	status, data, err := client.Request(context.Background(), http.MethodGet, path, nil)
	if err != nil || status != http.StatusOK || len(data) == 0 {
		return nil, false
	}
	var msgs []rawAPIMessage
	if err := json.Unmarshal(data, &msgs); err != nil {
		return nil, false
	}
	if msgs == nil {
		msgs = []rawAPIMessage{}
	}
	return msgs, true
}

// newestID returns the highest message id in the channel right now, 0 if it
// cannot be read. The API is authoritative; the rendered list is consulted only
// when the API is blind and the open page really is the channel in question.
func newestID(page playwright.Page, channelID string) int64 {
	ids := []int64{0}
	if channelID != "" {
		if msgs, ok := apiMessages(page, channelID, 5, 2.0); ok {
			for i := range msgs {
				if n, err := strconv.ParseInt(msgs[i].ID, 10, 64); err == nil {
					ids = append(ids, n)
				}
			}
		}
	}
	if len(ids) == 1 && channelID != "" && page != nil && strings.Contains(page.URL(), channelID) {
		if msgs, err := reading.ReadMessages(page, nil); err == nil {
			for i := range msgs {
				if msgs[i].ID == "" {
					continue
				}
				if n, err := strconv.ParseInt(msgs[i].ID, 10, 64); err == nil {
					ids = append(ids, n)
				}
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

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func pyValue(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func interactionUserID(interaction map[string]any) (string, bool) {
	rawUser, ok := interaction["user"]
	if !ok || rawUser == nil {
		return "", false
	}
	user, ok := rawUser.(map[string]any)
	if !ok {
		return "", false
	}
	rawID, ok := user["id"]
	if !ok || rawID == nil {
		return "", false
	}
	return pyValue(rawID), true
}

func replyFromMessage(msg discord.Message) *Reply {
	return &Reply{Message: msg}
}

type confirmInvocationOptions struct {
	sinceID    int64
	timeoutS   float64
	pollMs     int
	botGraceMs int
	seenNotes  map[string]struct{}
}

// confirmInvocation waits for the app's answer and returns it.
//
// The reply is identified the way Discord identifies it: it carries an
// interaction block naming the command and the account that invoked it. That
// keeps a busy channel honest -- a relay bot posting on its own schedule is a
// new bot message too, and counting one of those as the answer is the false
// positive a looser check produces.
//
// Apps that answer without that block still get their reply returned, but only
// after bot_grace_ms spent waiting for an interaction-tagged one, and the result
// says which of the two it was (Match).
//
// An ephemeral answer -- a cooldown refusal, a permission error -- is checked
// for on every pass too, because it is the only answer some commands give and
// it never reaches the channel endpoint. It comes back with match="ephemeral",
// Ephemeral=true, and the app's own text in Content.
func confirmInvocation(page playwright.Page, channelID, command string, opts confirmInvocationOptions) *Reply {
	me := ""
	if client := apiClient(page, 8); client != nil {
		if user, ok := client.WhoAmI(context.Background()); ok {
			me = user.ID
		}
	}
	waited := 0.0
	var candidate *Reply
	candidateAt := 0.0

	for {
		notes, _ := reading.EphemeralMessages(page)
		for _, note := range notes {
			nid := note.ID
			if nid == "" || !isDigits(nid) {
				continue
			}
			if _, seen := opts.seenNotes[nid]; seen {
				continue
			}
			noteID, err := strconv.ParseInt(nid, 10, 64)
			if err != nil || noteID <= opts.sinceID {
				continue
			}
			return &Reply{
				Message: discord.Message{
					ID:      nid,
					Author:  "discord",
					Content: note.Content,
				},
				Ephemeral: true,
				Match:     "ephemeral",
				Text:      note.Text,
			}
		}

		if msgs, ok := apiMessagesRaw(page, channelID, 10, 0); ok {
			for i := range msgs {
				msg := &msgs[i]
				mid := msg.ID
				if mid == "" {
					continue
				}
				midInt, err := strconv.ParseInt(mid, 10, 64)
				if err != nil || midInt <= opts.sinceID {
					continue
				}
				flat := discord.FlattenAPIMessage(msg.APIMessage)
				if len(msg.Interaction) > 0 {
					invokedBy, hasInvokedBy := interactionUserID(msg.Interaction)
					name := pyValue(msg.Interaction["name"])
					if name != "" && sameCommand(name, command) &&
						(!hasInvokedBy || me == "" || invokedBy == me) {
						reply := replyFromMessage(flat)
						reply.Interaction = &Interaction{
							Name: name,
							ID:   pyValue(msg.Interaction["id"]),
						}
						reply.Match = "interaction"
						return reply
					}
				}
				if msg.Author != nil && msg.Author.Bot && candidate == nil {
					reply := replyFromMessage(flat)
					reply.Match = "bot"
					candidate = reply
					candidateAt = waited
				}
			}
		}

		if candidate != nil && waited-candidateAt >= float64(opts.botGraceMs) {
			return candidate
		}
		if waited >= opts.timeoutS*1000 {
			return candidate
		}
		page.WaitForTimeout(float64(opts.pollMs))
		waited += float64(opts.pollMs)
	}
}

// SendSlash invokes an app command in the channel at url.
//
//	SendSlash(page, url, "about", nil, SendSlashOptions{})
//	SendSlash(page, url, "about", []string{"credits"}, SendSlashOptions{})
//	SendSlash(page, url, "coin", nil, SendSlashOptions{App: "examplebot"})
//
// Subcommands and options are found the way a person finds them: the whole
// invocation is typed, and the longest prefix Discord offers as a row is the
// one that gets picked. Whatever is left over is then typed as free text, which
// is what a plain string option wants.
//
// With confirm, the app's reply is awaited and returned as a Reply whose Match
// says how it was identified: an interaction-tagged message is the answer,
// match="bot" means it was taken as one on the grace timeout, and
// match="ephemeral" means the app replied privately -- a cooldown refusal reads
// that way, with the app's wording in Content and its whole line in Text.
//
// App names the application ("Carl-bot"), which matters when two apps offer the
// same command path; without it the first matching row wins.
//
// Returns nil with a nil error when the invocation could not be armed or typed
// (nothing was sent), and also when confirm is false or nothing answered. It
// returns an error when command is empty, when Discord does not offer it (with
// the close matches), or when the command list could not be read at all.
func SendSlash(page playwright.Page, url, command string, args []string, opts SendSlashOptions) (*Reply, error) {
	name := strings.TrimLeft(utils.Norm(command), "/")
	if name == "" {
		return nil, errors.New("command must be a command name, e.g. 'about' or '/about'")
	}

	tokens := []string{name}
	for _, arg := range args {
		if trimmed := strings.TrimSpace(arg); trimmed != "" {
			tokens = append(tokens, trimmed)
		}
	}

	channelID := ""
	if ref, ok := utils.ParseChannelURL(url); ok {
		channelID = ref.ChannelID
	}

	timeoutS := opts.TimeoutS
	if timeoutS <= 0 {
		timeoutS = 60
	}
	confirm := true
	if opts.Confirm != nil {
		confirm = *opts.Confirm
	}

	since := int64(0)
	if confirm && channelID != "" {
		since = newestID(page, channelID)
	}
	// Whatever is already on screen is not this command's answer.
	seenNotes := map[string]struct{}{}
	if confirm {
		notes, _ := reading.EphemeralMessages(page)
		for _, note := range notes {
			if note.ID != "" {
				seenNotes[note.ID] = struct{}{}
			}
		}
	}

	if err := reading.GotoChannel(page, url, reading.GotoChannelOptions{TimeoutS: timeoutS}); err != nil {
		return nil, err
	}

	var armed *CommandRow
	var leftover []string
	// Longest invocation first: '/about credits' is a command of its own, and
	// trying the short form first would pick the wrong one.
	for take := len(tokens); take >= 1; take-- {
		row := pickCommand(page, strings.Join(tokens[:take], " "), opts.App, 8.0, 250)
		if row != nil {
			armed = row
			leftover = tokens[take:]
			break
		}
	}

	if armed == nil {
		firstWord := name
		if fields := strings.Fields(name); len(fields) > 0 {
			firstWord = fields[0]
		}
		available := SlashCommands(page, "/"+firstWord, SlashCommandsOptions{TimeoutS: 6.0})
		limit := len(available)
		if limit > 6 {
			limit = 6
		}
		lines := make([]string, 0, limit)
		for _, row := range available[:limit] {
			lines = append(lines, fmt.Sprintf("%s [%s]", row.Command, row.App))
		}
		closeMatches := strings.Join(lines, ", ")
		resetComposer(page)
		if len(available) == 0 {
			// No list at all is not the same as a list without the command:
			// the query could not be placed, so say that rather than claim
			// Discord refused a name nothing was asked about.
			return nil, fmt.Errorf(
				"could not read the command list for %s (the query could not be typed into the composer, or the page is not on a channel)",
				pyRepr("/"+name),
			)
		}
		message := fmt.Sprintf("Discord does not offer %s in this channel", pyRepr("/"+strings.Join(tokens, " ")))
		if closeMatches != "" {
			message += ". Close matches: " + closeMatches
		}
		return nil, errors.New(message)
	}

	for _, extra := range leftover {
		if !appendText(page, extra) {
			fmt.Fprintf(
				os.Stderr,
				"[discordlib] could not type %s after %s; not sending\n",
				pyRepr(extra), pyRepr(armed.Command),
			)
			resetComposer(page)
			return nil, nil
		}
	}

	// The composer is the last word on whether anything is armed: pressing
	// Enter without a command node would post "/coin" as ordinary text, which
	// is worse than not sending.
	if ComposerCommand(page) == nil {
		fmt.Fprintf(
			os.Stderr,
			"[discordlib] %s was picked but the composer never armed it; not sending\n",
			pyRepr(armed.Command),
		)
		resetComposer(page)
		return nil, nil
	}

	// Sent from the keyboard, not by pressing the element: locator.press waits
	// for the same actionability a click does, so on a composer that sits below
	// the fold it times out instead of sending. The composer is focused, so the
	// keystroke goes to it.
	if err := page.Keyboard().Press("Enter"); err != nil {
		return nil, err
	}
	if !confirm || channelID == "" {
		return nil, nil
	}

	answered := confirmInvocation(page, channelID, name, confirmInvocationOptions{
		sinceID:    since,
		timeoutS:   float64(timeoutS),
		pollMs:     1500,
		botGraceMs: 4000,
		seenNotes:  seenNotes,
	})
	if answered == nil {
		fmt.Fprintf(
			os.Stderr,
			"[discordlib] /%s was sent but nothing answered it within %ds (no channel reply, and no ephemeral notice either)\n",
			name, timeoutS,
		)
	}
	return answered, nil
}

// InvokeSlash is SendSlash for a whole invocation in one string or list.
//
//	InvokeSlash(page, url, "/about credits", SendSlashOptions{})
//	InvokeSlash(page, url, []string{"reminder", "remindme", "5m", "call mum"}, SendSlashOptions{})
func InvokeSlash(page playwright.Page, url string, invocation any, opts SendSlashOptions) (*Reply, error) {
	var parts []string
	switch inv := invocation.(type) {
	case string:
		parts = strings.Fields(inv)
	case []string:
		parts = append([]string(nil), inv...)
	case []any:
		parts = make([]string, 0, len(inv))
		for _, item := range inv {
			parts = append(parts, fmt.Sprint(item))
		}
	default:
		return nil, errors.New("invocation must be a string or list of strings")
	}
	if len(parts) == 0 {
		return nil, errors.New("empty invocation")
	}
	return SendSlash(page, url, parts[0], parts[1:], opts)
}

// pyRepr formats a string like Python's repr for the error and stderr messages
// that include one.
func pyRepr(s string) string {
	escaped := strings.ReplaceAll(s, "\\", "\\\\")
	escaped = strings.ReplaceAll(escaped, "'", "\\'")
	escaped = strings.ReplaceAll(escaped, "\n", "\\n")
	escaped = strings.ReplaceAll(escaped, "\r", "\\r")
	escaped = strings.ReplaceAll(escaped, "\t", "\\t")
	return "'" + escaped + "'"
}
