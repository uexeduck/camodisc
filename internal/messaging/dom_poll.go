package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/reading"
	"github.com/uexeduck/camodisc/internal/utils"
)

// DOM-driven poll and thread creation for dom-mode.
//
// Discord's web client does not expose a dedicated Poll button in the composer
// toolbar. Poll creation lives behind the composer's "More message options"
// (attach) button, whose menu contains "Create Poll". That opens a modal
// dialog labelled "Create a Poll" with a question textarea, answer inputs
// ("Answer 1", ...), an "Add another answer" control, a "Duration" combobox,
// an "Allow Multiple Answers" checkbox, and a "Post" submit button.
//
// Thread creation from a message lives behind the message hover toolbar's
// "More" button -> "Create Thread" menu item. That opens an inline "New
// Thread" pane (not a role=dialog) with a thread-name input (maxlength 100)
// and a starter-message textbox; pressing Enter in the starter message creates
// the thread.

const (
	domPollDialogSelector  = `[role="dialog"][aria-label="Create a Poll"]`
	domPollQuestionMax     = 300
	domPollAnswerMax       = 55
	domPollMaxAnswers      = 10
	domThreadNameMax       = 100
	domThreadStarterLabel  = "Enter a message to start the conversation!"
	domPollReadbackTimeout = 15 * time.Second
)

type domPollDurationOption struct {
	Label string
	Hours int
}

// domPollDurationOptions are the exact duration choices the Discord web poll
// dialog offers, in menu order.
var domPollDurationOptions = []domPollDurationOption{
	{Label: "1 hour", Hours: 1},
	{Label: "4 hours", Hours: 4},
	{Label: "8 hours", Hours: 8},
	{Label: "24 hours", Hours: 24},
	{Label: "3 days", Hours: 72},
	{Label: "1 week", Hours: 168},
	{Label: "2 weeks", Hours: 336},
}

