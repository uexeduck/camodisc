package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/browser"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/export"
	"github.com/uexeduck/camodisc/internal/messaging"
	"github.com/uexeduck/camodisc/internal/reading"
	"github.com/uexeduck/camodisc/internal/slash"
	"github.com/uexeduck/camodisc/internal/utils"
	"github.com/uexeduck/camodisc/internal/watcher"
)

func isURLish(s string) bool {
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		return true
	}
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

func targetURL(o *options) string {
	exp := ""
	if isURLish(o.export) {
		exp = o.export
	}
	return firstNonEmpty(o.read, o.send, o.watch, o.purge, o.channel, exp, o.url)
}

func actionURL(o *options) string {
	return firstNonEmpty(o.url, o.read, o.send, o.watch, o.purge, o.channel)
}

func limitPtr(o *options) *int {
	if o.limit < 0 {
		return nil
	}
	v := o.limit
	return &v
}

// directDoc opens a one-shot browser session using the saved session, then
// closes it when fn returns.
func (a *app) directDoc(fn func(session *browser.Session) error) error {
	o := a.opts
	if !browser.SessionExists(o.session) {
		return failf("No session at %s. Run --login first.", o.session)
	}
	col := traceCollector(o)
	loginOpts := browser.LoginOptions{
		CredsPath:      o.creds,
		Headless:       o.headless,
		Humanize:       o.humanize,
		NoWait:         true,
		SessionPath:    o.session,
		NoReuseSession: false,
		NoSave:         true,
		NoServer:       o.noServer,
		AttachGoto:     targetURL(o),
	}
	if col != nil {
		loginOpts.Launch.Telemetry = col
	}
	session, err := browser.LoginFromCreds(loginOpts)
	if err != nil {
		return err
	}
	defer session.Close()
	if !session.LoggedIn {
		return failf("Session is not valid; run --login again.")
	}
	if col != nil {
		end := col.BeginPhase(tracePhaseName(o))
		defer func() {
			end()
			printTelemetry(a.errOut, col.Summary())
		}()
	}
	return fn(session)
}

// --- whoami ----------------------------------------------------------------

func (a *app) runWhoami(ctx context.Context) error {
	if a.daemon != nil {
		user, err := a.daemon.Whoami(ctx)
		if err != nil {
			return err
		}
		if user.ID == "" && user.Username == "" {
			return failf("Could not read the account from Discord.")
		}
		a.printWhoami(user.Username, user.DisplayName, user.ID, user.Bot)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		client := &discord.Client{Token: browser.LocalToken(s.Page)}
		me, ok := client.WhoAmI(ctx)
		if !ok {
			return failf("Could not read the account from Discord.")
		}
		a.printWhoami(me.Username, me.DisplayName, me.ID, me.Bot)
		return nil
	})
}

func (a *app) printWhoami(username, display, id string, bot bool) {
	fmt.Fprintf(a.out, "username : %s\n", username)
	fmt.Fprintf(a.out, "display  : %s\n", display)
	fmt.Fprintf(a.out, "id       : %s\n", id)
	fmt.Fprintf(a.out, "bot      : %s\n", pyBool(bot))
}

// --- read ------------------------------------------------------------------

func (a *app) runRead(ctx context.Context) error {
	o := a.opts
	url := firstNonEmpty(o.read, o.url)
	if a.daemon != nil {
		if o.latest {
			msg, err := a.daemon.Latest(ctx, url)
			if err != nil {
				return err
			}
			if msg == nil || (msg.ID == "" && msg.Author == "" && msg.Content == "") {
				return failf("No messages.")
			}
			fmt.Fprintf(a.out, "%s: %s\n", msg.Author, msg.Content)
			fmt.Fprintf(a.errOut, "\n1 message(s)\n")
			return nil
		}
		msgs, err := a.daemon.Read(ctx, url, limitPtr(o), o.api)
		if err != nil {
			return err
		}
		for _, msg := range msgs {
			fmt.Fprintf(a.out, "%s: %s\n", msg.Author, msg.Content)
		}
		fmt.Fprintf(a.errOut, "\n%d message(s)\n", len(msgs))
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		var msgs []discord.Message
		var err error
		switch {
		case o.api:
			lim := 100
			if o.limit >= 0 {
				lim = o.limit
			} else if o.full {
				lim = 1000
			}
			client := &discord.Client{Token: browser.LocalToken(s.Page)}
			msgs, err = client.APIHistory(ctx, url, lim, 100, -1)
		case o.full:
			msgs, err = reading.ReadHistory(s.Page, &url, limitPtr(o))
		default:
			noComposer := false
			if err = reading.GotoChannel(s.Page, url, reading.GotoChannelOptions{RequireComposer: &noComposer}); err == nil {
				msgs, err = reading.ReadMessages(s.Page, limitPtr(o))
			}
		}
		if err != nil {
			return err
		}
		if o.latest {
			if len(msgs) == 0 {
				return failf("No messages.")
			}
			msgs = msgs[len(msgs)-1:]
		}
		for i := range msgs {
			msg := &msgs[i]
			fmt.Fprintf(a.out, "%s: %s\n", msg.Author, msg.Content)
		}
		fmt.Fprintf(a.errOut, "\n%d message(s)\n", len(msgs))
		return nil
	})
}

