// Package composer ports discordlib/composer.py.
//
// The message composer is a Slate `contenteditable`, not an input. Typing into
// it is deliberately fussy: real typing events get dropped, so text is
// inserted atomically and then verified before anything is sent.
package composer

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/constants"
	"github.com/uexeduck/camodisc/internal/utils"
)

// ComposerText returns the current text sitting in the composer (draft text),
// normalised.
func ComposerText(page playwright.Page) (string, error) {
	el := page.Locator(constants.ComposerSelector).First()
	count, err := el.Count()
	if err != nil {
		return "", err
	}
	if count == 0 {
		return "", nil
	}
	text, err := el.InnerText()
	if err != nil {
		return "", err
	}
	return utils.Norm(text), nil
}

// Slate does not keep emoji as literal characters: it rewrites them to their
// shortcode (rendered as ":turtle:") and pads them with newlines. So innerText
// can never equal the raw text for a message containing emoji, and comparing
// them directly would refuse to send perfectly valid messages.
var emojiRE = regexp.MustCompile(
	`[\x{1f000}-\x{1faff}\x{2600}-\x{27bf}` +
		`\x{2190}-\x{21ff}\x{2b00}-\x{2bff}\x{fe0f}]+`,
)

// shortcodeRE is Python's r":[a-zA-Z0-9_+\-]+:" with the hyphen moved last so
// RE2 reads it literally without an escape.
var shortcodeRE = regexp.MustCompile(`:[a-zA-Z0-9_+-]+:`)

// isPythonSpace matches Python's Unicode \s: unicode.IsSpace plus the
// U+001C..U+001F information separators that Python's str.isspace also
// treats as whitespace (Go's unicode.IsSpace does not).
func isPythonSpace(r rune) bool {
	return unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f)
}

// stripWhitespace removes all whitespace. Python uses re.sub(r"\s+", "", text),
// whose \s is Unicode-aware; Go's regexp \s is ASCII-only, so this maps runes
// instead to keep the same behaviour.
func stripWhitespace(text string) string {
	return strings.Map(func(r rune) rune {
		if isPythonSpace(r) {
			return -1
		}
		return r
	}, text)
}

// skeleton is the comparison form of text: emoji and all whitespace removed.
//
// Emoji are stripped from the raw text and shortcodes from the composer's
// text, then both are compared with whitespace removed. That leaves the
// characters that actually matter (the ones keyboard bugs drop or double).
func skeleton(text string, shortcodes bool) string {
	if shortcodes {
		text = shortcodeRE.ReplaceAllString(text, "")
	} else {
		text = emojiRE.ReplaceAllString(text, "")
	}
	return stripWhitespace(text)
}

// emojiCount counts emoji code points matched in text. Rune count matches
// Python's len(m) on str (code points, not UTF-8 bytes).
func emojiCount(text string) int {
	total := 0
	for _, m := range emojiRE.FindAllString(text, -1) {
		total += utf8.RuneCountInString(m)
	}
	return total
}

// ComposerMatches reports whether the composer holds what we meant to type.
//
// exact demands character-for-character equality, which is the strongest
// check and is used whenever the text is plain single-line text. It is not
// achievable for multi-line input (Slate's innerText repeats the final line
// after a soft break) or for emoji (rewritten to shortcodes), so those fall
// back to a skeleton comparison plus an emoji count. Content is checked for
// real against the server's copy after sending.
func ComposerMatches(target, typed string, exact bool) bool {
	if exact {
		return typed == target
	}
	if skeleton(target, false) != skeleton(typed, true) {
		return false
	}
	if emojiCount(target) != len(shortcodeRE.FindAllString(typed, -1)) {
		return false
	}
	// Slate pads emoji with extra newlines but never drops one, so holding
	// fewer line breaks than intended means the lines were concatenated and the
	// text must not be sent.
	return strings.Count(typed, "\n") >= strings.Count(target, "\n")
}

