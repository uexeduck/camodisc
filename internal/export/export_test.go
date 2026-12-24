package export

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/uexeduck/camodisc/internal/discord"
)

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }

func TestExportMeta(t *testing.T) {
	title := "notes"
	url := "https://discord.com/channels/1/2"
	msgs := []discord.Message{
		{Author: "Bob", Timestamp: "2026-12-23T10:00:00+00:00"},
		{Author: "Alice", Timestamp: "2026-12-23T11:00:00+00:00"},
		{Author: "Alice", Timestamp: ""},
		{Author: "", Timestamp: "2026-12-24T09:30:00+00:00"},
	}

	meta := ExportMeta(msgs, &title, &url)
	if meta.Title == nil || *meta.Title != title {
		t.Errorf("Title = %v, want %q", meta.Title, title)
	}
	if meta.URL == nil || *meta.URL != url {
		t.Errorf("URL = %v, want %q", meta.URL, url)
	}
	if meta.Count != 4 {
		t.Errorf("Count = %d, want 4", meta.Count)
	}
	if meta.First == nil || *meta.First != "2026-12-23T10:00:00+00:00" {
		t.Errorf("First = %v", meta.First)
	}
	if meta.Last == nil || *meta.Last != "2026-12-24T09:30:00+00:00" {
		t.Errorf("Last = %v", meta.Last)
	}
	wantAuthors := []string{"?", "Alice", "Bob"}
	if !reflect.DeepEqual(meta.Authors, wantAuthors) {
		t.Errorf("Authors = %v, want %v", meta.Authors, wantAuthors)
	}
	if _, err := time.Parse("2006-01-02T15:04:05", meta.ExportedAt); err != nil {
		t.Errorf("ExportedAt %q not in ISO seconds form: %v", meta.ExportedAt, err)
	}
}

func TestExportMetaNoStamps(t *testing.T) {
	meta := ExportMeta(nil, nil, nil)
	if meta.Count != 0 {
		t.Errorf("Count = %d, want 0", meta.Count)
	}
	if meta.First != nil || meta.Last != nil {
		t.Errorf("First/Last = %v/%v, want nil/nil", meta.First, meta.Last)
	}
	if meta.Authors == nil || len(meta.Authors) != 0 {
		t.Errorf("Authors = %#v, want empty non-nil slice", meta.Authors)
	}
}

func sampleMessages() []discord.Message {
	return []discord.Message{
		{
			ID:        "1",
			Author:    "Alice",
			AuthorID:  "a1",
			Content:   "hello **world** <tag> & more",
			Timestamp: "2026-12-23T10:00:00.000000+00:00",
			Avatar:    "https://cdn.example/a.png",
		},
		{
			ID:              "2",
			Author:          "Bob",
			AuthorID:        "b1",
			Content:         "",
			Timestamp:       "2026-12-23T11:05:00+00:00",
			EditedTimestamp: "2026-12-23T11:06:00+00:00",
			Attachments: []discord.Attachment{
				{Filename: "build.log", URL: "https://cdn.example/build.log?sig=x", Size: 42},
			},
			Reactions: []discord.Reaction{
				{Emoji: "👍", Count: 2},
				{Emoji: "🎉", Count: 1},
			},
		},
	}
}

