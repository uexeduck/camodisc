package slash

import (
	"reflect"
	"testing"

	"github.com/uexeduck/camodisc/internal/discord"
)

func TestRowPath(t *testing.T) {
	tests := []struct {
		name string
		row  CommandRow
		want string
	}{
		{name: "simple", row: CommandRow{Command: "/about credits"}, want: "/about credits"},
		{name: "uppercase lowered", row: CommandRow{Command: "  /ABOUT Credits  "}, want: "/about credits"},
		{name: "zero width stripped", row: CommandRow{Command: "/he\u200blp"}, want: "/help"},
		{name: "empty", row: CommandRow{}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rowPath(tt.row); got != tt.want {
				t.Fatalf("rowPath(%+v) = %q, want %q", tt.row, got, tt.want)
			}
		})
	}
}

func TestSameCommand(t *testing.T) {
	tests := []struct {
		name string
		a, b string
		want bool
	}{
		{name: "identical", a: "/about credits", b: "/about credits", want: true},
		{name: "case insensitive", a: "/ABOUT Credits", b: "/about credits", want: true},
		{name: "leading slashes ignored", a: "about credits", b: "///about credits", want: true},
		{name: "whitespace trimmed", a: "  /about credits  ", b: "/about credits", want: true},
		{name: "zero width normalized", a: "/ab\u200bout credits", b: "/about credits", want: true},
		{name: "different", a: "/about credits", b: "/about help", want: false},
		{name: "empty equal", a: "", b: "/", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sameCommand(tt.a, tt.b); got != tt.want {
				t.Fatalf("sameCommand(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.want)
			}
		})
	}
}

func TestRowSignature(t *testing.T) {
	tests := []struct {
		name string
		rows []CommandRow
		want string
	}{
		{name: "nil", rows: nil, want: ""},
		{name: "empty", rows: []CommandRow{}, want: ""},
		{
			name: "ids length prefixed",
			rows: []CommandRow{{ID: "abc"}, {ID: ""}, {ID: "xy"}},
			want: "3:abc|0:|2:xy|",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rowSignature(tt.rows); got != tt.want {
				t.Fatalf("rowSignature(%+v) = %q, want %q", tt.rows, got, tt.want)
			}
		})
	}
}

func TestBestRow(t *testing.T) {
	rows := []CommandRow{
		{Command: "/help", App: "Carl-bot", ID: "carl-help"},
		{Command: "/HELP", App: "OtherBot", ID: "other-help"},
		{Command: "/about credits", App: "Carl-bot", ID: "carl-about"},
	}
	tests := []struct {
		name string
		rows []CommandRow
		path string
		app  string
		want string // ID of expected row, "" for nil
	}{
		{name: "no rows", rows: nil, path: "/help", app: "", want: ""},
		{name: "exact match first", rows: rows, path: "/help", app: "", want: "carl-help"},
		{name: "app preference selects match", rows: rows, path: "/help", app: "OtherBot", want: "other-help"},
		{name: "app preference is case and space insensitive", rows: rows, path: "/help", app: "  OTHERBOT ", want: "other-help"},
		{name: "app fallback when app absent", rows: rows, path: "/help", app: "UnknownApp", want: "carl-help"},
		{name: "path normalization", rows: rows, path: "ABOUT credits", app: "", want: "carl-about"},
		{name: "no matching path", rows: rows, path: "/nope", app: "", want: ""},
		{name: "app ignored when path differs", rows: rows, path: "/about credits", app: "OtherBot", want: "carl-about"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := bestRow(tt.rows, tt.path, tt.app)
			if tt.want == "" {
				if got != nil {
					t.Fatalf("bestRow = %+v, want nil", got)
				}
				return
			}
			if got == nil {
				t.Fatalf("bestRow = nil, want row %q", tt.want)
			}
			if got.ID != tt.want {
				t.Fatalf("bestRow ID = %q, want %q", got.ID, tt.want)
			}
		})
	}
}

func TestBestRowReturnsCopy(t *testing.T) {
	rows := []CommandRow{{Command: "/help", ID: "orig"}}
	got := bestRow(rows, "/help", "")
	if got == nil {
		t.Fatal("bestRow returned nil")
	}
	got.ID = "mutated"
	if rows[0].ID != "orig" {
		t.Fatalf("bestRow returned pointer into input slice; input mutated to %q", rows[0].ID)
	}
}

