package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Guild is a Discord server the logged-in account belongs to, as returned by
// GET /users/@me/guilds.
type Guild struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Icon string `json:"icon"`
}

// Channel is a guild channel, as returned by GET /guilds/{id}/channels.
type Channel struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     int    `json:"type"`
	ParentID string `json:"parent_id"`
	NSFW     bool   `json:"nsfw"`
	Topic    string `json:"topic"`
}

// Thread is a thread channel. Discord nests archived state and archive time
// under thread_metadata; the custom decoder below lifts those into Archived
// and ArchiveTimestamp while still accepting top-level copies if present.
type Thread struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	ParentID         string `json:"parent_id"`
	ArchiveTimestamp string `json:"archive_timestamp"`
	Archived         bool   `json:"archived"`
}

// UnmarshalJSON decodes a thread channel object, reading archived state and
// archive_timestamp from thread_metadata with top-level fallbacks.
func (t *Thread) UnmarshalJSON(data []byte) error {
	var raw struct {
		ID               string `json:"id"`
		Name             string `json:"name"`
		ParentID         string `json:"parent_id"`
		ArchiveTimestamp string `json:"archive_timestamp"`
		Archived         *bool  `json:"archived"`
		ThreadMetadata   *struct {
			Archived         *bool  `json:"archived"`
			ArchiveTimestamp string `json:"archive_timestamp"`
		} `json:"thread_metadata"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	t.ID = raw.ID
	t.Name = raw.Name
	t.ParentID = raw.ParentID
	t.ArchiveTimestamp = raw.ArchiveTimestamp
	t.Archived = false
	if raw.Archived != nil {
		t.Archived = *raw.Archived
	}
	if raw.ThreadMetadata != nil {
		if raw.ThreadMetadata.Archived != nil {
			t.Archived = *raw.ThreadMetadata.Archived
		}
		if t.ArchiveTimestamp == "" {
			t.ArchiveTimestamp = raw.ThreadMetadata.ArchiveTimestamp
		}
	}
	return nil
}

// ListGuilds lists the guilds the logged-in account is a member of.
func (c *Client) ListGuilds(ctx context.Context) ([]Guild, error) {
	status, data, err := c.Request(ctx, http.MethodGet, "/users/@me/guilds?limit=200", nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", status)
	}
	return decodeGuilds(data)
}

// ListChannels lists the channels in guildID.
func (c *Client) ListChannels(ctx context.Context, guildID string) ([]Channel, error) {
	guildID = strings.TrimSpace(guildID)
	if guildID == "" {
		return nil, fmt.Errorf("guildID is required")
	}
	status, data, err := c.Request(ctx, http.MethodGet, fmt.Sprintf("/guilds/%s/channels", guildID), nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", status)
	}
	return decodeChannels(data)
}

// SearchMessages searches guildID for messages matching query. total is
// Discord's total_results and msgs is the flattened, channel-group flattening
// of the response's grouped messages array. Missing fields decode to zero
// values and a missing messages array yields a non-nil empty slice.
func (c *Client) SearchMessages(ctx context.Context, guildID, query string, limit int) (int, []Message, error) {
	guildID = strings.TrimSpace(guildID)
	if guildID == "" {
		return 0, nil, fmt.Errorf("guildID is required")
	}
	if limit <= 0 {
		limit = 25
	}
	params := url.Values{}
	params.Set("content", query)
	params.Set("limit", strconv.Itoa(limit))
	path := fmt.Sprintf("/guilds/%s/messages/search?%s", guildID, params.Encode())

	status, data, err := c.Request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return 0, nil, err
	}
	if status != http.StatusOK {
		return 0, nil, fmt.Errorf("HTTP %d", status)
	}
	return decodeSearchMessages(data)
}

// SnapAutoArchiveDuration snaps minutes to the nearest Discord-allowed
// auto-archive duration (60, 1440, 4320 or 10080). Non-positive values and
// values at or below 60 yield 60; ties favour the shorter duration.
func SnapAutoArchiveDuration(minutes int) int {
	if minutes <= 0 {
		return 60
	}
	allowed := [...]int{60, 1440, 4320, 10080}
	best := allowed[0]
	bestDiff := minutes - best
	if bestDiff < 0 {
		bestDiff = -bestDiff
	}
	for _, v := range allowed[1:] {
		diff := minutes - v
		if diff < 0 {
			diff = -diff
		}
		if diff < bestDiff {
			best, bestDiff = v, diff
		}
	}
	return best
}

// CreateThread creates a public thread in channelID and returns the decoded
// thread channel object.
func (c *Client) CreateThread(ctx context.Context, channelID, name string, autoArchiveMinutes int) (*Thread, error) {
	channelID = strings.TrimSpace(channelID)
	if channelID == "" {
		return nil, fmt.Errorf("channelID is required")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("thread name is required")
	}
	payload := map[string]any{
		"name":                  name,
		"type":                  11, // public thread
		"auto_archive_duration": SnapAutoArchiveDuration(autoArchiveMinutes),
	}
	status, data, err := c.Request(ctx, http.MethodPost, fmt.Sprintf("/channels/%s/threads", channelID), payload)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return nil, fmt.Errorf("HTTP %d", status)
	}
	return decodeThread(data)
}

// ListActiveThreads lists the active threads in channelID.
//
// Discord refuses the active-threads endpoints for user tokens ("Only bots
// can use this endpoint"), so when /channels/{id}/threads/active fails this
// falls back to scanning recent parent-channel messages for thread-starter
// system messages, whose embedded thread object carries thread_metadata.
func (c *Client) ListActiveThreads(ctx context.Context, channelID string) ([]Thread, error) {
	channelID = strings.TrimSpace(channelID)
	if channelID == "" {
		return nil, fmt.Errorf("channelID is required")
	}
	status, data, err := c.Request(ctx, http.MethodGet, fmt.Sprintf("/channels/%s/threads/active", channelID), nil)
	if err == nil && status == http.StatusOK {
		return decodeActiveThreads(data)
	}

	status, data, err = c.Request(ctx, http.MethodGet, fmt.Sprintf("/channels/%s/messages?limit=100", channelID), nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", status)
	}
	threads, err := decodeActiveThreadsFromMessages(data)
	if err != nil {
		return nil, err
	}
	filtered := make([]Thread, 0, len(threads))
	for _, th := range threads {
		if th.ParentID != "" && th.ParentID != channelID {
			continue
		}
		if th.ParentID == "" {
			th.ParentID = channelID
		}
		filtered = append(filtered, th)
	}
	return filtered, nil
}

// JoinThread joins threadID as the logged-in account.
func (c *Client) JoinThread(ctx context.Context, threadID string) error {
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return fmt.Errorf("threadID is required")
	}
	status, _, err := c.Request(ctx, http.MethodPut, fmt.Sprintf("/channels/%s/thread-members/@me", threadID), nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK && status != http.StatusNoContent {
		return fmt.Errorf("HTTP %d", status)
	}
	return nil
}

func decodeGuilds(data json.RawMessage) ([]Guild, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return []Guild{}, nil
	}
	var guilds []Guild
	if err := json.Unmarshal(data, &guilds); err != nil {
		return nil, fmt.Errorf("decode guilds: %w", err)
	}
	if guilds == nil {
		guilds = []Guild{}
	}
	return guilds, nil
}

func decodeChannels(data json.RawMessage) ([]Channel, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return []Channel{}, nil
	}
	var channels []Channel
	if err := json.Unmarshal(data, &channels); err != nil {
		return nil, fmt.Errorf("decode channels: %w", err)
	}
	if channels == nil {
		channels = []Channel{}
	}
	return channels, nil
}

func decodeSearchMessages(data json.RawMessage) (int, []Message, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return 0, []Message{}, nil
	}
	var payload struct {
		TotalResults int            `json:"total_results"`
		Messages     [][]APIMessage `json:"messages"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return 0, nil, fmt.Errorf("decode search messages: %w", err)
	}
	msgs := make([]Message, 0)
	for _, group := range payload.Messages {
		for i := range group {
			msgs = append(msgs, FlattenAPIMessage(group[i]))
		}
	}
	return payload.TotalResults, msgs, nil
}