// selectPollDuration maps a requested hour count to the closest duration the
// web poll dialog offers. Non-positive values select the 24-hour default.
// Ties favour the shorter duration.
func selectPollDuration(hours int) domPollDurationOption {
	if hours <= 0 {
		hours = DefaultPollDurationHours
	}
	best := domPollDurationOptions[0]
	bestDiff := absInt(hours - best.Hours)
	for _, opt := range domPollDurationOptions[1:] {
		diff := absInt(hours - opt.Hours)
		if diff < bestDiff {
			best = opt
			bestDiff = diff
		}
	}
	return best
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// domPollEmojiShortcodes maps common unicode emoji to the ASCII shortcode
// names Discord's emoji picker searches by. The picker's search field does not
// accept raw unicode emoji, so a unicode answer emoji must be translated.
var domPollEmojiShortcodes = map[string]string{
	"🔴":  "red_circle",
	"🔵":  "blue_circle",
	"🟢":  "green_circle",
	"🟡":  "yellow_circle",
	"🟠":  "orange_circle",
	"🟣":  "purple_circle",
	"⚫":  "black_circle",
	"⚪":  "white_circle",
	"😭":  "sob",
	"😂":  "joy",
	"✅":  "white_check_mark",
	"❌":  "x",
	"👍":  "thumbsup",
	"👎":  "thumbsdown",
	"❤️": "heart",
	"🔥":  "fire",
	"⭐":  "star",
	"🎉":  "tada",
	"😎":  "sunglasses",
	"🤔":  "thinking",
	"🚀":  "rocket",
	"🐢":  "turtle",
	"🍕":  "pizza",
	"☕":  "coffee",
}

// pollEmojiSearchTerm converts a PollAnswerSpec.Emoji value into the ASCII
// shortcode name the emoji picker's search box accepts. Both ":sob:" and
// "sob" pass through; mapped unicode values become their shortcode. Unknown
// non-ASCII emoji return an error instead of silently being dropped.
func pollEmojiSearchTerm(emoji string) (string, error) {
	e := strings.TrimSpace(emoji)
	if e == "" {
		return "", nil
	}
	if mapped, ok := domPollEmojiShortcodes[e]; ok {
		e = mapped
	} else if len(e) > 2 && e[0] == ':' && e[len(e)-1] == ':' {
		e = e[1 : len(e)-1]
	}
	e = strings.ToLower(e)
	if e == "" {
		return "", fmt.Errorf("emoji %q has an empty shortcode", emoji)
	}
	for _, r := range e {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') ||
			r == '_' || r == '+' || r == '-'
		if !ok {
			return "", fmt.Errorf(
				"unsupported emoji %q for the web poll picker (use an ASCII shortcode such as :red_circle:)",
				emoji,
			)
		}
	}
	return e, nil
}

// mapPollAnswerRows maps 1-based poll answer ids to 0-based DOM row indexes.
// It rejects empty lists, non-positive ids, ids beyond the rendered row count,
// and duplicates.
func mapPollAnswerRows(answerIDs []int, rowCount int) ([]int, error) {
	if len(answerIDs) == 0 {
		return nil, errors.New("at least one answer id is required")
	}
	if rowCount <= 0 {
		return nil, errors.New("poll has no answer rows")
	}
	seen := make(map[int]struct{}, len(answerIDs))
	out := make([]int, 0, len(answerIDs))
	for _, id := range answerIDs {
		if id <= 0 {
			return nil, fmt.Errorf("answer id must be a positive integer, got %d", id)
		}
		if id > rowCount {
			return nil, fmt.Errorf(
				"answer id %d is out of range (poll has %d answers)", id, rowCount,
			)
		}
		if _, dup := seen[id]; dup {
			return nil, fmt.Errorf("duplicate answer id %d", id)
		}
		seen[id] = struct{}{}
		out = append(out, id-1)
	}
	return out, nil
}

// normalizePollUISpec trims and validates a PollSpec for the web poll dialog,
// including Discord's UI-only length limits (300-character question,
// 55-character answers, 10 answers max). It reuses buildPollPayload so REST
// and DOM paths enforce the same core rules.
func normalizePollUISpec(spec PollSpec) (PollSpec, error) {
	question := strings.TrimSpace(spec.Question)
	if question == "" {
		return PollSpec{}, errors.New("poll question is required")
	}
	if utf8.RuneCountInString(question) > domPollQuestionMax {
		return PollSpec{}, fmt.Errorf(
			"poll question exceeds %d characters", domPollQuestionMax,
		)
	}
	if len(spec.Answers) == 0 {
		return PollSpec{}, errors.New("poll requires at least one answer")
	}
	if len(spec.Answers) > domPollMaxAnswers {
		return PollSpec{}, fmt.Errorf("poll allows at most %d answers", domPollMaxAnswers)
	}
	out := PollSpec{
		Content:          strings.TrimSpace(spec.Content),
		Question:         question,
		Answers:          make([]PollAnswerSpec, len(spec.Answers)),
		DurationHours:    spec.DurationHours,
		AllowMultiselect: spec.AllowMultiselect,
	}
	for i, ans := range spec.Answers {
		text := strings.TrimSpace(ans.Text)
		if text == "" {
			return PollSpec{}, fmt.Errorf("poll answer %d text is required", i+1)
		}
		if utf8.RuneCountInString(text) > domPollAnswerMax {
			return PollSpec{}, fmt.Errorf(
				"poll answer %d exceeds %d characters (Discord web limit)",
				i+1, domPollAnswerMax,
			)
		}
		emoji := strings.TrimSpace(ans.Emoji)
		if emoji != "" {
			if _, err := pollEmojiSearchTerm(emoji); err != nil {
				return PollSpec{}, fmt.Errorf("poll answer %d: %w", i+1, err)
			}
		}
		out.Answers[i] = PollAnswerSpec{Text: text, Emoji: emoji}
	}
	if _, err := buildPollPayload(out); err != nil {
		return PollSpec{}, err
	}
	return out, nil
}

// findNewestPollMessage scans API messages, returning the flattened message
// with the highest snowflake id whose poll question matches question.
func findNewestPollMessage(msgs []discord.APIMessage, question string) *discord.Message {
	want := strings.TrimSpace(question)
	var best *discord.APIMessage
	var bestID int64 = -1
	for i := range msgs {
		m := &msgs[i]
		if m.Poll == nil {
			continue
		}
		if strings.TrimSpace(m.Poll.Question.Text) != want {
			continue
		}
		id, err := parseInt64(m.ID)
		if err != nil {
			continue
		}
		if id > bestID {
			bestID = id
			best = m
		}
	}
	if best == nil {
		return nil
	}
	msg := discord.FlattenAPIMessage(*best)
	return &msg
}

func domPollBool(page playwright.Page, js string, args ...any) (bool, error) {
	v, err := page.Evaluate(js, args...)
	if err != nil {
		return false, err
	}
	ok, _ := v.(bool)
	return ok, nil
}

func domPollString(page playwright.Page, js string, args ...any) (string, error) {
	v, err := page.Evaluate(js, args...)
	if err != nil {
		return "", err
	}
	s, _ := v.(string)
	return s, nil
}

func domPollInt(page playwright.Page, js string, args ...any) (int, error) {
	v, err := page.Evaluate(js, args...)
	if err != nil {
		return 0, err
	}
	switch n := v.(type) {
	case float64:
		return int(n), nil
	case int:
		return n, nil
	case int64:
		return int(n), nil
	default:
		return 0, nil
	}
}

func domPollWaitBool(
	page playwright.Page,
	timeout time.Duration,
	js string,
	args ...any,
) (bool, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		ok, err := domPollBool(page, js, args...)
		if err != nil {
			lastErr = err
		} else if ok {
			return true, nil
		}
		if time.Now().After(deadline) {
			if lastErr != nil {
				return false, lastErr
			}
			return false, nil
		}
		page.WaitForTimeout(150)
	}
}

func domPollLocatorPresent(loc playwright.Locator) bool {
	n, err := loc.Count()
	return err == nil && n > 0
}

func domPollOpenDialog(page playwright.Page) error {
	clicked, err := domPollBool(page, `() => {
		const btns = Array.from(document.querySelectorAll('button,[role="button"]'));
		const b = btns.find(x => (x.getAttribute('aria-label')||'') === 'More message options');
		if (!b) return false;
		b.click();
		return true;
	}`)
	if err != nil {
		return fmt.Errorf("poll create UI: open composer menu: %w", err)
	}
	if !clicked {
		return errors.New("poll create UI: composer More message options button not found")
	}
	itemSel := `() => Array.from(document.querySelectorAll('[role="menuitem"]')).some(i => (i.innerText||'').trim() === 'Create Poll')`
	found, err := domPollWaitBool(page, 3*time.Second, itemSel)
	if err != nil {
		return fmt.Errorf("poll create UI: wait for Create Poll menu item: %w", err)
	}
	if !found {
		return errors.New("poll create UI: Create Poll menu item not found")
	}
	clicked, err = domPollBool(page, `() => {
		const it = Array.from(document.querySelectorAll('[role="menuitem"]')).find(i => (i.innerText||'').trim() === 'Create Poll');
		if (!it) return false;
		it.click();
		return true;
	}`)
	if err != nil {
		return fmt.Errorf("poll create UI: click Create Poll: %w", err)
	}
	if !clicked {
		return errors.New("poll create UI: could not click Create Poll menu item")
	}
	dialogSel := `() => {
		const vis = el => {
			const r = el.getBoundingClientRect();
			return r.width > 0 && r.height > 0;
		};
		return Array.from(document.querySelectorAll('[role="dialog"]')).some(d =>
			vis(d) && ((d.getAttribute('aria-label')||'') === 'Create a Poll' ||
				(d.innerText||'').includes('Create a Poll'))
		);
	}`
	opened, err := domPollWaitBool(page, 6*time.Second, dialogSel)
	if err != nil {
		return fmt.Errorf("poll create UI: wait for poll dialog: %w", err)
	}
	if !opened {
		return errors.New("poll create UI: Create a Poll dialog did not open")
	}
	return nil
}

