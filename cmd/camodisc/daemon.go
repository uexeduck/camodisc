package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/messaging"
	"github.com/uexeduck/camodisc/internal/telemetry"
)

// daemonState is camodiscd.json, written by the daemon in the working directory.
type daemonState struct {
	Port  int    `json:"port"`
	PID   int    `json:"pid"`
	Token string `json:"token"`
}

// daemonAPIError is an error body {error:string} returned by the daemon.
type daemonAPIError struct{ Msg string }

func (e *daemonAPIError) Error() string { return e.Msg }

// daemonClient is the HTTP client for the camodisc daemon. The structs below are
// intentionally local mirrors of the wire contract rather than imports of the
// daemon package.
type daemonClient struct {
	baseURL string
	token   string
	http    *http.Client
}

func newDaemonClient(statePath string) *daemonClient {
	raw, err := os.ReadFile(statePath)
	if err != nil {
		return nil
	}
	var st daemonState
	if err := json.Unmarshal(raw, &st); err != nil || st.Port <= 0 {
		return nil
	}
	c := &daemonClient{
		baseURL: fmt.Sprintf("http://127.0.0.1:%d", st.Port),
		token:   st.Token,
		http:    &http.Client{},
	}
	if !c.health() {
		return nil
	}
	return c
}

// health probes GET /health with a 300ms budget.
func (c *daemonClient) health() bool {
	hc := &http.Client{Timeout: 300 * time.Millisecond}
	req, err := http.NewRequest(http.MethodGet, c.baseURL+"/health", http.NoBody)
	if err != nil {
		return false
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var payload struct {
		OK *bool `json:"ok"`
	}
	if json.Unmarshal(body, &payload) == nil && payload.OK != nil && !*payload.OK {
		return false
	}
	return true
}

func (c *daemonClient) do(ctx context.Context, method, path string, body, out any) error {
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rdr)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Error != "" {
			return &daemonAPIError{Msg: e.Error}
		}
		msg := strings.TrimSpace(string(raw))
		if msg == "" {
			msg = fmt.Sprintf("daemon returned HTTP %d", resp.StatusCode)
		}
		return &daemonAPIError{Msg: msg}
	}
	if out != nil {
		if len(raw) == 0 {
			return nil
		}
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode daemon response: %w", err)
		}
	}
	return nil
}

type daemonMessage struct {
	ID              string        `json:"id"`
	Author          string        `json:"author"`
	AuthorID        string        `json:"author_id"`
	Content         string        `json:"content"`
	Timestamp       string        `json:"timestamp"`
	EditedTimestamp string        `json:"edited_timestamp"`
	Poll            *discord.Poll `json:"poll,omitempty"`
}

type daemonUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Bot         bool   `json:"bot"`
}

type watchEvent struct {
	Type    string         `json:"type"`
	Event   string         `json:"event"`
	Message *daemonMessage `json:"message"`
	Before  *daemonMessage `json:"before"`
	After   *daemonMessage `json:"after"`
	ID      string         `json:"id"`
	Author  string         `json:"author"`
	Content string         `json:"content"`
	Stamp   string         `json:"timestamp"`
	Error   string         `json:"error"`
}

func (c *daemonClient) Login(ctx context.Context, credsPath string, headless, humanize bool) (bool, error) {
	req := struct {
		CredsPath string `json:"credsPath"`
		Headless  bool   `json:"headless"`
		Humanize  bool   `json:"humanize"`
	}{CredsPath: credsPath, Headless: headless, Humanize: humanize}
	var resp struct {
		OK bool `json:"ok"`
	}
	if err := c.do(ctx, http.MethodPost, "/login", req, &resp); err != nil {
		return false, err
	}
	return resp.OK, nil
}

func (c *daemonClient) Whoami(ctx context.Context) (daemonUser, error) {
	var user daemonUser
	if err := c.do(ctx, http.MethodPost, "/whoami", struct{}{}, &user); err != nil {
		return daemonUser{}, err
	}
	return user, nil
}

func (c *daemonClient) Read(ctx context.Context, channelURL string, limit *int, api bool) ([]daemonMessage, error) {
	req := struct {
		URL   string `json:"url"`
		Limit *int   `json:"limit,omitempty"`
		API   bool   `json:"api"`
	}{URL: channelURL, Limit: limit, API: api}
	var resp struct {
		Messages []daemonMessage `json:"messages"`
	}
	if err := c.do(ctx, http.MethodPost, "/read", req, &resp); err != nil {
		return nil, err
	}
	return resp.Messages, nil
}

