package messaging

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/discord"
)

// DefaultPollDurationHours is Discord's default poll duration when no duration
// is supplied (24 hours). PollSpec.DurationHours <= 0 selects this value.
const DefaultPollDurationHours = 24

// PollAnswerSpec is one answer supplied when creating a poll. Emoji is
// optional; an empty value omits the emoji key from the wire payload.
type PollAnswerSpec struct {
	Text  string `json:"text"`
	Emoji string `json:"emoji,omitempty"`
}

// PollSpec is the caller-facing description of a poll to create. Content is
// optional message text sent alongside the poll.
type PollSpec struct {
	Content          string           `json:"content,omitempty"`
	Question         string           `json:"question"`
	Answers          []PollAnswerSpec `json:"answers"`
	DurationHours    int              `json:"durationHours,omitempty"`
	AllowMultiselect bool             `json:"allowMultiselect"`
}

// PollOptions controls optional poll API behavior.
type PollOptions struct {
	// TokenWaitS bounds waiting for the page's session token. <= 0 uses the
	// standard apiTokenWait budget (8s).
	TokenWaitS float64
}

// PollVoter is one user returned by the poll voters endpoint.
type PollVoter struct {
	ID         string `json:"id"`
	Username   string `json:"username"`
	GlobalName string `json:"global_name"`
}

// buildPollPayload validates spec and builds the POST /channels/{id}/messages
// body. Pure function so the wire shape can be tested without a browser.
func buildPollPayload(spec PollSpec) (map[string]any, error) {
	question := strings.TrimSpace(spec.Question)
	if question == "" {
		return nil, errors.New("poll question is required")
	}
	if len(spec.Answers) == 0 {
		return nil, errors.New("poll requires at least one answer")
	}
	if len(spec.Answers) > 10 {
		return nil, errors.New("poll allows at most 10 answers")
	}
	answers := make([]map[string]any, 0, len(spec.Answers))
	for i, a := range spec.Answers {
		text := strings.TrimSpace(a.Text)
		if text == "" {
			return nil, fmt.Errorf("poll answer %d text is required", i+1)
		}
		media := map[string]any{"text": text}
		if emoji := strings.TrimSpace(a.Emoji); emoji != "" {
			media["emoji"] = map[string]any{"name": emoji}
		}
		answers = append(answers, map[string]any{"poll_media": media})
	}
	duration := spec.DurationHours
	if duration <= 0 {
		duration = DefaultPollDurationHours
	}
	payload := map[string]any{
		"poll": map[string]any{
			"question":          map[string]any{"text": question},
			"answers":           answers,
			"duration":          duration,
			"allow_multiselect": spec.AllowMultiselect,
		},
	}
	if strings.TrimSpace(spec.Content) != "" {
		payload["content"] = spec.Content
	}
	return payload, nil
}

// CreatePoll creates a poll by POSTing to /channels/{id}/messages and returns
// the flattened message (with Poll populated).
//
// DurationHours <= 0 selects Discord's default of 24 hours.
func CreatePoll(
	ctx context.Context,
	page playwright.Page,
	channelOrURL any,
	spec PollSpec,
	opts PollOptions,
) (*discord.Message, error) {
	payload, err := buildPollPayload(spec)
	if err != nil {
		return nil, err
	}
	channelID, err := resolveChannelID(channelOrURL)
	if err != nil {
		return nil, err
	}
	wait := apiTokenWait
	if opts.TokenWaitS > 0 {
		wait = time.Duration(opts.TokenWaitS * float64(time.Second))
	}
	ok, data, info := apiRequestWait(
		ctx, page, "POST",
		fmt.Sprintf("/channels/%s/messages", channelID),
		payload,
		wait,
	)
	if !ok {
		return nil, fmt.Errorf("poll create failed: %s", info)
	}
	msg, isObj := decodeAPIMessage(data)
	if !isObj {
		return nil, errors.New("poll create returned an unexpected response")
	}
	return msg, nil
}

// VotePoll casts the logged-in user's vote on a poll message.
func VotePoll(
	ctx context.Context,
	page playwright.Page,
	channelID, messageID string,
	answerIDs []int,
) error {
	channelID, err := validateSnowflake(channelID, "channelID")
	if err != nil {
		return err
	}
	msgID, err := validateSnowflake(messageID, "messageID")
	if err != nil {
		return err
	}
	if len(answerIDs) == 0 {
		return errors.New("at least one answer id is required")
	}
	for _, id := range answerIDs {
		if id <= 0 {
			return fmt.Errorf("answer id must be a positive integer, got %d", id)
		}
	}
	ok, _, info := apiRequest(
		ctx, page, "PUT",
		fmt.Sprintf("/channels/%s/polls/%s/answers/@me", channelID, msgID),
		map[string]any{"answer_ids": answerIDs},
	)
	if !ok {
		return fmt.Errorf("poll vote failed: %s", info)
	}
	return nil
}

// PollResults reads the poll object attached to messageID from the recent
// message list (a single-message GET may be forbidden by Discord).
func PollResults(
	ctx context.Context,
	page playwright.Page,
	channelID, messageID string,
) (*discord.Poll, error) {
	channelID, err := validateSnowflake(channelID, "channelID")
	if err != nil {
		return nil, err
	}
	msgID, err := validateSnowflake(messageID, "messageID")
	if err != nil {
		return nil, err
	}
	token := discord.WaitForToken(page, apiTokenWait, tokenPoll)
	if token == "" {
		return nil, errors.New("no session token (not logged in -- run `--login` or check creds.txt)")
	}
	client := &discord.Client{Token: token}
	msgs, err := client.APIMessages(ctx, channelID, 100)
	if err != nil {
		return nil, fmt.Errorf("poll results: %w", err)
	}
	for i := range msgs {
		m := &msgs[i]
		if m.ID != msgID {
			continue
		}
		if m.Poll == nil {
			return nil, fmt.Errorf("message %s has no poll", msgID)
		}
		return m.Poll, nil
	}
	return nil, errors.New("poll message not found in recent messages")
}

// PollVoters lists the users who voted for answerID on a poll message.
func PollVoters(
	ctx context.Context,
	page playwright.Page,
	channelID, messageID string,
	answerID int,
) ([]PollVoter, error) {
	channelID, err := validateSnowflake(channelID, "channelID")
	if err != nil {
		return nil, err
	}
	msgID, err := validateSnowflake(messageID, "messageID")
	if err != nil {
		return nil, err
	}
	if answerID <= 0 {
		return nil, fmt.Errorf("answer id must be a positive integer, got %d", answerID)
	}
	ok, data, info := apiRequest(
		ctx, page, "GET",
		fmt.Sprintf("/channels/%s/polls/%s/answers/%d", channelID, msgID, answerID),
		nil,
	)
	if !ok {
		return nil, fmt.Errorf("poll voters failed: %s", info)
	}
	var resp struct {
		Users []PollVoter `json:"users"`
	}
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &resp); err != nil {
			return nil, fmt.Errorf("decode poll voters: %w", err)
		}
	}
	if resp.Users == nil {
		resp.Users = []PollVoter{}
	}
	return resp.Users, nil
}
