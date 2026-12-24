package discord

import "encoding/json"

// Shared message contract. Other packages are written against exactly these
// field names and JSON tags, so do not rename them.

type Attachment struct {
	Filename string `json:"filename"`
	URL      string `json:"url"`
	Size     int64  `json:"size"`
}

type EmbedField struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type Embed struct {
	Title       string       `json:"title"`
	Description string       `json:"description"`
	URL         string       `json:"url"`
	Type        string       `json:"type"`
	Author      string       `json:"author"`
	Fields      []EmbedField `json:"fields"`
}

type Reaction struct {
	Emoji string `json:"emoji"`
	Count int    `json:"count"`
}

// Sticker is the minimal sticker shape exposed on messages: Discord sends
// full sticker objects in `stickers` and compact ones in `sticker_items`.
type Sticker struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Message struct {
	ID              string       `json:"id"`
	Author          string       `json:"author"`
	AuthorID        string       `json:"author_id"`
	Content         string       `json:"content"`
	Timestamp       string       `json:"timestamp"`
	EditedTimestamp string       `json:"edited_timestamp"`
	Avatar          string       `json:"avatar"`
	Attachments     []Attachment `json:"attachments"`
	Embeds          []Embed      `json:"embeds"`
	Reactions       []Reaction   `json:"reactions"`
	Stickers        []Sticker    `json:"stickers"`
	// Further field produced by _api_message_flat beyond reactions.
	Source string `json:"source"`
	// Poll is present on messages that carry a Discord poll. Results may be
	// nil on a poll-create response, which only echoes the poll definition.
	Poll *Poll `json:"poll,omitempty"`
}

// Poll types mirror Discord's poll wire format (message poll object).

type PollQuestion struct {
	Text string `json:"text"`
}

type PollEmoji struct {
	ID   *string `json:"id"`
	Name string  `json:"name"`
}

type PollMedia struct {
	Text  string     `json:"text"`
	Emoji *PollEmoji `json:"emoji,omitempty"`
}

type PollAnswer struct {
	AnswerID  int       `json:"answer_id"`
	PollMedia PollMedia `json:"poll_media"`
}

type PollAnswerCount struct {
	ID      int  `json:"id"`
	Count   int  `json:"count"`
	MeVoted bool `json:"me_voted"`
}

type PollResults struct {
	AnswerCounts []PollAnswerCount `json:"answer_counts"`
	IsFinalized  bool              `json:"is_finalized"`
}

type Poll struct {
	Question         PollQuestion `json:"question"`
	Answers          []PollAnswer `json:"answers"`
	AllowMultiselect bool         `json:"allow_multiselect"`
	LayoutType       int          `json:"layout_type"`
	Expiry           string       `json:"expiry"`
	Results          *PollResults `json:"results,omitempty"`
}

// RawAPIMessage is the Discord wire format. Field names mirror Discord's REST
// payload; FlattenAPIMessage reshapes it into the shared Message contract.

type APIAuthor struct {
	ID            string `json:"id"`
	Username      string `json:"username"`
	GlobalName    string `json:"global_name"`
	Discriminator string `json:"discriminator,omitempty"`
	Avatar        string `json:"avatar,omitempty"`
	Bot           bool   `json:"bot,omitempty"`
	System        bool   `json:"system,omitempty"`
	PublicFlags   int    `json:"public_flags,omitempty"`
}

type APIAttachment struct {
	ID          string `json:"id,omitempty"`
	Filename    string `json:"filename"`
	URL         string `json:"url"`
	ProxyURL    string `json:"proxy_url,omitempty"`
	ContentType string `json:"content_type,omitempty"`
	Size        int64  `json:"size"`
	Height      int    `json:"height,omitempty"`
	Width       int    `json:"width,omitempty"`
	Ephemeral   bool   `json:"ephemeral,omitempty"`
}

type APIEmbedAuthor struct {
	Name    string `json:"name"`
	URL     string `json:"url,omitempty"`
	IconURL string `json:"icon_url,omitempty"`
}

type APIEmbedField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline,omitempty"`
}

type APIEmbedFooter struct {
	Text    string `json:"text"`
	IconURL string `json:"icon_url,omitempty"`
}

type APIEmbedMedia struct {
	URL      string `json:"url,omitempty"`
	ProxyURL string `json:"proxy_url,omitempty"`
	Height   int    `json:"height,omitempty"`
	Width    int    `json:"width,omitempty"`
}

type APIEmbedProvider struct {
	Name string `json:"name,omitempty"`
	URL  string `json:"url,omitempty"`
}

type APIEmbed struct {
	Title       string            `json:"title"`
	Type        string            `json:"type"`
	Description string            `json:"description"`
	URL         string            `json:"url"`
	Author      *APIEmbedAuthor   `json:"author,omitempty"`
	Fields      []APIEmbedField   `json:"fields,omitempty"`
	Footer      *APIEmbedFooter   `json:"footer,omitempty"`
	Image       *APIEmbedMedia    `json:"image,omitempty"`
	Thumbnail   *APIEmbedMedia    `json:"thumbnail,omitempty"`
	Provider    *APIEmbedProvider `json:"provider,omitempty"`
	Color       int               `json:"color,omitempty"`
	Timestamp   string            `json:"timestamp,omitempty"`
}

type APIEmoji struct {
	ID       string `json:"id,omitempty"`
	Name     string `json:"name"`
	Animated bool   `json:"animated,omitempty"`
}

