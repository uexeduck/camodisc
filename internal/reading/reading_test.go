package reading

import (
	"testing"

	"github.com/uexeduck/camodisc/internal/discord"
)

func TestResolveAuthorsSharesAcrossGroup(t *testing.T) {
	// Newest first: the group's first message carries the author, the
	// continuation has only author_ref and must inherit it.
	msgs := []domMessage{
		{ID: "3", Author: "alice", Content: "third"},
		{ID: "2", Author: "", AuthorRef: "3", Content: "second"},
		{ID: "1", Author: "", AuthorRef: "3", Content: "first"},
	}
	got := resolveAuthors(msgs)
	for _, m := range got {
		if m.Author != "alice" {
			t.Errorf("msg %s author = %q, want alice", m.ID, m.Author)
		}
	}
}

func TestResolveAuthorsDoesNotOverwriteKnownAuthor(t *testing.T) {
	msgs := []domMessage{
		{ID: "2", Author: "alice"},
		{ID: "1", Author: "bob", AuthorRef: "2"},
	}
	got := resolveAuthors(msgs)
	if got[1].Author != "bob" {
		t.Errorf("known author overwritten: %q", got[1].Author)
	}
}

func TestResolveAuthorsEmpty(t *testing.T) {
	if got := resolveAuthors(nil); len(got) != 0 {
		t.Errorf("nil input returned %v", got)
	}
	if got := resolveAuthors([]domMessage{}); len(got) != 0 {
		t.Errorf("empty input returned %v", got)
	}
}

func TestResolveAuthorsUnknownRefStaysEmpty(t *testing.T) {
	msgs := []domMessage{{ID: "1", AuthorRef: "999"}}
	got := resolveAuthors(msgs)
	if got[0].Author != "" {
		t.Errorf("author = %q, want empty", got[0].Author)
	}
}

func TestNormalizeChannelTitle(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"Message #notes", "#notes"},
		{"message   #notes  ", "#notes"},
		{"  Message\t#general\n", "#general"},
		{"#notes", "#notes"},
		{"", ""},
		{"   ", ""},
		{"Message ", "Message"},
		{"Message", "Message"},
		{"Message  #notes", "#notes"},
	}
	for _, c := range cases {
		if got := normalizeChannelTitle(c.in); got != c.want {
			t.Errorf("normalizeChannelTitle(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestOnChannelURLs(t *testing.T) {
	sameChain := []struct {
		current, url string
		want         bool
	}{
		{
			"https://discord.com/channels/111/222?foo=bar",
			"https://discord.com/channels/111/222/",
			true,
		},
		{
			"https://discord.com/channels/111/333",
			"https://discord.com/channels/111/222",
			false,
		},
		{
			"https://discord.com/channels/999/222",
			"https://discord.com/channels/111/222",
			false,
		},
		{
			"https://example.test/page/?a=1",
			"https://example.test/page",
			true,
		},
		{
			"https://example.test/other",
			"https://example.test/page",
			false,
		},
	}
	for _, c := range sameChain {
		if got := onChannelURLs(c.current, c.url); got != c.want {
			t.Errorf("onChannelURLs(%q, %q) = %v, want %v", c.current, c.url, got, c.want)
		}
	}
}

func TestReadyForRead(t *testing.T) {
	cases := []struct {
		name                                         string
		composer, list, rendered, onChannel, require bool
		want                                         bool
	}{
		{"composer present required", true, false, false, false, true, true},
		{"composer absent required", false, true, true, true, true, false},
		{"read-only channel accepted", false, true, true, true, false, true},
		{"optional composer present", true, false, false, false, false, true},
		{"optional list not rendered", false, true, false, true, false, false},
		{"optional list wrong channel", false, true, true, false, false, false},
		{"optional list absent", false, false, true, true, false, false},
	}
	for _, c := range cases {
		got := readyForRead(c.composer, c.list, c.rendered, c.onChannel, c.require)
		if got != c.want {
			t.Errorf("%s: readyForRead(%v, %v, %v, %v, %v) = %v, want %v",
				c.name, c.composer, c.list, c.rendered, c.onChannel, c.require, got, c.want)
		}
	}
}

func TestPostGotoComposerWait(t *testing.T) {
	cases := []struct {
		name      string
		rendered  bool
		onChannel bool
		elapsedMs int
		leftMs    int
		want      int
	}{
		{"slow mount extends to 30s total", true, true, 8000, 40000, 22000},
		{"cap reached", true, true, 30000, 40000, 0},
		{"past cap", true, true, 35000, 40000, 0},
		{"bounded by budget", true, true, 8000, 5000, 5000},
		{"not rendered fast path", false, true, 8000, 40000, 0},
		{"wrong channel fast path", true, false, 8000, 40000, 0},
	}
	for _, c := range cases {
		got := postGotoComposerWait(c.rendered, c.onChannel, c.elapsedMs, c.leftMs)
		if got != c.want {
			t.Errorf("%s: postGotoComposerWait(%v, %v, %d, %d) = %d, want %d",
				c.name, c.rendered, c.onChannel, c.elapsedMs, c.leftMs, got, c.want)
		}
	}
}

func TestDOMToMessage(t *testing.T) {
	d := domMessage{
		ID:              "42",
		Author:          "examplebot",
		AuthorID:        "7",
		Content:         "",
		Timestamp:       "2026-01-02T03:04:05.000Z",
		EditedTimestamp: "",
		Avatar:          "https://cdn/a",
		Attachments:     []discord.Attachment{{Filename: "build.log", URL: "https://cdn/b"}},
		Embeds: []discord.Embed{{
			Title:       "t",
			Description: "Hello!",
			Author:      "CI",
			URL:         "https://ci",
			Fields:      []discord.EmbedField{{Name: "Uptime", Value: "3 days"}},
		}},
		Reactions: []discord.Reaction{},
		Source:    "dom",
	}
	msg := domToMessage(d)
	if msg.ID != "42" || msg.Author != "examplebot" || msg.AuthorID != "7" ||
		msg.Timestamp != d.Timestamp || msg.Avatar != d.Avatar || msg.Source != "dom" {
		t.Errorf("unexpected message: %#v", msg)
	}
	if len(msg.Attachments) != 1 || msg.Attachments[0].Filename != "build.log" {
		t.Errorf("attachments = %#v", msg.Attachments)
	}
	if len(msg.Embeds) != 1 || msg.Embeds[0].Description != "Hello!" ||
		len(msg.Embeds[0].Fields) != 1 || msg.Embeds[0].Fields[0].Name != "Uptime" {
		t.Errorf("embeds = %#v", msg.Embeds)
	}
	if msg.Reactions == nil || len(msg.Reactions) != 0 {
		t.Errorf("reactions must be non-nil empty: %#v", msg.Reactions)
	}
}

func TestTailLimit(t *testing.T) {
	items := []int{1, 2, 3, 4, 5}
	cases := []struct {
		limit int
		want  []int
	}{
		{2, []int{4, 5}},
		{9, []int{1, 2, 3, 4, 5}},
		{0, []int{1, 2, 3, 4, 5}},
		{-2, []int{3, 4, 5}},
		{-9, []int{}},
	}
	for _, c := range cases {
		got := tailLimit(items, c.limit)
		if len(got) != len(c.want) {
			t.Errorf("tailLimit(%d) = %v, want %v", c.limit, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("tailLimit(%d) = %v, want %v", c.limit, got, c.want)
				break
			}
		}
	}
}