func domPollAnswerCount(page playwright.Page) (int, error) {
	return domPollInt(page, `() => {
		const d = document.querySelector('[role="dialog"][aria-label="Create a Poll"]');
		if (!d) return 0;
		return d.querySelectorAll('input[aria-label^="Answer "]').length;
	}`)
}

func domPollEnsureAnswers(page playwright.Page, want int) error {
	for {
		have, err := domPollAnswerCount(page)
		if err != nil {
			return fmt.Errorf("poll create UI: count answer inputs: %w", err)
		}
		if have >= want {
			return nil
		}
		if have >= domPollMaxAnswers {
			return fmt.Errorf(
				"poll create UI: cannot add answer %d (dialog limit is %d)",
				want, domPollMaxAnswers,
			)
		}
		clicked, err := domPollBool(page, `() => {
			const d = document.querySelector('[role="dialog"][aria-label="Create a Poll"]');
			if (!d) return false;
			const b = Array.from(d.querySelectorAll('button,[role="button"]'))
				.find(x => (x.getAttribute('aria-label')||'') === 'Add another answer');
			if (!b) return false;
			b.click();
			return true;
		}`)
		if err != nil {
			return fmt.Errorf("poll create UI: add answer %d: %w", have+1, err)
		}
		if !clicked {
			return fmt.Errorf(
				"poll create UI: Add another answer control missing with %d answer rows (want %d)",
				have, want,
			)
		}
		grew, err := domPollWaitBool(page, 2*time.Second,
			`(n) => {
				const d = document.querySelector('[role="dialog"][aria-label="Create a Poll"]');
				return !!d && d.querySelectorAll('input[aria-label^="Answer "]').length > n;
			}`, have)
		if err != nil {
			return fmt.Errorf("poll create UI: wait for answer %d row: %w", have+1, err)
		}
		if !grew {
			return fmt.Errorf("poll create UI: answer row did not appear after clicking Add another answer")
		}
	}
}

func domPollPickEmoji(page playwright.Page, row int, emoji string) error {
	term, err := pollEmojiSearchTerm(emoji)
	if err != nil {
		return fmt.Errorf("poll create UI: answer %d: %w", row, err)
	}
	clicked, err := domPollBool(page, `(n) => {
		const d = document.querySelector('[role="dialog"][aria-label="Create a Poll"]');
		if (!d) return false;
		const b = Array.from(d.querySelectorAll('button,[role="button"]'))
			.find(x => (x.getAttribute('aria-label')||'') === ('Add emoji, answer ' + n));
		if (!b) return false;
		b.click();
		return true;
	}`, row)
	if err != nil {
		return fmt.Errorf("poll create UI: open emoji picker for answer %d: %w", row, err)
	}
	if !clicked {
		return fmt.Errorf("poll create UI: Add emoji button for answer %d not found", row)
	}
	searchReady, err := domPollWaitBool(page, 3*time.Second,
		`() => Array.from(document.querySelectorAll('input[aria-label="Search"]')).some(i => i.getBoundingClientRect().width > 0)`)
	if err != nil {
		return fmt.Errorf("poll create UI: wait for emoji search: %w", err)
	}
	if !searchReady {
		return errors.New("poll create UI: emoji picker search input not found")
	}
	search := page.Locator(`input[aria-label="Search"]`).Last()
	if err := search.Fill(term); err != nil {
		return fmt.Errorf("poll create UI: search emoji %q: %w", term, err)
	}
	found, err := domPollWaitBool(page, 4*time.Second, `(term) => {
		const inputs = Array.from(document.querySelectorAll('input[aria-label="Search"]'));
		if (!inputs.length) return false;
		const inp = inputs[inputs.length-1];
		const root = inp.closest('[role="dialog"]') || document;
		return Array.from(root.querySelectorAll('button[data-type="emoji"]'))
			.some(b => (b.getAttribute('data-name')||'') === term);
	}`, term)
	if err != nil {
		return fmt.Errorf("poll create UI: wait for emoji %q: %w", term, err)
	}
	if !found {
		_ = page.Keyboard().Press("Escape")
		return fmt.Errorf("poll create UI: emoji %q (%s) not found in picker", emoji, term)
	}
	picked, err := domPollBool(page, `(term) => {
		const inputs = Array.from(document.querySelectorAll('input[aria-label="Search"]'));
		if (!inputs.length) return false;
		const inp = inputs[inputs.length-1];
		const root = inp.closest('[role="dialog"]') || document;
		const btns = Array.from(root.querySelectorAll('button[data-type="emoji"]'))
			.filter(b => (b.getAttribute('data-name')||'') === term);
		const b = btns.find(x => !x.getAttribute('data-id')) || btns[0];
		if (!b) return false;
		b.click();
		return true;
	}`, term)
	if err != nil {
		return fmt.Errorf("poll create UI: click emoji %q: %w", term, err)
	}
	if !picked {
		return fmt.Errorf("poll create UI: emoji %q vanished before click", term)
	}
	applied, err := domPollWaitBool(page, 3*time.Second, `(n) => {
		const d = document.querySelector('[role="dialog"][aria-label="Create a Poll"]');
		if (!d) return false;
		return Array.from(d.querySelectorAll('button,[role="button"]')).some(b => {
			const a = b.getAttribute('aria-label')||'';
			return a.startsWith('Update emoji') && a.endsWith('answer ' + n);
		});
	}`, row)
	if err != nil {
		return fmt.Errorf("poll create UI: verify emoji on answer %d: %w", row, err)
	}
	if !applied {
		return fmt.Errorf("poll create UI: emoji was not applied to answer %d", row)
	}
	return nil
}

