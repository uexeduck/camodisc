package messaging

import (
	"context"
	"strings"
	"testing"

	"github.com/uexeduck/camodisc/internal/discord"
)

func TestManageWrappersValidationTable(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name string
		fn   func() error
		want string
	}{
		{
			"CreateGuildChannel bad guild",
			func() error {
				_, err := CreateGuildChannel(ctx, nil, "abc", discord.ChannelSpec{Name: "x"})
				return err
			},
			"guildID must be a numeric snowflake",
		},
		{
			"CreateGuildChannel empty guild",
			func() error { _, err := CreateGuildChannel(ctx, nil, "", discord.ChannelSpec{Name: "x"}); return err },
			"guildID is required",
		},
		{
			"CreateGuildChannel empty name",
			func() error {
				_, err := CreateGuildChannel(ctx, nil, "1111111111111111111", discord.ChannelSpec{Name: "  "})
				return err
			},
			"channel name is required",
		},
		{
			"CreateChannelIn empty name",
			func() error {
				_, err := CreateChannelIn(ctx, nil, "1111111111111111111", discord.ChannelSpec{})
				return err
			},
			"channel name is required",
		},
		{
			"CreateGuildChannel valid no token",
			func() error {
				_, err := CreateGuildChannel(ctx, nil, "1111111111111111111", discord.ChannelSpec{Name: "x"})
				return err
			},
			"no session token",
		},
		{
			"EditChannelByURL bad channel",
			func() error {
				name := "x"
				_, err := EditChannelByURL(ctx, nil, "not-a-channel", discord.ChannelEdit{Name: &name})
				return err
			},
			"not a channel id or URL",
		},
		{
			"EditChannelByURL bad snowflake",
			func() error {
				_, err := EditChannelByURL(ctx, nil, "abc", discord.ChannelEdit{})
				return err
			},
			"not a channel id or URL",
		},
		{
			"DeleteChannelByURL bad channel",
			func() error { return DeleteChannelByURL(ctx, nil, "") },
			"not a channel id or URL",
		},
		{
			"CreateInviteFor bad channel",
			func() error {
				_, err := CreateInviteFor(ctx, nil, "abc", discord.InviteSpec{MaxUses: 1})
				return err
			},
			"not a channel id or URL",
		},
		{
			"CreateInviteFor negative max uses",
			func() error {
				_, err := CreateInviteFor(ctx, nil, "2222222222222222222", discord.InviteSpec{MaxUses: -1})
				return err
			},
			"max uses must be non-negative",
		},
		{
			"CreateInviteFor negative max age",
			func() error {
				_, err := CreateInviteFor(ctx, nil, "2222222222222222222", discord.InviteSpec{MaxAgeSeconds: -5})
				return err
			},
			"max age seconds must be non-negative",
		},
		{
			"ListGuildInvites bad guild",
			func() error { _, err := ListGuildInvites(ctx, nil, "12x"); return err },
			"guildID must be a numeric snowflake",
		},
		{
			"RevokeInviteByCode empty",
			func() error { return RevokeInviteByCode(ctx, nil, "  ") },
			"invite code is required",
		},
		{
			"ListChannelWebhooks bad channel",
			func() error { _, err := ListChannelWebhooks(ctx, nil, "abc"); return err },
			"not a channel id or URL",
		},
		{
			"CreateChannelWebhook bad channel",
			func() error {
				_, err := CreateChannelWebhook(ctx, nil, "abc", "hook", "")
				return err
			},
			"not a channel id or URL",
		},
		{
			"CreateChannelWebhook empty name",
			func() error {
				_, err := CreateChannelWebhook(ctx, nil, "2222222222222222222", " ", "")
				return err
			},
			"webhook name is required",
		},
		{
			"DeleteWebhookByID bad id",
			func() error { return DeleteWebhookByID(ctx, nil, "abc") },
			"webhookID must be a numeric snowflake",
		},
		{
			"GuildAuditLog bad guild",
			func() error { _, _, err := GuildAuditLog(ctx, nil, "abc", 5, ""); return err },
			"guildID must be a numeric snowflake",
		},
		{
			"SetThreadArchived bad thread",
			func() error { return SetThreadArchived(ctx, nil, "abc", true, false) },
			"not a channel id or URL",
		},
		{
			"AddThreadMemberTo bad thread",
			func() error { return AddThreadMemberTo(ctx, nil, "abc", "3333333333333333333") },
			"not a channel id or URL",
		},
		{
			"AddThreadMemberTo bad user",
			func() error { return AddThreadMemberTo(ctx, nil, "7777777777777777777", "alt") },
			"userID must be a numeric snowflake",
		},
		{
			"RemoveThreadMemberFrom bad user",
			func() error { return RemoveThreadMemberFrom(ctx, nil, "7777777777777777777", "") },
			"userID is required",
		},
		{
			"CreateGroupDMWith empty recipients",
			func() error { _, err := CreateGroupDMWith(ctx, nil, nil); return err },
			"at least one recipient id is required",
		},
		{
			"CreateGroupDMWith bad recipient",
			func() error {
				_, err := CreateGroupDMWith(ctx, nil, []string{"3333333333333333333", "bad"})
				return err
			},
			"recipientID must be a numeric snowflake",
		},
		{
			"CreateGroupDMWith duplicate recipient",
			func() error {
				_, err := CreateGroupDMWith(ctx, nil, []string{"3333333333333333333", "3333333333333333333"})
				return err
			},
			"duplicate recipient id",
		},
		{
			"RemoveVote bad channel",
			func() error { return RemoveVote(ctx, nil, "abc", "8888888888888888888") },
			"channelID must be a numeric snowflake",
		},
		{
			"RemoveVote bad message",
			func() error { return RemoveVote(ctx, nil, "2222222222222222222", "poll") },
			"messageID must be a numeric snowflake",
		},
		{
			"ListReactors bad channel",
			func() error { _, err := ListReactors(ctx, nil, "abc", "8888888888888888888", "🔥"); return err },
			"channelID must be a numeric snowflake",
		},
		{
			"ListReactors bad message",
			func() error { _, err := ListReactors(ctx, nil, "2222222222222222222", "abc", "🔥"); return err },
			"messageID must be a numeric snowflake",
		},
		{
			"ListReactors empty emoji",
			func() error {
				_, err := ListReactors(ctx, nil, "2222222222222222222", "8888888888888888888", "  ")
				return err
			},
			"emoji is required",
		},
		{
			"ListReactors valid no token",
			func() error {
				_, err := ListReactors(ctx, nil, "2222222222222222222", "8888888888888888888", "🔥")
				return err
			},
			"no session token",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.fn()
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %q, want substring %q", err.Error(), tc.want)
			}
		})
	}
}