func (c *daemonClient) Latest(ctx context.Context, channelURL string) (*daemonMessage, error) {
	req := struct {
		URL string `json:"url"`
	}{URL: channelURL}
	var resp struct {
		Message *daemonMessage `json:"message"`
	}
	if err := c.do(ctx, http.MethodPost, "/latest", req, &resp); err != nil {
		return nil, err
	}
	return resp.Message, nil
}

func (c *daemonClient) Send(ctx context.Context, channelURL, text string) (*daemonMessage, error) {
	req := struct {
		URL  string `json:"url"`
		Text string `json:"text"`
	}{URL: channelURL, Text: text}
	var resp struct {
		Message *daemonMessage `json:"message"`
	}
	if err := c.do(ctx, http.MethodPost, "/send", req, &resp); err != nil {
		return nil, err
	}
	return resp.Message, nil
}

func (c *daemonClient) Typing(ctx context.Context, channelURL string) error {
	req := struct {
		URL string `json:"url"`
	}{URL: channelURL}
	var resp struct {
		OK *bool `json:"ok"`
	}
	if err := c.do(ctx, http.MethodPost, "/typing", req, &resp); err != nil {
		return err
	}
	if resp.OK != nil && !*resp.OK {
		return &daemonAPIError{Msg: "typing failed"}
	}
	return nil
}

func (c *daemonClient) Delete(ctx context.Context, channelURL string, ids []string, yes bool) (int, error) {
	req := struct {
		URL string   `json:"url"`
		IDs []string `json:"ids"`
		Yes bool     `json:"yes"`
	}{URL: channelURL, IDs: ids, Yes: yes}
	var resp struct {
		Deleted int `json:"deleted"`
	}
	if err := c.do(ctx, http.MethodPost, "/delete", req, &resp); err != nil {
		return 0, err
	}
	return resp.Deleted, nil
}

func (c *daemonClient) React(ctx context.Context, channelURL, messageID, emoji string) error {
	req := struct {
		URL       string `json:"url"`
		MessageID string `json:"messageId"`
		Emoji     string `json:"emoji"`
	}{URL: channelURL, MessageID: messageID, Emoji: emoji}
	return c.do(ctx, http.MethodPost, "/react", req, nil)
}

func (c *daemonClient) Unreact(ctx context.Context, channelURL, messageID, emoji string) error {
	req := struct {
		URL       string `json:"url"`
		MessageID string `json:"messageId"`
		Emoji     string `json:"emoji"`
	}{URL: channelURL, MessageID: messageID, Emoji: emoji}
	var resp struct {
		OK *bool `json:"ok"`
	}
	if err := c.do(ctx, http.MethodPost, "/unreact", req, &resp); err != nil {
		return err
	}
	if resp.OK != nil && !*resp.OK {
		return &daemonAPIError{Msg: "unreact failed"}
	}
	return nil
}

func (c *daemonClient) Edit(ctx context.Context, channelURL, messageID, text string) error {
	req := struct {
		URL       string `json:"url"`
		MessageID string `json:"messageId"`
		Text      string `json:"text"`
	}{URL: channelURL, MessageID: messageID, Text: text}
	return c.do(ctx, http.MethodPost, "/edit", req, nil)
}

func (c *daemonClient) Reply(ctx context.Context, channelURL, messageID, text string) error {
	req := struct {
		URL       string `json:"url"`
		MessageID string `json:"messageId"`
		Text      string `json:"text"`
	}{URL: channelURL, MessageID: messageID, Text: text}
	return c.do(ctx, http.MethodPost, "/reply", req, nil)
}

type daemonPollAnswer struct {
	Text  string `json:"text"`
	Emoji string `json:"emoji,omitempty"`
}

func (c *daemonClient) CreatePoll(ctx context.Context, channelURL string, spec messaging.PollSpec) (*daemonMessage, error) {
	answers := make([]daemonPollAnswer, 0, len(spec.Answers))
	for _, a := range spec.Answers {
		answers = append(answers, daemonPollAnswer{Text: a.Text, Emoji: a.Emoji})
	}
	req := struct {
		URL              string             `json:"url"`
		Content          string             `json:"content,omitempty"`
		Question         string             `json:"question"`
		Answers          []daemonPollAnswer `json:"answers"`
		DurationHours    int                `json:"durationHours"`
		AllowMultiselect bool               `json:"allowMultiselect"`
	}{
		URL:              channelURL,
		Content:          spec.Content,
		Question:         spec.Question,
		Answers:          answers,
		DurationHours:    spec.DurationHours,
		AllowMultiselect: spec.AllowMultiselect,
	}
	var resp struct {
		Message *daemonMessage `json:"message"`
	}
	if err := c.do(ctx, http.MethodPost, "/poll", req, &resp); err != nil {
		return nil, err
	}
	return resp.Message, nil
}

