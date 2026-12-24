package messaging

import (
	"context"
	"strings"
	"testing"
)

func TestCreateThreadInRejectsInvalidChannel(t *testing.T) {
	ctx := context.Background()
	for _, in := range []any{"", "not-a-channel", "https://discord.com/channels/1111111111111111111"} {
		thread, channelID, err := CreateThreadIn(ctx, nil, in, "probe")
		if err == nil {
			t.Errorf("CreateThreadIn(%v) expected error, got thread=%#v channelID=%q", in, thread, channelID)
		}
		if thread != nil || channelID != "" {
			t.Errorf("CreateThreadIn(%v) returned thread=%#v channelID=%q, want nils on invalid input", in, thread, channelID)
		}
	}
}

func TestCreateThreadInValidChannelNoPageToken(t *testing.T) {
	thread, channelID, err := CreateThreadIn(
		context.Background(), nil,
		"https://discord.com/channels/1111111111111111111/2222222222222222222",
		"probe",
	)
	if err == nil || !strings.Contains(err.Error(), "no session token") {
		t.Fatalf("err = %v, want no session token", err)
	}
	if thread != nil {
		t.Errorf("thread = %#v, want nil", thread)
	}
	if channelID != "2222222222222222222" {
		t.Errorf("channelID = %q, want 2222222222222222222", channelID)
	}
}

func TestFeatureWrappersValidateGuildID(t *testing.T) {
	ctx := context.Background()

	if _, err := ListChannelsPage(ctx, nil, "abc"); err == nil {
		t.Errorf("ListChannelsPage with non-numeric guildID expected error")
	}
	if _, _, err := SearchMessagesPage(ctx, nil, "", "camodisc", 5); err == nil {
		t.Errorf("SearchMessagesPage with empty guildID expected error")
	}
	if _, err := ListGuildsPage(ctx, nil); err == nil || !strings.Contains(err.Error(), "no session token") {
		t.Errorf("ListGuildsPage nil page err = %v, want no session token", err)
	}
}