// FocusComposer puts the caret in the composer without clicking it. True on
// success.
//
// Clicking is the obvious way and the unreliable one: Discord's layout is a
// fixed, non-scrolling grid, and the composer usually sits below the fold, so
// Playwright's click -- which requires the element to be visible and to
// receive the pointer -- waits out its timeout instead of clicking. Focusing
// from JS is enough, because the editor takes keyboard input from there.
//
// The caret goes inside the editor's last *text node*, not at the editor's
// own boundary. That distinction is the whole difference between typing and a
// corrupted composer: a caret collapsed against the element inserts a sibling
// text node next to Slate's, which Slate does not own -- so the text shows up
// twice in innerText and no Backspace will ever remove it.
//
// With toEnd, the caret goes after the last character, which is where a
// caller that is about to type more wants it.
func FocusComposer(page playwright.Page, toEnd bool) bool {
	result, err := page.Evaluate(`([sel, toEnd]) => {
	  const el = document.querySelector(sel);
	  if (!el) return false;
	  el.focus();
	  const walker = document.createTreeWalker(
	    el, NodeFilter.SHOW_TEXT, null);
	  const nodes = [];
	  while (walker.nextNode()) nodes.push(walker.currentNode);
	  const range = document.createRange();
	  const node = toEnd ? nodes[nodes.length - 1] : nodes[0];
	  if (node) {
	    const at = toEnd ? node.data.length : 0;
	    range.setStart(node, at);
	  } else {
	    range.selectNodeContents(el);
	  }
	  range.collapse(true);
	  const selection = window.getSelection();
	  selection.removeAllRanges();
	  selection.addRange(range);
	  return document.activeElement === el;
	}`, []any{constants.ComposerSelector, toEnd})
	if err != nil {
		return false
	}
	ok, _ := result.(bool)
	return ok
}

// DropStrayText removes text nodes the editor holds outside Slate's own nodes.
// Returns how many nodes went, for the caller to report.
//
// Written text does not only arrive as a Slate leaf: a browser-level insert
// can land a bare text node among the editor's children, and since Slate does
// not know about it, every delete key is a no-op and the composer looks
// permanently full. Nothing else in the library can remove that, so it is
// removed here.
func DropStrayText(page playwright.Page) int {
	result, err := page.Evaluate(`(sel) => {
	  const el = document.querySelector(sel);
	  if (!el) return 0;
	  let gone = 0;
	  Array.from(el.childNodes).forEach((node) => {
	    if (node.nodeType === Node.TEXT_NODE) {
	      el.removeChild(node);
	      gone += 1;
	    }
	  });
	  return gone;
	}`, constants.ComposerSelector)
	if err != nil {
		return 0
	}
	switch n := result.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	default:
		return 0
	}
}

// composerFocused reports whether the composer currently owns document focus.
func composerFocused(page playwright.Page) bool {
	result, err := page.Evaluate(
		`sel => !!document.activeElement && document.activeElement.matches(sel)`,
		constants.ComposerSelector,
	)
	if err != nil {
		return false
	}
	ok, _ := result.(bool)
	return ok
}

// startFocusGuard keeps the composer focused for a short window.
//
// A Discord marketing dialog (the Nitro promo) is open on a fresh headless
// load and its focus lock pulls document focus back to its own button ~7ms
// after anything else is focused. That steals the caret from the composer
// between Playwright round trips: InsertText lands nowhere and a later
// Locator.Press("Enter") goes to the dialog instead of sending. While a
// message is being typed and posted, a capture-phase focusin guard re-focuses
// the composer once per steal, then removes itself after ttlMs so it never
// traps focus for the rest of the session.
func startFocusGuard(page playwright.Page, ttlMs int) {
	_, _ = page.Evaluate(`([sel, ttl]) => {
	  if (window.__camodiscFocusGuardCleanup) {
	    try { window.__camodiscFocusGuardCleanup(); } catch (e) {}
	  }
	  let until = performance.now() + ttl;
	  let busy = false;
	  const handler = (e) => {
	    if (performance.now() > until) {
	      window.__camodiscFocusGuardCleanup();
	      return;
	    }
	    const ed = document.querySelector(sel);
	    if (!ed || e.target === ed || busy) return;
	    busy = true;
	    setTimeout(() => {
	      busy = false;
	      const ed2 = document.querySelector(sel);
	      if (ed2 && document.activeElement !== ed2) ed2.focus();
	    }, 0);
	  };
	  window.__camodiscFocusGuardCleanup = () => {
	    window.removeEventListener('focusin', handler, true);
	    window.__camodiscFocusGuardCleanup = null;
	  };
	  window.addEventListener('focusin', handler, true);
	  setTimeout(() => {
	    if (window.__camodiscFocusGuardCleanup) window.__camodiscFocusGuardCleanup();
	  }, ttl + 50);
	}`, []any{constants.ComposerSelector, ttlMs})
}

