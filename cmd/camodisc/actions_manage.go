package main

import (
	"context"
	"fmt"
	"github.com/uexeduck/camodisc/internal/browser"
	"github.com/uexeduck/camodisc/internal/messaging"
	"strings"
)

func isDigitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
func (a *app) runGroupDM(ctx context.Context) error {
	o := a.opts
	raw := splitIDList([]string{o.groupDM})
	if len(raw) == 0 {
		return failf("--group-dm requires recipient IDs")
	}
	clean := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, id := range raw {
		if !isDigitsOnly(id) {
			return failf("--group-dm recipient %q must be a numeric snowflake", id)
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		clean = append(clean, id)
	}
	if len(clean) < 2 {
		return failf("--group-dm requires at least 2 unique recipient IDs")
	}
	if len(clean) > 10 {
		return failf("--group-dm allows at most 10 recipients")
	}
	if a.daemon != nil {
		groupID, err := a.daemon.CreateGroupDM(ctx, clean)
		if err != nil {
			return err
		}
		if groupID == "" {
			return failf("group DM was not created")
		}
		fmt.Fprintf(a.out, "Group DM %s\n", groupID)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		groupID, err := messaging.CreateGroupDM(ctx, s.Page, clean)
		if err != nil {
			return err
		}
		if groupID == "" {
			return failf("group DM was not created")
		}
		fmt.Fprintf(a.out, "Group DM %s\n", groupID)
		return nil
	})
}
func (a *app) runSticker(ctx context.Context) error {
	o := a.opts
	url := firstNonEmpty(o.url)
	if url == "" {
		return failf("--sticker requires --url CHANNEL")
	}
	ids := splitIDList([]string{o.sticker})
	if len(ids) == 0 {
		return failf("--sticker requires at least one sticker ID")
	}
	if len(ids) > 3 {
		return failf("--sticker allows at most 3 sticker IDs")
	}
	for _, id := range ids {
		if !isDigitsOnly(id) {
			return failf("--sticker id %q must be a numeric snowflake", id)
		}
	}
	if a.daemon != nil {
		msg, err := a.daemon.SendSticker(ctx, url, ids)
		if err != nil {
			return err
		}
		if msg == nil {
			return failf("sticker was not sent")
		}
		fmt.Fprintf(a.out, "Sent sticker %s as %s\n", msg.ID, msg.Author)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		msg, err := messaging.SendSticker(ctx, s.Page, url, ids)
		if err != nil {
			return err
		}
		if msg == nil {
			return failf("sticker was not sent")
		}
		fmt.Fprintf(a.out, "Sent sticker %s as %s\n", msg.ID, msg.Author)
		return nil
	})
}
func (a *app) runPresence(ctx context.Context) error {
	status := strings.ToLower(strings.TrimSpace(a.opts.presence))
	if status == "" {
		return failf("--presence requires STATUS")
	}
	switch status {
	case "online", "idle", "dnd", "invisible":
	default:
		return failf("--presence must be one of: online, idle, dnd, invisible")
	}
	if a.daemon != nil {
		if err := a.daemon.SetPresence(ctx, status); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Presence: %s\n", status)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		if err := messaging.SetPresence(ctx, s.Page, status); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Presence: %s\n", status)
		return nil
	})
}

// --- generic tool passthrough ---------------------------------------------

func (a *app) runTool(ctx context.Context) error {
	o := a.opts
	if a.daemon == nil {
		return failf("tool %q requires a running daemon (POST /tools/%s)", o.tool, o.tool)
	}
	raw, err := a.daemon.Tool(ctx, o.tool, o.toolArgs)
	if err != nil {
		return err
	}
	if len(raw) > 0 {
		fmt.Fprintln(a.out, strings.TrimSpace(string(raw)))
	}
	return nil
}
