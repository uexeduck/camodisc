package messaging

import (
	"context"
	"strings"
	"testing"

	"github.com/uexeduck/camodisc/internal/discord"
)

func TestMessageLiSelector(t *testing.T) {
	cases := []struct {
		name      string
		channelID string
		messageID string
		want      string
	}{
		{
			"guild channel probe",
			"1111111111111111111",
			"3333333333333333333",
			`li[id="chat-messages-1111111111111111111-3333333333333333333"]`,
		},
		{
			"grouped message keeps same row id shape",
			"1111111111111111111",
			"2222222222222222222",
			`li[id="chat-messages-1111111111111111111-2222222222222222222"]`,
		},
		{
			"dm channel",
			"3333333333333333333",
			"4444444444444444444",
			`li[id="chat-messages-3333333333333333333-4444444444444444444"]`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := messageLiSelector(tc.channelID, tc.messageID); got != tc.want {
				t.Errorf("messageLiSelector = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMenuItemLabelMatches(t *testing.T) {
	matches := []struct {
		got  string
		want string
	}{
		{"Edit Message", "Edit Message"},
		{"  Edit   Message \n", "edit message"},
		{"Delete Message", "DELETE MESSAGE"},
		{"Pin Message", "Pin Message"},
		{"Unpin Message", "Unpin Message"},
		{"Reply", "reply"},
		{"Oh yeah. Pin it", "Oh yeah. Pin it"},
		{"Remove it please!", "Remove it please!"},
		{"", ""},
	}
	for _, tc := range matches {
		if !menuItemLabelMatches(tc.got, tc.want) {
			t.Errorf("menuItemLabelMatches(%q, %q) = false, want true", tc.got, tc.want)
		}
	}

	rejects := []struct {
		got  string
		want string
	}{
		{"Unpin Message", "Pin Message"},
		{"Pin Message", "Unpin Message"},
		{"Edit", "Edit Message"},
		{"Edit Message Now", "Edit Message"},
		{"Add Reactions", "Add Reaction"},
		{"Reply", "Reply All"},
		{"Delete", "Delete Message"},
		{":fire:", "fire"},
	}
	for _, tc := range rejects {
		if menuItemLabelMatches(tc.got, tc.want) {
			t.Errorf("menuItemLabelMatches(%q, %q) = true, want false", tc.got, tc.want)
		}
	}
}

func TestConfirmButtonLabel(t *testing.T) {
	valid := map[string]string{
		"pin":    "Oh yeah. Pin it",
		"unpin":  "Remove it please!",
		"delete": "Delete",
	}
	for action, want := range valid {
		got, err := confirmButtonLabel(action)
		if err != nil {
			t.Errorf("confirmButtonLabel(%q) error = %v", action, err)
			continue
		}
		if got != want {
			t.Errorf("confirmButtonLabel(%q) = %q, want %q", action, got, want)
		}
	}
	for _, bad := range []string{"", "Pin", "unpin all", "remove"} {
		if _, err := confirmButtonLabel(bad); err == nil {
			t.Errorf("confirmButtonLabel(%q) error = nil, want error", bad)
		}
	}
}

func TestResolveEmoji(t *testing.T) {
	cases := []struct {
		name       string
		input      string
		wantQuery  string
		wantUni    string
		wantName   string
		wantID     string
		wantErrSub string
	}{
		{name: "unicode fire", input: "🔥", wantQuery: "fire", wantUni: "🔥"},
		{name: "shortcode fire", input: ":fire:", wantQuery: "fire", wantUni: "🔥"},
		{name: "name fire", input: "fire", wantQuery: "fire", wantUni: "🔥"},
		{name: "trim unicode", input: "  ✅ ", wantQuery: "white_check_mark", wantUni: "✅"},
		{name: "name without unicode mapping", input: "custom_name", wantQuery: "custom_name"},
		{name: "custom name id", input: "party:123456789", wantQuery: "party", wantName: "party", wantID: "123456789"},
		{name: "empty", input: "   ", wantErrSub: "emoji is required"},
		{name: "unknown unicode", input: "🪼", wantErrSub: "unsupported unicode emoji"},
		{name: "bad mixed text", input: "not an emoji", wantErrSub: "unsupported unicode emoji"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveEmoji(tc.input)
			if tc.wantErrSub != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErrSub) {
					t.Fatalf("resolveEmoji(%q) error = %v, want substring %q", tc.input, err, tc.wantErrSub)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveEmoji(%q) unexpected error: %v", tc.input, err)
			}
			if got.Query != tc.wantQuery {
				t.Errorf("Query = %q, want %q", got.Query, tc.wantQuery)
			}
			if got.Unicode != tc.wantUni {
				t.Errorf("Unicode = %q, want %q", got.Unicode, tc.wantUni)
			}
			if got.CustomName != tc.wantName {
				t.Errorf("CustomName = %q, want %q", got.CustomName, tc.wantName)
			}
			if got.CustomID != tc.wantID {
				t.Errorf("CustomID = %q, want %q", got.CustomID, tc.wantID)
			}
		})
	}
}

func TestReactionMatchesSpec(t *testing.T) {
	fireSpec, err := resolveEmoji("🔥")
	if err != nil {
		t.Fatal(err)
	}
	sobSpec, err := resolveEmoji("sob")
	if err != nil {
		t.Fatal(err)
	}
	customSpec, err := resolveEmoji("party:123456789")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		r    discord.APIReaction
		spec emojiSpec
		want bool
	}{
		{"unicode name matches unicode input", discord.APIReaction{Emoji: &discord.APIEmoji{Name: "🔥"}, Me: true}, fireSpec, true},
		{"unicode name matches shortcode input", discord.APIReaction{Emoji: &discord.APIEmoji{Name: "🔥"}}, sobSpec, false},
		{"shortcode name matches shortcode input", discord.APIReaction{Emoji: &discord.APIEmoji{Name: "sob"}}, sobSpec, true},
		{"custom id matches", discord.APIReaction{Emoji: &discord.APIEmoji{ID: "123456789", Name: "party"}}, customSpec, true},
		{"custom id mismatch", discord.APIReaction{Emoji: &discord.APIEmoji{ID: "999", Name: "party"}}, customSpec, false},
		{"nil emoji false", discord.APIReaction{}, fireSpec, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := reactionMatchesSpec(tc.r, tc.spec); got != tc.want {
				t.Errorf("reactionMatchesSpec = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestOwnReactionPillMatches(t *testing.T) {
	fireSpec, _ := resolveEmoji("🔥")
	sobSpec, _ := resolveEmoji("😭")
	customSpec, _ := resolveEmoji("party:555")

	cases := []struct {
		name string
		aria string
		alt  string
		spec emojiSpec
		want bool
	}{
		{
			"own fire pill by aria and alt",
			"fire, 1 reaction, press to remove your reaction",
			"🔥",
			fireSpec,
			true,
		},
		{
			"own sob pill by alt when aria lacks shortcode",
			"crying face, 2 reactions, press to remove your reaction",
			"😭",
			sobSpec,
			true,
		},
		{
			"other people's pill is not removable",
			"fire, 1 reaction",
			"🔥",
			fireSpec,
			false,
		},
		{
			"wrong emoji",
			"sob, 1 reaction, press to remove your reaction",
			"😭",
			fireSpec,
			false,
		},
		{
			"custom emoji by name",
			"party, 1 reaction, press to remove your reaction",
			"party",
			customSpec,
			true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ownReactionPillMatches(tc.aria, tc.alt, tc.spec); got != tc.want {
				t.Errorf("ownReactionPillMatches = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestEmojiButtonMatches(t *testing.T) {
	fireSpec, _ := resolveEmoji("🔥")
	sobSpec, _ := resolveEmoji("sob")
	customSpec, _ := resolveEmoji("party:555")

	cases := []struct {
		name string
		text string
		alt  string
		spec emojiSpec
		want bool
	}{
		{"exact shortcode token", ":fire: :flame:", "", fireSpec, true},
		{"similar shortcode is not a match", ":fire_engine:", "", fireSpec, false},
		{"unicode alt matches", "", "🔥", fireSpec, true},
		{"alias token does not match another query", ":sob:", "", fireSpec, false},
		{"sob result", ":sob:", "", sobSpec, true},
		{"custom result text", ":party: custom", "", customSpec, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := emojiButtonMatches(tc.text, tc.alt, tc.spec); got != tc.want {
				t.Errorf("emojiButtonMatches = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestValidateDOMTarget(t *testing.T) {
	const channelURL = "https://discord.com/channels/1111111111111111111/2222222222222222222"
	cases := []struct {
		name        string
		channel     any
		messageID   any
		wantChannel string
		wantMessage string
		wantErrSub  string
	}{
		{
			"valid url and snowflake",
			channelURL,
			"3333333333333333333",
			"2222222222222222222",
			"3333333333333333333",
			"",
		},
		{
			"valid channel id and integer id",
			"2222222222222222222",
			3333333333333333333,
			"2222222222222222222",
			"3333333333333333333",
			"",
		},
		{
			"bad channel",
			"not-a-channel",
			"3333333333333333333",
			"",
			"",
			"not a channel id or URL",
		},
		{
			"bad channel url segment",
			"https://discord.com/channels/1111111111111111111/abc",
			"3333333333333333333",
			"",
			"",
			"not a channel id or URL",
		},
		{
			"bad message id",
			channelURL,
			"abc",
			"",
			"",
			"messageID must be a numeric snowflake",
		},
		{
			"empty message id",
			channelURL,
			"  ",
			"",
			"",
			"messageID is required",
		},
		{
			"nil message id",
			channelURL,
			nil,
			"",
			"",
			"messageID is required",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			channelID, msgID, err := validateDOMTarget(tc.channel, tc.messageID)
			if tc.wantErrSub != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErrSub) {
					t.Fatalf("validateDOMTarget error = %v, want substring %q", err, tc.wantErrSub)
				}
				return
			}
			if err != nil {
				t.Fatalf("validateDOMTarget unexpected error: %v", err)
			}
			if channelID != tc.wantChannel || msgID != tc.wantMessage {
				t.Errorf("got (%q, %q), want (%q, %q)", channelID, msgID, tc.wantChannel, tc.wantMessage)
			}
		})
	}
}

func TestDOMActionValidationTables(t *testing.T) {
	ctx := context.Background()
	const channelURL = "https://discord.com/channels/1111111111111111111/2222222222222222222"
	const msgID = "3333333333333333333"

	cases := []struct {
		name string
		fn   func() error
		want string
	}{
		{
			"EditMessageDOM bad channel",
			func() error {
				_, err := EditMessageDOM(ctx, nil, "bad", msgID, "x", SendMessageOptions{})
				return err
			},
			"not a channel id or URL",
		},
		{
			"EditMessageDOM bad message",
			func() error {
				_, err := EditMessageDOM(ctx, nil, channelURL, "abc", "x", SendMessageOptions{})
				return err
			},
			"messageID must be a numeric snowflake",
		},
		{
			"EditMessageDOM empty text",
			func() error {
				_, err := EditMessageDOM(ctx, nil, channelURL, msgID, "  ", SendMessageOptions{})
				return err
			},
			"text is required",
		},
		{
			"EditMessageDOM nil page",
			func() error {
				_, err := EditMessageDOM(ctx, nil, channelURL, msgID, "x", SendMessageOptions{})
				return err
			},
			"nil page",
		},
		{
			"DeleteMessageDOM bad message",
			func() error { return DeleteMessageDOM(ctx, nil, channelURL, "x1") },
			"messageID must be a numeric snowflake",
		},
		{
			"DeleteMessageDOM nil page",
			func() error { return DeleteMessageDOM(ctx, nil, channelURL, msgID) },
			"nil page",
		},
		{
			"ReplyDOM bad channel",
			func() error {
				_, err := ReplyDOM(ctx, nil, "", msgID, "x", SendMessageOptions{})
				return err
			},
			"not a channel id or URL",
		},
		{
			"ReplyDOM empty text",
			func() error {
				_, err := ReplyDOM(ctx, nil, channelURL, msgID, "", SendMessageOptions{})
				return err
			},
			"text is required",
		},
		{
			"ReplyDOM nil page",
			func() error {
				_, err := ReplyDOM(ctx, nil, channelURL, msgID, "x", SendMessageOptions{})
				return err
			},
			"nil page",
		},
		{
			"ReactDOM bad message",
			func() error { return ReactDOM(ctx, nil, channelURL, "bad", "🔥") },
			"messageID must be a numeric snowflake",
		},
		{
			"ReactDOM empty emoji",
			func() error { return ReactDOM(ctx, nil, channelURL, msgID, " ") },
			"emoji is required",
		},
		{
			"ReactDOM unsupported emoji",
			func() error { return ReactDOM(ctx, nil, channelURL, msgID, "🪼") },
			"unsupported unicode emoji",
		},
		{
			"ReactDOM nil page",
			func() error { return ReactDOM(ctx, nil, channelURL, msgID, "🔥") },
			"nil page",
		},
		{
			"UnreactDOM bad channel",
			func() error { return UnreactDOM(ctx, nil, "bad", msgID, "🔥") },
			"not a channel id or URL",
		},
		{
			"UnreactDOM empty emoji",
			func() error { return UnreactDOM(ctx, nil, channelURL, msgID, "") },
			"emoji is required",
		},
		{
			"UnreactDOM nil page",
			func() error { return UnreactDOM(ctx, nil, channelURL, msgID, "🔥") },
			"nil page",
		},
		{
			"PinMessageDOM bad channel",
			func() error { return PinMessageDOM(ctx, nil, "bad", msgID) },
			"not a channel id or URL",
		},
		{
			"PinMessageDOM nil page",
			func() error { return PinMessageDOM(ctx, nil, channelURL, msgID) },
			"nil page",
		},
		{
			"UnpinMessageDOM bad message",
			func() error { return UnpinMessageDOM(ctx, nil, channelURL, "nope") },
			"messageID must be a numeric snowflake",
		},
		{
			"UnpinMessageDOM nil page",
			func() error { return UnpinMessageDOM(ctx, nil, channelURL, msgID) },
			"nil page",
		},
		{
			"openMessageMenu nil page",
			func() error {
				_, err := openMessageMenu(ctx, nil, channelURL, msgID)
				return err
			},
			"nil page",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.fn()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}
}
