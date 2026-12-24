package daemon

import (
	"context"
	"errors"
	"fmt"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/messaging"
	"github.com/uexeduck/camodisc/internal/utils"
	"strings"

	"github.com/mxschmitt/playwright-go"
)

// channelIDForURL resolves a channel URL or id for messaging poll/pin calls,
// which take a channel snowflake rather than a URL.
func channelIDForURL(channelURL string) (string, error) {
	channelID, ok := utils.ChannelIDOf(channelURL)
	if !ok || channelID == "" {
		return "", fmt.Errorf("not a channel id or URL: %v", channelURL)
	}
	return channelID, nil
}
func (o *liveOps) CreatePoll(ctx context.Context, channelURL string, spec messaging.PollSpec) (*discord.Message, error) {
	if o.domMode && strings.TrimSpace(spec.Content) != "" {
		err := errors.New("poll caption/content is not supported in dom-mode; omit content or disable dom-mode")
		o.record("poll_create", channelURL, "", err)
		return nil, err
	}
	msg, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (*discord.Message, error) {
		if o.domMode {
			return messaging.CreatePollUI(ctx, page, channelURL, spec, messaging.PollOptions{})
		}
		return messaging.CreatePoll(ctx, page, channelURL, spec, messaging.PollOptions{})
	})
	if err != nil {
		o.record("poll_create", channelURL, "", err)
		return nil, err
	}
	if msg == nil {
		err := errors.New("poll was not created")
		o.record("poll_create", channelURL, "", err)
		return nil, err
	}
	o.record("poll_create", channelURL, msg.ID, nil)
	return msg, nil
}
func (o *liveOps) VotePoll(ctx context.Context, channelURL, messageID string, answerIDs []int) error {
	if o.domMode {
		err := withPooledPageErr(ctx, o, channelURL, func(page playwright.Page) error {
			return messaging.VotePollDOM(ctx, page, channelURL, messageID, answerIDs)
		})
		o.record("poll_vote", channelURL, messageID, err)
		return err
	}
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		o.record("poll_vote", channelURL, messageID, err)
		return err
	}
	err = withPooledPageErr(ctx, o, channelURL, func(page playwright.Page) error {
		return messaging.VotePoll(ctx, page, channelID, messageID, answerIDs)
	})
	o.record("poll_vote", channelURL, messageID, err)
	return err
}
func (o *liveOps) PollResults(ctx context.Context, channelURL, messageID string) (*discord.Poll, error) {
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		return nil, err
	}
	return withPooledPage(ctx, o, channelURL, func(page playwright.Page) (*discord.Poll, error) {
		return messaging.PollResults(ctx, page, channelID, messageID)
	})
}
func (o *liveOps) PollVoters(ctx context.Context, channelURL, messageID string, answerID int) ([]messaging.PollVoter, error) {
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		return nil, err
	}
	return withPooledPage(ctx, o, channelURL, func(page playwright.Page) ([]messaging.PollVoter, error) {
		return messaging.PollVoters(ctx, page, channelID, messageID, answerID)
	})
}
func (o *liveOps) Pin(ctx context.Context, channelURL, messageID string) error {
	if o.domMode {
		err := withPooledPageErr(ctx, o, channelURL, func(page playwright.Page) error {
			return messaging.PinMessageDOM(ctx, page, channelURL, messageID)
		})
		o.record("pin", channelURL, messageID, err)
		return err
	}
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		o.record("pin", channelURL, messageID, err)
		return err
	}
	err = withPooledPageErr(ctx, o, channelURL, func(page playwright.Page) error {
		return messaging.PinMessage(ctx, page, channelID, messageID)
	})
	o.record("pin", channelURL, messageID, err)
	return err
}
func (o *liveOps) Unpin(ctx context.Context, channelURL, messageID string) error {
	if o.domMode {
		err := withPooledPageErr(ctx, o, channelURL, func(page playwright.Page) error {
			return messaging.UnpinMessageDOM(ctx, page, channelURL, messageID)
		})
		o.record("unpin", channelURL, messageID, err)
		return err
	}
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		o.record("unpin", channelURL, messageID, err)
		return err
	}
	err = withPooledPageErr(ctx, o, channelURL, func(page playwright.Page) error {
		return messaging.UnpinMessage(ctx, page, channelID, messageID)
	})
	o.record("unpin", channelURL, messageID, err)
	return err
}
func (o *liveOps) ListPins(ctx context.Context, channelURL string) ([]discord.Message, error) {
	channelID, err := channelIDForURL(channelURL)
	if err != nil {
		return nil, err
	}
	return withPooledPage(ctx, o, channelURL, func(page playwright.Page) ([]discord.Message, error) {
		return messaging.ListPins(ctx, page, channelID)
	})
}

// CreateGroupDM creates a group DM with recipientIDs through the Add to DM UI
// flow. Like SendDM, it resolves the first recipient's real DM channel before
// pooling so the page opens directly on a DM with a composer and the Add to
// DM control in the header.
func (o *liveOps) CreateGroupDM(ctx context.Context, recipientIDs []string) (string, error) {
	dmURL := "https://discord.com/channels/@me"
	if len(recipientIDs) < 2 {
		err := errors.New("at least 2 recipients are required for a group DM")
		o.record("group_dm_create", dmURL, "", err)
		return "", err
	}
	dmID, err := messaging.ResolveDMChannel(ctx, o.client(), recipientIDs[0])
	if err != nil {
		o.record("group_dm_create", dmURL, "", err)
		return "", err
	}
	dmURL = messaging.DMChannelURL(dmID)
	groupID, err := withPooledPage(ctx, o, dmURL, func(page playwright.Page) (string, error) {
		return messaging.CreateGroupDM(ctx, page, recipientIDs)
	})
	if err != nil {
		o.record("group_dm_create", dmURL, "", err)
		return "", err
	}
	o.record("group_dm_create", dmURL, groupID, nil)
	return groupID, nil
}

// SendSticker sends one to three stickers to channelURL through a pooled
// channel page and records the result in the audit ledger.
func (o *liveOps) SendSticker(ctx context.Context, channelURL string, stickerIDs []string) (*discord.Message, error) {
	msg, err := withPooledPage(ctx, o, channelURL, func(page playwright.Page) (*discord.Message, error) {
		return messaging.SendSticker(ctx, page, channelURL, stickerIDs)
	})
	if err != nil {
		o.record("sticker", channelURL, "", err)
		return nil, err
	}
	if msg == nil {
		err := errors.New("sticker send returned no message")
		o.record("sticker", channelURL, "", err)
		return nil, err
	}
	o.record("sticker", channelURL, msg.ID, nil)
	return msg, nil
}

// SetPresence changes the account presence on the session page, not a pooled
// channel page, serialized with the other session-page readers.
func (o *liveOps) SetPresence(ctx context.Context, status string) error {
	o.sessionPageMu.Lock()
	defer o.sessionPageMu.Unlock()
	if o.closed || o.session == nil || o.session.Page == nil {
		err := errors.New("browser session is not available")
		o.record("presence", "", "", err)
		return err
	}
	err := messaging.SetPresence(ctx, o.session.Page, status)
	o.record("presence", "", "", err)
	return err
}
