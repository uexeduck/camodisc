package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/discord"
)

// buildStickerPayload validates stickerIDs and builds the POST
// /channels/{id}/messages body. Discord accepts 1-3 sticker ids per message.
// Pure function so the wire shape can be tested without a browser.
func buildStickerPayload(stickerIDs []string) (map[string]any, error) {
	if len(stickerIDs) == 0 {
		return nil, errors.New("at least one sticker id is required")
	}
	if len(stickerIDs) > 3 {
		return nil, fmt.Errorf("discord allows at most 3 stickers per message, got %d", len(stickerIDs))
	}
	ids := make([]string, 0, len(stickerIDs))
	for i, raw := range stickerIDs {
		id, err := validateSnowflake(raw, fmt.Sprintf("stickerIDs[%d]", i))
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return map[string]any{"sticker_ids": ids}, nil
}

// SendSticker sends one to three stickers to channelOrURL via
// POST /channels/{id}/messages and returns the flattened message with Stickers
// populated from the response.
func SendSticker(
	ctx context.Context,
	page playwright.Page,
	channelOrURL string,
	stickerIDs []string,
) (*discord.Message, error) {
	payload, err := buildStickerPayload(stickerIDs)
	if err != nil {
		return nil, err
	}
	channelID, err := resolveChannelID(channelOrURL)
	if err != nil {
		return nil, err
	}
	ok, data, info := apiRequestWait(
		ctx, page, "POST",
		fmt.Sprintf("/channels/%s/messages", channelID),
		payload,
		apiTokenWait,
	)
	if !ok {
		return nil, fmt.Errorf("sticker send failed: %s", info)
	}
	msg, isObj := decodeAPIMessage(data)
	if !isObj {
		return nil, errors.New("sticker send returned an unexpected response")
	}
	if len(msg.Stickers) == 0 {
		return nil, errors.New("sticker send returned a message with no stickers")
	}
	return msg, nil
}

// presenceLabels maps the SetPresence status enum to Discord's menu labels.
var presenceLabels = map[string]string{
	"online":    "Online",
	"idle":      "Idle",
	"dnd":       "Do Not Disturb",
	"invisible": "Invisible",
}

// presenceLabel validates status against the enum and returns its Discord UI
// label. Accepted values: online, idle, dnd, invisible (case-insensitive).
func presenceLabel(status string) (string, error) {
	key := strings.ToLower(strings.TrimSpace(status))
	label, ok := presenceLabels[key]
	if !ok {
		return "", fmt.Errorf(
			"invalid presence status %q (want one of: online, idle, dnd, invisible)",
			status,
		)
	}
	return label, nil
}

// evalMap evaluates js on page and decodes a JSON object result into a map.
// Playwright's returned value shapes vary; a JSON round-trip normalises them.
func evalMap(page playwright.Page, js string) map[string]any {
	v, err := page.Evaluate(js)
	if err != nil || v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return nil
	}
	return m
}

func clickPoint(page playwright.Page, x, y float64) error {
	if err := page.Mouse().Move(x, y); err != nil {
		return err
	}
	return page.Mouse().Click(x, y)
}

// openAccountPopout clicks the bottom-left account avatar until the profile
// popout dialog appears.
func openAccountPopout(page playwright.Page) error {
	for attempt := 0; attempt < 4; attempt++ {
		if n, _ := page.Locator(`[role="dialog"]`).Count(); n > 0 {
			return nil
		}
		m := evalMap(page, `() => {
			const b = document.querySelector('[aria-label="Manage profile and status"]');
			if (!b) return null;
			const w = b.parentElement;
			const rect = (w && w.getBoundingClientRect().width > 0 ? w : b).getBoundingClientRect();
			return {x: rect.x + 16, y: rect.y + rect.height / 2};
		}`)
		if m != nil {
			x, _ := m["x"].(float64)
			y, _ := m["y"].(float64)
			_ = clickPoint(page, x, y)
		}
		page.WaitForTimeout(900)
		if n, _ := page.Locator(`[role="dialog"]`).Count(); n > 0 {
			return nil
		}
		page.WaitForTimeout(600)
	}
	return errors.New("account popout did not open")
}

