package messaging

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/discord"
)

// CreateGuildChannel creates a channel in guildID using the page token.
func CreateGuildChannel(
	ctx context.Context,
	page playwright.Page,
	guildID string,
	spec discord.ChannelSpec,
) (*discord.Channel, error) {
	guildID, err := validateSnowflake(guildID, "guildID")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(spec.Name) == "" {
		return nil, errors.New("channel name is required")
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return nil, err
	}
	ch, err := client.CreateChannel(ctx, guildID, spec)
	if err != nil {
		return nil, fmt.Errorf("create channel failed: %w", err)
	}
	return ch, nil
}

// CreateChannelIn is an alias for CreateGuildChannel.
func CreateChannelIn(
	ctx context.Context,
	page playwright.Page,
	guildID string,
	spec discord.ChannelSpec,
) (*discord.Channel, error) {
	return CreateGuildChannel(ctx, page, guildID, spec)
}

// EditChannelByURL edits the channel referenced by channelURLOrID.
func EditChannelByURL(
	ctx context.Context,
	page playwright.Page,
	channelURLOrID any,
	spec discord.ChannelEdit,
) (*discord.Channel, error) {
	channelID, err := resolveChannelID(channelURLOrID)
	if err != nil {
		return nil, err
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return nil, err
	}
	ch, err := client.EditChannel(ctx, channelID, spec)
	if err != nil {
		return nil, fmt.Errorf("edit channel failed: %w", err)
	}
	return ch, nil
}

// DeleteChannelByURL deletes the channel referenced by channelURLOrID.
func DeleteChannelByURL(
	ctx context.Context,
	page playwright.Page,
	channelURLOrID any,
) error {
	channelID, err := resolveChannelID(channelURLOrID)
	if err != nil {
		return err
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return err
	}
	if err := client.DeleteChannel(ctx, channelID); err != nil {
		return fmt.Errorf("delete channel failed: %w", err)
	}
	return nil
}

// CreateInviteFor creates an invite on the channel referenced by
// channelURLOrID.
func CreateInviteFor(
	ctx context.Context,
	page playwright.Page,
	channelURLOrID any,
	spec discord.InviteSpec,
) (*discord.Invite, error) {
	channelID, err := resolveChannelID(channelURLOrID)
	if err != nil {
		return nil, err
	}
	if spec.MaxUses < 0 {
		return nil, fmt.Errorf("max uses must be non-negative, got %d", spec.MaxUses)
	}
	if spec.MaxAgeSeconds < 0 {
		return nil, fmt.Errorf("max age seconds must be non-negative, got %d", spec.MaxAgeSeconds)
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return nil, err
	}
	inv, err := client.CreateInvite(ctx, channelID, spec)
	if err != nil {
		return nil, fmt.Errorf("create invite failed: %w", err)
	}
	return inv, nil
}

// ListGuildInvites lists the invites of guildID using the page token.
func ListGuildInvites(
	ctx context.Context,
	page playwright.Page,
	guildID string,
) ([]discord.Invite, error) {
	guildID, err := validateSnowflake(guildID, "guildID")
	if err != nil {
		return nil, err
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return nil, err
	}
	invites, err := client.ListInvites(ctx, guildID)
	if err != nil {
		return nil, fmt.Errorf("list invites failed: %w", err)
	}
	return invites, nil
}

// RevokeInviteByCode deletes an invite code using the page token.
func RevokeInviteByCode(ctx context.Context, page playwright.Page, code string) error {
	code = strings.TrimSpace(code)
	if code == "" {
		return errors.New("invite code is required")
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return err
	}
	if err := client.RevokeInvite(ctx, code); err != nil {
		return fmt.Errorf("revoke invite failed: %w", err)
	}
	return nil
}

// ListChannelWebhooks lists the webhooks of the channel referenced by
// channelURLOrID.
func ListChannelWebhooks(
	ctx context.Context,
	page playwright.Page,
	channelURLOrID any,
) ([]discord.Webhook, error) {
	channelID, err := resolveChannelID(channelURLOrID)
	if err != nil {
		return nil, err
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return nil, err
	}
	hooks, err := client.ListWebhooks(ctx, channelID)
	if err != nil {
		return nil, fmt.Errorf("list webhooks failed: %w", err)
	}
	return hooks, nil
}