// --- send / attach ---------------------------------------------------------

func (a *app) runSend(ctx context.Context) error {
	o := a.opts
	url := firstNonEmpty(o.send, o.url)
	if o.text == "" && len(o.attach) == 0 {
		return failf("--send requires --text")
	}
	if a.daemon != nil {
		msg, err := a.daemon.Send(ctx, url, o.text)
		if err != nil {
			return err
		}
		if msg == nil {
			return failf("Could not place the text in the composer; nothing was sent.")
		}
		fmt.Fprintf(a.out, "Sent %s as %s: %s\n", msg.ID, msg.Author, pyRepr(msg.Content))
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		msg, err := messaging.SendMessage(ctx, s.Page, url, o.text, messaging.SendMessageOptions{})
		if err != nil {
			return err
		}
		if msg == nil {
			return failf("Could not place the text in the composer; nothing was sent.")
		}
		fmt.Fprintf(a.out, "Sent %s as %s: %s\n", msg.ID, msg.Author, pyRepr(msg.Content))
		return nil
	})
}

func (a *app) runAttach(ctx context.Context) error {
	o := a.opts
	url := firstNonEmpty(o.send, o.url)
	if url == "" {
		return failf("--attach requires --send URL")
	}
	files := []string(o.attach)
	if a.daemon != nil {
		if err := a.daemon.Attach(ctx, url, files); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Uploaded %d file(s) to %s\n", len(files), url)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		ok, err := messaging.AttachFiles(ctx, s.Page, url, files, messaging.AttachOptions{Text: o.text})
		if err != nil {
			return err
		}
		if !ok {
			return failf("The upload was not confirmed in the channel; check before retrying to avoid a duplicate.")
		}
		newest, err := reading.ReadLatest(s.Page)
		if err != nil {
			return err
		}
		where := ""
		if newest != nil && newest.ID != "" {
			where = fmt.Sprintf(" as %s", newest.ID)
		}
		fmt.Fprintf(a.out, "Uploaded %d file(s) to %s%s\n", len(files), url, where)
		return nil
	})
}

// --- purge / delete-ids ----------------------------------------------------

func (a *app) runPurge(ctx context.Context) error {
	o := a.opts
	url := firstNonEmpty(o.purge, o.url)
	limit := o.limit
	if limit <= 0 {
		limit = 50
	}
	if a.daemon != nil {
		me, err := a.daemon.Whoami(ctx)
		if err != nil {
			return err
		}
		lim := limit
		msgs, err := a.daemon.Read(ctx, url, &lim, true)
		if err != nil {
			return err
		}
		var mine []daemonMessage
		for _, m := range msgs {
			if m.AuthorID != "" && me.ID != "" {
				if m.AuthorID == me.ID {
					mine = append(mine, m)
				}
				continue
			}
			if m.Author != "" && (m.Author == me.Username || m.Author == me.DisplayName) {
				mine = append(mine, m)
			}
		}
		if !o.yes {
			fmt.Fprintf(a.out, "Would delete %d message(s). Re-run with --yes to do it.\n", len(mine))
			for _, m := range mine {
				fmt.Fprintf(a.out, "  %s  %s\n", m.ID, pyRepr(truncRunes(m.Content, 60)))
			}
			return nil
		}
		ids := make([]string, 0, len(mine))
		for _, m := range mine {
			ids = append(ids, m.ID)
		}
		deleted, err := a.daemon.Delete(ctx, url, ids, true)
		if err != nil {
			return err
		}
		failed := len(ids) - deleted
		if failed < 0 {
			failed = 0
		}
		fmt.Fprintf(a.out, "Deleted %d, failed %d\n", deleted, failed)
		if failed > 0 {
			return &silentExit{code: 1}
		}
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		client := &discord.Client{Token: browser.LocalToken(s.Page)}
		mine, err := client.MyMessages(ctx, url, limit)
		if err != nil {
			return err
		}
		if !o.yes {
			fmt.Fprintf(a.out, "Would delete %d message(s). Re-run with --yes to do it.\n", len(mine))
			for i := range mine {
				m := &mine[i]
				fmt.Fprintf(a.out, "  %s  %s\n", m.ID, pyRepr(truncRunes(m.Content, 60)))
			}
			return nil
		}
		ids := make([]string, 0, len(mine))
		for i := range mine {
			m := &mine[i]
			ids = append(ids, m.ID)
		}
		result, err := messaging.DeleteMessages[string](ctx, s.Page, url, ids, messaging.DeleteMessagesOptions{
			OnProgress: func(i, n int, mid string, ok bool) {
				status := "deleted"
				if !ok {
					status = "FAILED "
				}
				fmt.Fprintf(a.errOut, "[%d/%d] %s %s\n", i, n, status, mid)
			},
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Deleted %d, failed %d\n", len(result.Deleted), len(result.Failed))
		if len(result.Failed) > 0 {
			return &silentExit{code: 1}
		}
		return nil
	})
}

func (a *app) runDeleteIDs(ctx context.Context) error {
	o := a.opts
	url := firstNonEmpty(o.channel, o.purge, o.url, o.read)
	if url == "" {
		return failf("--delete-ids requires --channel URL")
	}
	ids := splitIDList(o.deleteIDs)
	if len(ids) == 0 {
		return failf("--delete-ids requires at least one message id")
	}
	if !o.yes {
		fmt.Fprintf(a.out, "Would delete %d message(s). Re-run with --yes to do it.\n", len(ids))
		return nil
	}
	if a.daemon != nil {
		deleted, err := a.daemon.Delete(ctx, url, ids, true)
		if err != nil {
			return err
		}
		failed := len(ids) - deleted
		if failed < 0 {
			failed = 0
		}
		fmt.Fprintf(a.out, "Deleted %d, failed %d\n", deleted, failed)
		if failed > 0 {
			return &silentExit{code: 1}
		}
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		result, err := messaging.DeleteMessages[string](ctx, s.Page, url, ids, messaging.DeleteMessagesOptions{})
		if err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Deleted %d, failed %d\n", len(result.Deleted), len(result.Failed))
		for _, failed := range result.Failed {
			fmt.Fprintf(a.errOut, "  failed: %s\n", failed)
		}
		if len(result.Failed) > 0 {
			return &silentExit{code: 1}
		}
		return nil
	})
}

