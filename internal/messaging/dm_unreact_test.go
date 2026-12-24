package messaging

import (
	"context"
	"strings"
	"testing"

	"github.com/uexeduck/camodisc/internal/discord"
)

func TestBuildOpenDMBody(t *testing.T) {
	valid := []struct {
		in   any
		want string
	}{
		{"3333333333333333333", "3333333333333333333"},
		{" 3333333333333333333 ", "3333333333333333333"},
		{3333333333333333333, "3333333333333333333"},
	}
	for _, tc := range valid {
		body, err := buildOpenDMBody(tc.in)
		if err != nil {
			t.Errorf("buildOpenDMBody(%#v) err = %v", tc.in, err)
			continue
		}
		if len(body) != 1 || body["recipient_id"] != tc.want {
			t.Errorf("buildOpenDMBody(%#v) = %v, want recipient_id %q", tc.in, body, tc.want)
		}
	}
	for _, in := range []any{"", "   ", nil, "abc", "12x", "-1", "@me"} {
		if _, err := buildOpenDMBody(in); err == nil {
			t.Errorf("buildOpenDMBody(%#v) succeeded, want error", in)
		} else if !strings.Contains(err.Error(), "userID") {
			t.Errorf("buildOpenDMBody(%#v) error = %q, want userID named", in, err)
		}
	}
}

func TestResolveDMChannelValidation(t *testing.T) {
	ctx := context.Background()
	client := &discord.Client{Token: "test-token"}
	for _, in := range []any{"", "   ", nil, "abc", "-1", "@me"} {
		if _, err := ResolveDMChannel(ctx, client, in); err == nil {
			t.Errorf("ResolveDMChannel(%#v) succeeded, want error", in)
		} else if !strings.Contains(err.Error(), "userID") {
			t.Errorf("ResolveDMChannel(%#v) error = %q, want userID named", in, err)
		}
	}
	if _, err := ResolveDMChannel(ctx, nil, "123"); err == nil {
		t.Error("ResolveDMChannel with nil client succeeded, want error")
	}
}

func TestDMChannelURLAndSendDMToChannelValidation(t *testing.T) {
	if got := DMChannelURL("123"); got != "https://discord.com/channels/@me/123" {
		t.Errorf("DMChannelURL = %q", got)
	}
	for _, id := range []string{"", "abc", "@me/1"} {
		if _, err := SendDMToChannel(context.Background(), nil, id, "hi", SendMessageOptions{}); err == nil {
			t.Errorf("SendDMToChannel(%q) succeeded, want error", id)
		} else if !strings.Contains(err.Error(), "DM channelID") {
			t.Errorf("SendDMToChannel(%q) error = %q, want DM channelID named", id, err)
		}
	}
}

func TestUnreactValidation(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name      string
		channelID string
		messageID string
		emoji     string
		want      string
	}{
		{"empty channel", "", "10", "+1", "channelID"},
		{"non-numeric channel", "abc", "10", "+1", "channelID"},
		{"empty message", "123", "", "+1", "messageID"},
		{"non-numeric message", "123", "12x", "+1", "messageID"},
		{"empty emoji", "123", "10", "", "emoji"},
		{"whitespace emoji", "123", "10", "   ", "emoji"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Unreact(ctx, nil, tc.channelID, tc.messageID, tc.emoji)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Unreact(%q, %q, %q) err = %v, want %q", tc.channelID, tc.messageID, tc.emoji, err, tc.want)
			}
		})
	}
}
