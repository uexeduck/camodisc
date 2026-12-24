package discord

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFlattenAPIMessageBotEmbedOnly(t *testing.T) {
	raw := APIMessage{
		ID:        "9007199254740993",
		Type:      0,
		Timestamp: "2026-01-02T03:04:05.000000+00:00",
		Author: &APIAuthor{
			ID:       "111",
			Username: "BuildBot",
			Bot:      true,
		},
		Content: "",
		Embeds: []APIEmbed{{
			Title:       "Deploy finished",
			Description: "All green",
			URL:         "https://ci.example.com/build/7",
			Type:        "rich",
			Author:      &APIEmbedAuthor{Name: "CI"},
			Fields: []APIEmbedField{
				{Name: "branch", Value: "main"},
				{Name: "duration", Value: "42s"},
			},
		}},
		WebhookID: "222",
		Pinned:    false,
		Flags:     0,
	}

	msg := FlattenAPIMessage(raw)

	if msg.ID != raw.ID {
		t.Errorf("ID = %q, want %q", msg.ID, raw.ID)
	}
	if msg.Author != "BuildBot" {
		t.Errorf("Author = %q, want %q (global_name empty fallback to username)", msg.Author, "BuildBot")
	}
	if msg.AuthorID != "111" {
		t.Errorf("AuthorID = %q, want %q", msg.AuthorID, "111")
	}
	if msg.Content != "" {
		t.Errorf("Content = %q, want empty", msg.Content)
	}
	if msg.Timestamp != raw.Timestamp {
		t.Errorf("Timestamp = %q, want %q", msg.Timestamp, raw.Timestamp)
	}
	if msg.EditedTimestamp != "" {
		t.Errorf("EditedTimestamp = %q, want empty", msg.EditedTimestamp)
	}
	if msg.Avatar != "" {
		t.Errorf("Avatar = %q, want empty", msg.Avatar)
	}
	if msg.Source != "api" {
		t.Errorf("Source = %q, want %q", msg.Source, "api")
	}
	if msg.Attachments == nil || len(msg.Attachments) != 0 {
		t.Errorf("Attachments = %#v, want non-nil empty slice", msg.Attachments)
	}
	if msg.Reactions == nil || len(msg.Reactions) != 0 {
		t.Errorf("Reactions = %#v, want non-nil empty slice", msg.Reactions)
	}
	if len(msg.Embeds) != 1 {
		t.Fatalf("len(Embeds) = %d, want 1", len(msg.Embeds))
	}
	e := msg.Embeds[0]
	if e.Title != "Deploy finished" || e.Description != "All green" ||
		e.URL != "https://ci.example.com/build/7" || e.Type != "rich" || e.Author != "CI" {
		t.Errorf("embed = %#v, fields not flattened as expected", e)
	}
	if len(e.Fields) != 2 || e.Fields[0] != (EmbedField{Name: "branch", Value: "main"}) ||
		e.Fields[1] != (EmbedField{Name: "duration", Value: "42s"}) {
		t.Errorf("embed fields = %#v, want branch/main and duration/42s", e.Fields)
	}
}