// stopFocusGuard removes the temporary focus guard, if one is active.
func stopFocusGuard(page playwright.Page) {
	_, _ = page.Evaluate(`() => {
	  if (window.__camodiscFocusGuardCleanup) {
	    try { window.__camodiscFocusGuardCleanup(); } catch (e) {}
	  }
	}`)
}

// ClearComposer discards any saved draft in the composer. Returns true if it
// is empty.
//
// Two routes, because deleting here depends on the editor still owning its
// DOM: select-all + Backspace first, then one Backspace per character, which
// needs no selection at all. Every route is verified, so a half-deleted draft
// is never reported as cleared.
//
// This only works while Slate's own nodes are intact -- see TypeMessage for why
// locator.fill() must not be used on this editor.
func ClearComposer(page playwright.Page, attempts int) bool {
	// Hold focus for the whole clear: without the guard the open Nitro
	// dialog's focus lock retakes it between round trips and every Backspace
	// goes to the dialog instead of Slate.
	startFocusGuard(page, 5000)
	ok := clearComposer(page, attempts)
	stopFocusGuard(page)
	return ok
}

func clearComposer(page playwright.Page, attempts int) bool {
	// Focus first, click only as a fallback -- see FocusComposer for why the
	// click is the fragile one. Without this, a composer that is off-screen is
	// never focused, the Backspaces below go to the page, and the draft the
	// caller wanted cleared is reported as cleared while it is still there.
	if !FocusComposer(page, true) {
		timeout := float64(2_000)
		err := page.Locator(constants.ComposerSelector).First().Click(
			playwright.LocatorClickOptions{Timeout: &timeout},
		)
		if err != nil {
			text, textErr := ComposerText(page)
			return textErr == nil && text == ""
		}
		page.WaitForTimeout(150)
	}

	for i := 0; i < attempts; i++ {
		current, err := ComposerText(page)
		if err != nil {
			return false
		}
		if current == "" {
			return true
		}

		// Stray nodes first: keystrokes cannot reach them, so every route below
		// would otherwise report failure for a composer that is one deletion
		// away from empty.
		gone := DropStrayText(page)
		if gone != 0 {
			page.WaitForTimeout(100)
			text, err := ComposerText(page)
			if err == nil && text == "" {
				return true
			}
		}

		// Deliberately not Control+a: that is handled by the page, not the
		// editor, so it highlights the whole client (message list included) and
		// deletes nothing. The editor's own keys are End then Shift+Home, which
		// selects the last line inside Slate. Locator.Press focuses the composer
		// immediately before dispatching, and the focus guard keeps the focus
		// from escaping between the three calls.
		composer := page.Locator(constants.ComposerSelector).First()
		if err := composer.Press("End"); err != nil {
			return false
		}
		if err := composer.Press("Shift+Home"); err != nil {
			return false
		}
		if err := composer.Press("Backspace"); err != nil {
			return false
		}
		page.WaitForTimeout(150)
		if text, err := ComposerText(page); err == nil && text == "" {
			return true
		}

		// Python's len(current) counts code points, so the rune count keeps the
		// same number of Backspaces for non-ASCII drafts.
		for n := 0; n < utf8.RuneCountInString(current)+2; n++ {
			if err := composer.Press("Backspace"); err != nil {
				return false
			}
		}
		page.WaitForTimeout(150)
	}

	text, err := ComposerText(page)
	return err == nil && text == ""
}

