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

// ChannelSpec describes a guild channel to create.
type ChannelSpec struct {
	Name     string
	Type     int
	ParentID string
	Topic    string
	NSFW     bool
}

// ChannelEdit holds optional channel fields to update. Nil fields are left
// untouched; a non-nil pointer to an empty Topic or ParentID clears the field.
type ChannelEdit struct {
	Name     *string `json:"name,omitempty"`
	Type     *int    `json:"type,omitempty"`
	ParentID *string `json:"parent_id,omitempty"`
	Topic    *string `json:"topic,omitempty"`
	NSFW     *bool   `json:"nsfw,omitempty"`
}

// Invite is a Discord invite code with channel/guild/inviter ids lifted from
// the nested objects Discord returns.
type Invite struct {
	Code      string `json:"code"`
	ChannelID string `json:"channel_id"`
	GuildID   string `json:"guild_id"`
	Uses      int    `json:"uses"`
	MaxUses   int    `json:"max_uses"`
	MaxAge    int    `json:"max_age"`
	Temporary bool   `json:"temporary"`
	InviterID string `json:"inviter_id"`
}

// UnmarshalJSON decodes an invite object, preferring Discord's nested
// channel/guild/inviter ids and falling back to flat fields.
func (i *Invite) UnmarshalJSON(data []byte) error {
	var raw struct {
		Code      string `json:"code"`
		ChannelID string `json:"channel_id"`
		GuildID   string `json:"guild_id"`
		Uses      int    `json:"uses"`
		MaxUses   int    `json:"max_uses"`
		MaxAge    int    `json:"max_age"`
		Temporary bool   `json:"temporary"`
		InviterID string `json:"inviter_id"`
		Channel   *struct {
			ID string `json:"id"`
		} `json:"channel"`
		Guild *struct {
			ID string `json:"id"`
		} `json:"guild"`
		Inviter *struct {
			ID string `json:"id"`
		} `json:"inviter"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	i.Code = raw.Code
	i.ChannelID = raw.ChannelID
	i.GuildID = raw.GuildID
	i.Uses = raw.Uses
	i.MaxUses = raw.MaxUses
	i.MaxAge = raw.MaxAge
	i.Temporary = raw.Temporary
	i.InviterID = raw.InviterID
	if raw.Channel != nil && raw.Channel.ID != "" {
		i.ChannelID = raw.Channel.ID
	}
	if raw.Guild != nil && raw.Guild.ID != "" {
		i.GuildID = raw.Guild.ID
	}
	if raw.Inviter != nil && raw.Inviter.ID != "" {
		i.InviterID = raw.Inviter.ID
	}
	return nil
}

// InviteSpec controls how CreateInvite builds an invite.
type InviteSpec struct {
	MaxUses       int
	MaxAgeSeconds int
	Temporary     bool
	Unique        bool
}

// Webhook is a channel webhook. Token is only present in the response to
// CreateWebhook/GetWebhook for some callers.
type Webhook struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ChannelID string `json:"channel_id"`
	GuildID   string `json:"guild_id"`
	Token     string `json:"token,omitempty"`
}

// AuditChange is one field diff in an audit log entry.
type AuditChange struct {
	Key string          `json:"key"`
	Old json.RawMessage `json:"old_value,omitempty"`
	New json.RawMessage `json:"new_value,omitempty"`
}

// AuditLogEntry is one entry from a guild audit log.
type AuditLogEntry struct {
	ID         string        `json:"id"`
	ActionType int           `json:"action_type"`
	UserID     string        `json:"user_id"`
	TargetID   string        `json:"target_id"`
	Changes    []AuditChange `json:"changes"`
}

// UserSummary is the minimal user shape returned by reaction and group-DM
// endpoints.
type UserSummary struct {
	ID         string `json:"id"`
	Username   string `json:"username"`
	GlobalName string `json:"global_name"`
}

// GroupDM is a group direct message channel returned by CreateGroupDM.
type GroupDM struct {
	ID         string        `json:"id"`
	Type       int           `json:"type"`
	Recipients []UserSummary `json:"recipients"`
}

// isSnowflake reports whether s is a non-empty all-digit Discord id.
func isSnowflake(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func requireSnowflake(value, name string) (string, error) {
	s := strings.TrimSpace(value)
	if s == "" {
		return "", fmt.Errorf("%s is required", name)
	}
	if !isSnowflake(s) {
		return "", fmt.Errorf("%s must be a numeric snowflake, got %q", name, s)
	}
	return s, nil
}

func requirePathCode(value, name string) (string, error) {
	s := strings.TrimSpace(value)
	if s == "" {
		return "", fmt.Errorf("%s is required", name)
	}
	return s, nil
}

// CreateChannel creates a channel in guildID via POST /guilds/{id}/channels.
func (c *Client) CreateChannel(ctx context.Context, guildID string, spec ChannelSpec) (*Channel, error) {
	guildID, err := requireSnowflake(guildID, "guildID")
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(spec.Name)
	if name == "" {
		return nil, fmt.Errorf("channel name is required")
	}
	if spec.Type < 0 {
		return nil, fmt.Errorf("channel type must be non-negative, got %d", spec.Type)
	}
	payload := map[string]any{
		"name": name,
		"type": spec.Type,
	}
	if spec.ParentID != "" {
		parentID, err := requireSnowflake(spec.ParentID, "parentID")
		if err != nil {
			return nil, err
		}
		payload["parent_id"] = parentID
	}
	if spec.Topic != "" {
		payload["topic"] = spec.Topic
	}
	if spec.NSFW {
		payload["nsfw"] = true
	}
	status, data, err := c.Request(ctx, http.MethodPost, fmt.Sprintf("/guilds/%s/channels", guildID), payload)
	if err != nil {
		return nil, fmt.Errorf("create channel: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return nil, fmt.Errorf("create channel: HTTP %d", status)
	}
	return decodeChannel(data)
}

// buildChannelEditPayload validates spec and builds the PATCH body.
func buildChannelEditPayload(spec ChannelEdit) (map[string]any, error) {
	payload := make(map[string]any)
	if spec.Name != nil {
		name := strings.TrimSpace(*spec.Name)
		if name == "" {
			return nil, fmt.Errorf("channel name is required (non-empty)")
		}
		payload["name"] = name
	}
	if spec.Type != nil {
		if *spec.Type < 0 {
			return nil, fmt.Errorf("channel type must be non-negative, got %d", *spec.Type)
		}
		payload["type"] = *spec.Type
	}
	if spec.ParentID != nil {
		parent := strings.TrimSpace(*spec.ParentID)
		if parent == "" {
			payload["parent_id"] = nil
		} else {
			parentID, err := requireSnowflake(parent, "parentID")
			if err != nil {
				return nil, err
			}
			payload["parent_id"] = parentID
		}
	}
	if spec.Topic != nil {
		payload["topic"] = *spec.Topic
	}
	if spec.NSFW != nil {
		payload["nsfw"] = *spec.NSFW
	}
	if len(payload) == 0 {
		return nil, fmt.Errorf("no channel fields to edit")
	}
	return payload, nil
}

// EditChannel updates channelID via PATCH /channels/{id}.
func (c *Client) EditChannel(ctx context.Context, channelID string, spec ChannelEdit) (*Channel, error) {
	channelID, err := requireSnowflake(channelID, "channelID")
	if err != nil {
		return nil, err
	}
	payload, err := buildChannelEditPayload(spec)
	if err != nil {
		return nil, err
	}
	status, data, err := c.Request(ctx, http.MethodPatch, fmt.Sprintf("/channels/%s", channelID), payload)
	if err != nil {
		return nil, fmt.Errorf("edit channel: %w", err)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("edit channel: HTTP %d", status)
	}
	return decodeChannel(data)
}

// DeleteChannel deletes channelID via DELETE /channels/{id}.
func (c *Client) DeleteChannel(ctx context.Context, channelID string) error {
	channelID, err := requireSnowflake(channelID, "channelID")
	if err != nil {
		return err
	}
	status, _, err := c.Request(ctx, http.MethodDelete, fmt.Sprintf("/channels/%s", channelID), nil)
	if err != nil {
		return fmt.Errorf("delete channel: %w", err)
	}
	if status != http.StatusOK && status != http.StatusNoContent {
		return fmt.Errorf("delete channel: HTTP %d", status)
	}
	return nil
}

// CreateInvite creates an invite on channelID via POST /channels/{id}/invites.
func (c *Client) CreateInvite(ctx context.Context, channelID string, spec InviteSpec) (*Invite, error) {
	channelID, err := requireSnowflake(channelID, "channelID")
	if err != nil {
		return nil, err
	}
	if spec.MaxUses < 0 {
		return nil, fmt.Errorf("max uses must be non-negative, got %d", spec.MaxUses)
	}
	if spec.MaxAgeSeconds < 0 {
		return nil, fmt.Errorf("max age seconds must be non-negative, got %d", spec.MaxAgeSeconds)
	}
	payload := map[string]any{
		"max_uses":  spec.MaxUses,
		"max_age":   spec.MaxAgeSeconds,
		"temporary": spec.Temporary,
		"unique":    spec.Unique,
	}
	status, data, err := c.Request(ctx, http.MethodPost, fmt.Sprintf("/channels/%s/invites", channelID), payload)
	if err != nil {
		return nil, fmt.Errorf("create invite: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return nil, fmt.Errorf("create invite: HTTP %d", status)
	}
	invite, err := decodeInvite(data)
	if err != nil {
		return nil, err
	}
	return invite, nil
}

// ListInvites lists the invites of guildID via GET /guilds/{id}/invites.
func (c *Client) ListInvites(ctx context.Context, guildID string) ([]Invite, error) {
	guildID, err := requireSnowflake(guildID, "guildID")
	if err != nil {
		return nil, err
	}
	status, data, err := c.Request(ctx, http.MethodGet, fmt.Sprintf("/guilds/%s/invites", guildID), nil)
	if err != nil {
		return nil, fmt.Errorf("list invites: %w", err)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("list invites: HTTP %d", status)
	}
	return decodeInvites(data)
}

// RevokeInvite deletes an invite code via DELETE /invites/{code}.
func (c *Client) RevokeInvite(ctx context.Context, code string) error {
	code, err := requirePathCode(code, "invite code")
	if err != nil {
		return err
	}
	status, _, err := c.Request(ctx, http.MethodDelete, fmt.Sprintf("/invites/%s", url.PathEscape(code)), nil)
	if err != nil {
		return fmt.Errorf("revoke invite: %w", err)
	}
	if status != http.StatusOK && status != http.StatusNoContent {
		return fmt.Errorf("revoke invite: HTTP %d", status)
	}
	return nil
}

// ListWebhooks lists the webhooks of channelID via GET /channels/{id}/webhooks.
func (c *Client) ListWebhooks(ctx context.Context, channelID string) ([]Webhook, error) {
	channelID, err := requireSnowflake(channelID, "channelID")
	if err != nil {
		return nil, err
	}
	status, data, err := c.Request(ctx, http.MethodGet, fmt.Sprintf("/channels/%s/webhooks", channelID), nil)
	if err != nil {
		return nil, fmt.Errorf("list webhooks: %w", err)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("list webhooks: HTTP %d", status)
	}
	return decodeWebhooks(data)
}

// CreateWebhook creates a webhook on channelID via POST /channels/{id}/webhooks.
func (c *Client) CreateWebhook(ctx context.Context, channelID, name, avatarDataURI string) (*Webhook, error) {
	channelID, err := requireSnowflake(channelID, "channelID")
	if err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("webhook name is required")
	}
	payload := map[string]any{"name": name}
	if strings.TrimSpace(avatarDataURI) != "" {
		payload["avatar"] = avatarDataURI
	}
	status, data, err := c.Request(ctx, http.MethodPost, fmt.Sprintf("/channels/%s/webhooks", channelID), payload)
	if err != nil {
		return nil, fmt.Errorf("create webhook: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return nil, fmt.Errorf("create webhook: HTTP %d", status)
	}
	return decodeWebhook(data)
}

// DeleteWebhook deletes webhookID via DELETE /webhooks/{id}.
func (c *Client) DeleteWebhook(ctx context.Context, webhookID string) error {
	webhookID, err := requireSnowflake(webhookID, "webhookID")
	if err != nil {
		return err
	}
	status, _, err := c.Request(ctx, http.MethodDelete, fmt.Sprintf("/webhooks/%s", webhookID), nil)
	if err != nil {
		return fmt.Errorf("delete webhook: %w", err)
	}
	if status != http.StatusOK && status != http.StatusNoContent {
		return fmt.Errorf("delete webhook: HTTP %d", status)
	}
	return nil
}

// ListAuditLog fetches guildID's audit log via GET /guilds/{id}/audit-logs.
// limit defaults to 50 and is clamped to Discord's maximum of 100. before is an
// optional audit log entry id to page backwards from.
func (c *Client) ListAuditLog(ctx context.Context, guildID string, limit int, before string) ([]AuditLogEntry, int, error) {
	guildID, err := requireSnowflake(guildID, "guildID")
	if err != nil {
		return nil, 0, err
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	params := url.Values{}
	params.Set("limit", strconv.Itoa(limit))
	before = strings.TrimSpace(before)
	if before != "" {
		before, err = requireSnowflake(before, "before")
		if err != nil {
			return nil, 0, err
		}
		params.Set("before", before)
	}
	path := fmt.Sprintf("/guilds/%s/audit-logs?%s", guildID, params.Encode())
	status, data, err := c.Request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("list audit log: %w", err)
	}
	if status != http.StatusOK {
		return nil, 0, fmt.Errorf("list audit log: HTTP %d", status)
	}
	return decodeAuditLog(data)
}

// ArchiveThread sets a thread's archived/locked state via PATCH /channels/{id}.
func (c *Client) ArchiveThread(ctx context.Context, threadID string, archived, locked bool) error {
	threadID, err := requireSnowflake(threadID, "threadID")
	if err != nil {
		return err
	}
	// Discord rejects "invitable" on public threads with HTTP 400 50024
	// ("Cannot execute action on this channel type"), so only send the
	// archived/locked fields accepted by all thread types.
	payload := map[string]any{
		"archived": archived,
		"locked":   locked,
	}
	status, _, err := c.Request(ctx, http.MethodPatch, fmt.Sprintf("/channels/%s", threadID), payload)
	if err != nil {
		return fmt.Errorf("archive thread: %w", err)
	}
	if status != http.StatusOK && status != http.StatusNoContent {
		return fmt.Errorf("archive thread: HTTP %d", status)
	}
	return nil
}

// AddThreadMember adds userID to threadID via
// PUT /channels/{id}/thread-members/{userID}.
func (c *Client) AddThreadMember(ctx context.Context, threadID, userID string) error {
	threadID, err := requireSnowflake(threadID, "threadID")
	if err != nil {
		return err
	}
	userID, err = requireSnowflake(userID, "userID")
	if err != nil {
		return err
	}
	status, _, err := c.Request(ctx, http.MethodPut, fmt.Sprintf("/channels/%s/thread-members/%s", threadID, userID), nil)
	if err != nil {
		return fmt.Errorf("add thread member: %w", err)
	}
	if status != http.StatusOK && status != http.StatusNoContent {
		return fmt.Errorf("add thread member: HTTP %d", status)
	}
	return nil
}

// RemoveThreadMember removes userID from threadID via
// DELETE /channels/{id}/thread-members/{userID}.
func (c *Client) RemoveThreadMember(ctx context.Context, threadID, userID string) error {
	threadID, err := requireSnowflake(threadID, "threadID")
	if err != nil {
		return err
	}
	userID, err = requireSnowflake(userID, "userID")
	if err != nil {
		return err
	}
	status, _, err := c.Request(ctx, http.MethodDelete, fmt.Sprintf("/channels/%s/thread-members/%s", threadID, userID), nil)
	if err != nil {
		return fmt.Errorf("remove thread member: %w", err)
	}
	if status != http.StatusOK && status != http.StatusNoContent {
		return fmt.Errorf("remove thread member: HTTP %d", status)
	}
	return nil
}

// CreateGroupDM creates a group DM with recipientIDs via
// POST /users/@me/channels.
//
// This REST path is a dead end for user tokens: Discord answers 50007
// (Cannot send messages to this user) even when 1:1 POST /users/@me/channels
// {"recipient_id": ...} opens fine for the same recipients. Use
// messaging.CreateGroupDM, which drives the Add to DM UI flow instead.
func (c *Client) CreateGroupDM(ctx context.Context, recipientIDs []string) (*GroupDM, error) {
	if len(recipientIDs) == 0 {
		return nil, fmt.Errorf("at least one recipient id is required")
	}
	ids := make([]string, 0, len(recipientIDs))
	seen := make(map[string]struct{}, len(recipientIDs))
	for _, id := range recipientIDs {
		clean, err := requireSnowflake(id, "recipientID")
		if err != nil {
			return nil, err
		}
		if _, dup := seen[clean]; dup {
			return nil, fmt.Errorf("duplicate recipient id %s", clean)
		}
		seen[clean] = struct{}{}
		ids = append(ids, clean)
	}
	status, data, err := c.Request(ctx, http.MethodPost, "/users/@me/channels", map[string]any{"recipients": ids})
	if err != nil {
		return nil, fmt.Errorf("create group DM: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return nil, fmt.Errorf("create group DM: HTTP %d", status)
	}
	return decodeGroupDM(data)
}

// RemoveVotePoll removes the logged-in user's vote from a poll via
// DELETE /channels/{id}/polls/{mid}/answers/@me.
func (c *Client) RemoveVotePoll(ctx context.Context, channelID, messageID string) error {
	channelID, err := requireSnowflake(channelID, "channelID")
	if err != nil {
		return err
	}
	messageID, err = requireSnowflake(messageID, "messageID")
	if err != nil {
		return err
	}
	status, _, err := c.Request(
		ctx, http.MethodDelete,
		fmt.Sprintf("/channels/%s/polls/%s/answers/@me", channelID, messageID),
		nil,
	)
	if err != nil {
		return fmt.Errorf("remove poll vote: %w", err)
	}
	if status != http.StatusOK && status != http.StatusNoContent {
		return fmt.Errorf("remove poll vote: HTTP %d", status)
	}
	return nil
}

// ListReactions lists the users who reacted with emoji on a message via
// GET /channels/{id}/messages/{mid}/reactions/{emoji}.
func (c *Client) ListReactions(ctx context.Context, channelID, messageID, emoji string, limit int) ([]UserSummary, error) {
	channelID, err := requireSnowflake(channelID, "channelID")
	if err != nil {
		return nil, err
	}
	messageID, err = requireSnowflake(messageID, "messageID")
	if err != nil {
		return nil, err
	}
	emoji = strings.TrimSpace(emoji)
	if emoji == "" {
		return nil, fmt.Errorf("emoji is required (non-empty)")
	}
	if limit <= 0 {
		limit = 25
	}
	if limit > 100 {
		limit = 100
	}
	path := fmt.Sprintf(
		"/channels/%s/messages/%s/reactions/%s?limit=%d",
		channelID, messageID, url.PathEscape(emoji), limit,
	)
	status, data, err := c.Request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, fmt.Errorf("list reactions: %w", err)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("list reactions: HTTP %d", status)
	}
	return decodeUserSummaries(data)
}

func decodeChannel(data json.RawMessage) (*Channel, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("decode channel: empty response")
	}
	var ch Channel
	if err := json.Unmarshal(data, &ch); err != nil {
		return nil, fmt.Errorf("decode channel: %w", err)
	}
	return &ch, nil
}

func decodeInvite(data json.RawMessage) (*Invite, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("decode invite: empty response")
	}
	var inv Invite
	if err := json.Unmarshal(data, &inv); err != nil {
		return nil, fmt.Errorf("decode invite: %w", err)
	}
	return &inv, nil
}

func decodeInvites(data json.RawMessage) ([]Invite, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return []Invite{}, nil
	}
	var invites []Invite
	if err := json.Unmarshal(data, &invites); err != nil {
		return nil, fmt.Errorf("decode invites: %w", err)
	}
	if invites == nil {
		invites = []Invite{}
	}
	return invites, nil
}

func decodeWebhook(data json.RawMessage) (*Webhook, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("decode webhook: empty response")
	}
	var wh Webhook
	if err := json.Unmarshal(data, &wh); err != nil {
		return nil, fmt.Errorf("decode webhook: %w", err)
	}
	return &wh, nil
}

func decodeWebhooks(data json.RawMessage) ([]Webhook, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return []Webhook{}, nil
	}
	var hooks []Webhook
	if err := json.Unmarshal(data, &hooks); err != nil {
		return nil, fmt.Errorf("decode webhooks: %w", err)
	}
	if hooks == nil {
		hooks = []Webhook{}
	}
	return hooks, nil
}

func decodeAuditLog(data json.RawMessage) ([]AuditLogEntry, int, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return []AuditLogEntry{}, 0, nil
	}
	var payload struct {
		Entries []AuditLogEntry `json:"audit_log_entries"`
		Total   *int            `json:"total"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, 0, fmt.Errorf("decode audit log: %w", err)
	}
	entries := payload.Entries
	if entries == nil {
		entries = []AuditLogEntry{}
	}
	for i := range entries {
		if entries[i].Changes == nil {
			entries[i].Changes = []AuditChange{}
		}
	}
	total := len(entries)
	if payload.Total != nil {
		total = *payload.Total
	}
	return entries, total, nil
}

func decodeGroupDM(data json.RawMessage) (*GroupDM, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("decode group DM: empty response")
	}
	var dm GroupDM
	if err := json.Unmarshal(data, &dm); err != nil {
		return nil, fmt.Errorf("decode group DM: %w", err)
	}
	if dm.Recipients == nil {
		dm.Recipients = []UserSummary{}
	}
	return &dm, nil
}

func decodeUserSummaries(data json.RawMessage) ([]UserSummary, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return []UserSummary{}, nil
	}
	var users []UserSummary
	if err := json.Unmarshal(data, &users); err != nil {
		return nil, fmt.Errorf("decode users: %w", err)
	}
	if users == nil {
		users = []UserSummary{}
	}
	return users, nil
}
