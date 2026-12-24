package messaging

import (
	"reflect"
	"strings"
	"testing"
)

func TestBuildStickerPayload(t *testing.T) {
	t.Run("single sticker", func(t *testing.T) {
		payload, err := buildStickerPayload([]string{"9999999999999999999"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := map[string]any{"sticker_ids": []string{"9999999999999999999"}}
		if !reflect.DeepEqual(payload, want) {
			t.Errorf("payload = %#v, want %#v", payload, want)
		}
	})

	t.Run("trims whitespace and keeps up to three", func(t *testing.T) {
		payload, err := buildStickerPayload([]string{" 1 ", "2", "3"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		ids, _ := payload["sticker_ids"].([]string)
		if !reflect.DeepEqual(ids, []string{"1", "2", "3"}) {
			t.Errorf("sticker_ids = %#v, want [1 2 3]", payload["sticker_ids"])
		}
	})

	for _, tc := range []struct {
		name string
		ids  []string
		want string
	}{
		{"empty list", nil, "at least one sticker id"},
		{"too many", []string{"1", "2", "3", "4"}, "at most 3"},
		{"empty id", []string{" "}, "non-empty numeric snowflake"},
		{"non numeric", []string{"abc"}, "numeric snowflake"},
		{"negative", []string{"-5"}, "numeric snowflake"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := buildStickerPayload(tc.ids)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestPresenceLabel(t *testing.T) {
	valid := []struct {
		input string
		want  string
	}{
		{"online", "Online"},
		{"idle", "Idle"},
		{"dnd", "Do Not Disturb"},
		{"invisible", "Invisible"},
		{" Online ", "Online"},
		{"DND", "Do Not Disturb"},
		{"INVISIBLE", "Invisible"},
	}
	for _, tc := range valid {
		got, err := presenceLabel(tc.input)
		if err != nil {
			t.Errorf("presenceLabel(%q) error = %v, want nil", tc.input, err)
			continue
		}
		if got != tc.want {
			t.Errorf("presenceLabel(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}

	invalid := []string{"", "offline", "do not disturb", "Invisible-ish", "busy", "away"}
	for _, in := range invalid {
		if got, err := presenceLabel(in); err == nil {
			t.Errorf("presenceLabel(%q) = %q, want error", in, got)
		}
	}
}