func TestSkeleton(t *testing.T) {
	tests := []struct {
		name       string
		text       string
		shortcodes bool
		want       string
	}{
		{name: "removes whitespace", text: " a b\tc\nd ", shortcodes: false, want: "abcd"},
		{name: "removes control separators", text: "a\x1cb\x1f", shortcodes: false, want: "ab"},
		{name: "drops emoji by default", text: "hi \U0001f600 there", shortcodes: false, want: "hithere"},
		{name: "drops symbol emoji and variation selector", text: "x\u2600\uFE0Fy", shortcodes: false, want: "xy"},
		{name: "emoji kept in shortcode mode", text: "hi \U0001f600", shortcodes: true, want: "hi\U0001f600"},
		{name: "drops shortcodes in shortcode mode", text: "a:smile:b :+1: c", shortcodes: true, want: "abc"},
		{name: "shortcode regex not matching invalid", text: "a:smile b:c", shortcodes: true, want: "a:smileb:c"},
		{name: "empty", text: "", shortcodes: false, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := skeleton(tt.text, tt.shortcodes); got != tt.want {
				t.Fatalf("skeleton(%q, %v) = %q, want %q", tt.text, tt.shortcodes, got, tt.want)
			}
		})
	}
}

func TestIsDigits(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"", false},
		{"123", true},
		{"12a", false},
		{"-1", false},
		{" 1", false},
		{"\u0661\u0662", true}, // Arabic-Indic digits count via unicode.IsDigit
	}
	for _, tt := range tests {
		if got := isDigits(tt.in); got != tt.want {
			t.Errorf("isDigits(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestValueString(t *testing.T) {
	tests := []struct {
		name string
		in   any
		want string
	}{
		{"nil", nil, ""},
		{"string", "hello", "hello"},
		{"int", 42, "42"},
		{"int64", int64(7), "7"},
		{"bool", true, "true"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := valueString(tt.in); got != tt.want {
				t.Fatalf("valueString(%v) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestInteractionUserID(t *testing.T) {
	tests := []struct {
		name   string
		in     map[string]any
		want   string
		wantOK bool
	}{
		{name: "string id", in: map[string]any{"user": map[string]any{"id": "123"}}, want: "123", wantOK: true},
		{name: "numeric id", in: map[string]any{"user": map[string]any{"id": 123}}, want: "123", wantOK: true},
		{name: "nil map", in: nil, want: "", wantOK: false},
		{name: "missing user", in: map[string]any{}, want: "", wantOK: false},
		{name: "nil user", in: map[string]any{"user": nil}, want: "", wantOK: false},
		{name: "wrong user type", in: map[string]any{"user": "bad"}, want: "", wantOK: false},
		{name: "missing id", in: map[string]any{"user": map[string]any{}}, want: "", wantOK: false},
		{name: "nil id", in: map[string]any{"user": map[string]any{"id": nil}}, want: "", wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := interactionUserID(tt.in)
			if got != tt.want || ok != tt.wantOK {
				t.Fatalf("interactionUserID(%v) = (%q, %v), want (%q, %v)", tt.in, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestReprString(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"hello", "'hello'"},
		{"", "''"},
		{"it's", "'it\\'s'"},
		{"a\\b", "'a\\\\b'"},
		{"a\nb\rc\td", "'a\\nb\\rc\\td'"},
	}
	for _, tt := range tests {
		if got := reprString(tt.in); got != tt.want {
			t.Errorf("reprString(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestRowsOf(t *testing.T) {
	if got := rowsOf(nil); got == nil || len(got) != 0 {
		t.Fatalf("rowsOf(nil) = %#v, want empty non-nil slice", got)
	}
	if got := rowsOf(&listboxData{}); got == nil || len(got) != 0 {
		t.Fatalf("rowsOf(empty) = %#v, want empty non-nil slice", got)
	}
	rows := []CommandRow{{Command: "/a"}}
	if got := rowsOf(&listboxData{Rows: rows}); !reflect.DeepEqual(got, rows) {
		t.Fatalf("rowsOf = %#v, want %#v", got, rows)
	}
}

func TestReplyFromMessage(t *testing.T) {
	msg := discord.Message{ID: "1", Content: "hi"}
	got := replyFromMessage(msg)
	if got == nil || got.ID != msg.ID || got.Content != msg.Content {
		t.Fatalf("replyFromMessage = %#v, want Message %#v", got, msg)
	}
	if got.Match != "" || got.Interaction != nil || got.Ephemeral || got.Text != "" {
		t.Fatalf("replyFromMessage set unexpected fields: %#v", got)
	}
}

func TestNormalizeQuery(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"/", "/"},
		{" / ", "/"},
		{"ping", "/ping"},
		{"/ping", "/ping"},
		{"  /about credits  ", "/about credits"},
	}
	for _, tt := range tests {
		if got := normalizeQuery(tt.in); got != tt.want {
			t.Errorf("normalizeQuery(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
	for _, q := range []string{"", "   ", "/", " / "} {
		if got := SlashCommands(nil, q); len(got) != 0 {
			t.Errorf("SlashCommands(nil, %q) = %#v, want empty", q, got)
		}
	}
}