// --- export ----------------------------------------------------------------

func resolveExport(o *options) (url, outPath, format string, err error) {
	if o.export == "" {
		return "", "", "", failf("--export requires a URL or destination file")
	}
	if isURLish(o.export) {
		url = o.export
		outPath = o.out
	} else {
		outPath = o.export
		if isURLish(o.out) {
			url = o.out
		} else {
			url = firstNonEmpty(o.read, o.url, o.channel, o.watch, o.purge, o.send)
		}
	}
	if outPath == "" {
		return "", "", "", failf("--export requires an output file (use --export FILE or --export URL --out FILE)")
	}
	if url == "" {
		return "", "", "", failf("--export requires a channel URL (use --read URL with --export FILE or --export URL --out FILE)")
	}
	format = strings.ToLower(strings.TrimSpace(o.format))
	if format == "markdown" || format == "mdown" {
		format = "md"
	}
	if format == "" {
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(outPath), "."))
		if ext == "json" {
			format = "json"
		} else {
			format = "md"
		}
	}
	if format != "md" && format != "json" {
		return "", "", "", failf("format must be 'md' or 'json', got %q", o.format)
	}
	return url, outPath, format, nil
}

func exportContentCount(content, format string) int {
	if format == "json" {
		var archive struct {
			Meta struct {
				Count *int `json:"count"`
			} `json:"meta"`
			Messages []json.RawMessage `json:"messages"`
		}
		if json.Unmarshal([]byte(content), &archive) == nil {
			if archive.Meta.Count != nil {
				return *archive.Meta.Count
			}
			if archive.Messages != nil {
				return len(archive.Messages)
			}
		}
		var list []json.RawMessage
		if json.Unmarshal([]byte(content), &list) == nil {
			return len(list)
		}
		return 0
	}
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "- messages:") {
			val := strings.TrimSpace(strings.TrimPrefix(trimmed, "- messages:"))
			if n, err := strconv.Atoi(val); err == nil {
				return n
			}
		}
	}
	return 0
}

type pageExportSource struct {
	page playwright.Page
	ctx  context.Context
}

func (s *pageExportSource) ReadHistory(url *string, limit *int) ([]discord.Message, error) {
	return reading.ReadHistory(s.page, url, limit)
}

func (s *pageExportSource) APIHistory(channelOrURL string, limit int) ([]discord.Message, error) {
	client := &discord.Client{Token: browser.LocalToken(s.page)}
	return client.APIHistory(s.ctx, channelOrURL, limit, 100, -1)
}

func (s *pageExportSource) ChannelTitle() string {
	return reading.ChannelTitle(s.page)
}