// ensureComposerFocus verifies that the composer really owns document focus.
//
// FocusComposer's JS focus can report success on a page that is still taking
// focus (headless Camoufox in particular), and a caret that is not in the
// editor swallows InsertText silently. So focus is checked from JS and
// locator.Focus() is tried before falling back to the clicking routes.
func ensureComposerFocus(page playwright.Page) bool {
	if FocusComposer(page, true) && composerFocused(page) {
		return true
	}
	timeout := float64(1_500)
	if err := page.Locator(constants.ComposerSelector).First().Focus(
		playwright.LocatorFocusOptions{Timeout: &timeout},
	); err == nil {
		page.WaitForTimeout(100)
		if composerFocused(page) {
			return true
		}
	}
	return false
}

// clickFocusComposer clicks the composer's centre and reports whether that
// left document focus on it. Locator.Click targets the element's centre.
func clickFocusComposer(page playwright.Page) bool {
	timeout := float64(2_000)
	if err := page.Locator(constants.ComposerSelector).First().Click(
		playwright.LocatorClickOptions{Timeout: &timeout},
	); err != nil {
		return false
	}
	page.WaitForTimeout(150)
	return composerFocused(page)
}

// insertTextExecCommand puts the caret at the end inside Slate's text node and
// lets the browser's editing command insert the whole string at once. Slate
// handles the resulting beforeinput/input event, so its DOM stays intact --
// unlike locator.fill(), which replaces textContent. This is the fallback
// when CDP InsertText reaches an editor that is not receiving keyboard input.
func insertTextExecCommand(page playwright.Page, text string) bool {
	result, err := page.Evaluate(`([sel, text]) => {
	  const el = document.querySelector(sel);
	  if (!el) return false;
	  el.focus();
	  const walker = document.createTreeWalker(
	    el, NodeFilter.SHOW_TEXT, null);
	  const nodes = [];
	  while (walker.nextNode()) nodes.push(walker.currentNode);
	  const range = document.createRange();
	  const node = nodes.length ? nodes[nodes.length - 1] : null;
	  if (node) {
	    range.setStart(node, node.data.length);
	  } else {
	    range.selectNodeContents(el);
	  }
	  range.collapse(true);
	  const selection = window.getSelection();
	  selection.removeAllRanges();
	  selection.addRange(range);
	  return document.execCommand('insertText', false, text);
	}`, []any{constants.ComposerSelector, text})
	if err != nil {
		return false
	}
	ok, _ := result.(bool)
	return ok
}

// composerTextAfter settles briefly and reads the composer back.
func composerTextAfter(page playwright.Page) string {
	page.WaitForTimeout(200)
	typed, err := ComposerText(page)
	if err != nil {
		return ""
	}
	return typed
}

