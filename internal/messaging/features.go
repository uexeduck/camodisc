package messaging

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/discord"
)

// featureTokenClient builds a REST client from the page's session token using
// the same token budget and polling cadence as apiRequestWait.
func featureTokenClient(page playwright.Page) (*discord.Client, error) {
	token := discord.WaitForToken(page, apiTokenWait, tokenPoll)
	if token == "" {
		return nil, errors.New("no session token (not logged in -- run `--login` or check creds.txt)")
	}
	return &discord.Client{Token: token}, nil
}

// ListGuildsPage lists the logged-in account's guilds using the page token.
func ListGuildsPage(ctx context.Context, page playwright.Page) ([]discord.Guild, error) {
	client, err := featureTokenClient(page)
	if err != nil {
		return nil, err
	}
	guilds, err := client.ListGuilds(ctx)
	if err != nil {
		return nil, fmt.Errorf("list guilds failed: %w", err)
	}
	return guilds, nil
}

// ListChannelsPage lists the channels of guildID using the page token.
func ListChannelsPage(ctx context.Context, page playwright.Page, guildID string) ([]discord.Channel, error) {
	guildID, err := validateSnowflake(guildID, "guildID")
	if err != nil {
		return nil, err
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return nil, err
	}
	channels, err := client.ListChannels(ctx, guildID)
	if err != nil {
		return nil, fmt.Errorf("list channels failed: %w", err)
	}
	return channels, nil
}

// SearchMessagesPage searches guildID for messages matching query using the
// page token, returning Discord's total_results and flattened messages.
func SearchMessagesPage(
	ctx context.Context,
	page playwright.Page,
	guildID, query string,
	limit int,
) (int, []discord.Message, error) {
	guildID, err := validateSnowflake(guildID, "guildID")
	if err != nil {
		return 0, nil, err
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return 0, nil, err
	}
	total, msgs, err := client.SearchMessages(ctx, guildID, query, limit)
	if err != nil {
		return 0, nil, fmt.Errorf("search messages failed: %w", err)
	}
	return total, msgs, nil
}

// CreateThreadIn resolves channelURLOrID to a channel id, creates a public
// thread named name (60-minute auto-archive default) and joins it as the
// logged-in account.
func CreateThreadIn(
	ctx context.Context,
	page playwright.Page,
	channelURLOrID any,
	name string,
) (*discord.Thread, string, error) {
	channelID, err := resolveChannelID(channelURLOrID)
	if err != nil {
		return nil, "", err
	}
	if strings.TrimSpace(name) == "" {
		return nil, channelID, errors.New("thread name is required")
	}
	client, err := featureTokenClient(page)
	if err != nil {
		return nil, channelID, err
	}
	thread, err := client.CreateThread(ctx, channelID, name, 60)
	if err != nil {
		return nil, channelID, fmt.Errorf("create thread failed: %w", err)
	}
	if err := client.JoinThread(ctx, thread.ID); err != nil {
		return thread, channelID, fmt.Errorf("join thread %s failed: %w", thread.ID, err)
	}
	return thread, channelID, nil
}