func (a *app) runExport(ctx context.Context) error {
	o := a.opts
	url, outPath, format, err := resolveExport(o)
	if err != nil {
		return err
	}
	source := "dom"
	if o.api {
		source = "api"
	}
	if a.daemon != nil {
		content, err := a.daemon.Export(ctx, url, format, limitPtr(o), source)
		if err != nil {
			return err
		}
		if err := os.WriteFile(outPath, []byte(content), 0o644); err != nil {
			return fmt.Errorf("write export %s: %w", outPath, err)
		}
		count := exportContentCount(content, format)
		fmt.Fprintf(a.out, "Wrote %d message(s) to %s (%s, %d bytes)\n", count, outPath, format, len([]byte(content)))
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		src := &pageExportSource{page: s.Page, ctx: ctx}
		result, err := export.ExportChannel(src, url, outPath, export.Options{
			Format: format,
			Limit:  limitPtr(o),
			Source: source,
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Wrote %d message(s) to %s (%s, %d bytes)\n", result.Count, result.Path, result.Format, result.Bytes)
		return nil
	})
}

// --- watch -----------------------------------------------------------------

func (a *app) printWatchNew(msg daemonMessage) {
	fmt.Fprintf(a.out, "new  %s  %s: %s\n", sliceTimestamp(msg.Timestamp), msg.Author, msg.Content)
}

func (a *app) runWatch(ctx context.Context) error {
	o := a.opts
	source := "dom"
	where := "page"
	if o.api {
		source = "api"
		where = "API"
	}
	interval := time.Duration(o.interval * float64(time.Second))
	if a.daemon != nil {
		fmt.Fprintf(a.errOut, "Watching %s via %s, every %ss. Ctrl+C to stop.\n", o.watch, where, pyFloat(o.interval))
		sctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
		wctx := sctx
		var cancel context.CancelFunc
		if o.duration > 0 {
			wctx, cancel = context.WithTimeout(sctx, time.Duration(o.duration*float64(time.Second)))
			defer cancel()
		}
		intervalMs := int(o.interval*1000 + 0.5)
		if intervalMs <= 0 {
			intervalMs = 2000
		}
		seen := map[string]struct{}{}
		err := a.daemon.Watch(wctx, o.watch, source, intervalMs, func(ev watchEvent) error {
			if ev.Error != "" {
				return &daemonAPIError{Msg: ev.Error}
			}
			typ := strings.ToLower(ev.Type)
			if typ == "" {
				typ = strings.ToLower(ev.Event)
			}
			if typ == "edit" || strings.Contains(typ, "edit") || ev.After != nil || ev.Before != nil {
				before, after := ev.Before, ev.After
				if before == nil {
					before = &daemonMessage{}
				}
				if after == nil {
					after = &daemonMessage{}
				}
				author := firstNonEmpty(after.Author, before.Author, ev.Author)
				fmt.Fprintf(a.out, "edit          %s: %s -> %s\n", author, pyRepr(before.Content), pyRepr(after.Content))
				if after.ID != "" {
					seen[after.ID] = struct{}{}
				}
				return nil
			}
			msg := ev.Message
			if msg == nil {
				msg = &daemonMessage{ID: ev.ID, Author: ev.Author, Content: ev.Content, Timestamp: ev.Stamp}
			}
			if msg.ID != "" {
				seen[msg.ID] = struct{}{}
			} else {
				seen[fmt.Sprintf("#%d", len(seen)+1)] = struct{}{}
			}
			a.printWatchNew(*msg)
			return nil
		})
		if err != nil {
			switch {
			case errors.Is(err, context.DeadlineExceeded) && o.duration > 0 && sctx.Err() == nil:
				// Duration elapsed: normal end.
			case errors.Is(err, context.Canceled):
				return &interruptError{}
			default:
				return err
			}
		}
		fmt.Fprintf(a.errOut, "\n%d message(s) seen.\n", len(seen))
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		fmt.Fprintf(a.errOut, "Watching %s via %s, every %ss. Ctrl+C to stop.\n", o.watch, where, pyFloat(o.interval))
		sctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
		duration := time.Duration(0)
		if o.duration > 0 {
			duration = time.Duration(o.duration * float64(time.Second))
		}
		seen, err := watcher.WatchChannel(sctx, s.Page, watcher.Options{
			URL:      o.watch,
			Source:   source,
			Interval: interval,
			Duration: duration,
			OnMessage: func(msg discord.Message) {
				fmt.Fprintf(a.out, "new  %s  %s: %s\n", sliceTimestamp(msg.Timestamp), msg.Author, msg.Content)
			},
			OnEdit: func(before, after discord.Message) {
				fmt.Fprintf(a.out, "edit          %s: %s -> %s\n", after.Author, pyRepr(before.Content), pyRepr(after.Content))
			},
		})
		if err != nil {
			if errors.Is(err, context.Canceled) && sctx.Err() != nil {
				return &interruptError{}
			}
			return err
		}
		fmt.Fprintf(a.errOut, "\n%d message(s) seen.\n", len(seen))
		return nil
	})
}

// --- react / edit / reply / slash / typing ---------------------------------

func (a *app) runReact(ctx context.Context) error {
	o := a.opts
	url := actionURL(o)
	if url == "" {
		return failf("--react requires a channel URL (use --url or --read)")
	}
	if a.daemon != nil {
		msgID := o.messageID
		if msgID == "" {
			latest, err := a.daemon.Latest(ctx, url)
			if err != nil {
				return err
			}
			if latest == nil || latest.ID == "" {
				return failf("No messages.")
			}
			msgID = latest.ID
		}
		if err := a.daemon.React(ctx, url, msgID, o.react); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Reacted %s to %s\n", o.react, msgID)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		msgID := o.messageID
		if msgID == "" {
			latest, err := reading.ReadLatest(s.Page, url)
			if err != nil {
				return err
			}
			if latest == nil || latest.ID == "" {
				return failf("No messages.")
			}
			msgID = latest.ID
		}
		ok, err := messaging.React(ctx, s.Page, url, msgID, o.react)
		if err != nil {
			return err
		}
		if !ok {
			return failf("react failed")
		}
		fmt.Fprintf(a.out, "Reacted %s to %s\n", o.react, msgID)
		return nil
	})
}

