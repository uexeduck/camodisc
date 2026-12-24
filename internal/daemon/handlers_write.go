package daemon

import (
	"fmt"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/messaging"
	"net/http"
	"strings"
)

type sendRequest struct {
	URL  string `json:"url"`
	Text string `json:"text"`
}

func (s *Server) handleSend(w http.ResponseWriter, r *http.Request) {
	var req sendRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.Text == "" {
		writeError(w, http.StatusBadRequest, "text is required")
		return
	}

	defer s.beginPhase("send")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	msg, err := ops.Send(r.Context(), req.URL, req.Text)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if msg == nil {
		writeError(w, http.StatusInternalServerError, "message was not sent")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": msg})
}
func (s *Server) handleTyping(w http.ResponseWriter, r *http.Request) {
	var req urlRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}

	defer s.beginPhase("typing")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	ok, err := ops.Typing(r.Context(), req.URL)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": ok})
}

type deleteRequest struct {
	URL string   `json:"url"`
	IDs []string `json:"ids"`
	Yes bool     `json:"yes"`
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	var req deleteRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	ids := make([]string, 0, len(req.IDs))
	for _, id := range req.IDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			ids = append(ids, trimmed)
		}
	}
	if len(ids) == 0 {
		writeError(w, http.StatusBadRequest, "ids is required")
		return
	}
	// Same guard as the CLI's --yes: without confirmation, list nothing and
	// delete nothing.
	if !req.Yes {
		writeError(w, http.StatusConflict, "deleting messages requires yes=true")
		return
	}

	defer s.beginPhase("delete")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	deleted, err := ops.Delete(r.Context(), req.URL, ids)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"deleted": deleted})
}

type reactRequest struct {
	URL       string `json:"url"`
	MessageID string `json:"messageId"`
	Emoji     string `json:"emoji"`
}

