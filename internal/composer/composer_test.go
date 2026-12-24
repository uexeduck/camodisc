package composer

import (
	"testing"

	"github.com/uexeduck/camodisc/internal/utils"
)

func TestSkeleton(t *testing.T) {
	cases := []struct {
		name       string
		text       string
		shortcodes bool
		want       string
	}{
		{
			name:       "raw text strips emoji",
			text:       "hello 🐢 world",
			shortcodes: false,
			want:       "helloworld",
		},
		{
			name:       "composer text strips turtle shortcode",
			text:       "hello :turtle: world",
			shortcodes: true,
			want:       "helloworld",
		},
		{
			name:       "raw text keeps shortcode literal",
			text:       "hello :turtle: world",
			shortcodes: false,
			want:       "hello:turtle:world",
		},
		{
			name:       "composer text without shortcodes keeps emoji",
			text:       "hello 🐢 world",
			shortcodes: true,
			want:       "hello🐢world",
		},
		{
			name:       "shortcode allows digits plus underscore hyphen",
			text:       "a :+1: b :a_b-c9: c",
			shortcodes: true,
			want:       "abc",
		},
		{
			name:       "strips newlines tabs and unicode spaces",
			text:       " a\tb\nc\u00a0d\u3000e\x1cf ",
			shortcodes: false,
			want:       "abcdef",
		},
		{
			name:       "variation selector and heart emoji stripped",
			text:       "love ❤️ and 👋",
			shortcodes: false,
			want:       "loveand",
		},
		{
			name:       "slate padding newlines stripped",
			text:       "hi\n:turtle:\n\n",
			shortcodes: true,
			want:       "hi",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := skeleton(tc.text, tc.shortcodes); got != tc.want {
				t.Fatalf("skeleton(%q, %v) = %q, want %q", tc.text, tc.shortcodes, got, tc.want)
			}
		})
	}
}

func TestEmojiCount(t *testing.T) {
	cases := []struct {
		name string
		text string
		want int
	}{
		{"plain ascii", "hello world", 0},
		{"shortcode is not emoji", "hello :turtle: world", 0},
		{"single turtle", "hello 🐢", 1},
		{"two turtles adjacent form one run of two", "🐢🐢", 2},
		{"emoji in two runs", "🐢 hi 🐢", 2},
		{"heart with variation selector counts both code points", "❤️", 2},
		{"zwj gap splits runs", "👨\u200d👩\u200d👧", 3},
		{"regional indicators", "🇺🇸", 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := emojiCount(tc.text); got != tc.want {
				t.Fatalf("emojiCount(%q) = %d, want %d", tc.text, got, tc.want)
			}
		})
	}
}

func TestComposerMatches(t *testing.T) {
	cases := []struct {
		name   string
		target string
		typed  string
		exact  bool
		want   bool
	}{
		{
			name:   "exact plain single-line equality",
			target: "hello world",
			typed:  "hello world",
			exact:  true,
			want:   true,
		},
		{
			name:   "exact rejects trailing whitespace",
			target: "hello world",
			typed:  "hello world ",
			exact:  true,
			want:   false,
		},
		{
			name:   "exact rejects emoji rewritten to shortcode",
			target: "hello 🐢",
			typed:  "hello\n:turtle:\n\n",
			exact:  true,
			want:   false,
		},
		{
			name:   "non-exact accepts emoji as padded turtle shortcode",
			target: "hello 🐢",
			typed:  "hello\n:turtle:\n\n",
			exact:  false,
			want:   true,
		},
		{
			name:   "non-exact rejects dropped emoji",
			target: "hello 🐢",
			typed:  "hello",
			exact:  false,
			want:   false,
		},
		{
			name:   "non-exact rejects extra shortcode",
			target: "hello",
			typed:  "hello :turtle:",
			exact:  false,
			want:   false,
		},
		{
			name:   "non-exact accepts extra trailing newline for multiline",
			target: "line one\nline two",
			typed:  "line one\nline two\n",
			exact:  false,
			want:   true,
		},
		{
			name:   "non-exact rejects concatenated lines",
			target: "line one\nline two",
			typed:  "line one line two",
			exact:  false,
			want:   false,
		},
		{
			name:   "non-exact rejects typed shortcode where target had literal shortcode",
			target: "a :turtle: b",
			typed:  "a :turtle: b",
			exact:  false,
			want:   false,
		},
		{
			name:   "non-exact treats unicode nbsp as whitespace",
			target: "a\u00a0b",
			typed:  "a b",
			exact:  false,
			want:   true,
		},
		{
			name:   "norm removes zero-width junk from raw and composer text",
			target: utils.Norm("  \u200bhi there\u200b  "),
			typed:  utils.Norm("hi there"),
			exact:  true,
			want:   true,
		},
		{
			name:   "norm difference still caught",
			target: utils.Norm("hi there\u200b"),
			typed:  utils.Norm("hi  there"),
			exact:  true,
			want:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ComposerMatches(tc.target, tc.typed, tc.exact); got != tc.want {
				t.Fatalf(
					"ComposerMatches(%q, %q, %v) = %v, want %v",
					tc.target, tc.typed, tc.exact, got, tc.want,
				)
			}
		})
	}
}