func (a *app) runUnreact(ctx context.Context) error {
	o := a.opts
	url := actionURL(o)
	if url == "" {
		return failf("--unreact requires a channel URL (use --url or --read)")
	}
	if a.daemon != nil {
		msgID := o.messageID
		if msgID == "" {
			latest, err := a.daemon.Latest(ctx, url)
			if err != nil {
				return err
			}
			if latest == nil || latest.ID == "" {
				return failf("No messages.")
			}
			msgID = latest.ID
		}
		if err := a.daemon.Unreact(ctx, url, msgID, o.unreact); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Unreacted %s from %s\n", o.unreact, msgID)
		return nil
	}
	channelID, err := pollChannelID(url)
	if err != nil {
		return err
	}
	return a.directDoc(func(s *browser.Session) error {
		msgID := o.messageID
		if msgID == "" {
			latest, err := reading.ReadLatest(s.Page, url)
			if err != nil {
				return err
			}
			if latest == nil || latest.ID == "" {
				return failf("No messages.")
			}
			msgID = latest.ID
		}
		if err := messaging.Unreact(ctx, s.Page, channelID, msgID, o.unreact); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Unreacted %s from %s\n", o.unreact, msgID)
		return nil
	})
}

func (a *app) runEdit(ctx context.Context) error {
	o := a.opts
	url := actionURL(o)
	if url == "" {
		return failf("--edit requires a channel URL (use --url or --read)")
	}
	if o.text == "" {
		return failf("--edit requires --text")
	}
	if a.daemon != nil {
		if err := a.daemon.Edit(ctx, url, o.edit, o.text); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Edited %s\n", o.edit)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		msg, err := messaging.EditMessage(ctx, s.Page, url, o.edit, o.text, messaging.EditMessageOptions{})
		if err != nil {
			return err
		}
		if msg == nil {
			return failf("edit failed")
		}
		fmt.Fprintf(a.out, "Edited %s\n", o.edit)
		return nil
	})
}

func (a *app) runReply(ctx context.Context) error {
	o := a.opts
	url := actionURL(o)
	if url == "" {
		return failf("--reply requires a channel URL (use --url or --read)")
	}
	if o.text == "" {
		return failf("--reply requires --text")
	}
	if a.daemon != nil {
		if err := a.daemon.Reply(ctx, url, o.reply, o.text); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Replied to %s\n", o.reply)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		msg, err := messaging.ReplyTo(ctx, s.Page, url, o.reply, o.text)
		if err != nil {
			return err
		}
		if msg == nil {
			return failf("reply failed")
		}
		fmt.Fprintf(a.out, "Replied to %s\n", o.reply)
		return nil
	})
}

func (a *app) printSlashReply(raw json.RawMessage) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return
	}
	var payload map[string]any
	if json.Unmarshal(raw, &payload) != nil {
		fmt.Fprintln(a.out, trimmed)
		return
	}
	if content, ok := payload["content"].(string); ok && content != "" {
		fmt.Fprintln(a.out, content)
		return
	}
	if text, ok := payload["text"].(string); ok && text != "" {
		fmt.Fprintln(a.out, text)
		return
	}
	fmt.Fprintln(a.out, trimmed)
}

func (a *app) runSlash(ctx context.Context) error {
	o := a.opts
	url := actionURL(o)
	if url == "" {
		return failf("--slash requires a channel URL (use --url or --read)")
	}
	args := splitArgs(o.args)
	if a.daemon != nil {
		raw, err := a.daemon.Slash(ctx, url, o.slash, args)
		if err != nil {
			return err
		}
		a.printSlashReply(raw)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		reply, err := slash.SendSlash(s.Page, url, o.slash, args, slash.SendSlashOptions{})
		if err != nil {
			return err
		}
		if reply == nil {
			return failf("slash command returned no reply")
		}
		content := reply.Content
		if content == "" {
			content = reply.Text
		}
		if content != "" {
			fmt.Fprintln(a.out, content)
		}
		return nil
	})
}

func (a *app) runTyping(ctx context.Context) error {
	o := a.opts
	url := firstNonEmpty(o.typing, o.url)
	if url == "" {
		return failf("--typing requires a channel URL")
	}
	if a.daemon != nil {
		return a.daemon.Typing(ctx, url)
	}
	return a.directDoc(func(s *browser.Session) error {
		ok, err := messaging.SendTyping(ctx, s.Page, url)
		if err != nil {
			return err
		}
		if !ok {
			return failf("typing failed")
		}
		return nil
	})
}

