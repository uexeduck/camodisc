package daemon

import (
	"context"
	"errors"
	"fmt"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/export"
	"github.com/uexeduck/camodisc/internal/reading"
	"github.com/uexeduck/camodisc/internal/utils"
	"github.com/uexeduck/camodisc/internal/watcher"
	"sort"
	"strconv"
	"time"

	"github.com/mxschmitt/playwright-go"
)

func (o *liveOps) WhoAmI(ctx context.Context) (discord.CurrentUser, error) {
	user, ok := o.client().WhoAmI(ctx)
	if !ok {
		return discord.CurrentUser{}, errors.New("could not read the current user from Discord")
	}
	return user, nil
}
func (o *liveOps) Read(ctx context.Context, channelURL string, limit *int, api bool) ([]discord.Message, error) {
	if api {
		channelID, ok := utils.ChannelIDOf(channelURL)
		if !ok || channelID == "" {
			return nil, fmt.Errorf("not a channel URL or id: %s", channelURL)
		}
		n := 50
		if limit != nil && *limit > 0 {
			n = *limit
		} else if limit != nil && *limit == 0 {
			return []discord.Message{}, nil
		}
		raw, err := o.client().APIMessages(ctx, channelID, n)
		if err != nil {
			return nil, err
		}
		msgs := make([]discord.Message, 0, len(raw))
		for i := range raw {
			msgs = append(msgs, discord.FlattenAPIMessage(raw[i]))
		}
		sort.SliceStable(msgs, func(i, j int) bool {
			return snowflake(msgs[i].ID) < snowflake(msgs[j].ID)
		})
		return msgs, nil
	}
	return withPooledPage(ctx, o, channelURL, func(page playwright.Page) ([]discord.Message, error) {
		noComposer := false
		if err := reading.GotoChannel(page, channelURL, reading.GotoChannelOptions{RequireComposer: &noComposer}); err != nil {
			return nil, err
		}
		return reading.ReadMessages(page, limit)
	})
}
func snowflake(id string) int64 {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return 0
	}
	return n
}
func (o *liveOps) Latest(ctx context.Context, channelURL string) (*discord.Message, error) {
	return withPooledPage(ctx, o, channelURL, func(page playwright.Page) (*discord.Message, error) {
		return reading.ReadLatest(page, channelURL)
	})
}

// exportSource adapts the page-backed readers to export.Source.
type exportSource struct {
	ctx  context.Context
	ops  *liveOps
	page playwright.Page
}

var _ export.Source = (*exportSource)(nil)

func (s *exportSource) ReadHistory(url *string, limit *int) ([]discord.Message, error) {
	return reading.ReadHistory(s.page, url, limit)
}
func (s *exportSource) APIHistory(channelOrURL string, limit int) ([]discord.Message, error) {
	return s.ops.client().APIHistory(s.ctx, channelOrURL, limit, 0, -1)
}
func (s *exportSource) ChannelTitle() string {
	return reading.ChannelTitle(s.page)
}

// Export reads the channel through exportSource and renders it with
// internal/export's formatters. ExportChannel itself is not called because it
// writes to a file and does not return the Meta object the /export response
// must carry; the same Source interface and ExportMeta/MessagesTo* functions
// are used instead.
func (o *liveOps) Export(ctx context.Context, channelURL, format string, limit *int, source string) (string, export.Meta, error) {
	entry, err := o.pool.acquire(ctx, channelURL)
	if err != nil {
		return "", export.Meta{}, err
	}
	defer o.pool.release(entry)

	src := &exportSource{ctx: ctx, ops: o, page: entry.page}
	var msgs []discord.Message
	if source == "api" {
		if limit != nil && *limit <= 0 {
			msgs = []discord.Message{}
		} else {
			n := 1000
			if limit != nil {
				n = *limit
			}
			msgs, err = src.APIHistory(channelURL, n)
			if err != nil {
				return "", export.Meta{}, err
			}
		}
	} else {
		msgs, err = src.ReadHistory(&channelURL, limit)
		if err != nil {
			return "", export.Meta{}, err
		}
	}
	if msgs == nil {
		msgs = []discord.Message{}
	}
	title := src.ChannelTitle()
	if title == "" {
		title = channelURL
	}
	meta := export.ExportMeta(msgs, &title, &channelURL)
	var content string
	if format == "md" {
		content = export.MessagesToMarkdown(msgs, &meta)
	} else {
		content, err = export.MessagesToJSON(msgs, meta)
		if err != nil {
			return "", export.Meta{}, err
		}
	}
	return content, meta, nil
}

// Watch streams watcher events for one channel. It holds that channel's page
// lock for the whole stream duration; other channels keep working concurrently.
func (o *liveOps) Watch(ctx context.Context, channelURL, source string, interval time.Duration, emit func(WatchEvent)) error {
	entry, err := o.pool.acquire(ctx, channelURL)
	if err != nil {
		return err
	}
	defer o.pool.release(entry)

	opts := watcher.Options{
		URL:      channelURL,
		Source:   source,
		Interval: interval,
		OnMessage: func(msg discord.Message) {
			emit(WatchEvent{Type: "message", Message: msg})
		},
		OnEdit: func(before, after discord.Message) {
			b := before
			emit(WatchEvent{Type: "edit", Message: after, Before: &b})
		},
		OnError: func(err error) {
			emit(WatchEvent{Type: "error", Message: err.Error()})
		},
	}
	if source == "api" {
		opts.Client = o.client()
	}
	_, err = watcher.WatchChannel(ctx, entry.page, opts)
	return err
}