func (s *Server) handleReact(w http.ResponseWriter, r *http.Request) {
	var req reactRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.MessageID = strings.TrimSpace(req.MessageID)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.MessageID == "" {
		writeError(w, http.StatusBadRequest, "messageId is required")
		return
	}
	if req.Emoji == "" {
		writeError(w, http.StatusBadRequest, "emoji is required")
		return
	}

	defer s.beginPhase("react")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	ok, err := ops.React(r.Context(), req.URL, req.MessageID, req.Emoji)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": ok})
}
func (s *Server) handleUnreact(w http.ResponseWriter, r *http.Request) {
	var req reactRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.MessageID = strings.TrimSpace(req.MessageID)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.MessageID == "" {
		writeError(w, http.StatusBadRequest, "messageId is required")
		return
	}
	if req.Emoji == "" {
		writeError(w, http.StatusBadRequest, "emoji is required")
		return
	}

	defer s.beginPhase("unreact")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if err := ops.Unreact(r.Context(), req.URL, req.MessageID, req.Emoji); err != nil {
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type messageTextRequest struct {
	URL       string `json:"url"`
	MessageID string `json:"messageId"`
	Text      string `json:"text"`
}

func (s *Server) handleEdit(w http.ResponseWriter, r *http.Request) {
	var req messageTextRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.MessageID = strings.TrimSpace(req.MessageID)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.MessageID == "" {
		writeError(w, http.StatusBadRequest, "messageId is required")
		return
	}
	if req.Text == "" {
		writeError(w, http.StatusBadRequest, "text is required")
		return
	}

	defer s.beginPhase("edit")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	msg, err := ops.Edit(r.Context(), req.URL, req.MessageID, req.Text)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if msg == nil {
		writeError(w, http.StatusInternalServerError, "edit failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": msg})
}
func (s *Server) handleReply(w http.ResponseWriter, r *http.Request) {
	var req messageTextRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.MessageID = strings.TrimSpace(req.MessageID)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.MessageID == "" {
		writeError(w, http.StatusBadRequest, "messageId is required")
		return
	}
	if req.Text == "" {
		writeError(w, http.StatusBadRequest, "text is required")
		return
	}

	defer s.beginPhase("reply")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	msg, err := ops.Reply(r.Context(), req.URL, req.MessageID, req.Text)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if msg == nil {
		writeError(w, http.StatusInternalServerError, "reply failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": msg})
}

type pollAnswerRequest struct {
	Text  string `json:"text"`
	Emoji string `json:"emoji"`
}
type pollRequest struct {
	URL              string              `json:"url"`
	Content          string              `json:"content"`
	Question         string              `json:"question"`
	Answers          []pollAnswerRequest `json:"answers"`
	DurationHours    int                 `json:"durationHours"`
	AllowMultiselect bool                `json:"allowMultiselect"`
}

func (s *Server) handlePoll(w http.ResponseWriter, r *http.Request) {
	var req pollRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.Question = strings.TrimSpace(req.Question)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.Question == "" {
		writeError(w, http.StatusBadRequest, "question is required")
		return
	}
	if len(req.Answers) == 0 {
		writeError(w, http.StatusBadRequest, "answers is required")
		return
	}
	if len(req.Answers) > 10 {
		writeError(w, http.StatusBadRequest, "at most 10 answers are allowed")
		return
	}
	answers := make([]messaging.PollAnswerSpec, 0, len(req.Answers))
	for i, a := range req.Answers {
		text := strings.TrimSpace(a.Text)
		if text == "" {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("answers[%d].text is required", i))
			return
		}
		answers = append(answers, messaging.PollAnswerSpec{Text: text, Emoji: strings.TrimSpace(a.Emoji)})
	}
	// Same message as the camodisc facade's dom-mode CreatePoll guard.
	const domModePollCaption = "poll caption/content is not supported in dom-mode; omit content or disable dom-mode"
	if s.DomMode && strings.TrimSpace(req.Content) != "" {
		writeError(w, http.StatusBadRequest, domModePollCaption)
		return
	}
	spec := messaging.PollSpec{
		Content:          req.Content,
		Question:         req.Question,
		Answers:          answers,
		DurationHours:    req.DurationHours,
		AllowMultiselect: req.AllowMultiselect,
	}

	defer s.beginPhase("poll")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	msg, err := ops.CreatePoll(r.Context(), req.URL, spec)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if msg == nil {
		writeError(w, http.StatusInternalServerError, "poll create failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": msg})
}

type pollVoteRequest struct {
	URL       string `json:"url"`
	MessageID string `json:"messageId"`
	AnswerIDs []int  `json:"answerIds"`
}

func (s *Server) handlePollVote(w http.ResponseWriter, r *http.Request) {
	var req pollVoteRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.MessageID = strings.TrimSpace(req.MessageID)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.MessageID == "" {
		writeError(w, http.StatusBadRequest, "messageId is required")
		return
	}
	if len(req.AnswerIDs) == 0 {
		writeError(w, http.StatusBadRequest, "answerIds is required")
		return
	}
	for _, id := range req.AnswerIDs {
		if id <= 0 {
			writeError(w, http.StatusBadRequest, "answerIds must be positive integers")
			return
		}
	}

	defer s.beginPhase("poll_vote")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if err := ops.VotePoll(r.Context(), req.URL, req.MessageID, req.AnswerIDs); err != nil {
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type pollMessageRequest struct {
	URL       string `json:"url"`
	MessageID string `json:"messageId"`
}

func (s *Server) handlePollResults(w http.ResponseWriter, r *http.Request) {
	var req pollMessageRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.MessageID = strings.TrimSpace(req.MessageID)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.MessageID == "" {
		writeError(w, http.StatusBadRequest, "messageId is required")
		return
	}

	defer s.beginPhase("poll_results")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	poll, err := ops.PollResults(r.Context(), req.URL, req.MessageID)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if poll == nil {
		writeError(w, http.StatusNotFound, "poll results unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"poll": poll})
}

type pollVotersRequest struct {
	URL       string `json:"url"`
	MessageID string `json:"messageId"`
	AnswerID  int    `json:"answerId"`
}

func (s *Server) handlePollVoters(w http.ResponseWriter, r *http.Request) {
	var req pollVotersRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.MessageID = strings.TrimSpace(req.MessageID)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.MessageID == "" {
		writeError(w, http.StatusBadRequest, "messageId is required")
		return
	}
	if req.AnswerID <= 0 {
		writeError(w, http.StatusBadRequest, "answerId is required")
		return
	}

	defer s.beginPhase("poll_voters")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	users, err := ops.PollVoters(r.Context(), req.URL, req.MessageID, req.AnswerID)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if users == nil {
		users = []messaging.PollVoter{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

type pinRequest struct {
	URL       string `json:"url"`
	MessageID string `json:"messageId"`
	Action    string `json:"action"`
}

func (s *Server) handlePin(w http.ResponseWriter, r *http.Request) {
	var req pinRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.MessageID = strings.TrimSpace(req.MessageID)
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.MessageID == "" {
		writeError(w, http.StatusBadRequest, "messageId is required")
		return
	}
	if action != "pin" && action != "unpin" {
		writeError(w, http.StatusBadRequest, "action must be 'pin' or 'unpin'")
		return
	}

	defer s.beginPhase(action)()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if action == "pin" {
		err = ops.Pin(r.Context(), req.URL, req.MessageID)
	} else {
		err = ops.Unpin(r.Context(), req.URL, req.MessageID)
	}
	if err != nil {
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
func (s *Server) handlePins(w http.ResponseWriter, r *http.Request) {
	var req urlRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}

	defer s.beginPhase("pins")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	pins, err := ops.ListPins(r.Context(), req.URL)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if pins == nil {
		pins = []discord.Message{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"pins": pins})
}

type dmRequest struct {
	UserID string `json:"userId"`
	Text   string `json:"text"`
}

func (s *Server) handleDM(w http.ResponseWriter, r *http.Request) {
	var req dmRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.UserID = strings.TrimSpace(req.UserID)
	if req.UserID == "" {
		writeError(w, http.StatusBadRequest, "userId is required")
		return
	}
	if req.Text == "" {
		writeError(w, http.StatusBadRequest, "text is required")
		return
	}
	defer s.beginPhase("dm")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	msg, err := ops.SendDM(r.Context(), req.UserID, req.Text)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if msg == nil {
		writeError(w, http.StatusInternalServerError, "message was not sent")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": msg})
}

// validateSnowflakeID mirrors messaging.validateSnowflake at the HTTP
// boundary: trimmed non-empty all-digit snowflake.
func validateSnowflakeID(raw, field string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("%s is required (non-empty numeric snowflake)", field)
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return "", fmt.Errorf("%s must be a numeric snowflake, got %q", field, raw)
		}
	}
	return s, nil
}

type groupDMRequest struct {
	RecipientIDs []string `json:"recipientIds"`
}

func (s *Server) handleGroupDM(w http.ResponseWriter, r *http.Request) {
	var req groupDMRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(req.RecipientIDs) == 0 {
		writeError(w, http.StatusBadRequest, "recipientIds is required (at least 2)")
		return
	}
	clean := make([]string, 0, len(req.RecipientIDs))
	seen := make(map[string]struct{}, len(req.RecipientIDs))
	for i, raw := range req.RecipientIDs {
		id, err := validateSnowflakeID(raw, fmt.Sprintf("recipientIds[%d]", i))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		clean = append(clean, id)
	}
	if len(clean) < 2 {
		writeError(w, http.StatusBadRequest, fmt.Sprintf(
			"group DM needs at least 2 unique recipients (got %d)", len(clean)))
		return
	}
	if len(clean) > 10 {
		writeError(w, http.StatusBadRequest, fmt.Sprintf(
			"discord allows at most 10 recipients in a group DM, got %d", len(clean)))
		return
	}

	defer s.beginPhase("group_dm")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	groupID, err := ops.CreateGroupDM(r.Context(), clean)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if groupID == "" {
		writeError(w, http.StatusInternalServerError, "group DM was not created")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"groupId": groupID})
}

type stickerRequest struct {
	URL        string   `json:"url"`
	StickerIDs []string `json:"stickerIds"`
}

func (s *Server) handleSticker(w http.ResponseWriter, r *http.Request) {
	var req stickerRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if len(req.StickerIDs) == 0 {
		writeError(w, http.StatusBadRequest, "stickerIds is required (1 to 3)")
		return
	}
	if len(req.StickerIDs) > 3 {
		writeError(w, http.StatusBadRequest, fmt.Sprintf(
			"discord allows at most 3 stickers per message, got %d", len(req.StickerIDs)))
		return
	}
	ids := make([]string, 0, len(req.StickerIDs))
	for i, raw := range req.StickerIDs {
		id, err := validateSnowflakeID(raw, fmt.Sprintf("stickerIds[%d]", i))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		ids = append(ids, id)
	}

	defer s.beginPhase("sticker")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	msg, err := ops.SendSticker(r.Context(), req.URL, ids)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if msg == nil {
		writeError(w, http.StatusInternalServerError, "sticker was not sent")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": msg})
}

type presenceRequest struct {
	Status string `json:"status"`
}

func (s *Server) handlePresence(w http.ResponseWriter, r *http.Request) {
	var req presenceRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	status := strings.ToLower(strings.TrimSpace(req.Status))
	switch status {
	case "online", "idle", "dnd", "invisible":
	default:
		writeError(w, http.StatusBadRequest, fmt.Sprintf(
			"invalid presence status %q (want one of: online, idle, dnd, invisible)", req.Status))
		return
	}

	defer s.beginPhase("presence")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if err := ops.SetPresence(r.Context(), status); err != nil {
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// attachRequest carries DAEMON-HOST local paths. Attach uploads files from the
// daemon machine, not the CLI machine, so it is only reachable on the bearer-
// authenticated loopback listener.
type attachRequest struct {
	URL   string   `json:"url"`
	Paths []string `json:"paths"`
}

func (s *Server) handleAttach(w http.ResponseWriter, r *http.Request) {
	var req attachRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if len(req.Paths) == 0 {
		writeError(w, http.StatusBadRequest, "paths is required")
		return
	}
	paths := make([]string, 0, len(req.Paths))
	for i, p := range req.Paths {
		p = strings.TrimSpace(p)
		if p == "" {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("paths[%d] must not be empty", i))
			return
		}
		paths = append(paths, p)
	}
	defer s.beginPhase("attach")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	msg, err := ops.Attach(r.Context(), req.URL, paths)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if msg == nil {
		writeError(w, http.StatusInternalServerError, "attach was not confirmed in the channel")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": msg})
}

type slashRequest struct {
	URL     string   `json:"url"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

func (s *Server) handleSlash(w http.ResponseWriter, r *http.Request) {
	var req slashRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.Command = strings.TrimSpace(req.Command)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.Command == "" {
		writeError(w, http.StatusBadRequest, "command is required")
		return
	}
	if req.Args == nil {
		req.Args = []string{}
	}

	defer s.beginPhase("slash")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	reply, err := ops.Slash(r.Context(), req.URL, req.Command, req.Args)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if reply == nil {
		writeError(w, http.StatusInternalServerError, "command was not sent or no reply received")
		return
	}
	writeJSON(w, http.StatusOK, reply)
}