// --- polls / pins ----------------------------------------------------------

// parsePollAnswer parses a --poll-answer SPEC: either "text" or "emoji|text".
func parsePollAnswer(spec string) (messaging.PollAnswerSpec, error) {
	emoji := ""
	text := spec
	if idx := strings.Index(spec, "|"); idx >= 0 {
		emoji = strings.TrimSpace(spec[:idx])
		text = spec[idx+1:]
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return messaging.PollAnswerSpec{}, fmt.Errorf("answer text is required in %q", spec)
	}
	return messaging.PollAnswerSpec{Text: text, Emoji: emoji}, nil
}

// parseAnswerIDs parses a comma-separated list of positive poll answer ids.
func parseAnswerIDs(s string) ([]int, error) {
	ids := make([]int, 0)
	for _, part := range strings.Split(s, ",") {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		n, err := strconv.Atoi(trimmed)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("invalid answer id %q: must be a positive integer", trimmed)
		}
		ids = append(ids, n)
	}
	if len(ids) == 0 {
		return nil, errors.New("at least one answer id is required (use --answer-ids 1,2)")
	}
	return ids, nil
}

func pollChannelID(url string) (string, error) {
	channelID, ok := utils.ChannelIDOf(url)
	if !ok || channelID == "" {
		return "", failf("not a channel id or URL: %s", url)
	}
	return channelID, nil
}

func joinInts(ids []int) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.Itoa(id)
	}
	return strings.Join(parts, ",")
}

func printPollSpec(w io.Writer, spec messaging.PollSpec) {
	fmt.Fprintf(w, "question : %s\n", spec.Question)
	fmt.Fprintf(w, "multi    : %s\n", pyBool(spec.AllowMultiselect))
	for i, ans := range spec.Answers {
		emoji := ""
		if ans.Emoji != "" {
			emoji = ans.Emoji + " "
		}
		fmt.Fprintf(w, "  [%d] %s%s\n", i+1, emoji, ans.Text)
	}
}

// printPollSummary prints a poll's question and answers, with vote counts,
// me_voted markers and finalized state when results are present.
func printPollSummary(w io.Writer, poll *discord.Poll) {
	if poll == nil {
		return
	}
	fmt.Fprintf(w, "question : %s\n", poll.Question.Text)
	fmt.Fprintf(w, "multi    : %s\n", pyBool(poll.AllowMultiselect))
	if poll.Expiry != "" {
		fmt.Fprintf(w, "expires  : %s\n", poll.Expiry)
	}
	counts := make(map[int]discord.PollAnswerCount)
	if poll.Results != nil {
		for _, c := range poll.Results.AnswerCounts {
			counts[c.ID] = c
		}
	}
	for _, ans := range poll.Answers {
		emoji := ""
		if ans.PollMedia.Emoji != nil && ans.PollMedia.Emoji.Name != "" {
			emoji = ans.PollMedia.Emoji.Name + " "
		}
		if poll.Results != nil {
			c := counts[ans.AnswerID]
			me := ""
			if c.MeVoted {
				me = " (me voted)"
			}
			fmt.Fprintf(w, "  [%d] %s%s: %d vote(s)%s\n", ans.AnswerID, emoji, ans.PollMedia.Text, c.Count, me)
		} else {
			fmt.Fprintf(w, "  [%d] %s%s\n", ans.AnswerID, emoji, ans.PollMedia.Text)
		}
	}
	if poll.Results != nil {
		fmt.Fprintf(w, "finalized: %s\n", pyBool(poll.Results.IsFinalized))
	}
}

func (a *app) runPoll(ctx context.Context) error {
	o := a.opts
	url := actionURL(o)
	if url == "" {
		return failf("--poll requires a channel URL (use --url or --read)")
	}
	question := strings.TrimSpace(o.poll)
	if question == "" {
		return failf("--poll requires a question")
	}
	answers := make([]messaging.PollAnswerSpec, 0, len(o.pollAnswers))
	for _, raw := range o.pollAnswers {
		ans, err := parsePollAnswer(raw)
		if err != nil {
			return failf("--poll-answer: %v", err)
		}
		answers = append(answers, ans)
	}
	if len(answers) == 0 {
		return failf("--poll requires at least one --poll-answer")
	}
	spec := messaging.PollSpec{
		Content:          o.text,
		Question:         question,
		Answers:          answers,
		DurationHours:    o.pollDuration,
		AllowMultiselect: o.pollMultiselect,
	}
	printCreated := func(msg *discord.Message) {
		fmt.Fprintf(a.out, "Created poll %s\n", msg.ID)
		if msg.Poll != nil {
			printPollSummary(a.out, msg.Poll)
		} else {
			printPollSpec(a.out, spec)
		}
	}
	if a.daemon != nil {
		msg, err := a.daemon.CreatePoll(ctx, url, spec)
		if err != nil {
			return err
		}
		if msg == nil {
			return failf("poll create failed")
		}
		printCreated(&discord.Message{ID: msg.ID, Poll: msg.Poll})
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		msg, err := messaging.CreatePoll(ctx, s.Page, url, spec, messaging.PollOptions{})
		if err != nil {
			return err
		}
		printCreated(msg)
		return nil
	})
}