func TestMessagesToMarkdownGolden(t *testing.T) {
	msgs := []discord.Message{
		{
			Author:    "Alice",
			Content:   "  hello **world**\nsecond line  ",
			Timestamp: "2026-12-23T10:00:00.000000+00:00",
		},
		{
			Author:          "Bob",
			Content:         "",
			Timestamp:       "2026-12-23T11:05:00+00:00",
			EditedTimestamp: "2026-12-23T11:06:00+00:00",
			Attachments:     []discord.Attachment{{Filename: "build.log"}},
			Reactions: []discord.Reaction{
				{Emoji: "👍", Count: 2},
				{Emoji: "🎉", Count: 1},
			},
		},
		{
			Author:    "",
			Content:   "   \n  ",
			Timestamp: "2026-12-24T09:00:00.000000+00:00",
			Embeds: []discord.Embed{
				{
					Title:       "examplebot",
					Description: "  Uptime:   3 days\n\nstatus OK ",
					Fields: []discord.EmbedField{
						{Name: "Uptime", Value: "3   days"},
					},
				},
				{Author: "bot-author"},
				{Description: ""},
			},
		},
		{
			Author:    "Alice",
			Content:   "crlf\r\nnext\rlast",
			Timestamp: "2026-12-24T09:30:00+00:00",
		},
	}
	meta := Meta{
		Title:      strPtr("notes"),
		URL:        strPtr("https://discord.com/channels/1/2"),
		ExportedAt: "2026-12-24T02:41:59",
		Count:      4,
		First:      strPtr("2026-12-23T10:00:00.000000+00:00"),
		Last:       strPtr("2026-12-24T09:30:00+00:00"),
		Authors:    []string{"?", "Alice", "Bob"},
	}

	want := "# notes\n" +
		"\n" +
		"- source: https://discord.com/channels/1/2\n" +
		"- messages: 4\n" +
		"- range: 2026-12-23 10:00 to 2026-12-24 09:30 (UTC)\n" +
		"- exported: 2026-12-24T02:41:59\n" +
		"\n" +
		"---\n" +
		"\n" +
		"## 2026-12-23\n" +
		"\n" +
		"**Alice** - 10:00\n" +
		"hello **world**\n" +
		"second line\n" +
		"\n" +
		"**Bob** - 11:05 (edited)\n" +
		"*(no text)*\n" +
		"[attachment] build.log\n" +
		"[reactions] 👍 x2  🎉 x1\n" +
		"\n" +
		"## 2026-12-24\n" +
		"\n" +
		"**?** - 09:00\n" +
		"*(no text)*\n" +
		"[embed] examplebot - Uptime: 3 days status OK\n" +
		"[embed] Uptime: 3 days\n" +
		"[embed] bot-author\n" +
		"[embed] embed\n" +
		"\n" +
		"**Alice** - 09:30\n" +
		"crlf\n" +
		"next\n" +
		"last\n"

	got := MessagesToMarkdown(msgs, &meta)
	if got != want {
		t.Errorf("MessagesToMarkdown mismatch\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestMessagesToMarkdownDefaultMeta(t *testing.T) {
	msgs := []discord.Message{
		{Author: "Alice", Content: "hi", Timestamp: "2026-12-23T10:00:00+00:00"},
	}
	got := MessagesToMarkdown(msgs, nil)
	lines := strings.Split(got, "\n")
	if lines[0] != "# channel export" {
		t.Errorf("title line = %q", lines[0])
	}
	if lines[1] != "" {
		t.Errorf("line 1 = %q, want blank", lines[1])
	}
	if lines[2] != "- messages: 1" {
		t.Errorf("count line = %q", lines[2])
	}
	if lines[3] != "- range: 2026-12-23 10:00 to 2026-12-23 10:00 (UTC)" {
		t.Errorf("range line = %q", lines[3])
	}
	if !strings.HasPrefix(lines[4], "- exported: ") {
		t.Errorf("exported line = %q", lines[4])
	}
	if lines[5] != "" || lines[6] != "---" || lines[7] != "" || lines[8] != "## 2026-12-23" {
		t.Errorf("section header lines = %#v", lines[5:9])
	}
	if strings.Contains(got, "- source:") {
		t.Errorf("unexpected source line in default metadata:\n%s", got)
	}
	if !strings.HasSuffix(got, "**Alice** - 10:00\nhi\n") {
		t.Errorf("message tail wrong:\n%s", got)
	}
}

func TestMessagesToMarkdownEmpty(t *testing.T) {
	got := MessagesToMarkdown(nil, nil)
	lines := strings.Split(got, "\n")
	wantPrefix := []string{"# channel export", "", "- messages: 0"}
	if !reflect.DeepEqual(lines[:3], wantPrefix) {
		t.Errorf("prefix = %#v, want %#v", lines[:3], wantPrefix)
	}
	if !strings.HasPrefix(lines[3], "- exported: ") {
		t.Errorf("exported line = %q", lines[3])
	}
	if len(lines) != 7 || lines[4] != "" || lines[5] != "---" || lines[6] != "" {
		t.Errorf("footer lines = %#v", lines[4:])
	}
}

func TestMessagesToJSONPlainList(t *testing.T) {
	msgs := sampleMessages()
	out, err := MessagesToJSON(msgs, nil)
	if err != nil {
		t.Fatalf("MessagesToJSON error: %v", err)
	}
	if strings.HasSuffix(out, "\n") {
		t.Errorf("output should not end with newline")
	}
	if !strings.Contains(out, "hello **world** <tag> & more") {
		t.Errorf("expected HTML chars to stay unescaped, got:\n%s", out)
	}

	var decoded []map[string]any
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, out)
	}
	if len(decoded) != 2 {
		t.Fatalf("decoded %d messages, want 2", len(decoded))
	}
	first := decoded[0]
	for _, key := range []string{
		"id", "author", "author_id", "content", "timestamp",
		"edited_timestamp", "avatar", "attachments", "embeds", "reactions",
	} {
		if _, ok := first[key]; !ok {
			t.Errorf("first message missing key %q in %v", key, first)
		}
	}
	if first["content"] != "hello **world** <tag> & more" {
		t.Errorf("content = %v", first["content"])
	}
	second := decoded[1]
	atts, ok := second["attachments"].([]any)
	if !ok || len(atts) != 1 {
		t.Fatalf("attachments = %#v", second["attachments"])
	}
	att := atts[0].(map[string]any)
	if att["filename"] != "build.log" || att["url"] != "https://cdn.example/build.log?sig=x" || att["size"] != float64(42) {
		t.Errorf("attachment = %v", att)
	}
	reactions, ok := second["reactions"].([]any)
	if !ok || len(reactions) != 2 {
		t.Fatalf("reactions = %#v", second["reactions"])
	}
	if r := reactions[0].(map[string]any); r["emoji"] != "👍" || r["count"] != float64(2) {
		t.Errorf("reaction = %v", r)
	}
}