// CreateChannelWebhook creates a webhook on the channel referenced by
// channelURLOrID.
func CreateChannelWebhook(
	ctx context.Context,
	page playwright.Page,
	channelURLOrID any,
	name, avatarDataURI string,
) (*discord.Webhook, error) {
	channelID, err := resolveChannelID(channelURLOrID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(name) == "" {
		return nil, errors.New("webhook name is required")
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return nil, err
	}
	hook, err := client.CreateWebhook(ctx, channelID, name, avatarDataURI)
	if err != nil {
		return nil, fmt.Errorf("create webhook failed: %w", err)
	}
	return hook, nil
}

// DeleteWebhookByID deletes webhookID using the page token.
func DeleteWebhookByID(ctx context.Context, page playwright.Page, webhookID string) error {
	webhookID, err := validateSnowflake(webhookID, "webhookID")
	if err != nil {
		return err
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return err
	}
	if err := client.DeleteWebhook(ctx, webhookID); err != nil {
		return fmt.Errorf("delete webhook failed: %w", err)
	}
	return nil
}

// GuildAuditLog fetches guildID's audit log using the page token.
func GuildAuditLog(
	ctx context.Context,
	page playwright.Page,
	guildID string,
	limit int,
	before string,
) ([]discord.AuditLogEntry, int, error) {
	guildID, err := validateSnowflake(guildID, "guildID")
	if err != nil {
		return nil, 0, err
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return nil, 0, err
	}
	entries, total, err := client.ListAuditLog(ctx, guildID, limit, before)
	if err != nil {
		return nil, 0, fmt.Errorf("audit log failed: %w", err)
	}
	return entries, total, nil
}

// SetThreadArchived sets archived/locked state for the thread referenced by
// threadURLOrID.
func SetThreadArchived(
	ctx context.Context,
	page playwright.Page,
	threadURLOrID any,
	archived, locked bool,
) error {
	threadID, err := resolveChannelID(threadURLOrID)
	if err != nil {
		return err
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return err
	}
	if err := client.ArchiveThread(ctx, threadID, archived, locked); err != nil {
		return fmt.Errorf("set thread archived failed: %w", err)
	}
	return nil
}

// AddThreadMemberTo adds userID to the thread referenced by threadURLOrID.
func AddThreadMemberTo(
	ctx context.Context,
	page playwright.Page,
	threadURLOrID any,
	userID string,
) error {
	threadID, err := resolveChannelID(threadURLOrID)
	if err != nil {
		return err
	}
	userID, err = validateSnowflake(userID, "userID")
	if err != nil {
		return err
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return err
	}
	if err := client.AddThreadMember(ctx, threadID, userID); err != nil {
		return fmt.Errorf("add thread member failed: %w", err)
	}
	return nil
}

// RemoveThreadMemberFrom removes userID from the thread referenced by
// threadURLOrID.
func RemoveThreadMemberFrom(
	ctx context.Context,
	page playwright.Page,
	threadURLOrID any,
	userID string,
) error {
	threadID, err := resolveChannelID(threadURLOrID)
	if err != nil {
		return err
	}
	userID, err = validateSnowflake(userID, "userID")
	if err != nil {
		return err
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return err
	}
	if err := client.RemoveThreadMember(ctx, threadID, userID); err != nil {
		return fmt.Errorf("remove thread member failed: %w", err)
	}
	return nil
}

// CreateGroupDMWith creates a group DM with recipientIDs using the page token.
func CreateGroupDMWith(
	ctx context.Context,
	page playwright.Page,
	recipientIDs []string,
) (*discord.GroupDM, error) {
	if len(recipientIDs) == 0 {
		return nil, errors.New("at least one recipient id is required")
	}
	clean := make([]string, 0, len(recipientIDs))
	seen := make(map[string]struct{}, len(recipientIDs))
	for _, id := range recipientIDs {
		v, err := validateSnowflake(id, "recipientID")
		if err != nil {
			return nil, err
		}
		if _, dup := seen[v]; dup {
			return nil, fmt.Errorf("duplicate recipient id %s", v)
		}
		seen[v] = struct{}{}
		clean = append(clean, v)
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return nil, err
	}
	dm, err := client.CreateGroupDM(ctx, clean)
	if err != nil {
		return nil, fmt.Errorf("create group DM failed: %w", err)
	}
	return dm, nil
}

// RemoveVote removes the logged-in user's vote from the poll message.
func RemoveVote(
	ctx context.Context,
	page playwright.Page,
	channelID, messageID string,
) error {
	channelID, err := validateSnowflake(channelID, "channelID")
	if err != nil {
		return err
	}
	msgID, err := validateSnowflake(messageID, "messageID")
	if err != nil {
		return err
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return err
	}
	if err := client.RemoveVotePoll(ctx, channelID, msgID); err != nil {
		return fmt.Errorf("remove poll vote failed: %w", err)
	}
	return nil
}

// ListReactors lists the users who reacted with emoji on the message.
func ListReactors(
	ctx context.Context,
	page playwright.Page,
	channelID, messageID, emoji string,
) ([]discord.UserSummary, error) {
	channelID, err := validateSnowflake(channelID, "channelID")
	if err != nil {
		return nil, err
	}
	msgID, err := validateSnowflake(messageID, "messageID")
	if err != nil {
		return nil, err
	}
	emoji = strings.TrimSpace(emoji)
	if emoji == "" {
		return nil, errors.New("emoji is required (non-empty)")
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return nil, err
	}
	users, err := client.ListReactions(ctx, channelID, msgID, emoji, 100)
	if err != nil {
		return nil, fmt.Errorf("list reactors failed: %w", err)
	}
	return users, nil
}
