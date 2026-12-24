package utils

import "testing"

func TestChannelURL(t *testing.T) {
	tests := []struct {
		name     string
		server   any
		channel  any
		expected string
	}{
		{"ints", 123, 456, "https://discord.com/channels/123/456"},
		{"strings", "123", "456", "https://discord.com/channels/123/456"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ChannelURL(tt.server, tt.channel); got != tt.expected {
				t.Errorf("ChannelURL(%v, %v) = %q, want %q", tt.server, tt.channel, got, tt.expected)
			}
		})
	}
}

func TestParseChannelURL(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		wantOK  bool
		wantRef ChannelRef
	}{
		{
			name:    "normal guild URL",
			url:     "https://discord.com/channels/123456789/987654321",
			wantOK:  true,
			wantRef: ChannelRef{ServerID: "123456789", ChannelID: "987654321"},
		},
		{
			name:    "guild URL with trailing path",
			url:     "https://discord.com/channels/123456789/987654321/111222333",
			wantOK:  true,
			wantRef: ChannelRef{ServerID: "123456789", ChannelID: "987654321"},
		},
		{
			name:    "DM @me URL",
			url:     "https://discord.com/channels/@me/987654321",
			wantOK:  true,
			wantRef: ChannelRef{ServerID: "@me", ChannelID: "987654321"},
		},
		{
			name:    "DM @me URL with extra path",
			url:     "https://discord.com/channels/@me/123/456",
			wantOK:  true,
			wantRef: ChannelRef{ServerID: "@me", ChannelID: "123"},
		},
		{
			name:   "DM @me without channel",
			url:    "https://discord.com/channels/@me",
			wantOK: false,
		},
		{
			name:   "DM @me with non-numeric channel",
			url:    "https://discord.com/channels/@me/abc",
			wantOK: false,
		},
		{
			name:   "non-numeric junk",
			url:    "https://discord.com/channels/abc/def",
			wantOK: false,
		},
		{
			name:   "empty string",
			url:    "",
			wantOK: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseChannelURL(tt.url)
			if ok != tt.wantOK {
				t.Fatalf("ParseChannelURL(%q) ok = %v, want %v (got %+v)", tt.url, ok, tt.wantOK, got)
			}
			if ok && got != tt.wantRef {
				t.Errorf("ParseChannelURL(%q) = %+v, want %+v", tt.url, got, tt.wantRef)
			}
		})
	}
}

func TestChannelIDOf(t *testing.T) {
	tests := []struct {
		name   string
		input  any
		wantID string
		wantOK bool
	}{
		{"bare numeric id string", "987654321", "987654321", true},
		{"bare numeric id int", 987654321, "987654321", true},
		{"channel URL", "https://discord.com/channels/123456789/987654321", "987654321", true},
		{"non-numeric junk", "not-a-channel", "", false},
		{"DM @me URL", "https://discord.com/channels/@me/987654321", "987654321", true},
		{"empty string", "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ChannelIDOf(tt.input)
			if ok != tt.wantOK || got != tt.wantID {
				t.Errorf("ChannelIDOf(%v) = (%q, %v), want (%q, %v)", tt.input, got, ok, tt.wantID, tt.wantOK)
			}
		})
	}
}

func TestNorm(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"plain", "hello", "hello"},
		{"surrounding whitespace", "  hello \t\n", "hello"},
		{"zero-width around text", "\u200b\u200c\u200d\ufeff\u2060 hello \u200b", "hello"},
		{"only zero-width", "\u200b\u200c\u200d\ufeff\u2060", ""},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Norm(tt.input); got != tt.expected {
				t.Errorf("Norm(%q) = %q, want %q", tt.input, got, tt.expected)
			}
		})
	}
}

func TestMDStamp(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"ISO timestamp", "2026-12-24T02:41:59.123456+00:00", "2026-12-24 02:41"},
		{"empty string", "", "?"},
		{"short string", "2026-12-24", "2026-12-24"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MDStamp(tt.input); got != tt.expected {
				t.Errorf("MDStamp(%q) = %q, want %q", tt.input, got, tt.expected)
			}
		})
	}
}