func (c *daemonClient) VotePoll(ctx context.Context, channelURL, messageID string, answerIDs []int) error {
	req := struct {
		URL       string `json:"url"`
		MessageID string `json:"messageId"`
		AnswerIDs []int  `json:"answerIds"`
	}{URL: channelURL, MessageID: messageID, AnswerIDs: answerIDs}
	var resp struct {
		OK *bool `json:"ok"`
	}
	if err := c.do(ctx, http.MethodPost, "/poll/vote", req, &resp); err != nil {
		return err
	}
	if resp.OK != nil && !*resp.OK {
		return &daemonAPIError{Msg: "poll vote failed"}
	}
	return nil
}

func (c *daemonClient) PollResults(ctx context.Context, channelURL, messageID string) (*discord.Poll, error) {
	req := struct {
		URL       string `json:"url"`
		MessageID string `json:"messageId"`
	}{URL: channelURL, MessageID: messageID}
	var resp struct {
		Poll *discord.Poll `json:"poll"`
	}
	if err := c.do(ctx, http.MethodPost, "/poll/results", req, &resp); err != nil {
		return nil, err
	}
	return resp.Poll, nil
}

func (c *daemonClient) PollVoters(ctx context.Context, channelURL, messageID string, answerID int) ([]messaging.PollVoter, error) {
	req := struct {
		URL       string `json:"url"`
		MessageID string `json:"messageId"`
		AnswerID  int    `json:"answerId"`
	}{URL: channelURL, MessageID: messageID, AnswerID: answerID}
	var resp struct {
		Users []messaging.PollVoter `json:"users"`
	}
	if err := c.do(ctx, http.MethodPost, "/poll/voters", req, &resp); err != nil {
		return nil, err
	}
	return resp.Users, nil
}

func (c *daemonClient) Pin(ctx context.Context, channelURL, messageID, action string) error {
	req := struct {
		URL       string `json:"url"`
		MessageID string `json:"messageId"`
		Action    string `json:"action"`
	}{URL: channelURL, MessageID: messageID, Action: action}
	var resp struct {
		OK *bool `json:"ok"`
	}
	if err := c.do(ctx, http.MethodPost, "/pin", req, &resp); err != nil {
		return err
	}
	if resp.OK != nil && !*resp.OK {
		return &daemonAPIError{Msg: action + " failed"}
	}
	return nil
}

func (c *daemonClient) ListPins(ctx context.Context, channelURL string) ([]daemonMessage, error) {
	req := struct {
		URL string `json:"url"`
	}{URL: channelURL}
	var resp struct {
		Pins []daemonMessage `json:"pins"`
	}
	if err := c.do(ctx, http.MethodPost, "/pins", req, &resp); err != nil {
		return nil, err
	}
	return resp.Pins, nil
}

type daemonChannel struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     int    `json:"type"`
	ParentID string `json:"parentId"`
	NSFW     bool   `json:"nsfw"`
	Topic    string `json:"topic"`
}

func (c *daemonClient) ListGuilds(ctx context.Context) ([]discord.Guild, error) {
	var resp struct {
		Guilds []discord.Guild `json:"guilds"`
	}
	if err := c.do(ctx, http.MethodPost, "/guilds", struct{}{}, &resp); err != nil {
		return nil, err
	}
	return resp.Guilds, nil
}

func (c *daemonClient) ListChannels(ctx context.Context, guildID string) ([]discord.Channel, error) {
	req := struct {
		GuildID string `json:"guildId"`
	}{GuildID: guildID}
	var resp struct {
		Channels []daemonChannel `json:"channels"`
	}
	if err := c.do(ctx, http.MethodPost, "/channels", req, &resp); err != nil {
		return nil, err
	}
	out := make([]discord.Channel, 0, len(resp.Channels))
	for _, ch := range resp.Channels {
		out = append(out, discord.Channel{
			ID: ch.ID, Name: ch.Name, Type: ch.Type,
			ParentID: ch.ParentID, NSFW: ch.NSFW, Topic: ch.Topic,
		})
	}
	return out, nil
}