func TestFlattenAPIMessageMissingAuthorFields(t *testing.T) {
	t.Run("nil author", func(t *testing.T) {
		msg := FlattenAPIMessage(APIMessage{ID: "1"})
		if msg.Author != "" {
			t.Errorf("Author = %q, want empty", msg.Author)
		}
		if msg.AuthorID != "" {
			t.Errorf("AuthorID = %q, want empty", msg.AuthorID)
		}
		if msg.Content != "" {
			t.Errorf("Content = %q, want empty", msg.Content)
		}
		if msg.Attachments == nil || msg.Embeds == nil || msg.Reactions == nil {
			t.Errorf("slices must be non-nil: attachments=%#v embeds=%#v reactions=%#v",
				msg.Attachments, msg.Embeds, msg.Reactions)
		}
	})

	t.Run("author with zero value fields", func(t *testing.T) {
		msg := FlattenAPIMessage(APIMessage{Author: &APIAuthor{}})
		if msg.Author != "" || msg.AuthorID != "" {
			t.Errorf("Author=%q AuthorID=%q, want both empty", msg.Author, msg.AuthorID)
		}
	})

	t.Run("global_name preferred over username", func(t *testing.T) {
		msg := FlattenAPIMessage(APIMessage{
			Author: &APIAuthor{ID: "42", Username: "oldname", GlobalName: "Display"},
		})
		if msg.Author != "Display" {
			t.Errorf("Author = %q, want %q", msg.Author, "Display")
		}
		if msg.AuthorID != "42" {
			t.Errorf("AuthorID = %q, want %q", msg.AuthorID, "42")
		}
	})

	t.Run("embed author and reaction emoji missing", func(t *testing.T) {
		msg := FlattenAPIMessage(APIMessage{
			Embeds:    []APIEmbed{{Title: "t"}},
			Reactions: []APIReaction{{Count: 3}},
		})
		if len(msg.Embeds) != 1 || msg.Embeds[0].Author != "" {
			t.Errorf("Embeds = %#v, want author empty", msg.Embeds)
		}
		if msg.Embeds[0].Fields == nil {
			t.Errorf("embed Fields must be non-nil")
		}
		if len(msg.Reactions) != 1 || msg.Reactions[0].Emoji != "" || msg.Reactions[0].Count != 3 {
			t.Errorf("Reactions = %#v, want emoji empty count 3", msg.Reactions)
		}
	})
}

func TestFlattenAPIMessageEmptyAttachments(t *testing.T) {
	raw := APIMessage{
		ID:          "5",
		Content:     "see <@42>",
		Attachments: []APIAttachment{},
		Author:      &APIAuthor{ID: "9", Username: "alice"},
	}
	msg := FlattenAPIMessage(raw)
	if msg.Attachments == nil {
		t.Fatal("Attachments = nil, want non-nil empty slice")
	}
	if len(msg.Attachments) != 0 {
		t.Errorf("len(Attachments) = %d, want 0", len(msg.Attachments))
	}
	// Mentions stay as raw markup, exactly as Discord stores them.
	if msg.Content != "see <@42>" {
		t.Errorf("Content = %q, want %q", msg.Content, "see <@42>")
	}

	// Wire-format decoding of an attachment should populate the three shared fields.
	var decoded APIMessage
	wire := `{"id":"7","author":{"id":"1","username":"bot","bot":true},"content":"",
		"attachments":[{"id":"a1","filename":"notes.txt","url":"https://cdn.example/notes.txt","size":123,
		"content_type":"text/plain","proxy_url":"https://proxy/notes.txt"}],
		"reactions":[{"emoji":{"id":"e1","name":"fire"},"count":2,"me":false}],
		"embeds":[],"mentions":[],"webhook_id":"w1","pinned":true,"type":0,"flags":0}`
	if err := json.Unmarshal([]byte(wire), &decoded); err != nil {
		t.Fatalf("unmarshal wire message: %v", err)
	}
	got := FlattenAPIMessage(decoded)
	if len(got.Attachments) != 1 || got.Attachments[0] != (Attachment{
		Filename: "notes.txt", URL: "https://cdn.example/notes.txt", Size: 123,
	}) {
		t.Errorf("Attachments = %#v, want notes.txt/url/size 123", got.Attachments)
	}
	if len(got.Reactions) != 1 || got.Reactions[0] != (Reaction{Emoji: "fire", Count: 2}) {
		t.Errorf("Reactions = %#v, want fire/2", got.Reactions)
	}
}

