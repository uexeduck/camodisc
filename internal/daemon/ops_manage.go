package daemon

import (
	"context"
	"errors"
	"fmt"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/messaging"

	"github.com/mxschmitt/playwright-go"
)

func (o *liveOps) ListGuilds(ctx context.Context) ([]discord.Guild, error) {
	guilds, err := o.client().ListGuilds(ctx)
	if err != nil {
		return nil, err
	}
	if guilds == nil {
		guilds = []discord.Guild{}
	}
	return guilds, nil
}
func (o *liveOps) ListChannels(ctx context.Context, guildID string) ([]discord.Channel, error) {
	channels, err := o.client().ListChannels(ctx, guildID)
	if err != nil {
		return nil, err
	}
	if channels == nil {
		channels = []discord.Channel{}
	}
	return channels, nil
}
func (o *liveOps) SearchMessages(ctx context.Context, guildID, query string, limit int) (int, []discord.Message, error) {
	total, msgs, err := o.client().SearchMessages(ctx, guildID, query, limit)
	if err != nil {
		return 0, nil, err
	}
	if msgs == nil {
		msgs = []discord.Message{}
	}
	return total, msgs, nil
}
func (o *liveOps) CreateThread(ctx context.Context, channelURL, name string, autoArchiveMinutes int) (*discord.Thread, string, error) {
	var (
		thread    *discord.Thread
		channelID string
		err       error
	)
	if autoArchiveMinutes <= 0 || autoArchiveMinutes == 60 {
		entry, acquireErr := o.pool.acquire(ctx, channelURL)
		if acquireErr != nil {
			err = acquireErr
		} else {
			thread, channelID, err = messaging.CreateThreadIn(ctx, entry.page, channelURL, name)
			o.pool.release(entry)
		}
	} else {
		channelID, err = channelIDForURL(channelURL)
		if err == nil {
			client := o.client()
			thread, err = client.CreateThread(ctx, channelID, name, autoArchiveMinutes)
			if err == nil {
				if joinErr := client.JoinThread(ctx, thread.ID); joinErr != nil {
					err = fmt.Errorf("join thread %s failed: %w", thread.ID, joinErr)
				}
			}
		}
	}
	if err != nil {
		id := ""
		if thread != nil {
			id = thread.ID
		}
		o.record("thread_create", channelURL, id, err)
		return thread, channelID, err
	}
	if thread == nil {
		err = errors.New("thread was not created")
		o.record("thread_create", channelURL, "", err)
		return nil, channelID, err
	}
	o.record("thread_create", channelURL, thread.ID, nil)
	return thread, channelID, nil
}

// CreateThreadFrom creates a thread named name from messageID in channelURL
// and returns the new thread id. In dom-mode it uses the message's UI action;
// otherwise it falls back to CreateThreadIn (REST channel thread creation,
// where messageID is not used).
func (o *liveOps) CreateThreadFrom(ctx context.Context, channelURL, messageID, name string) (string, error) {
	var (
		threadID string
		err      error
	)
	if o.domMode {
		threadID, err = withPooledPage(ctx, o, channelURL, func(page playwright.Page) (string, error) {
			return messaging.CreateThreadUI(ctx, page, channelURL, messageID, name)
		})
	} else {
		threadID, err = withPooledPage(ctx, o, channelURL, func(page playwright.Page) (string, error) {
			thread, _, createErr := messaging.CreateThreadIn(ctx, page, channelURL, name)
			if createErr != nil {
				return "", createErr
			}
			if thread == nil || thread.ID == "" {
				return "", errors.New("thread was not created")
			}
			return thread.ID, nil
		})
	}
	if err != nil {
		o.record("thread_from_create", channelURL, messageID, err)
		return "", err
	}
	if threadID == "" {
		err = errors.New("thread was not created")
		o.record("thread_from_create", channelURL, messageID, err)
		return "", err
	}
	o.record("thread_from_create", channelURL, threadID, nil)
	return threadID, nil
}
func (o *liveOps) ListThreads(ctx context.Context, channelURL string) ([]discord.Thread, error) {
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		return nil, err
	}
	threads, err := o.client().ListActiveThreads(ctx, channelID)
	if err != nil {
		return nil, err
	}
	if threads == nil {
		threads = []discord.Thread{}
	}
	return threads, nil
}
func (o *liveOps) JoinThread(ctx context.Context, threadID string) error {
	err := o.client().JoinThread(ctx, threadID)
	o.record("thread_join", threadID, "", err)
	return err
}