func (a *app) runVotePoll(ctx context.Context) error {
	o := a.opts
	url := actionURL(o)
	if url == "" {
		return failf("--vote-poll requires a channel URL (use --url or --read)")
	}
	msgID := strings.TrimSpace(o.votePoll)
	if msgID == "" {
		return failf("--vote-poll requires a message id")
	}
	ids, err := parseAnswerIDs(o.answerIDs)
	if err != nil {
		return failf("--vote-poll: %v", err)
	}
	if a.daemon != nil {
		if err := a.daemon.VotePoll(ctx, url, msgID, ids); err != nil {
			return err
		}
	} else {
		channelID, err := pollChannelID(url)
		if err != nil {
			return err
		}
		if err := a.directDoc(func(s *browser.Session) error {
			return messaging.VotePoll(ctx, s.Page, channelID, msgID, ids)
		}); err != nil {
			return err
		}
	}
	fmt.Fprintf(a.out, "Voted on poll %s: answers %s\n", msgID, joinInts(ids))
	return nil
}

func (a *app) runPollResults(ctx context.Context) error {
	o := a.opts
	url := actionURL(o)
	if url == "" {
		return failf("--poll-results requires a channel URL (use --url or --read)")
	}
	msgID := strings.TrimSpace(o.pollResults)
	if msgID == "" {
		return failf("--poll-results requires a message id")
	}
	var poll *discord.Poll
	if a.daemon != nil {
		var err error
		poll, err = a.daemon.PollResults(ctx, url, msgID)
		if err != nil {
			return err
		}
	} else {
		channelID, err := pollChannelID(url)
		if err != nil {
			return err
		}
		if err := a.directDoc(func(s *browser.Session) error {
			p, err := messaging.PollResults(ctx, s.Page, channelID, msgID)
			if err != nil {
				return err
			}
			poll = p
			return nil
		}); err != nil {
			return err
		}
	}
	if poll == nil {
		return failf("poll results unavailable")
	}
	fmt.Fprintf(a.out, "Poll %s\n", msgID)
	printPollSummary(a.out, poll)
	return nil
}

func (a *app) runPinAction(ctx context.Context, action, rawID string) error {
	o := a.opts
	url := actionURL(o)
	if url == "" {
		return failf("--%s requires a channel URL (use --url or --read)", action)
	}
	msgID := strings.TrimSpace(rawID)
	if msgID == "" {
		return failf("--%s requires a message id", action)
	}
	if a.daemon != nil {
		if err := a.daemon.Pin(ctx, url, msgID, action); err != nil {
			return err
		}
	} else {
		channelID, err := pollChannelID(url)
		if err != nil {
			return err
		}
		if err := a.directDoc(func(s *browser.Session) error {
			if action == "pin" {
				return messaging.PinMessage(ctx, s.Page, channelID, msgID)
			}
			return messaging.UnpinMessage(ctx, s.Page, channelID, msgID)
		}); err != nil {
			return err
		}
	}
	if action == "pin" {
		fmt.Fprintf(a.out, "Pinned %s\n", msgID)
	} else {
		fmt.Fprintf(a.out, "Unpinned %s\n", msgID)
	}
	return nil
}

func (a *app) runPin(ctx context.Context) error {
	return a.runPinAction(ctx, "pin", a.opts.pin)
}

func (a *app) runUnpin(ctx context.Context) error {
	return a.runPinAction(ctx, "unpin", a.opts.unpin)
}

// --- guilds / channels / search / dm / threads -----------------------------

func printGuilds(w io.Writer, guilds []discord.Guild) {
	for _, g := range guilds {
		fmt.Fprintf(w, "%s  %s\n", g.ID, g.Name)
	}
}

func printChannels(w io.Writer, channels []discord.Channel) {
	for _, ch := range channels {
		fmt.Fprintf(w, "%s  %s  type=%d\n", ch.ID, ch.Name, ch.Type)
	}
}

func printThreads(w io.Writer, threads []discord.Thread) {
	for _, th := range threads {
		fmt.Fprintf(w, "%s  %s\n", th.ID, th.Name)
	}
}

func (a *app) runGuilds(ctx context.Context) error {
	if a.daemon != nil {
		guilds, err := a.daemon.ListGuilds(ctx)
		if err != nil {
			return err
		}
		printGuilds(a.out, guilds)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		guilds, err := messaging.ListGuildsPage(ctx, s.Page)
		if err != nil {
			return err
		}
		printGuilds(a.out, guilds)
		return nil
	})
}

func (a *app) runChannels(ctx context.Context) error {
	guildID := strings.TrimSpace(a.opts.channels)
	if guildID == "" {
		return failf("--channels requires GUILDID")
	}
	if a.daemon != nil {
		channels, err := a.daemon.ListChannels(ctx, guildID)
		if err != nil {
			return err
		}
		printChannels(a.out, channels)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		channels, err := messaging.ListChannelsPage(ctx, s.Page, guildID)
		if err != nil {
			return err
		}
		printChannels(a.out, channels)
		return nil
	})
}