func domPollSelectDuration(page playwright.Page, opt domPollDurationOption) error {
	clicked, err := domPollBool(page, `() => {
		const d = document.querySelector('[role="dialog"][aria-label="Create a Poll"]');
		if (!d) return false;
		const c = d.querySelector('[role="combobox"][aria-label="Duration"]');
		if (!c) return false;
		c.click();
		return true;
	}`)
	if err != nil {
		return fmt.Errorf("poll create UI: open duration selector: %w", err)
	}
	if !clicked {
		return errors.New("poll create UI: Duration combobox not found")
	}
	found, err := domPollWaitBool(page, 3*time.Second, `(label) => {
		return Array.from(document.querySelectorAll('[role="option"]'))
			.some(o => (o.innerText||'').trim() === label);
	}`, opt.Label)
	if err != nil {
		return fmt.Errorf("poll create UI: wait for duration option %q: %w", opt.Label, err)
	}
	if !found {
		return fmt.Errorf("poll create UI: duration option %q not offered", opt.Label)
	}
	selected, err := domPollBool(page, `(label) => {
		const o = Array.from(document.querySelectorAll('[role="option"]'))
			.find(x => (x.innerText||'').trim() === label);
		if (!o) return false;
		o.click();
		return true;
	}`, opt.Label)
	if err != nil {
		return fmt.Errorf("poll create UI: select duration %q: %w", opt.Label, err)
	}
	if !selected {
		return fmt.Errorf("poll create UI: duration option %q disappeared before click", opt.Label)
	}
	verified, err := domPollWaitBool(page, 3*time.Second, `(label) => {
		const d = document.querySelector('[role="dialog"][aria-label="Create a Poll"]');
		if (!d) return false;
		const c = d.querySelector('[role="combobox"][aria-label="Duration"]');
		return !!c && (c.innerText||'').trim() === label;
	}`, opt.Label)
	if err != nil {
		return fmt.Errorf("poll create UI: verify duration %q: %w", opt.Label, err)
	}
	if !verified {
		return fmt.Errorf("poll create UI: Duration did not switch to %q", opt.Label)
	}
	return nil
}

func domPollEnableMultiselect(page playwright.Page) error {
	clicked, err := domPollBool(page, `() => {
		const d = document.querySelector('[role="dialog"][aria-label="Create a Poll"]');
		if (!d) return false;
		const cb = d.querySelector('input[type="checkbox"]');
		if (!cb) return false;
		if (!cb.checked) cb.click();
		return true;
	}`)
	if err != nil {
		return fmt.Errorf("poll create UI: toggle Allow Multiple Answers: %w", err)
	}
	if !clicked {
		return errors.New("poll create UI: Allow Multiple Answers checkbox not found")
	}
	checked, err := domPollWaitBool(page, 2*time.Second, `() => {
		const d = document.querySelector('[role="dialog"][aria-label="Create a Poll"]');
		const cb = d && d.querySelector('input[type="checkbox"]');
		return !!cb && cb.checked;
	}`)
	if err != nil {
		return fmt.Errorf("poll create UI: verify multiselect toggle: %w", err)
	}
	if !checked {
		return errors.New("poll create UI: Allow Multiple Answers did not become checked")
	}
	return nil
}

func domPollSubmit(page playwright.Page) error {
	clicked, err := domPollBool(page, `() => {
		const d = document.querySelector('[role="dialog"][aria-label="Create a Poll"]');
		if (!d) return false;
		const btns = Array.from(d.querySelectorAll('button,[role="button"]'));
		const b = btns.find(x => (x.innerText||'').trim() === 'Post');
		if (!b) return false;
		if (b.disabled || b.getAttribute('aria-disabled') === 'true') return false;
		b.click();
		return true;
	}`)
	if err != nil {
		return fmt.Errorf("poll create UI: submit Post: %w", err)
	}
	if !clicked {
		text, _ := domPollString(page, `() => {
			const d = document.querySelector('[role="dialog"][aria-label="Create a Poll"]');
			return d ? (d.innerText||'').slice(0, 400) : '';
		}`)
		return fmt.Errorf("poll create UI: Post button missing or disabled (%s)", text)
	}
	closed, err := domPollWaitBool(page, 8*time.Second, `() => {
		const d = document.querySelector('[role="dialog"][aria-label="Create a Poll"]');
		if (!d) return true;
		const r = d.getBoundingClientRect();
		return r.width === 0 && r.height === 0;
	}`)
	if err != nil {
		return fmt.Errorf("poll create UI: wait for dialog close: %w", err)
	}
	if !closed {
		text, _ := domPollString(page, `() => {
			const d = document.querySelector('[role="dialog"][aria-label="Create a Poll"]');
			return d ? (d.innerText||'').slice(0, 400) : '';
		}`)
		return fmt.Errorf("poll create UI: dialog stayed open after Post (%s)", text)
	}
	return nil
}

func domContextOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func domCheckContext(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

// CreatePollUI creates a poll through Discord's web UI.
//
// Flow: channel -> composer "More message options" -> "Create Poll" dialog ->
// question, answers (adding rows up to 10), optional emoji per answer, duration
// (mapped to the closest web option), optional Allow Multiple Answers ->
// "Post" -> wait for the dialog to close -> REST readback of the new message.
//
// Emoji values are entered via the answer's emoji picker using ASCII
// shortcodes; common unicode emoji are mapped, while unknown non-ASCII emoji
// return an error. PollSpec.Content has no field in Discord's poll dialog and is
// not sent by this DOM path (use CreatePoll for captioned REST polls).
func CreatePollUI(
	ctx context.Context,
	page playwright.Page,
	channelURL string,
	spec PollSpec,
	opts PollOptions,
) (*discord.Message, error) {
	normalized, err := normalizePollUISpec(spec)
	if err != nil {
		return nil, err
	}
	channelID, err := resolveChannelID(channelURL)
	if err != nil {
		return nil, err
	}
	if page == nil {
		return nil, errors.New("poll create UI: nil page")
	}
	if err := domCheckContext(ctx); err != nil {
		return nil, err
	}
	if err := reading.GotoChannel(page, channelURL, reading.GotoChannelOptions{TimeoutS: 60}); err != nil {
		return nil, fmt.Errorf("poll create UI: goto channel: %w", err)
	}
	_ = page.BringToFront()
	page.WaitForTimeout(300)
	if err := domPollOpenDialog(page); err != nil {
		return nil, err
	}

	question := page.Locator(domPollDialogSelector + ` textarea`).First()
	if !domPollLocatorPresent(question) {
		return nil, errors.New("poll create UI: question textarea not found")
	}
	if err := question.Fill(normalized.Question); err != nil {
		return nil, fmt.Errorf("poll create UI: fill question: %w", err)
	}
	if err := domPollEnsureAnswers(page, len(normalized.Answers)); err != nil {
		return nil, err
	}
	for i, ans := range normalized.Answers {
		sel := fmt.Sprintf(
			`%s input[aria-label="Answer %d"]`, domPollDialogSelector, i+1,
		)
		input := page.Locator(sel).First()
		if !domPollLocatorPresent(input) {
			return nil, fmt.Errorf("poll create UI: answer %d input not found", i+1)
		}
		if err := input.Fill(ans.Text); err != nil {
			return nil, fmt.Errorf("poll create UI: fill answer %d: %w", i+1, err)
		}
		if ans.Emoji != "" {
			if err := domPollPickEmoji(page, i+1, ans.Emoji); err != nil {
				return nil, err
			}
		}
	}
	if err := domPollSelectDuration(page, selectPollDuration(normalized.DurationHours)); err != nil {
		return nil, err
	}
	if normalized.AllowMultiselect {
		if err := domPollEnableMultiselect(page); err != nil {
			return nil, err
		}
	}

	wait := apiTokenWait
	if opts.TokenWaitS > 0 {
		wait = time.Duration(opts.TokenWaitS * float64(time.Second))
	}
	token := discord.WaitForToken(page, wait, tokenPoll)
	if token == "" {
		return nil, errors.New("poll create UI: no session token (not logged in)")
	}
	client := &discord.Client{Token: token}
	cctx := domContextOrBackground(ctx)
	var beforeID int64 = -1
	if msgs, err := client.APIMessages(cctx, channelID, 50); err == nil {
		if prior := findNewestPollMessage(msgs, normalized.Question); prior != nil {
			if id, perr := parseInt64(prior.ID); perr == nil {
				beforeID = id
			}
		}
	}

	if err := domPollSubmit(page); err != nil {
		return nil, err
	}

	deadline := time.Now().Add(domPollReadbackTimeout)
	var lastErr error
	for {
		if err := domCheckContext(ctx); err != nil {
			return nil, err
		}
		msgs, err := client.APIMessages(cctx, channelID, 50)
		if err != nil {
			lastErr = err
		} else if msg := findNewestPollMessage(msgs, normalized.Question); msg != nil {
			if id, perr := parseInt64(msg.ID); perr == nil && id > beforeID {
				return msg, nil
			}
		}
		if time.Now().After(deadline) {
			break
		}
		page.WaitForTimeout(500)
	}
	if lastErr != nil {
		return nil, fmt.Errorf("poll create UI: readback failed: %w", lastErr)
	}
	return nil, errors.New("poll create UI: posted poll not found in API readback")
}

// domPollMessageItem locates the rendered message row for messageID, falling
// back to opening the message link once when the row is not in the current
// virtualized window.
func domPollMessageItem(
	page playwright.Page,
	channelURL, channelID, messageID string,
) (playwright.Locator, error) {
	li := page.Locator(fmt.Sprintf(
		`li[id="chat-messages-%s-%s"]`, channelID, messageID,
	)).First()
	if domPollLocatorPresent(li) {
		return li, nil
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		if domPollLocatorPresent(li) {
			return li, nil
		}
		if time.Now().After(deadline) {
			break
		}
		page.WaitForTimeout(200)
	}
	ref, ok := utils.ParseChannelURL(channelURL)
	if !ok || ref.ServerID == "" || ref.ChannelID == "" {
		return li, fmt.Errorf("message %s not rendered and channel URL is not navigable", messageID)
	}
	msgURL := fmt.Sprintf("https://discord.com/channels/%s/%s/%s", ref.ServerID, ref.ChannelID, messageID)
	if err := reading.GotoChannel(page, msgURL, reading.GotoChannelOptions{TimeoutS: 60}); err != nil {
		return li, fmt.Errorf("message %s not rendered; open message link: %w", messageID, err)
	}
	_ = page.BringToFront()
	deadline = time.Now().Add(6 * time.Second)
	for {
		if domPollLocatorPresent(li) {
			return li, nil
		}
		if time.Now().After(deadline) {
			break
		}
		page.WaitForTimeout(200)
	}
	return li, fmt.Errorf("message %s not rendered in channel %s", messageID, channelID)
}

type domPollVoteTarget struct {
	AnswerID    int
	Row         int
	BeforeCount int
	Already     bool
}

func pollAnswerCounts(poll *discord.Poll) map[int]discord.PollAnswerCount {
	out := make(map[int]discord.PollAnswerCount)
	if poll == nil || poll.Results == nil {
		return out
	}
	for _, ac := range poll.Results.AnswerCounts {
		out[ac.ID] = ac
	}
	return out
}

func pollVoteSatisfied(poll *discord.Poll, targets []domPollVoteTarget) bool {
	if poll == nil || poll.Results == nil {
		return false
	}
	counts := pollAnswerCounts(poll)
	for _, t := range targets {
		ac, ok := counts[t.AnswerID]
		if !ok || !ac.MeVoted {
			return false
		}
		want := t.BeforeCount
		if !t.Already {
			want++
		}
		if ac.Count < want {
			return false
		}
	}
	return true
}

// VotePollDOM casts votes by clicking poll answer rows in the rendered message
// and verifies the result through PollResults.
//
// answerIDs are 1-based answer ids in rendered row order. Answers already
// marked me_voted in the baseline readback are not clicked again; all requested
// answers must end up me_voted with counts at least their baseline (plus one
// for newly voted answers).
func VotePollDOM(
	ctx context.Context,
	page playwright.Page,
	channelURL, messageID string,
	answerIDs []int,
) error {
	channelID, err := resolveChannelID(channelURL)
	if err != nil {
		return err
	}
	msgID, err := validateSnowflake(messageID, "messageID")
	if err != nil {
		return err
	}
	if _, err := mapPollAnswerRows(answerIDs, domPollMaxAnswers); err != nil {
		return err
	}
	if page == nil {
		return errors.New("vote poll UI: nil page")
	}
	if err := domCheckContext(ctx); err != nil {
		return err
	}
	if err := reading.GotoChannel(page, channelURL, reading.GotoChannelOptions{TimeoutS: 60}); err != nil {
		return fmt.Errorf("vote poll UI: goto channel: %w", err)
	}
	_ = page.BringToFront()
	cctx := domContextOrBackground(ctx)
	baseline, err := PollResults(cctx, page, channelID, msgID)
	if err != nil {
		return fmt.Errorf("vote poll UI: baseline readback: %w", err)
	}
	if baseline.Results != nil && baseline.Results.IsFinalized {
		return fmt.Errorf("vote poll UI: poll %s is already closed", msgID)
	}
	li, err := domPollMessageItem(page, channelURL, channelID, msgID)
	if err != nil {
		return fmt.Errorf("vote poll UI: %w", err)
	}
	_ = li.ScrollIntoViewIfNeeded()
	liSel := fmt.Sprintf(`li[id="chat-messages-%s-%s"]`, channelID, msgID)
	rowsSel := liSel + ` [aria-label="Poll options"] > *`
	rows := page.Locator(rowsSel)
	rowCount := 0
	deadline := time.Now().Add(5 * time.Second)
	for {
		if n, cerr := rows.Count(); cerr == nil && n > 0 {
			rowCount = n
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("vote poll UI: poll answer rows not found for message %s", msgID)
		}
		page.WaitForTimeout(200)
	}
	indexes, err := mapPollAnswerRows(answerIDs, rowCount)
	if err != nil {
		return fmt.Errorf("vote poll UI: %w", err)
	}
	before := pollAnswerCounts(baseline)
	targets := make([]domPollVoteTarget, 0, len(answerIDs))
	for i, id := range answerIDs {
		ac := before[id]
		targets = append(targets, domPollVoteTarget{
			AnswerID:    id,
			Row:         indexes[i],
			BeforeCount: ac.Count,
			Already:     ac.MeVoted,
		})
	}
	clickedAny := false
	for _, t := range targets {
		if t.Already {
			continue
		}
		if err := domCheckContext(ctx); err != nil {
			return err
		}
		clickedAny = true
		row := rows.Nth(t.Row)
		_ = row.ScrollIntoViewIfNeeded()
		clickErr := row.Click(playwright.LocatorClickOptions{
			Timeout: playwright.Float(5000),
		})
		if clickErr != nil {
			fallback, ferr := domPollBool(page, `([sel, idx]) => {
				const rows = Array.from(document.querySelectorAll(sel));
				const el = rows[idx];
				if (!el) return false;
				el.click();
				return true;
			}`, []any{rowsSel, t.Row})
			if ferr != nil || !fallback {
				return fmt.Errorf(
					"vote poll UI: click answer %d row: %w", t.AnswerID, clickErr,
				)
			}
		}
		page.WaitForTimeout(400)
	}
	if clickedAny {
		// The active poll UI selects answers as radios/checkboxes first and
		// submits the selection with its "Vote" button.
		voteDeadline := time.Now().Add(4 * time.Second)
		voteClicked := false
		for {
			ok, verr := domPollBool(page, `(sel) => {
				const li = document.querySelector(sel);
				if (!li) return false;
				const b = Array.from(li.querySelectorAll('button,[role="button"]'))
					.find(x => (x.innerText||'').trim() === 'Vote');
				if (!b) return false;
				if (b.disabled || b.getAttribute('aria-disabled') === 'true') return false;
				b.click();
				return true;
			}`, liSel)
			if verr == nil && ok {
				voteClicked = true
				break
			}
			if time.Now().After(voteDeadline) {
				break
			}
			page.WaitForTimeout(150)
		}
		if !voteClicked {
			return errors.New("vote poll UI: poll Vote button not found or stayed disabled")
		}
		page.WaitForTimeout(300)
	}

	deadline = time.Now().Add(12 * time.Second)
	var lastErr error
	for {
		if err := domCheckContext(ctx); err != nil {
			return err
		}
		poll, perr := PollResults(cctx, page, channelID, msgID)
		if perr != nil {
			lastErr = perr
		} else if pollVoteSatisfied(poll, targets) {
			return nil
		}
		if time.Now().After(deadline) {
			break
		}
		page.WaitForTimeout(400)
	}
	if lastErr != nil {
		return fmt.Errorf("vote poll UI: verification readback failed: %w", lastErr)
	}
	return fmt.Errorf(
		"vote poll UI: answer(s) %v did not show as voted in REST poll results", answerIDs,
	)
}

func domThreadHoverMessage(page playwright.Page, li playwright.Locator) error {
	if err := li.ScrollIntoViewIfNeeded(); err != nil {
		return fmt.Errorf("thread create UI: scroll message into view: %w", err)
	}
	_ = page.Mouse().Move(100, 100)
	page.WaitForTimeout(200)
	box, err := li.BoundingBox()
	if err != nil {
		return fmt.Errorf("thread create UI: message bounds: %w", err)
	}
	if box == nil {
		return errors.New("thread create UI: target message is not visible")
	}
	y := box.Y + box.Height/2
	if box.Height > 40 {
		y = box.Y + 18
	}
	_ = page.Mouse().Move(box.X+box.Width/2, y)
	page.WaitForTimeout(700)
	return nil
}

func domThreadVerifyChannel(
	ctx context.Context,
	client *discord.Client,
	threadID, parentID, name string,
) bool {
	status, data, err := client.Request(
		ctx, http.MethodGet, fmt.Sprintf("/channels/%s", threadID), nil,
	)
	if err != nil || status != http.StatusOK {
		return false
	}
	var ch struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		ParentID string `json:"parent_id"`
	}
	if json.Unmarshal(data, &ch) != nil {
		return false
	}
	return ch.ID == threadID && ch.Name == name &&
		(ch.ParentID == "" || ch.ParentID == parentID)
}

