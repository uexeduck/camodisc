package slash

import (
	"encoding/json"
	"fmt"
	"github.com/uexeduck/camodisc/internal/composer"
	"github.com/uexeduck/camodisc/internal/constants"
	"github.com/uexeduck/camodisc/internal/utils"
	"os"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mxschmitt/playwright-go"
)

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
// comparison below matches the composer skeleton. internal/composer keeps its
// skeleton helper unexported, and ComposerMatches only checks whole-text
// equality -- append-text checks need prefix/contains checks, hence this local
// copy.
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
			attempt, attempts, reprString(text), reprString(typed),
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

// normalizeQuery trims whitespace and ensures a leading slash for non-empty queries.
func normalizeQuery(query string) string {
	q := strings.TrimSpace(query)
	if q == "" {
		return ""
	}
	if !strings.HasPrefix(q, "/") {
		return "/" + q
	}
	return q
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
// catalogue. A bare "/" returns no rows: Discord opens the listbox only
// after a command-name character follows the slash, so pass a prefix such
// as "/p". Empty queries and bare "/" return an empty slice immediately without
// typing into the composer. Returns an empty list when Discord shows no list at
// all (no matches, or the page is not on a channel).
func SlashCommands(page playwright.Page, query string, opts ...SlashCommandsOptions) []CommandRow {
	normalized := normalizeQuery(query)
	if normalized == "" || normalized == "/" {
		return []CommandRow{}
	}
	timeoutS := 6.0
	if len(opts) > 0 && opts[0].TimeoutS > 0 {
		timeoutS = opts[0].TimeoutS
	}
	if !typeQuery(page, normalized, 3) {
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