func (a *app) runSearch(ctx context.Context) error {
	o := a.opts
	query := strings.TrimSpace(o.search)
	if query == "" {
		return failf("--search requires QUERY")
	}
	guildID := strings.TrimSpace(o.guild)
	if guildID == "" {
		return failf("--search requires --guild GUILDID")
	}
	limit := 0
	if o.limit >= 0 {
		limit = o.limit
	}
	if a.daemon != nil {
		total, msgs, err := a.daemon.Search(ctx, guildID, query, limit)
		if err != nil {
			return err
		}
		for _, msg := range msgs {
			fmt.Fprintf(a.out, "%s: %s\n", msg.Author, msg.Content)
		}
		fmt.Fprintf(a.errOut, "\n%d result(s) (total %d)\n", len(msgs), total)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		total, msgs, err := messaging.SearchMessagesPage(ctx, s.Page, guildID, query, limit)
		if err != nil {
			return err
		}
		for i := range msgs {
			msg := &msgs[i]
			fmt.Fprintf(a.out, "%s: %s\n", msg.Author, msg.Content)
		}
		fmt.Fprintf(a.errOut, "\n%d result(s) (total %d)\n", len(msgs), total)
		return nil
	})
}

func (a *app) runDM(ctx context.Context) error {
	o := a.opts
	userID := strings.TrimSpace(o.dm)
	if userID == "" {
		return failf("--dm requires USERID")
	}
	if o.text == "" {
		return failf("--dm requires --text")
	}
	printSentDM := func(msg *daemonMessage) {
		fmt.Fprintf(a.out, "Sent DM %s as %s: %s\n", msg.ID, msg.Author, pyRepr(msg.Content))
	}
	if a.daemon != nil {
		msg, err := a.daemon.SendDM(ctx, userID, o.text)
		if err != nil {
			return err
		}
		if msg == nil {
			return failf("Could not place the text in the composer; nothing was sent.")
		}
		printSentDM(msg)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		msg, err := messaging.SendDM(ctx, s.Page, userID, o.text, messaging.SendMessageOptions{})
		if err != nil {
			return err
		}
		if msg == nil {
			return failf("Could not place the text in the composer; nothing was sent.")
		}
		fmt.Fprintf(a.out, "Sent DM %s as %s: %s\n", msg.ID, msg.Author, pyRepr(msg.Content))
		return nil
	})
}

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

func (a *app) runThreadCreate(ctx context.Context) error {
	o := a.opts
	name := strings.TrimSpace(o.threadCreate)
	if name == "" {
		return failf("--thread-create requires NAME")
	}
	url := firstNonEmpty(o.url)
	if url == "" {
		return failf("--thread-create requires --url CHANNEL")
	}
	if a.daemon != nil {
		thread, channelID, err := a.daemon.CreateThread(ctx, url, name, 0)
		if err != nil {
			return err
		}
		if thread == nil {
			return failf("thread was not created")
		}
		fmt.Fprintf(a.out, "Created thread %s in %s: %s\n", thread.ID, channelID, thread.Name)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		thread, channelID, err := messaging.CreateThreadIn(ctx, s.Page, url, name)
		if err != nil {
			return err
		}
		if thread == nil {
			return failf("thread was not created")
		}
		fmt.Fprintf(a.out, "Created thread %s in %s: %s\n", thread.ID, channelID, thread.Name)
		return nil
	})
}

func (a *app) runThreads(ctx context.Context) error {
	o := a.opts
	url := firstNonEmpty(o.url)
	if url == "" {
		return failf("--threads requires --url CHANNEL")
	}
	if a.daemon != nil {
		threads, err := a.daemon.ListThreads(ctx, url)
		if err != nil {
			return err
		}
		printThreads(a.out, threads)
		fmt.Fprintf(a.errOut, "\n%d thread(s)\n", len(threads))
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		channelID, err := pollChannelID(url)
		if err != nil {
			return err
		}
		client := &discord.Client{Token: browser.LocalToken(s.Page)}
		threads, err := client.ListActiveThreads(ctx, channelID)
		if err != nil {
			return err
		}
		printThreads(a.out, threads)
		fmt.Fprintf(a.errOut, "\n%d thread(s)\n", len(threads))
		return nil
	})
}

func (a *app) runThreadJoin(ctx context.Context) error {
	threadID := strings.TrimSpace(a.opts.threadJoin)
	if threadID == "" {
		return failf("--thread-join requires ID")
	}
	if a.daemon != nil {
		if err := a.daemon.JoinThread(ctx, threadID); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Joined thread %s\n", threadID)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		client := &discord.Client{Token: browser.LocalToken(s.Page)}
		if err := client.JoinThread(ctx, threadID); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Joined thread %s\n", threadID)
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