func (c *daemonClient) Search(ctx context.Context, guildID, query string, limit int) (int, []daemonMessage, error) {
	req := struct {
		GuildID string `json:"guildId"`
		Query   string `json:"query"`
		Limit   int    `json:"limit,omitempty"`
	}{GuildID: guildID, Query: query, Limit: limit}
	var resp struct {
		Total    int             `json:"total"`
		Messages []daemonMessage `json:"messages"`
	}
	if err := c.do(ctx, http.MethodPost, "/search", req, &resp); err != nil {
		return 0, nil, err
	}
	return resp.Total, resp.Messages, nil
}

func (c *daemonClient) SendDM(ctx context.Context, userID, text string) (*daemonMessage, error) {
	req := struct {
		UserID string `json:"userId"`
		Text   string `json:"text"`
	}{UserID: userID, Text: text}
	var resp struct {
		Message *daemonMessage `json:"message"`
	}
	if err := c.do(ctx, http.MethodPost, "/dm", req, &resp); err != nil {
		return nil, err
	}
	return resp.Message, nil
}

func (c *daemonClient) CreateGroupDM(ctx context.Context, recipientIDs []string) (string, error) {
	req := struct {
		RecipientIDs []string `json:"recipientIds"`
	}{RecipientIDs: recipientIDs}
	var resp struct {
		GroupID string `json:"groupId"`
	}
	if err := c.do(ctx, http.MethodPost, "/dm/group", req, &resp); err != nil {
		return "", err
	}
	return resp.GroupID, nil
}

func (c *daemonClient) SendSticker(ctx context.Context, channelURL string, stickerIDs []string) (*daemonMessage, error) {
	req := struct {
		URL        string   `json:"url"`
		StickerIDs []string `json:"stickerIds"`
	}{URL: channelURL, StickerIDs: stickerIDs}
	var resp struct {
		Message *daemonMessage `json:"message"`
	}
	if err := c.do(ctx, http.MethodPost, "/sticker", req, &resp); err != nil {
		return nil, err
	}
	return resp.Message, nil
}

func (c *daemonClient) SetPresence(ctx context.Context, status string) error {
	req := struct {
		Status string `json:"status"`
	}{Status: status}
	var resp struct {
		OK *bool `json:"ok"`
	}
	if err := c.do(ctx, http.MethodPost, "/presence", req, &resp); err != nil {
		return err
	}
	if resp.OK != nil && !*resp.OK {
		return &daemonAPIError{Msg: "presence update failed"}
	}
	return nil
}

func (c *daemonClient) CreateThread(ctx context.Context, channelURL, name string, autoArchiveMinutes int) (*discord.Thread, string, error) {
	req := struct {
		URL                string `json:"url"`
		Name               string `json:"name"`
		AutoArchiveMinutes int    `json:"autoArchiveMinutes,omitempty"`
	}{URL: channelURL, Name: name, AutoArchiveMinutes: autoArchiveMinutes}
	var resp struct {
		Thread    *discord.Thread `json:"thread"`
		ChannelID string          `json:"channelId"`
	}
	if err := c.do(ctx, http.MethodPost, "/threads", req, &resp); err != nil {
		return nil, "", err
	}
	return resp.Thread, resp.ChannelID, nil
}

func (c *daemonClient) CreateThreadFrom(ctx context.Context, channelURL, messageID, name string) (string, error) {
	req := struct {
		URL       string `json:"url"`
		MessageID string `json:"messageId"`
		Name      string `json:"name"`
	}{URL: channelURL, MessageID: messageID, Name: name}
	var resp struct {
		ThreadID string `json:"threadId"`
	}
	if err := c.do(ctx, http.MethodPost, "/threads/from", req, &resp); err != nil {
		return "", err
	}
	return resp.ThreadID, nil
}

func (c *daemonClient) ListThreads(ctx context.Context, channelURL string) ([]discord.Thread, error) {
	req := struct {
		URL string `json:"url"`
	}{URL: channelURL}
	var resp struct {
		Threads []discord.Thread `json:"threads"`
	}
	if err := c.do(ctx, http.MethodPost, "/threads/list", req, &resp); err != nil {
		return nil, err
	}
	return resp.Threads, nil
}

