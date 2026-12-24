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

	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/reading"
	"github.com/uexeduck/camodisc/internal/utils"
)

// groupDMRow is one visible recipient row in Discord's Add to DM dialog.
type groupDMRow struct {
	ID      string  `json:"id"`
	Text    string  `json:"text"`
	Checked bool    `json:"checked"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
}

// validateGroupDMRecipients validates 2..10 snowflake recipient ids, trimming
// and deduplicating them in order.
func validateGroupDMRecipients(recipientIDs []string) ([]string, error) {
	if len(recipientIDs) == 0 {
		return nil, errors.New("at least 2 recipients are required for a group DM")
	}
	clean := make([]string, 0, len(recipientIDs))
	seen := make(map[string]struct{}, len(recipientIDs))
	for i, raw := range recipientIDs {
		id, err := validateSnowflake(raw, fmt.Sprintf("recipientIDs[%d]", i))
		if err != nil {
			return nil, err
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		clean = append(clean, id)
	}
	if len(clean) < 2 {
		return nil, fmt.Errorf(
			"group DM needs at least 2 unique recipients (got %d); use SendDM or ResolveDMChannel for a 1:1 DM",
			len(clean),
		)
	}
	if len(clean) > 10 {
		return nil, fmt.Errorf("discord allows at most 10 recipients in a group DM, got %d", len(clean))
	}
	return clean, nil
}

// groupDMSearchQueries returns the dialog search queries to try for a user:
// the username handle first, then global_name when it differs.
func groupDMSearchQueries(username, globalName string) []string {
	username = strings.TrimSpace(username)
	globalName = strings.TrimSpace(globalName)
	out := make([]string, 0, 2)
	if username != "" {
		out = append(out, username)
	}
	if globalName != "" && !strings.EqualFold(globalName, username) {
		out = append(out, globalName)
	}
	return out
}

// matchGroupDMRow picks the row for uid from the Add to DM dialog rows.
//
// Discord's data-list-item-id carries the exact user id (for example
// "NO_LIST___<uid>"), so that is authoritative when present. Text fallback
// matches "@<username>" or global_name case-insensitively, or username as a
// delimited token.
func matchGroupDMRow(rows []groupDMRow, uid, username, globalName string) (groupDMRow, bool) {
	uid = strings.TrimSpace(uid)
	if uid != "" {
		for _, row := range rows {
			if strings.Contains(row.ID, uid) {
				return row, true
			}
		}
	}
	username = strings.ToLower(strings.TrimSpace(username))
	username = strings.TrimPrefix(username, "@")
	globalName = strings.ToLower(strings.TrimSpace(globalName))
	for _, row := range rows {
		text := strings.ToLower(row.Text)
		if text == "" {
			continue
		}
		if username != "" && (strings.Contains(text, "@"+username) || containsWord(text, username)) {
			return row, true
		}
		if globalName != "" && strings.Contains(text, globalName) {
			return row, true
		}
	}
	return groupDMRow{}, false
}

// containsWord reports whether word appears in text bounded by non-handle
// characters. Discord usernames may contain letters, digits, '_' and '.'.
func containsWord(text, word string) bool {
	if word == "" {
		return false
	}
	start := 0
	for {
		idx := strings.Index(text[start:], word)
		if idx < 0 {
			return false
		}
		idx += start
		beforeOK := idx == 0 || !isHandleChar(text[idx-1])
		after := idx + len(word)
		afterOK := after >= len(text) || !isHandleChar(text[after])
		if beforeOK && afterOK {
			return true
		}
		start = idx + 1
	}
}

func isHandleChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') || b == '_' || b == '.'
}

type groupDMUser struct {
	Username   string
	GlobalName string
}

// lookupGroupDMUser fetches username and global_name via
// GET /users/{id}/profile. The bare /users/{id} route returns 403
// ("missing permissions for this channel") to user tokens, while the profile
// route returns the user object nested under "user".
func lookupGroupDMUser(ctx context.Context, client *discord.Client, uid string) (groupDMUser, error) {
	status, data, err := client.Request(ctx, http.MethodGet, "/users/"+uid+"/profile", nil)
	if err != nil {
		return groupDMUser{}, fmt.Errorf("lookup user %s: %w", uid, err)
	}
	if status != http.StatusOK {
		return groupDMUser{}, fmt.Errorf("lookup user %s: HTTP %d", uid, status)
	}
	type userFields struct {
		Username   string `json:"username"`
		GlobalName string `json:"global_name"`
	}
	var raw struct {
		User *userFields `json:"user"`
		userFields
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return groupDMUser{}, fmt.Errorf("lookup user %s: unexpected response: %w", uid, err)
	}
	fields := raw.userFields
	if raw.User != nil && (raw.User.Username != "" || raw.User.GlobalName != "") {
		fields = *raw.User
	}
	u := groupDMUser{
		Username:   strings.TrimSpace(fields.Username),
		GlobalName: strings.TrimSpace(fields.GlobalName),
	}
	if u.Username == "" && u.GlobalName == "" {
		return groupDMUser{}, fmt.Errorf("lookup user %s: response has no username", uid)
	}
	return u, nil
}

// evalGroupDMRows returns the visible [role=checkbox] recipient rows in the
// open dialog.
func evalGroupDMRows(page playwright.Page) []groupDMRow {
	v, err := page.Evaluate(`() => {
		const d = document.querySelector('[role="dialog"]');
		if (!d) return [];
		const vis = el => {
			const r = el.getBoundingClientRect();
			const s = getComputedStyle(el);
			return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none';
		};
		return Array.from(d.querySelectorAll('[role="checkbox"]')).filter(vis).map(el => {
			const r = el.getBoundingClientRect();
			const input = el.querySelector('input[type="checkbox"]');
			const checked = el.getAttribute('aria-checked') === 'true' ||
				(input && input.checked) || el.getAttribute('aria-selected') === 'true';
			return {
				id: el.getAttribute('data-list-item-id') || '',
				text: (el.innerText || el.textContent || '').replace(/\s+/g, ' ').trim(),
				checked: !!checked,
				x: r.x + r.width / 2,
				y: r.y + r.height / 2,
			};
		});
	}`)
	if err != nil || v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var rows []groupDMRow
	if json.Unmarshal(b, &rows) != nil {
		return nil
	}
	return rows
}

func groupDMDialogOpen(page playwright.Page) bool {
	v, err := page.Evaluate(`() => {
		const d = document.querySelector('[role="dialog"]');
		if (!d) return false;
		const r = d.getBoundingClientRect();
		if (r.width <= 0 || r.height <= 0) return false;
		const hasSearch = Array.from(d.querySelectorAll('input')).some(el =>
			((el.getAttribute('placeholder') || '').trim().toLowerCase() === 'search'));
		const text = (d.innerText || '').toLowerCase();
		return hasSearch || text.includes('add to dm');
	}`)
	if err != nil {
		return false
	}
	b, _ := v.(bool)
	return b
}

// openAddToDMDialog opens the Add to DM dialog on a 1:1 DM header, or accepts
// an already-open dialog.
func openAddToDMDialog(ctx context.Context, page playwright.Page) error {
	if groupDMDialogOpen(page) {
		return nil
	}
	btn := evalMap(page, `() => {
		const vis = el => {
			const r = el.getBoundingClientRect();
			const s = getComputedStyle(el);
			return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none';
		};
		for (const el of document.querySelectorAll('button,[role="button"]')) {
			if (!vis(el)) continue;
			const t = ((el.getAttribute('aria-label') || '') + ' ' +
				(el.getAttribute('title') || '') + ' ' + (el.innerText || '')).toLowerCase();
			if (t.includes('add to dm')) {
				const r = el.getBoundingClientRect();
				return {x: r.x + r.width / 2, y: r.y + r.height / 2};
			}
		}
		return null;
	}`)
	if btn == nil {
		return errors.New("add to DM button not found in DM header")
	}
	bx, _ := btn["x"].(float64)
	by, _ := btn["y"].(float64)
	if err := clickPoint(page, bx, by); err != nil {
		return fmt.Errorf("click Add to DM: %w", err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if groupDMDialogOpen(page) {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("add to DM dialog did not open")
		}
		page.WaitForTimeout(300)
	}
}

// focusGroupDMSearch clicks the dialog's Search input so keyboard input goes
// there.
func focusGroupDMSearch(page playwright.Page) error {
	inp := evalMap(page, `() => {
		const d = document.querySelector('[role="dialog"]');
		if (!d) return null;
		const vis = el => {
			const r = el.getBoundingClientRect();
			const s = getComputedStyle(el);
			return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none';
		};
		const inputs = Array.from(d.querySelectorAll('input')).filter(vis);
		const el = inputs.find(e =>
			((e.getAttribute('placeholder') || '').trim().toLowerCase() === 'search')) || inputs[0];
		if (!el) return null;
		const r = el.getBoundingClientRect();
		return {x: r.x + r.width / 2, y: r.y + r.height / 2};
	}`)
	if inp == nil {
		return errors.New("search input not found in Add to DM dialog")
	}
	x, _ := inp["x"].(float64)
	y, _ := inp["y"].(float64)
	if err := clickPoint(page, x, y); err != nil {
		return fmt.Errorf("click Search input: %w", err)
	}
	return nil
}

// clearAndTypeGroupDMSearch clears any previous query and types query.
func clearAndTypeGroupDMSearch(page playwright.Page, query string) error {
	if err := focusGroupDMSearch(page); err != nil {
		return err
	}
	if err := page.Keyboard().Press("Control+A"); err != nil {
		return err
	}
	if err := page.Keyboard().Press("Backspace"); err != nil {
		return err
	}
	return page.Keyboard().Type(query, playwright.KeyboardTypeOptions{
		Delay: playwright.Float(50),
	})
}

// waitForGroupDMRow polls the dialog rows until the recipient row appears.
func waitForGroupDMRow(
	ctx context.Context,
	page playwright.Page,
	uid, username, globalName string,
	timeout time.Duration,
) (groupDMRow, bool, error) {
	deadline := time.Now().Add(timeout)
	for {
		if err := ctx.Err(); err != nil {
			return groupDMRow{}, false, err
		}
		rows := evalGroupDMRows(page)
		if row, ok := matchGroupDMRow(rows, uid, username, globalName); ok {
			return row, true, nil
		}
		if time.Now().After(deadline) {
			return groupDMRow{}, false, nil
		}
		page.WaitForTimeout(300)
	}
}

// waitForGroupDMRowChecked polls until the matched row reports checked.
func waitForGroupDMRowChecked(
	ctx context.Context,
	page playwright.Page,
	uid, username, globalName string,
	timeout time.Duration,
) (bool, error) {
	deadline := time.Now().Add(timeout)
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		rows := evalGroupDMRows(page)
		if row, ok := matchGroupDMRow(rows, uid, username, globalName); ok && row.Checked {
			return true, nil
		}
		if time.Now().After(deadline) {
			return false, nil
		}
		page.WaitForTimeout(300)
	}
}

// CreateGroupDM creates a group DM containing the logged-in account plus
// recipientIDs and returns the group channel id.
//
// Discord's REST endpoint POST /users/@me/channels with {"recipients": [...]}
// rejects user tokens with 50007 (Cannot send messages to this user), even
// though opening a 1:1 DM via {"recipient_id": ...} works. So this drives
// Discord's UI instead: open the 1:1 DM with the first recipient, use the
// header's Add to DM dialog to search and check every remaining recipient,
// click Create Group Message, and wait for the URL to move to the new group
// channel.
//
// recipientIDs must contain 2..10 snowflake user ids; duplicates are removed.
// A single recipient is an error because that is SendDM / ResolveDMChannel.
// If Discord already has a group with exactly these recipients the UI may not
// navigate; the existing group's channel id is returned after a short settle.
func CreateGroupDM(ctx context.Context, page playwright.Page, recipientIDs []string) (string, error) {
	if page == nil {
		return "", errors.New("create group DM: nil page")
	}
	clean, err := validateGroupDMRecipients(recipientIDs)
	if err != nil {
		return "", fmt.Errorf("create group DM: %w", err)
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return "", fmt.Errorf("create group DM: %w", err)
	}

	// Open the 1:1 DM with the first recipient; the Add to DM dialog lives in
	// that DM's header.
	dmID, err := ResolveDMChannel(ctx, client, clean[0])
	if err != nil {
		return "", fmt.Errorf("create group DM: open first recipient DM: %w", err)
	}
	dmURL := DMChannelURL(dmID)
	if err := reading.GotoChannel(page, dmURL, reading.GotoChannelOptions{TimeoutS: 60}); err != nil {
		return "", fmt.Errorf("create group DM: open DM page: %w", err)
	}
	composerSel := `div[role="textbox"][data-slate-editor="true"]`
	composerDeadline := time.Now().Add(15 * time.Second)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if n, _ := page.Locator(composerSel).Count(); n > 0 {
			break
		}
		if time.Now().After(composerDeadline) {
			return "", errors.New("create group DM: composer not present on DM page")
		}
		page.WaitForTimeout(300)
	}

	users := make(map[string]groupDMUser, len(clean)-1)
	for _, uid := range clean[1:] {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		user, ok := users[uid]
		if !ok {
			user, err = lookupGroupDMUser(ctx, client, uid)
			if err != nil {
				return "", fmt.Errorf("create group DM: %w", err)
			}
			users[uid] = user
		}
		if err := openAddToDMDialog(ctx, page); err != nil {
			return "", fmt.Errorf("create group DM: dialog: %w", err)
		}

		queries := groupDMSearchQueries(user.Username, user.GlobalName)
		var (
			matched  bool
			lastErr  error
			selected bool
		)
		for _, query := range queries {
			if err := clearAndTypeGroupDMSearch(page, query); err != nil {
				lastErr = fmt.Errorf("search %q: %w", query, err)
				continue
			}
			row, found, err := waitForGroupDMRow(ctx, page, uid, user.Username, user.GlobalName, 15*time.Second)
			if err != nil {
				return "", err
			}
			if !found {
				lastErr = fmt.Errorf("search %q: no recipient row for user %s", query, uid)
				continue
			}
			matched = true
			if row.Checked {
				selected = true
				break
			}
			if err := clickPoint(page, row.X, row.Y); err != nil {
				lastErr = fmt.Errorf("click row for user %s: %w", uid, err)
				continue
			}
			checked, err := waitForGroupDMRowChecked(ctx, page, uid, user.Username, user.GlobalName, 10*time.Second)
			if err != nil {
				return "", err
			}
			if !checked {
				lastErr = fmt.Errorf("row for user %s did not become checked", uid)
				continue
			}
			selected = true
			break
		}
		if !selected {
			if lastErr == nil {
				lastErr = fmt.Errorf("no search query for user %s", uid)
			}
			if matched {
				return "", fmt.Errorf("create group DM: row: %w", lastErr)
			}
			return "", fmt.Errorf("create group DM: search: %w", lastErr)
		}
	}

	// Give Discord's dialog state a beat to settle after the last selection
	// before clicking create; the proven probe waited ~900ms here.
	page.WaitForTimeout(700)

	// Click Create Group Message.
	btn := evalMap(page, `() => {
		const d = document.querySelector('[role="dialog"]');
		if (!d) return null;
		const vis = el => {
			const r = el.getBoundingClientRect();
			const s = getComputedStyle(el);
			return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none';
		};
		const btns = Array.from(d.querySelectorAll('button,[role="button"]')).filter(vis);
		const b = btns.find(el => (el.innerText || '').trim().toLowerCase() === 'create group message') ||
			btns.find(el => (el.innerText || '').toLowerCase().includes('create group message'));
		if (!b) return null;
		const r = b.getBoundingClientRect();
		return {
			x: r.x + r.width / 2,
			y: r.y + r.height / 2,
			disabled: !!b.disabled || b.getAttribute('aria-disabled') === 'true',
		};
	}`)
	if btn == nil {
		return "", errors.New("create group DM: create: Create Group Message button not found")
	}
	if disabled, _ := btn["disabled"].(bool); disabled {
		return "", errors.New("create group DM: create: Create Group Message button is disabled")
	}
	cx, _ := btn["x"].(float64)
	cy, _ := btn["y"].(float64)
	if err := clickPoint(page, cx, cy); err != nil {
		return "", fmt.Errorf("create group DM: create: click Create Group Message: %w", err)
	}

	// Poll for the URL change. If Discord refuses to create a duplicate group
	// (same recipient set as an existing group) the URL can stay on the 1:1
	// DM; after a short settle window, accept an existing group that already
	// contains exactly these recipients.
	started := time.Now()
	deadline := started.Add(60 * time.Second)
	var existingChecked bool
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		ref, ok := utils.ParseChannelURL(page.URL())
		if ok && ref.ServerID == "@me" && ref.ChannelID != dmID {
			return ref.ChannelID, nil
		}
		if !existingChecked && time.Since(started) >= 8*time.Second {
			existingChecked = true
			if gid, ok := findExistingGroupDM(ctx, client, clean); ok && gid != dmID {
				return gid, nil
			}
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf(
				"create group DM: create: URL did not change to a new group channel within 60s (still %s)",
				page.URL(),
			)
		}
		page.WaitForTimeout(400)
	}
}

// findExistingGroupDM looks up whether the account already has a group DM with
// exactly these recipients (excluding self, as Discord's channel list does).
// It is the fallback when the UI refuses to create a duplicate group.
func findExistingGroupDM(
	ctx context.Context,
	client *discord.Client,
	recipientIDs []string,
) (string, bool) {
	status, data, err := client.Request(ctx, http.MethodGet, "/users/@me/channels", nil)
	if err != nil || status != http.StatusOK {
		return "", false
	}
	var channels []struct {
		ID         string `json:"id"`
		Type       int    `json:"type"`
		Recipients []struct {
			ID string `json:"id"`
		} `json:"recipients"`
	}
	if err := json.Unmarshal(data, &channels); err != nil {
		return "", false
	}
	want := make(map[string]struct{}, len(recipientIDs))
	for _, id := range recipientIDs {
		want[id] = struct{}{}
	}
	best := ""
	for _, ch := range channels {
		if ch.Type != 3 || len(ch.Recipients) != len(want) || ch.ID == "" {
			continue
		}
		ok := true
		for _, r := range ch.Recipients {
			if _, found := want[r.ID]; !found {
				ok = false
				break
			}
		}
		if ok && ch.ID > best {
			best = ch.ID
		}
	}
	return best, best != ""
}
