// Package export writes a channel's messages out as JSON or Markdown.
package export

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/utils"
)

// Meta is the summary header shared by the JSON and Markdown exporters.
//
// Fields that Python leaves as None are pointers so they marshal as JSON null.
type Meta struct {
	Title      *string  `json:"title"`
	URL        *string  `json:"url"`
	ExportedAt string   `json:"exported_at"`
	Count      int      `json:"count"`
	First      *string  `json:"first"`
	Last       *string  `json:"last"`
	Authors    []string `json:"authors"`
}

// ExportMeta builds the summary fields shared by the JSON and Markdown
// exporters.
func ExportMeta(msgs []discord.Message, title, url *string) Meta {
	var stamps []string
	authors := make(map[string]struct{}, len(msgs))
	for i := range msgs {
		m := &msgs[i]
		if m.Timestamp != "" {
			stamps = append(stamps, m.Timestamp)
		}
		author := m.Author
		if author == "" {
			author = "?"
		}
		authors[author] = struct{}{}
	}
	names := make([]string, 0, len(authors))
	for author := range authors {
		names = append(names, author)
	}
	sort.Strings(names)

	meta := Meta{
		Title:      title,
		URL:        url,
		ExportedAt: time.Now().Format("2006-01-02T15:04:05"),
		Count:      len(msgs),
		Authors:    names,
	}
	if len(stamps) > 0 {
		first := stamps[0]
		last := stamps[len(stamps)-1]
		meta.First = &first
		meta.Last = &last
	}
	return meta
}

// MessagesToJSON renders messages as JSON with 2-space indentation.
//
// With a non-nil meta the result is an archive object carrying both the
// summary and the messages; with nil it is a plain list, which is easier to
// pipe into other tools.
func MessagesToJSON(msgs []discord.Message, meta any) (string, error) {
	indent := 2
	return MessagesToJSONIndent(msgs, meta, &indent)
}