func TestMessagesToJSONArchive(t *testing.T) {
	msgs := sampleMessages()
	title := "notes"
	url := "https://discord.com/channels/1/2"
	meta := ExportMeta(msgs, &title, &url)
	out, err := MessagesToJSON(msgs, meta)
	if err != nil {
		t.Fatalf("MessagesToJSON error: %v", err)
	}
	var decoded struct {
		Meta     map[string]any   `json:"meta"`
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, out)
	}
	for _, key := range []string{"title", "url", "exported_at", "count", "first", "last", "authors"} {
		if _, ok := decoded.Meta[key]; !ok {
			t.Errorf("meta missing key %q in %v", key, decoded.Meta)
		}
	}
	if decoded.Meta["title"] != "notes" || decoded.Meta["url"] != url {
		t.Errorf("meta title/url = %v / %v", decoded.Meta["title"], decoded.Meta["url"])
	}
	if decoded.Meta["count"] != float64(2) {
		t.Errorf("meta count = %v", decoded.Meta["count"])
	}
	if decoded.Meta["first"] != "2026-12-23T10:00:00.000000+00:00" ||
		decoded.Meta["last"] != "2026-12-23T11:05:00+00:00" {
		t.Errorf("meta first/last = %v / %v", decoded.Meta["first"], decoded.Meta["last"])
	}
	authors, _ := decoded.Meta["authors"].([]any)
	if !reflect.DeepEqual(authors, []any{"Alice", "Bob"}) {
		t.Errorf("meta authors = %#v", authors)
	}
	if len(decoded.Messages) != 2 {
		t.Errorf("messages len = %d", len(decoded.Messages))
	}
}