func decodeThread(data json.RawMessage) (*Thread, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("decode thread: empty response")
	}
	var thread Thread
	if err := json.Unmarshal(data, &thread); err != nil {
		return nil, fmt.Errorf("decode thread: %w", err)
	}
	return &thread, nil
}

// decodeActiveThreadsFromMessages scans a raw channel messages array for
// non-archived thread objects embedded in thread-starter system messages.
func decodeActiveThreadsFromMessages(data json.RawMessage) ([]Thread, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return []Thread{}, nil
	}
	var raws []struct {
		Type   int     `json:"type"`
		Thread *Thread `json:"thread"`
	}
	if err := json.Unmarshal(data, &raws); err != nil {
		return nil, fmt.Errorf("decode channel messages: %w", err)
	}
	threads := make([]Thread, 0)
	seen := make(map[string]struct{})
	for _, raw := range raws {
		if raw.Thread == nil || raw.Thread.ID == "" || raw.Thread.Archived {
			continue
		}
		if _, ok := seen[raw.Thread.ID]; ok {
			continue
		}
		seen[raw.Thread.ID] = struct{}{}
		threads = append(threads, *raw.Thread)
	}
	return threads, nil
}

func decodeActiveThreads(data json.RawMessage) ([]Thread, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return []Thread{}, nil
	}
	var payload struct {
		Threads []Thread `json:"threads"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("decode active threads: %w", err)
	}
	threads := payload.Threads
	if threads == nil {
		threads = []Thread{}
	}
	return threads, nil
}