type APIReaction struct {
	Emoji *APIEmoji `json:"emoji"`
	Count int       `json:"count"`
	Me    bool      `json:"me,omitempty"`
}

type APIMessageReference struct {
	MessageID       string `json:"message_id,omitempty"`
	ChannelID       string `json:"channel_id,omitempty"`
	GuildID         string `json:"guild_id,omitempty"`
	Type            int    `json:"type,omitempty"`
	FailIfNotExists *bool  `json:"fail_if_not_exists,omitempty"`
}

type APIMessage struct {
	ID                string               `json:"id"`
	ChannelID         string               `json:"channel_id,omitempty"`
	GuildID           string               `json:"guild_id,omitempty"`
	Author            *APIAuthor           `json:"author,omitempty"`
	Content           string               `json:"content,omitempty"`
	Timestamp         string               `json:"timestamp,omitempty"`
	EditedTimestamp   string               `json:"edited_timestamp,omitempty"`
	Attachments       []APIAttachment      `json:"attachments,omitempty"`
	Embeds            []APIEmbed           `json:"embeds,omitempty"`
	Reactions         []APIReaction        `json:"reactions,omitempty"`
	Mentions          []APIAuthor          `json:"mentions,omitempty"`
	MentionRoles      []string             `json:"mention_roles,omitempty"`
	MentionEveryone   bool                 `json:"mention_everyone,omitempty"`
	TTS               bool                 `json:"tts,omitempty"`
	Pinned            bool                 `json:"pinned,omitempty"`
	Flags             int                  `json:"flags,omitempty"`
	Type              int                  `json:"type,omitempty"`
	WebhookID         string               `json:"webhook_id,omitempty"`
	Nonce             any                  `json:"nonce,omitempty"`
	ReferencedMessage *APIMessage          `json:"referenced_message,omitempty"`
	MessageReference  *APIMessageReference `json:"message_reference,omitempty"`
	Components        []json.RawMessage    `json:"components,omitempty"`
	Stickers          []Sticker            `json:"stickers,omitempty"`
	StickerItems      []json.RawMessage    `json:"sticker_items,omitempty"`
	Poll              *Poll                `json:"poll,omitempty"`
}

// FlattenAPIMessage reshapes an API message into the same keys the DOM reader
// returns, mirroring discordlib.api._api_message_flat.
//
// Callbacks should not have to care which source a watcher polls, so an API
// message is flattened to match: a display-name author, and the raw content
// (mentions stay as `<@id>` markup, exactly as Discord stores them). Missing
// strings flatten to "" and slices are always non-nil, matching the Python
// shape (None / [] respectively) as closely as the shared Go contract allows.
func FlattenAPIMessage(raw APIMessage) Message {
	var authorName, authorID string
	if raw.Author != nil {
		// Python: author.get("global_name") or author.get("username")
		authorName = raw.Author.GlobalName
		if authorName == "" {
			authorName = raw.Author.Username
		}
		authorID = raw.Author.ID
	}

	attachments := make([]Attachment, 0, len(raw.Attachments))
	for _, a := range raw.Attachments {
		attachments = append(attachments, Attachment{
			Filename: a.Filename,
			URL:      a.URL,
			Size:     a.Size,
		})
	}

	// Bots answer with embeds and an empty content string, so this is where a
	// bot message's text actually lives.
	embeds := make([]Embed, 0, len(raw.Embeds))
	for i := range raw.Embeds {
		e := &raw.Embeds[i]
		var embedAuthor string
		if e.Author != nil {
			embedAuthor = e.Author.Name
		}
		fields := make([]EmbedField, 0, len(e.Fields))
		for _, f := range e.Fields {
			fields = append(fields, EmbedField{Name: f.Name, Value: f.Value})
		}
		embeds = append(embeds, Embed{
			Title:       e.Title,
			Description: e.Description,
			URL:         e.URL,
			Type:        e.Type,
			Author:      embedAuthor,
			Fields:      fields,
		})
	}

	reactions := make([]Reaction, 0, len(raw.Reactions))
	for _, r := range raw.Reactions {
		var emoji string
		if r.Emoji != nil {
			emoji = r.Emoji.Name
		}
		reactions = append(reactions, Reaction{
			Emoji: emoji,
			Count: r.Count,
		})
	}

	// Prefer the full `stickers` array when present; fall back to the compact
	// `sticker_items` sent on some responses (e.g. readback lists).
	stickers := make([]Sticker, 0, len(raw.Stickers))
	for _, s := range raw.Stickers {
		stickers = append(stickers, Sticker{ID: s.ID, Name: s.Name})
	}
	if len(stickers) == 0 {
		for _, item := range raw.StickerItems {
			var s Sticker
			if json.Unmarshal(item, &s) == nil && s.ID != "" {
				stickers = append(stickers, s)
			}
		}
	}

	return Message{
		ID:              raw.ID,
		Author:          authorName,
		AuthorID:        authorID,
		Content:         raw.Content,
		Timestamp:       raw.Timestamp,
		EditedTimestamp: raw.EditedTimestamp,
		// The API flattener hardcodes avatar to None; the shared contract uses
		// a string, so it becomes "".
		Avatar:      "",
		Attachments: attachments,
		Embeds:      embeds,
		Reactions:   reactions,
		Stickers:    stickers,
		Source:      "api",
		// Pass poll through as-is: create-response polls have no results yet.
		Poll: raw.Poll,
	}
}