// CreateThreadUI creates a thread on messageID through Discord's web UI and
// returns the new thread channel id.
//
// Flow: channel -> scroll to message -> hover -> message toolbar "More" ->
// "Create Thread" -> inline "New Thread" pane -> fill thread name
// (input maxlength 100) -> type a starter message (the thread name) in the
// "Enter a message to start the conversation!" textbox -> Enter -> poll for the
// thread URL / REST readback.
func CreateThreadUI(
	ctx context.Context,
	page playwright.Page,
	channelURL, messageID, name string,
) (string, error) {
	channelID, err := resolveChannelID(channelURL)
	if err != nil {
		return "", err
	}
	msgID, err := validateSnowflake(messageID, "messageID")
	if err != nil {
		return "", err
	}
	threadName := strings.TrimSpace(name)
	if threadName == "" {
		return "", errors.New("thread name is required")
	}
	if utf8.RuneCountInString(threadName) > domThreadNameMax {
		return "", fmt.Errorf(
			"thread name exceeds %d characters", domThreadNameMax,
		)
	}
	if strings.ContainsAny(threadName, "\r\n") {
		return "", errors.New("thread name must be a single line")
	}
	if page == nil {
		return "", errors.New("thread create UI: nil page")
	}
	if err := domCheckContext(ctx); err != nil {
		return "", err
	}
	if err := reading.GotoChannel(page, channelURL, reading.GotoChannelOptions{TimeoutS: 60}); err != nil {
		return "", fmt.Errorf("thread create UI: goto channel: %w", err)
	}
	_ = page.BringToFront()
	page.WaitForTimeout(300)
	li, err := domPollMessageItem(page, channelURL, channelID, msgID)
	if err != nil {
		return "", fmt.Errorf("thread create UI: %w", err)
	}
	if err := domThreadHoverMessage(page, li); err != nil {
		return "", err
	}
	liSel := fmt.Sprintf(`li[id="chat-messages-%s-%s"]`, channelID, msgID)
	clicked, err := domPollBool(page, `(sel) => {
		const li = document.querySelector(sel);
		if (!li) return false;
		const lr = li.getBoundingClientRect();
		const bs = Array.from(document.querySelectorAll('[aria-label="More"]')).filter(b => {
			const r = b.getBoundingClientRect();
			return r.width > 0 && r.height > 0 &&
				r.y >= lr.y - 60 && r.y <= lr.y + 80 && r.x >= lr.x;
		});
		if (!bs.length) return false;
		bs.sort((a, b) => b.getBoundingClientRect().x - a.getBoundingClientRect().x);
		bs[0].click();
		return true;
	}`, liSel)
	if err != nil {
		return "", fmt.Errorf("thread create UI: open message menu: %w", err)
	}
	if !clicked {
		return "", errors.New("thread create UI: message hover More button not found")
	}
	menuSel := `() => Array.from(document.querySelectorAll('[role="menuitem"]')).some(i => (i.innerText||'').trim() === 'Create Thread')`
	found, err := domPollWaitBool(page, 3*time.Second, menuSel)
	if err != nil {
		return "", fmt.Errorf("thread create UI: wait for Create Thread menu item: %w", err)
	}
	if !found {
		return "", errors.New("thread create UI: Create Thread menu item not found (message may not allow threads)")
	}
	clicked, err = domPollBool(page, `() => {
		const it = Array.from(document.querySelectorAll('[role="menuitem"]')).find(i => (i.innerText||'').trim() === 'Create Thread');
		if (!it) return false;
		it.click();
		return true;
	}`)
	if err != nil {
		return "", fmt.Errorf("thread create UI: click Create Thread: %w", err)
	}
	if !clicked {
		return "", errors.New("thread create UI: could not click Create Thread menu item")
	}

	nameReady, err := domPollWaitBool(page, 5*time.Second, `() => {
		const vis = el => {
			const r = el.getBoundingClientRect();
			return r.width > 0 && r.height > 0;
		};
		const cands = Array.from(document.querySelectorAll('input[maxlength="100"], [role="dialog"] input'));
		const inp = cands.find(i => vis(i) &&
			(i.getAttribute('maxlength') === '100' ||
				/thread/i.test((i.getAttribute('placeholder')||'') + (i.getAttribute('aria-label')||''))));
		if (!inp) return false;
		inp.setAttribute('data-camodisc-thread-name', '1');
		return true;
	}`)
	if err != nil {
		return "", fmt.Errorf("thread create UI: wait for thread name input: %w", err)
	}
	if !nameReady {
		return "", errors.New("thread create UI: thread name input not found (Create Thread pane did not open)")
	}
	nameLoc := page.Locator(`input[data-camodisc-thread-name="1"]`).First()
	if err := nameLoc.Fill(threadName); err != nil {
		return "", fmt.Errorf("thread create UI: fill thread name: %w", err)
	}
	gotName, err := nameLoc.InputValue()
	if err != nil || gotName != threadName {
		return "", fmt.Errorf(
			"thread create UI: thread name input holds %q, want %q", gotName, threadName,
		)
	}

	starter := page.Locator(fmt.Sprintf(
		`[role="textbox"][aria-label=%q]`, domThreadStarterLabel,
	)).First()
	if domPollLocatorPresent(starter) {
		if err := starter.Click(playwright.LocatorClickOptions{
			Timeout: playwright.Float(5000),
		}); err != nil {
			_, _ = page.Evaluate(`(label) => {
				const el = document.querySelector('[role="textbox"][aria-label="' + label + '"]');
				if (el) el.focus();
			}`, domThreadStarterLabel)
			page.WaitForTimeout(150)
		}
		if err := page.Keyboard().InsertText(threadName); err != nil {
			return "", fmt.Errorf("thread create UI: type starter message: %w", err)
		}
		page.WaitForTimeout(250)
		started, _ := domPollString(page, `(label) => {
			const el = document.querySelector('[role="textbox"][aria-label="' + label + '"]');
			return el ? (el.innerText||'') : '';
		}`, domThreadStarterLabel)
		if strings.TrimSpace(started) == "" {
			if err := starter.Type(threadName, playwright.LocatorTypeOptions{
				Delay: playwright.Float(20),
			}); err != nil {
				return "", fmt.Errorf("thread create UI: type starter message fallback: %w", err)
			}
			page.WaitForTimeout(250)
		}
		if err := page.Keyboard().Press("Enter"); err != nil {
			return "", fmt.Errorf("thread create UI: submit thread starter: %w", err)
		}
	} else {
		clicked, err := domPollBool(page, `() => {
			const root = document.querySelector('[role="dialog"]') || document;
			const b = Array.from(root.querySelectorAll('button,[role="button"]'))
				.find(x => /^(create thread|create)$/i.test((x.innerText||'').trim()));
			if (!b) return false;
			b.click();
			return true;
		}`)
		if err != nil {
			return "", fmt.Errorf("thread create UI: submit dialog: %w", err)
		}
		if !clicked {
			if err := nameLoc.Press("Enter"); err != nil {
				return "", fmt.Errorf(
					"thread create UI: no starter textbox or Create Thread button, and Enter in name failed: %w",
					err,
				)
			}
		}
	}

	cctx := domContextOrBackground(ctx)
	var client *discord.Client
	if token := discord.WaitForToken(page, apiTokenWait, tokenPoll); token != "" {
		client = &discord.Client{Token: token}
	}
	deadline := time.Now().Add(20 * time.Second)
	var candidate string
	for {
		if err := domCheckContext(ctx); err != nil {
			return "", err
		}
		if ref, ok := utils.ParseChannelURL(page.URL()); ok &&
			ref.ChannelID != "" && ref.ChannelID != channelID {
			candidate = ref.ChannelID
		}
		if client == nil {
			if token := discord.WaitForToken(page, time.Second, tokenPoll); token != "" {
				client = &discord.Client{Token: token}
			}
		}
		if client != nil {
			if candidate != "" && domThreadVerifyChannel(cctx, client, candidate, channelID, threadName) {
				return candidate, nil
			}
			if threads, err := client.ListActiveThreads(cctx, channelID); err == nil {
				var bestID string
				var bestNum int64 = -1
				for _, th := range threads {
					if th.Name != threadName {
						continue
					}
					if th.ParentID != "" && th.ParentID != channelID {
						continue
					}
					if th.ID == candidate {
						return candidate, nil
					}
					if n, perr := parseInt64(th.ID); perr == nil && n > bestNum {
						bestNum = n
						bestID = th.ID
					}
				}
				if candidate == "" && bestID != "" {
					return bestID, nil
				}
			}
		} else if candidate != "" {
			return candidate, nil
		}
		if time.Now().After(deadline) {
			break
		}
		page.WaitForTimeout(500)
	}
	if candidate != "" {
		return candidate, nil
	}
	return "", errors.New("thread create UI: thread did not open or appear in active threads in time")
}