// MessagesToJSONIndent is MessagesToJSON with a custom indentation width.
// A nil indent matches Python's json.dumps(indent=None): compact output.
func MessagesToJSONIndent(msgs []discord.Message, meta any, indent *int) (string, error) {
	if msgs == nil {
		msgs = []discord.Message{}
	}
	var payload any
	if meta == nil {
		payload = msgs
	} else {
		payload = struct {
			Meta     any               `json:"meta"`
			Messages []discord.Message `json:"messages"`
		}{Meta: meta, Messages: msgs}
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	// Python's json.dumps(ensure_ascii=False) leaves <, > and & alone.
	enc.SetEscapeHTML(false)
	if indent != nil && *indent > 0 {
		enc.SetIndent("", strings.Repeat(" ", *indent))
	}
	if err := enc.Encode(payload); err != nil {
		return "", err
	}
	// Encoder.Encode appends a newline; json.dumps does not.
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

// MessagesToMarkdown renders messages as readable Markdown, grouped by day.
//
// Message bodies are written as-is rather than escaped, so the export stays
// readable; if you need byte-exact text (or mention markup), use the JSON
// export instead.
func MessagesToMarkdown(msgs []discord.Message, meta *Meta) string {
	if meta == nil {
		generated := ExportMeta(msgs, nil, nil)
		meta = &generated
	}
	var lines []string

	title := "channel export"
	if meta.Title != nil && *meta.Title != "" {
		title = *meta.Title
	}
	lines = append(lines, "# "+title, "")
	if meta.URL != nil && *meta.URL != "" {
		lines = append(lines, "- source: "+*meta.URL)
	}
	lines = append(lines, "- messages: "+strconv.Itoa(meta.Count))
	if meta.First != nil && meta.Last != nil && *meta.First != "" && *meta.Last != "" {
		lines = append(lines, "- range: "+utils.MDStamp(*meta.First)+" to "+utils.MDStamp(*meta.Last)+" (UTC)")
	}
	lines = append(lines, "- exported: "+meta.ExportedAt, "", "---", "")

	currentDay := ""
	var hasDay bool
	for i := range msgs {
		msg := &msgs[i]
		ts := msg.Timestamp
		day := firstRunes(ts, 10)
		if day != "" && (!hasDay || day != currentDay) {
			currentDay = day
			hasDay = true
			lines = append(lines, "## "+day, "")
		}

		author := msg.Author
		if author == "" {
			author = "?"
		}
		header := "**" + author + "** - " + fromRunes(utils.MDStamp(ts), 11)
		if msg.EditedTimestamp != "" {
			header += " (edited)"
		}
		lines = append(lines, header)

		body := strings.TrimSpace(msg.Content)
		if body != "" {
			lines = append(lines, pySplitLines(body)...)
		} else {
			lines = append(lines, "*(no text)*")
		}

		for _, att := range msg.Attachments {
			lines = append(lines, "[attachment] "+att.Filename)
		}

		// Bot messages are usually an embed with no text, so the embed is what
		// an archive has to carry or the message reads as empty.
		for _, embed := range msg.Embeds {
			label := embed.Title
			if label == "" {
				label = embed.Author
			}
			if label == "" {
				label = "embed"
			}
			description := strings.Join(strings.Fields(embed.Description), " ")
			line := "[embed] " + label
			if description != "" {
				line += " - " + description
			}
			lines = append(lines, line)
			for _, field := range embed.Fields {
				value := strings.Join(strings.Fields(field.Value), " ")
				lines = append(lines, "[embed] "+field.Name+": "+value)
			}
		}

		if len(msg.Reactions) > 0 {
			rendered := make([]string, len(msg.Reactions))
			for i, r := range msg.Reactions {
				rendered[i] = r.Emoji + " x" + strconv.Itoa(r.Count)
			}
			lines = append(lines, "[reactions] "+strings.Join(rendered, "  "))
		}

		lines = append(lines, "")
	}

	return strings.Join(lines, "\n")
}

// Source supplies the messages and title for ExportChannel. An adapter over
// the discord package's page-backed helpers implements it; keeping it an
// interface lets export be tested without a browser.
type Source interface {
	// ReadHistory pages the rendered channel. A nil url means export whatever
	// the page is showing right now without navigating.
	ReadHistory(url *string, limit *int) ([]discord.Message, error)
	// APIHistory walks the REST history for a channel id or URL.
	APIHistory(channelOrURL string, limit int) ([]discord.Message, error)
	// ChannelTitle is a best-effort channel name; empty means unknown.
	ChannelTitle() string
}

// Options are the optional knobs for ExportChannel, mirroring the keyword
// arguments of the Python function.
type Options struct {
	// Format overrides the file extension ("md", "json", "markdown",
	// "mdown"). Empty infers it from the path, defaulting to "md".
	Format string
	// Limit keeps the most recent N messages; nil writes the whole history.
	// A value <= 0 exports no messages without touching the source.
	Limit *int
	// Source picks where messages come from: "dom" (default) or "api".
	Source string
	// Title overrides the channel title; empty falls back to the source's
	// channel title, then to the channel id or URL.
	Title *string
	// Navigate controls whether the DOM source opens channelOrURL first.
	// nil defaults to true; false exports the page's current contents.
	Navigate *bool
}

// Result is what ExportChannel reports about the written file.
type Result struct {
	Path   string `json:"path"`
	Format string `json:"format"`
	Count  int    `json:"count"`
	Bytes  int    `json:"bytes"`
	Title  string `json:"title"`
	Source string `json:"source"`
}

// ExportChannel writes a channel's messages to a JSON or Markdown file.
//
// Format is inferred from the file extension when not given. Limit keeps the
// most recent N messages; without it the whole history is written. Source
// picks the DOM reader ("dom") or the REST history ("api"). With Navigate
// false, whatever the page is showing right now is exported and no URL is
// opened.
func ExportChannel(src Source, channelOrURL, path string, opts Options) (Result, error) {
	resolved := opts.Format
	if resolved == "" {
		resolved = pathSuffix(path)
		if resolved == "" {
			resolved = "md"
		}
	}
	resolved = strings.ToLower(resolved)
	if resolved == "markdown" || resolved == "mdown" {
		resolved = "md"
	}
	if resolved != "md" && resolved != "json" {
		return Result{}, fmt.Errorf(
			"format must be 'md' or 'json' (or use a .md/.json path), got %s",
			pyRepr(opts.Format),
		)
	}

	source := opts.Source
	if source == "" {
		source = "dom"
	}
	if source != "dom" && source != "api" {
		return Result{}, fmt.Errorf("source must be 'dom' or 'api', got %s", pyRepr(source))
	}

	var msgs []discord.Message
	var err error
	switch {
	case opts.Limit != nil && *opts.Limit <= 0:
		msgs = []discord.Message{}
	case source == "api":
		limit := 1000
		if opts.Limit != nil {
			limit = *opts.Limit
		}
		msgs, err = src.APIHistory(channelOrURL, limit)
		if err != nil {
			return Result{}, err
		}
	default:
		navigate := true
		if opts.Navigate != nil {
			navigate = *opts.Navigate
		}
		var url *string
		if navigate {
			url = &channelOrURL
		}
		msgs, err = src.ReadHistory(url, opts.Limit)
		if err != nil {
			return Result{}, err
		}
	}
	if msgs == nil {
		msgs = []discord.Message{}
	}

	resolvedTitle := ""
	if opts.Title != nil {
		resolvedTitle = *opts.Title
	}
	if resolvedTitle == "" {
		resolvedTitle = src.ChannelTitle()
	}
	if resolvedTitle == "" {
		resolvedTitle = channelOrURL
	}

	meta := ExportMeta(msgs, &resolvedTitle, &channelOrURL)
	var text string
	if resolved == "md" {
		text = MessagesToMarkdown(msgs, &meta)
	} else {
		text, err = MessagesToJSON(msgs, meta)
		if err != nil {
			return Result{}, err
		}
	}

	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		return Result{}, fmt.Errorf("write export %s: %w", path, err)
	}

	return Result{
		Path:   path,
		Format: resolved,
		Count:  len(msgs),
		Bytes:  len(text),
		Title:  resolvedTitle,
		Source: source,
	}, nil
}

// pathSuffix returns the file extension without its dot, matching how
// Python's Path.suffix behaves for the cases that matter here.
func pathSuffix(path string) string {
	base := filepath.Base(path)
	idx := strings.LastIndex(base, ".")
	if idx <= 0 || idx == len(base)-1 {
		return ""
	}
	return base[idx+1:]
}

// pyRepr formats a string the way Python's repr does for the simple
// identifiers that appear in validation errors; empty stands for None.
func pyRepr(s string) string {
	if s == "" {
		return "None"
	}
	escaped := strings.ReplaceAll(s, "\\", "\\\\")
	escaped = strings.ReplaceAll(escaped, "'", "\\'")
	return "'" + escaped + "'"
}

// firstRunes returns up to the first n runes of s.
func firstRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}

// fromRunes returns s from rune index start onward, or "" when start is past
// the end (matching Python's s[start:] slicing).
func fromRunes(s string, start int) string {
	runes := []rune(s)
	if start >= len(runes) {
		return ""
	}
	return string(runes[start:])
}

// pySplitLines mirrors Python's str.splitlines, which splits on \r\n, \r, \n
// and the other Unicode line boundaries while keeping empty lines.
func pySplitLines(s string) []string {
	runes := []rune(s)
	var lines []string
	start := 0
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch r {
		case '\n', '\v', '\f', '\x1c', '\x1d', '\x1e', '\u0085', '\u2028', '\u2029':
			lines = append(lines, string(runes[start:i]))
			start = i + 1
		case '\r':
			lines = append(lines, string(runes[start:i]))
			if i+1 < len(runes) && runes[i+1] == '\n' {
				i++
			}
			start = i + 1
		}
	}
	if start < len(runes) {
		lines = append(lines, string(runes[start:]))
	}
	return lines
}