func TestMessagesToJSONEmpty(t *testing.T) {
	out, err := MessagesToJSON(nil, nil)
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if out != "[]" {
		t.Errorf("plain empty = %q, want []", out)
	}

	meta := ExportMeta(nil, nil, nil)
	out, err = MessagesToJSON(nil, meta)
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	var decoded struct {
		Meta     map[string]any   `json:"meta"`
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if decoded.Meta["title"] != nil || decoded.Meta["url"] != nil {
		t.Errorf("title/url = %v/%v, want null", decoded.Meta["title"], decoded.Meta["url"])
	}
	if decoded.Meta["first"] != nil || decoded.Meta["last"] != nil {
		t.Errorf("first/last = %v/%v, want null", decoded.Meta["first"], decoded.Meta["last"])
	}
	if decoded.Meta["count"] != float64(0) {
		t.Errorf("count = %v", decoded.Meta["count"])
	}
	authors, ok := decoded.Meta["authors"].([]any)
	if !ok || len(authors) != 0 {
		t.Errorf("authors = %#v, want []", decoded.Meta["authors"])
	}
	if decoded.Messages == nil || len(decoded.Messages) != 0 {
		t.Errorf("messages = %#v, want []", decoded.Messages)
	}
}

func TestMessagesToJSONIndentNil(t *testing.T) {
	msgs := []discord.Message{{ID: "1"}}
	out, err := MessagesToJSONIndent(msgs, nil, nil)
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if strings.Contains(out, "\n") {
		t.Errorf("compact output should be single line: %q", out)
	}
	var decoded []map[string]any
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if len(decoded) != 1 || decoded[0]["id"] != "1" {
		t.Errorf("decoded = %v", decoded)
	}
}

type fakeSource struct {
	readCalls  int
	readURL    *string
	readLimit  *int
	readResult []discord.Message
	readErr    error

	apiCalls   int
	apiChannel string
	apiLimit   int
	apiResult  []discord.Message
	apiErr     error

	title      string
	titleCalls int
}

func (f *fakeSource) ReadHistory(url *string, limit *int) ([]discord.Message, error) {
	f.readCalls++
	if url != nil {
		v := *url
		f.readURL = &v
	} else {
		f.readURL = nil
	}
	if limit != nil {
		v := *limit
		f.readLimit = &v
	} else {
		f.readLimit = nil
	}
	return f.readResult, f.readErr
}

func (f *fakeSource) APIHistory(channelOrURL string, limit int) ([]discord.Message, error) {
	f.apiCalls++
	f.apiChannel = channelOrURL
	f.apiLimit = limit
	return f.apiResult, f.apiErr
}

func (f *fakeSource) ChannelTitle() string {
	f.titleCalls++
	return f.title
}

func TestExportChannelMarkdownDOM(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.md")
	msgs := sampleMessages()
	src := &fakeSource{readResult: msgs, title: "general"}

	res, err := ExportChannel(src, "https://discord.com/channels/1/2", path, Options{})
	if err != nil {
		t.Fatalf("ExportChannel error: %v", err)
	}
	if src.readCalls != 1 || src.apiCalls != 0 {
		t.Errorf("calls read=%d api=%d", src.readCalls, src.apiCalls)
	}
	if src.readURL == nil || *src.readURL != "https://discord.com/channels/1/2" {
		t.Errorf("readURL = %v, want channel URL (default navigate=true)", src.readURL)
	}
	if src.readLimit != nil {
		t.Errorf("readLimit = %v, want nil", src.readLimit)
	}
	if src.titleCalls != 1 {
		t.Errorf("titleCalls = %d, want 1", src.titleCalls)
	}
	if res.Path != path || res.Format != "md" || res.Count != 2 || res.Title != "general" || res.Source != "dom" {
		t.Errorf("result = %+v", res)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read written file: %v", err)
	}
	if res.Bytes != len(body) {
		t.Errorf("result.Bytes = %d, file bytes = %d", res.Bytes, len(body))
	}
	text := string(body)
	for _, want := range []string{
		"# general\n",
		"- source: https://discord.com/channels/1/2\n",
		"- messages: 2\n",
		"- range: 2026-12-23 10:00 to 2026-12-23 11:05 (UTC)\n",
		"## 2026-12-23\n",
		"**Alice** - 10:00\n",
		"**Bob** - 11:05 (edited)\n",
		"[attachment] build.log\n",
		"[reactions] 👍 x2  🎉 x1\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("markdown missing %q\n%s", want, text)
		}
	}
}

