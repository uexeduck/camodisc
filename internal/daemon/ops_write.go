package daemon

import (
	"context"
	"errors"
	"fmt"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/messaging"
	"github.com/uexeduck/camodisc/internal/slash"
	"strings"

	"github.com/mxschmitt/playwright-go"
)

func (o *liveOps) Send(ctx context.Context, channelURL, text string) (*discord.Message, error) {
	msg, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (*discord.Message, error) {
		return messaging.SendMessage(ctx, page, channelURL, text, messaging.SendMessageOptions{})
	})
	if err != nil {
		o.record("send", channelURL, "", err)
		return nil, err
	}
	if msg == nil {
		err := errors.New("message was not placed in the composer; nothing was sent")
		o.record("send", channelURL, "", err)
		return nil, err
	}
	o.record("send", channelURL, msg.ID, nil)
	return msg, nil
}
func (o *liveOps) Typing(ctx context.Context, channelURL string) (bool, error) {
	ok, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (bool, error) {
		return messaging.SendTyping(ctx, page, channelURL)
	})
	if err != nil {
		o.record("typing", channelURL, "", err)
		return ok, err
	}
	if !ok {
		o.record("typing", channelURL, "", errors.New("typing indicator was not shown"))
		return ok, nil
	}
	o.record("typing", channelURL, "", nil)
	return ok, nil
}
func (o *liveOps) Delete(ctx context.Context, channelURL string, ids []string) (int, error) {
	target := strings.Join(ids, ",")
	if o.domMode {
		deleted, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (int, error) {
			n := 0
			for _, id := range ids {
				if delErr := messaging.DeleteMessageDOM(ctx, page, channelURL, id); delErr != nil {
					return n, fmt.Errorf("delete %s: %w", id, delErr)
				}
				n++
			}
			return n, nil
		})
		if err != nil {
			o.record("delete", channelURL, target, err)
			return deleted, err
		}
		o.record("delete", channelURL, target, nil)
		return deleted, nil
	}
	result, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (messaging.DeleteMessagesResult, error) {
		return messaging.DeleteMessages(ctx, page, channelURL, ids, messaging.DeleteMessagesOptions{})
	})
	if err != nil {
		o.record("delete", channelURL, target, err)
		return len(result.Deleted), err
	}
	o.record("delete", channelURL, target, nil)
	return len(result.Deleted), nil
}
func (o *liveOps) React(ctx context.Context, channelURL, messageID, emoji string) (bool, error) {
	ok, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (bool, error) {
		if o.domMode {
			if reactErr := messaging.ReactDOM(ctx, page, channelURL, messageID, emoji); reactErr != nil {
				return false, reactErr
			}
			return true, nil
		}
		return messaging.React(ctx, page, channelURL, messageID, emoji)
	})
	if err != nil {
		o.record("react", channelURL, messageID, err)
		return ok, err
	}
	if !ok {
		o.record("react", channelURL, messageID, errors.New("reaction was not accepted"))
		return ok, nil
	}
	o.record("react", channelURL, messageID, nil)
	return ok, nil
}
func (o *liveOps) Unreact(ctx context.Context, channelURL, messageID, emoji string) error {
	if o.domMode {
		err := withPooledPageErr(ctx, o, channelURL, func(page playwright.Page) error {
			return messaging.UnreactDOM(ctx, page, channelURL, messageID, emoji)
		})
		o.record("unreact", channelURL, messageID, err)
		return err
	}
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		o.record("unreact", channelURL, messageID, err)
		return err
	}
	err = withPooledPageErr(ctx, o, channelURL, func(page playwright.Page) error {
		return messaging.Unreact(ctx, page, channelID, messageID, emoji)
	})
	o.record("unreact", channelURL, messageID, err)
	return err
}
func (o *liveOps) Edit(ctx context.Context, channelURL, messageID, text string) (*discord.Message, error) {
	msg, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (*discord.Message, error) {
		if o.domMode {
			return messaging.EditMessageDOM(ctx, page, channelURL, messageID, text, messaging.SendMessageOptions{})
		}
		return messaging.EditMessage(ctx, page, channelURL, messageID, text, messaging.EditMessageOptions{})
	})
	if err != nil {
		o.record("edit", channelURL, messageID, err)
		return nil, err
	}
	if msg == nil {
		err := errors.New("edit was not accepted")
		o.record("edit", channelURL, messageID, err)
		return nil, err
	}
	editedID := msg.ID
	if editedID == "" {
		editedID = messageID
	}
	o.record("edit", channelURL, editedID, nil)
	return msg, nil
}
func (o *liveOps) Reply(ctx context.Context, channelURL, messageID, text string) (*discord.Message, error) {
	msg, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (*discord.Message, error) {
		if o.domMode {
			return messaging.ReplyDOM(ctx, page, channelURL, messageID, text, messaging.SendMessageOptions{})
		}
		return messaging.ReplyTo(ctx, page, channelURL, messageID, text)
	})
	if err != nil {
		o.record("reply", channelURL, messageID, err)
		return nil, err
	}
	if msg == nil {
		err := errors.New("reply was not accepted")
		o.record("reply", channelURL, messageID, err)
		return nil, err
	}
	o.record("reply", channelURL, msg.ID, nil)
	return msg, nil
}
func (o *liveOps) SendDM(ctx context.Context, userID, text string) (*discord.Message, error) {
	// Resolve the DM channel before pooling so the pool key is the real DM
	// channel and newPageEntry navigates straight to a channel page with a
	// composer. Pooling on /channels/@me parked the page on the friends home,
	// which has neither composer nor message list, so opening it timed out
	// before SendDM ever ran.
	dmURL := "https://discord.com/channels/@me"
	dmID, err := messaging.ResolveDMChannel(ctx, o.client(), userID)
	if err != nil {
		o.record("dm", dmURL, "", err)
		return nil, err
	}
	dmURL = messaging.DMChannelURL(dmID)
	msg, err := withPooledPage(ctx, o, dmURL, func(page playwright.Page) (*discord.Message, error) {
		return messaging.SendDMToChannel(ctx, page, dmID, text, messaging.SendMessageOptions{})
	})
	if err != nil {
		o.record("dm", dmURL, "", err)
		return nil, err
	}
	if msg == nil {
		err := errors.New("message was not placed in the composer; nothing was sent")
		o.record("dm", dmURL, "", err)
		return nil, err
	}
	o.record("dm", dmURL, msg.ID, nil)
	return msg, nil
}
func (o *liveOps) Attach(ctx context.Context, channelURL string, paths []string) (*discord.Message, error) {
	msg, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (*discord.Message, error) {
		return messaging.AttachFilesDetailed(ctx, page, channelURL, paths, messaging.AttachOptions{})
	})
	if err != nil {
		o.record("attach", channelURL, "", err)
		return nil, err
	}
	if msg == nil {
		o.record("attach", channelURL, "", errors.New("upload was not confirmed in the channel"))
		return nil, nil
	}
	o.record("attach", channelURL, msg.ID, nil)
	return msg, nil
}

// withPooledPageErr is withPooledPage for operations that return only error.
func withPooledPageErr(ctx context.Context, o *liveOps, channelURL string, fn func(playwright.Page) error) error {
	entry, err := o.pool.acquire(ctx, channelURL)
	if err != nil {
		return err
	}
	defer o.pool.release(entry)
	return fn(entry.page)
}
func (o *liveOps) Slash(ctx context.Context, channelURL, command string, args []string) (*slash.Reply, error) {
	reply, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (*slash.Reply, error) {
		return slash.SendSlash(page, channelURL, command, args, slash.SendSlashOptions{})
	})
	if err != nil {
		o.record("slash", channelURL, "", err)
		return nil, err
	}
	if reply == nil {
		err := errors.New("command was not sent or no reply received")
		o.record("slash", channelURL, "", err)
		return nil, err
	}
	o.record("slash", channelURL, reply.ID, nil)
	return reply, nil
}
