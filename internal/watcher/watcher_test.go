package watcher

import (
	"testing"
	"time"

	"github.com/uexeduck/camodisc/internal/discord"
)

func TestMessageChanged(t *testing.T) {
	base := discord.Message{
		ID:              "100",
		Content:         "hello",
		EditedTimestamp: "2026-01-01T00:00:00.000Z",
		Embeds: []discord.Embed{
			{Title: "t", Description: "d", Fields: []discord.EmbedField{{Name: "n", Value: "v"}}},
		},
	}

	tests := []struct {
		name   string
		before discord.Message
		after  discord.Message
		want   bool
	}{
		{
			name:   "no change",
			before: base,
			after:  base,
			want:   false,
		},
		{
			name:   "content change",
			before: base,
			after:  func() discord.Message { m := base; m.Content = "hello edited"; return m }(),
			want:   true,
		},
		{
			name:   "content change ignores zero-width and surrounding whitespace",
			before: base,
			after:  func() discord.Message { m := base; m.Content = " \u200bhello\u200b "; return m }(),
			want:   false,
		},
		{
			name:   "embed change",
			before: base,
			after: func() discord.Message {
				m := base
				m.Embeds = []discord.Embed{{Title: "changed", Description: "d"}}
				return m
			}(),
			want: true,
		},
		{
			name:   "embed field change",
			before: base,
			after: func() discord.Message {
				m := base
				m.Embeds = []discord.Embed{
					{Title: "t", Description: "d", Fields: []discord.EmbedField{{Name: "n", Value: "new"}}},
				}
				return m
			}(),
			want: true,
		},
		{
			name:   "nil and empty embeds are equal",
			before: func() discord.Message { m := base; m.Embeds = nil; return m }(),
			after:  func() discord.Message { m := base; m.Embeds = []discord.Embed{}; return m }(),
			want:   false,
		},
		{
			name:   "edited_timestamp change",
			before: base,
			after:  func() discord.Message { m := base; m.EditedTimestamp = "2026-01-01T00:01:00.000Z"; return m }(),
			want:   true,
		},
		{
			name:   "edited_timestamp added",
			before: func() discord.Message { m := base; m.EditedTimestamp = ""; return m }(),
			after:  base,
			want:   true,
		},
		{
			name:   "edited_timestamp cleared does not count alone",
			before: base,
			after:  func() discord.Message { m := base; m.EditedTimestamp = ""; return m }(),
			want:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := MessageChanged(tc.before, tc.after); got != tc.want {
				t.Fatalf("MessageChanged() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestWaitTick(t *testing.T) {
	const tick = 250 * time.Millisecond
	tests := []struct {
		name      string
		remaining time.Duration
		dirty     bool
		tick      time.Duration
		want      tickDecision
	}{
		{
			name:      "dirty polls immediately",
			remaining: 10 * time.Second,
			dirty:     true,
			tick:      tick,
			want:      tickDecision{pollNow: true},
		},
		{
			name:      "dirty with expired interval still polls immediately",
			remaining: 0,
			dirty:     true,
			tick:      tick,
			want:      tickDecision{pollNow: true},
		},
		{
			name:      "clean interval sleeps one tick",
			remaining: 10 * time.Second,
			dirty:     false,
			tick:      tick,
			want:      tickDecision{sleep: tick},
		},
		{
			name:      "remaining shorter than tick sleeps remaining",
			remaining: 100 * time.Millisecond,
			dirty:     false,
			tick:      tick,
			want:      tickDecision{sleep: 100 * time.Millisecond},
		},
		{
			name:      "expired interval polls now",
			remaining: 0,
			dirty:     false,
			tick:      tick,
			want:      tickDecision{pollNow: true},
		},
		{
			name:      "negative remaining polls now",
			remaining: -time.Second,
			dirty:     false,
			tick:      tick,
			want:      tickDecision{pollNow: true},
		},
		{
			name:      "non-positive tick sleeps remaining",
			remaining: 2 * time.Second,
			dirty:     false,
			tick:      0,
			want:      tickDecision{sleep: 2 * time.Second},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := waitTick(tc.remaining, tc.dirty, tc.tick); got != tc.want {
				t.Fatalf("waitTick(%v, %v, %v) = %+v, want %+v", tc.remaining, tc.dirty, tc.tick, got, tc.want)
			}
		})
	}
}

func TestObserverTick(t *testing.T) {
	tests := []struct {
		interval time.Duration
		want     time.Duration
	}{
		{interval: 10 * time.Second, want: 250 * time.Millisecond},
		{interval: 2 * time.Second, want: 250 * time.Millisecond},
		{interval: 1 * time.Second, want: 250 * time.Millisecond},
		{interval: 400 * time.Millisecond, want: 100 * time.Millisecond},
	}
	for _, tc := range tests {
		if got := observerTick(tc.interval); got != tc.want {
			t.Fatalf("observerTick(%v) = %v, want %v", tc.interval, got, tc.want)
		}
	}
}