func (c *daemonClient) JoinThread(ctx context.Context, threadID string) error {
	req := struct {
		ThreadID string `json:"threadId"`
	}{ThreadID: threadID}
	var resp struct {
		OK *bool `json:"ok"`
	}
	if err := c.do(ctx, http.MethodPost, "/threads/join", req, &resp); err != nil {
		return err
	}
	if resp.OK != nil && !*resp.OK {
		return &daemonAPIError{Msg: "thread join failed"}
	}
	return nil
}

func (c *daemonClient) Attach(ctx context.Context, channelURL string, paths []string) error {
	req := struct {
		URL   string   `json:"url"`
		Paths []string `json:"paths"`
	}{URL: channelURL, Paths: paths}
	var resp struct {
		OK *bool `json:"ok"`
	}
	if err := c.do(ctx, http.MethodPost, "/attach", req, &resp); err != nil {
		return err
	}
	if resp.OK != nil && !*resp.OK {
		return &daemonAPIError{Msg: "attach failed"}
	}
	return nil
}

func (c *daemonClient) Slash(ctx context.Context, channelURL, command string, args []string) (json.RawMessage, error) {
	if args == nil {
		args = []string{}
	}
	req := struct {
		URL     string   `json:"url"`
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}{URL: channelURL, Command: command, Args: args}
	var raw json.RawMessage
	if err := c.do(ctx, http.MethodPost, "/slash", req, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func (c *daemonClient) Export(ctx context.Context, channelURL, format string, limit *int, source string) (string, error) {
	req := struct {
		URL    string `json:"url"`
		Format string `json:"format"`
		Limit  *int   `json:"limit,omitempty"`
		Source string `json:"source"`
	}{URL: channelURL, Format: format, Limit: limit, Source: source}
	var resp struct {
		Content string `json:"content"`
	}
	if err := c.do(ctx, http.MethodPost, "/export", req, &resp); err != nil {
		return "", err
	}
	return resp.Content, nil
}

// Tool is the generic passthrough: POST /tools/{name} with {args:[...]}.
func (c *daemonClient) Tool(ctx context.Context, name string, args []string) (json.RawMessage, error) {
	if args == nil {
		args = []string{}
	}
	req := struct {
		Args []string `json:"args"`
	}{Args: args}
	var raw json.RawMessage
	if err := c.do(ctx, http.MethodPost, "/tools/"+url.PathEscape(name), req, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// Memory fetches memory statistics from the daemon (GET /debug/memory).
func (c *daemonClient) Memory(ctx context.Context) (memoryStats, error) {
	var st memoryStats
	if err := c.do(ctx, http.MethodGet, "/debug/memory", nil, &st); err != nil {
		return memoryStats{}, err
	}
	return st, nil
}

// Network fetches the daemon telemetry summary (GET /debug/network).
func (c *daemonClient) Network(ctx context.Context) (telemetry.Summary, error) {
	var sum telemetry.Summary
	if err := c.do(ctx, http.MethodGet, "/debug/network", nil, &sum); err != nil {
		return telemetry.Summary{}, err
	}
	return sum, nil
}

// Watch opens POST /watch and consumes the SSE/JSON-lines stream, calling
// onEvent for each JSON object until the stream ends or ctx is cancelled.
func (c *daemonClient) Watch(ctx context.Context, channelURL, source string, intervalMs int, onEvent func(watchEvent) error) error {
	req := struct {
		URL        string `json:"url"`
		Source     string `json:"source"`
		IntervalMs int    `json:"intervalMs"`
	}{URL: channelURL, Source: source, IntervalMs: intervalMs}
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/watch", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &e) == nil && e.Error != "" {
			return &daemonAPIError{Msg: e.Error}
		}
		msg := strings.TrimSpace(string(body))
		if msg == "" {
			msg = fmt.Sprintf("daemon returned HTTP %d", resp.StatusCode)
		}
		return &daemonAPIError{Msg: msg}
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		payload := ""
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "data:"):
			payload = strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
		case strings.HasPrefix(trimmed, "{"):
			payload = trimmed
		default:
			continue
		}
		if payload == "" {
			continue
		}
		if payload == "[DONE]" {
			return nil
		}
		var ev watchEvent
		if err := json.Unmarshal([]byte(payload), &ev); err != nil {
			return fmt.Errorf("decode watch event: %w", err)
		}
		if err := onEvent(ev); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	return ctx.Err()
}