func TestExportChannelNavigateFalseAndInferredFormat(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.JSON")
	msgs := sampleMessages()
	src := &fakeSource{readResult: msgs, title: "general"}

	res, err := ExportChannel(src, "123", path, Options{Navigate: boolPtr(false)})
	if err != nil {
		t.Fatalf("ExportChannel error: %v", err)
	}
	if src.readURL != nil {
		t.Errorf("readURL = %q, want nil when navigate=false", *src.readURL)
	}
	if res.Format != "json" || res.Count != 2 || res.Source != "dom" {
		t.Errorf("result = %+v", res)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read written file: %v", err)
	}
	var decoded struct {
		Meta     map[string]any   `json:"meta"`
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("invalid JSON file: %v", err)
	}
	if decoded.Meta["title"] != "general" || decoded.Meta["url"] != "123" {
		t.Errorf("meta title/url = %v / %v", decoded.Meta["title"], decoded.Meta["url"])
	}
	if len(decoded.Messages) != 2 {
		t.Errorf("messages len = %d", len(decoded.Messages))
	}
}

func TestExportChannelAPI(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "api.json")
	msgs := []discord.Message{{Author: "Alice", Content: "from api", Timestamp: "2026-12-23T10:00:00+00:00"}}
	src := &fakeSource{apiResult: msgs, title: "api-channel"}

	res, err := ExportChannel(src, "999", path, Options{Source: "api"})
	if err != nil {
		t.Fatalf("ExportChannel error: %v", err)
	}
	if src.apiCalls != 1 || src.readCalls != 0 {
		t.Errorf("calls api=%d read=%d", src.apiCalls, src.readCalls)
	}
	if src.apiChannel != "999" || src.apiLimit != 1000 {
		t.Errorf("api call channel=%q limit=%d, want 999/1000", src.apiChannel, src.apiLimit)
	}
	if res.Format != "json" || res.Source != "api" || res.Count != 1 || res.Title != "api-channel" {
		t.Errorf("result = %+v", res)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read written file: %v", err)
	}
	var decoded struct {
		Meta     map[string]any   `json:"meta"`
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("invalid JSON file: %v", err)
	}
	if len(decoded.Messages) != 1 || decoded.Messages[0]["content"] != "from api" {
		t.Errorf("messages = %v", decoded.Messages)
	}
}

func TestExportChannelAPILimit(t *testing.T) {
	dir := t.TempDir()
	src := &fakeSource{apiResult: nil, title: "ch"}
	limit := 50
	res, err := ExportChannel(src, "999", filepath.Join(dir, "out.md"), Options{Source: "api", Limit: &limit})
	if err != nil {
		t.Fatalf("ExportChannel error: %v", err)
	}
	if src.apiLimit != 50 {
		t.Errorf("api limit = %d, want 50", src.apiLimit)
	}
	if res.Count != 0 {
		t.Errorf("count = %d, want 0", res.Count)
	}
}

func TestExportChannelLimitNonPositive(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "empty.md")
	src := &fakeSource{title: "ch"}
	zero := 0
	res, err := ExportChannel(src, "123", path, Options{Limit: &zero})
	if err != nil {
		t.Fatalf("ExportChannel error: %v", err)
	}
	if src.readCalls != 0 || src.apiCalls != 0 {
		t.Errorf("source should not be called for limit<=0: read=%d api=%d", src.readCalls, src.apiCalls)
	}
	if res.Count != 0 || res.Format != "md" {
		t.Errorf("result = %+v", res)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read written file: %v", err)
	}
	if !strings.Contains(string(body), "- messages: 0\n") {
		t.Errorf("markdown missing zero count:\n%s", body)
	}
}