// TypeMessage places text in the composer without sending it.
//
// The text goes in as one atomic insert (keyboard.insert_text) after the
// composer is verifiably focused and empty. Measured against Discord's Slate
// editor, per-key emulation loses and duplicates characters (0/3 exact at
// 10ms per key, 1/3 at 50ms), while an atomic insert is exact -- newlines
// included, so a single call handles multi-line text.
//
// Headless Camoufox has been seen where InsertText leaves the composer empty
// even after focusing from JS, so each attempt walks a fallback chain:
// verified focus (JS caret + locator.Focus) then InsertText; click the
// composer centre then InsertText; JS el.focus() + execCommand insertText
// (Slate accepts it as a real editing event); and per-key keyboard.type with
// a small delay as the last resort. Every route is verified with ComposerText
// and a mismatch retries the whole sequence rather than sending.
//
// Note what is deliberately *not* used here: locator.fill(). It replaces the
// value by writing textContent, which throws away the editor's own DOM
// (data-slate-node / data-slate-leaf). Slate then no longer recognises the
// content, and every later deletion silently does nothing -- clearing breaks,
// and so does anything built on it. Keystroke-clearing plus an atomic insert
// leaves the editor intact.
//
// The composer is verified against the requested text and retried on
// mismatch, so a partial or corrupted message is never sent. Empty or
// whitespace-only text is refused.
//
// delayMs is accepted for backwards compatibility and ignored.
func TypeMessage(page playwright.Page, text string, timeoutS, attempts int, delayMs *int) bool {
	_ = delayMs
	// Hidden pages drop synthetic input: concurrent DOM sends were probed to
	// work only when each page is brought to the front right before typing.
	// Best-effort; a fronting failure is not fatal to the typing attempt.
	_ = page.BringToFront()
	target := utils.Norm(text)
	if target == "" {
		fmt.Fprintln(os.Stderr, "[discordlib] refusing to type an empty message")
		return false
	}

	composer := page.Locator(constants.ComposerSelector).First()
	ms := float64(timeoutS) * 1000
	if err := composer.WaitFor(playwright.LocatorWaitForOptions{
		State:   playwright.WaitForSelectorStateVisible,
		Timeout: &ms,
	}); err != nil {
		return false
	}
	// Character-for-character is the strongest check, but it only works for
	// plain single-line text: Slate stores newlines and emoji in forms the raw
	// text does not have (soft breaks, ':turtle:' shortcodes plus padding).
	strict := !strings.Contains(target, "\n") && !emojiRE.MatchString(target)

	// Hold the composer's focus while the insert routes run: the open Nitro
	// dialog's focus lock otherwise retakes focus milliseconds after each
	// focus call (see startFocusGuard).
	startFocusGuard(page, 15000)

	for attempt := 1; attempt <= attempts; attempt++ {
		// insert_text adds at the caret, so the composer has to start empty or
		// the new text lands next to a leftover draft.
		if !clearComposer(page, 4) {
			fmt.Fprintf(
				os.Stderr,
				"[discordlib] could not empty the composer on attempt %d/%d\n",
				attempt, attempts,
			)
			continue
		}

		typed := ""

		// Route 1: verified focus then the atomic CDP insert.
		if ensureComposerFocus(page) {
			if err := page.Keyboard().InsertText(target); err == nil {
				typed = composerTextAfter(page)
				if ComposerMatches(target, typed, strict) {
					startFocusGuard(page, 5000)
					return true
				}
			}
		}

		// Route 2: click the composer centre, verify focus, then InsertText.
		if clearComposer(page, 4) && clickFocusComposer(page) {
			if err := page.Keyboard().InsertText(target); err == nil {
				typed = composerTextAfter(page)
				if ComposerMatches(target, typed, strict) {
					startFocusGuard(page, 5000)
					return true
				}
			}
		}

		// Route 3: JS el.focus() + execCommand insertText.
		if clearComposer(page, 4) && insertTextExecCommand(page, target) {
			typed = composerTextAfter(page)
			if ComposerMatches(target, typed, strict) {
				startFocusGuard(page, 5000)
				return true
			}
		}

		// Route 4: per-key typing with a delay, last resort because Slate drops
		// or duplicates keys under fast synthetic input. Locator.Type focuses
		// the composer before each run, which is the best shot at beating a
		// focus thief.
		if clearComposer(page, 4) {
			delay := 30.0
			if err := composer.Type(
				target,
				playwright.LocatorTypeOptions{Delay: &delay},
			); err == nil {
				typed = composerTextAfter(page)
				if ComposerMatches(target, typed, strict) {
					startFocusGuard(page, 5000)
					return true
				}
			}
		}

		fmt.Fprintf(
			os.Stderr,
			"[discordlib] composer mismatch on attempt %d/%d; not sending.\n"+
				"  wanted: %q\n  typed : %q\n",
			attempt, attempts, target, typed,
		)
	}

	return false
}