func TestPollJSONRoundTripAndFlatten(t *testing.T) {
	wire := `{"id":"123","channel_id":"456","author":{"id":"1","username":"me","global_name":"Me"},
		"content":"poll text","timestamp":"2026-12-24T00:00:00+00:00",
		"poll":{"question":{"text":"Pick one"},
		"answers":[
			{"answer_id":1,"poll_media":{"text":"Red","emoji":{"id":null,"name":"🔴"}}},
			{"answer_id":2,"poll_media":{"text":"Blue"}}],
		"allow_multiselect":false,"layout_type":1,
		"expiry":"2026-12-25T00:00:00+00:00",
		"results":{"answer_counts":[{"id":1,"count":2,"me_voted":true},{"id":2,"count":0,"me_voted":false}],"is_finalized":false}}}`
	var decoded APIMessage
	if err := json.Unmarshal([]byte(wire), &decoded); err != nil {
		t.Fatalf("unmarshal poll message: %v", err)
	}
	if decoded.Poll == nil {
		t.Fatal("APIMessage.Poll = nil, want poll")
	}
	msg := FlattenAPIMessage(decoded)
	if msg.Poll == nil {
		t.Fatal("Message.Poll = nil, want poll copied through")
	}
	p := msg.Poll
	if p.Question.Text != "Pick one" || p.AllowMultiselect || p.LayoutType != 1 ||
		p.Expiry != "2026-12-25T00:00:00+00:00" {
		t.Errorf("poll metadata = %+v", p)
	}
	if len(p.Answers) != 2 {
		t.Fatalf("answers = %#v, want 2", p.Answers)
	}
	if p.Answers[0].AnswerID != 1 || p.Answers[0].PollMedia.Text != "Red" ||
		p.Answers[0].PollMedia.Emoji == nil || p.Answers[0].PollMedia.Emoji.Name != "🔴" ||
		p.Answers[0].PollMedia.Emoji.ID != nil {
		t.Errorf("answer[0] = %+v", p.Answers[0])
	}
	if p.Answers[1].AnswerID != 2 || p.Answers[1].PollMedia.Text != "Blue" ||
		p.Answers[1].PollMedia.Emoji != nil {
		t.Errorf("answer[1] = %+v", p.Answers[1])
	}
	if p.Results == nil || p.Results.IsFinalized || len(p.Results.AnswerCounts) != 2 {
		t.Fatalf("results = %+v", p.Results)
	}
	if c := p.Results.AnswerCounts[0]; c.ID != 1 || c.Count != 2 || !c.MeVoted {
		t.Errorf("count[0] = %+v", c)
	}
	if c := p.Results.AnswerCounts[1]; c.ID != 2 || c.Count != 0 || c.MeVoted {
		t.Errorf("count[1] = %+v", c)
	}

	// Flattened Message must marshal with the same wire poll keys and roundtrip.
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal flattened message: %v", err)
	}
	var back Message
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("unmarshal flattened message: %v", err)
	}
	if back.Poll == nil || back.Poll.Question.Text != "Pick one" ||
		len(back.Poll.Answers) != 2 || back.Poll.Results == nil ||
		len(back.Poll.Results.AnswerCounts) != 2 || back.Poll.Results.AnswerCounts[0].Count != 2 {
		t.Fatalf("roundtrip poll = %+v (raw %s)", back.Poll, raw)
	}
	for _, want := range []string{`"poll"`, `"poll_media"`, `"answer_id"`, `"answer_counts"`, `"me_voted"`, `"is_finalized"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("marshaled message missing %s: %s", want, raw)
		}
	}

	// Create-response-shaped poll: no results key -> Results stays nil.
	createWire := `{"id":"124","poll":{"question":{"text":"Now?"},"answers":[{"answer_id":1,"poll_media":{"text":"Yes","emoji":{"name":"✅"}}}],"allow_multiselect":true,"layout_type":1,"expiry":"2026-12-25T00:00:00+00:00"}}`
	var created APIMessage
	if err := json.Unmarshal([]byte(createWire), &created); err != nil {
		t.Fatalf("unmarshal create poll: %v", err)
	}
	flat := FlattenAPIMessage(created)
	if flat.Poll == nil || flat.Poll.Results != nil || !flat.Poll.AllowMultiselect {
		t.Fatalf("create-shaped poll = %+v, want nil results", flat.Poll)
	}
	if flat.Poll.Answers[0].PollMedia.Emoji == nil || flat.Poll.Answers[0].PollMedia.Emoji.Name != "✅" {
		t.Errorf("create-shaped emoji = %+v", flat.Poll.Answers[0].PollMedia.Emoji)
	}
}