func TestExportChannelFormatAliases(t *testing.T) {
	dir := t.TempDir()
	for _, tt := range []struct {
		format string
		path   string
		want   string
	}{
		{"markdown", "out.json", "md"},
		{"mdown", "out.txt", "md"},
		{"MD", "out.json", "md"},
		{"JSON", "out.md", "json"},
		{"", "noext", "md"},
	} {
		src := &fakeSource{title: "ch"}
		path := filepath.Join(dir, tt.path)
		res, err := ExportChannel(src, "123", path, Options{Format: tt.format})
		if err != nil {
			t.Errorf("format %q: unexpected error: %v", tt.format, err)
			continue
		}
		if res.Format != tt.want {
			t.Errorf("format %q path %q -> %q, want %q", tt.format, tt.path, res.Format, tt.want)
		}
	}
}

func TestExportChannelValidationErrors(t *testing.T) {
	dir := t.TempDir()
	src := &fakeSource{title: "ch"}

	if _, err := ExportChannel(src, "123", filepath.Join(dir, "out.xml"), Options{}); err == nil {
		t.Errorf("expected error for .xml extension")
	} else if !strings.Contains(err.Error(), "format must be 'md' or 'json'") {
		t.Errorf("unexpected format error: %v", err)
	}
	if _, err := ExportChannel(src, "123", filepath.Join(dir, "out.md"), Options{Format: "xml"}); err == nil {
		t.Errorf("expected error for Format=xml")
	} else if !strings.Contains(err.Error(), "'xml'") {
		t.Errorf("unexpected format error text: %v", err)
	}
	if _, err := ExportChannel(src, "123", filepath.Join(dir, "out.md"), Options{Source: "bogus"}); err == nil {
		t.Errorf("expected error for Source=bogus")
	} else if !strings.Contains(err.Error(), "source must be 'dom' or 'api'") || !strings.Contains(err.Error(), "'bogus'") {
		t.Errorf("unexpected source error: %v", err)
	}
}

func TestExportChannelTitlePrecedence(t *testing.T) {
	dir := t.TempDir()

	src := &fakeSource{title: "from-source"}
	res, err := ExportChannel(src, "123", filepath.Join(dir, "a.md"), Options{Title: strPtr("custom")})
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if res.Title != "custom" || src.titleCalls != 0 {
		t.Errorf("title=%q titleCalls=%d, want custom/0", res.Title, src.titleCalls)
	}

	src = &fakeSource{title: ""}
	res, err = ExportChannel(src, "https://discord.com/channels/1/2", filepath.Join(dir, "b.md"), Options{})
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if res.Title != "https://discord.com/channels/1/2" || src.titleCalls != 1 {
		t.Errorf("title=%q titleCalls=%d, want channel fallback", res.Title, src.titleCalls)
	}
}

func TestExportChannelSourceError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.md")
	src := &fakeSource{readErr: errors.New("boom")}
	if _, err := ExportChannel(src, "123", path, Options{}); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("err = %v, want boom", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("file should not be written on source error; stat err = %v", err)
	}

	src = &fakeSource{apiErr: errors.New("api boom")}
	if _, err := ExportChannel(src, "123", path, Options{Source: "api"}); err == nil || !strings.Contains(err.Error(), "api boom") {
		t.Errorf("err = %v, want api boom", err)
	}
}

func TestExportChannelWriteError(t *testing.T) {
	src := &fakeSource{title: "ch"}
	path := filepath.Join(t.TempDir(), "missing-dir", "out.md")
	if _, err := ExportChannel(src, "123", path, Options{}); err == nil {
		t.Errorf("expected write error for missing directory")
	}
}
