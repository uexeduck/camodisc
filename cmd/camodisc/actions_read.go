package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/uexeduck/camodisc/internal/browser"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/export"
	"github.com/uexeduck/camodisc/internal/messaging"
	"github.com/uexeduck/camodisc/internal/reading"
	"github.com/uexeduck/camodisc/internal/watcher"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mxschmitt/playwright-go"
)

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
		fmt.Fprintf(a.errOut, "Watching %s via %s, every %ss. Ctrl+C to stop.\n", o.watch, where, floatString(o.interval))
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
				fmt.Fprintf(a.out, "edit          %s: %s -> %s\n", author, reprString(before.Content), reprString(after.Content))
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
		fmt.Fprintf(a.errOut, "Watching %s via %s, every %ss. Ctrl+C to stop.\n", o.watch, where, floatString(o.interval))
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
				fmt.Fprintf(a.out, "edit          %s: %s -> %s\n", after.Author, reprString(before.Content), reprString(after.Content))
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