// readPresenceText returns the account panel's subtext (username + status),
// e.g. "alice Online".
func readPresenceText(page playwright.Page) string {
	v, err := page.Evaluate(`() => {
		const sec = document.querySelector('[aria-label="User status and settings"]');
		if (!sec) return '';
		const sub = sec.querySelector('[class*="panelSubtextContainer"]');
		return (sub && (sub.innerText || '').trim() !== '')
			? (sub.innerText || '').trim().replace(/\s+/g, ' ')
			: (sec.innerText || '').trim().replace(/\s+/g, ' ');
	}`)
	if err != nil {
		return ""
	}
	s, _ := v.(string)
	return s
}

// SetPresence switches the logged-in account's status via the account popout:
// click the bottom-left avatar, click "Your Status", then pick the matching
// item in Discord's "Status Actions" menu. It verifies the change by reading
// the account panel's status text back and fails if the new status never
// appears.
func SetPresence(ctx context.Context, page playwright.Page, status string) error {
	label, err := presenceLabel(status)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := page.Locator(`[aria-label="Manage profile and status"]`).WaitFor(
		playwright.LocatorWaitForOptions{
			State:   playwright.WaitForSelectorStateAttached,
			Timeout: playwright.Float(15000),
		},
	); err != nil {
		return fmt.Errorf("account panel not found: %w", err)
	}
	if err := openAccountPopout(page); err != nil {
		return err
	}

	btn := evalMap(page, `() => {
		const dlg = document.querySelector('[role="dialog"]');
		if (!dlg) return null;
		for (const el of dlg.querySelectorAll('[role="button"], button')) {
			const r = el.getBoundingClientRect();
			if (r.width <= 0 || r.height <= 0) continue;
			const t = ((el.innerText || '') + ' ' + (el.getAttribute('aria-label') || '')).toLowerCase();
			if (t.includes('your status')) {
				return {x: r.x + r.width / 2, y: r.y + r.height / 2};
			}
		}
		return null;
	}`)
	if btn == nil {
		return errors.New("status selector not found in account popout")
	}
	bx, _ := btn["x"].(float64)
	by, _ := btn["y"].(float64)
	if err := clickPoint(page, bx, by); err != nil {
		return fmt.Errorf("click status selector: %w", err)
	}
	page.WaitForTimeout(800)

	menuSel := `[role="menu"][aria-label="Status Actions"] [role="menuitem"]`
	if err := page.Locator(menuSel).First().WaitFor(
		playwright.LocatorWaitForOptions{
			State:   playwright.WaitForSelectorStateVisible,
			Timeout: playwright.Float(5000),
		},
	); err != nil {
		return fmt.Errorf("status menu did not open: %w", err)
	}

	wantJS, _ := json.Marshal(strings.ToLower(label))
	item := evalMap(page, fmt.Sprintf(`() => {
		const want = %s;
		for (const el of document.querySelectorAll('[role="menu"][aria-label="Status Actions"] [role="menuitem"]')) {
			const r = el.getBoundingClientRect();
			if (r.width <= 0 || r.height <= 0) continue;
			const lines = (el.innerText || '').trim().split('\n').map(s => s.trim().toLowerCase());
			if (lines[0] === want) {
				return {x: r.x + r.width / 2, y: r.y + r.height / 2};
			}
		}
		return null;
	}`, wantJS))
	if item == nil {
		return fmt.Errorf("status option %q not found in Status Actions menu", label)
	}
	ix, _ := item["x"].(float64)
	iy, _ := item["y"].(float64)
	if err := clickPoint(page, ix, iy); err != nil {
		return fmt.Errorf("click status option %q: %w", label, err)
	}

	want := strings.ToLower(label)
	deadline := time.Now().Add(5 * time.Second)
	var observed string
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		observed = readPresenceText(page)
		if strings.HasSuffix(strings.ToLower(observed), want) {
			_ = page.Keyboard().Press("Escape")
			return nil
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	return fmt.Errorf("presence did not change to %q (account panel shows %q)", label, observed)
}
