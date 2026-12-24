package daemon

import (
	"github.com/uexeduck/camodisc/internal/discord"
	"net/http"
	"strings"
)

func (s *Server) handleGuilds(w http.ResponseWriter, r *http.Request) {
	var req struct{}
	if err := decodeJSON(r, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	defer s.beginPhase("guilds")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	guilds, err := ops.ListGuilds(r.Context())
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if guilds == nil {
		guilds = []discord.Guild{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"guilds": guilds})
}

type channelsRequest struct {
	GuildID string `json:"guildId"`
}
type channelResponse struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     int    `json:"type"`
	ParentID string `json:"parentId"`
	NSFW     bool   `json:"nsfw"`
	Topic    string `json:"topic"`
}

func (s *Server) handleChannels(w http.ResponseWriter, r *http.Request) {
	var req channelsRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.GuildID = strings.TrimSpace(req.GuildID)
	if req.GuildID == "" {
		writeError(w, http.StatusBadRequest, "guildId is required")
		return
	}
	defer s.beginPhase("channels")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	channels, err := ops.ListChannels(r.Context(), req.GuildID)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	out := make([]channelResponse, 0, len(channels))
	for _, ch := range channels {
		out = append(out, channelResponse{
			ID: ch.ID, Name: ch.Name, Type: ch.Type,
			ParentID: ch.ParentID, NSFW: ch.NSFW, Topic: ch.Topic,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": out})
}

type searchRequest struct {
	GuildID string `json:"guildId"`
	Query   string `json:"query"`
	Limit   *int   `json:"limit"`
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	var req searchRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.GuildID = strings.TrimSpace(req.GuildID)
	req.Query = strings.TrimSpace(req.Query)
	if req.GuildID == "" {
		writeError(w, http.StatusBadRequest, "guildId is required")
		return
	}
	if req.Query == "" {
		writeError(w, http.StatusBadRequest, "query is required")
		return
	}
	if req.Limit != nil && *req.Limit < 0 {
		writeError(w, http.StatusBadRequest, "limit must be non-negative")
		return
	}
	limit := 0
	if req.Limit != nil {
		limit = *req.Limit
	}
	defer s.beginPhase("search")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	total, msgs, err := ops.SearchMessages(r.Context(), req.GuildID, req.Query, limit)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if msgs == nil {
		msgs = []discord.Message{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "messages": msgs})
}

type threadCreateRequest struct {
	URL                string `json:"url"`
	Name               string `json:"name"`
	AutoArchiveMinutes int    `json:"autoArchiveMinutes"`
}

func (s *Server) handleThreadCreate(w http.ResponseWriter, r *http.Request) {
	var req threadCreateRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.Name = strings.TrimSpace(req.Name)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if req.AutoArchiveMinutes < 0 {
		writeError(w, http.StatusBadRequest, "autoArchiveMinutes must be non-negative")
		return
	}
	defer s.beginPhase("thread_create")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	thread, channelID, err := ops.CreateThread(r.Context(), req.URL, req.Name, req.AutoArchiveMinutes)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if thread == nil {
		writeError(w, http.StatusInternalServerError, "thread was not created")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"thread": thread, "channelId": channelID})
}

type threadFromRequest struct {
	URL       string `json:"url"`
	MessageID string `json:"messageId"`
	Name      string `json:"name"`
}

// handleThreadCreateFrom creates a thread from a source message: via the
// message's UI action in dom-mode, or as a REST channel thread otherwise.
func (s *Server) handleThreadCreateFrom(w http.ResponseWriter, r *http.Request) {
	var req threadFromRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.MessageID = strings.TrimSpace(req.MessageID)
	req.Name = strings.TrimSpace(req.Name)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.MessageID == "" {
		writeError(w, http.StatusBadRequest, "messageId is required")
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	defer s.beginPhase("thread_from_create")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	threadID, err := ops.CreateThreadFrom(r.Context(), req.URL, req.MessageID, req.Name)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if threadID == "" {
		writeError(w, http.StatusInternalServerError, "thread was not created")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"threadId": threadID})
}
func (s *Server) handleThreads(w http.ResponseWriter, r *http.Request) {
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
	defer s.beginPhase("threads")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	threads, err := ops.ListThreads(r.Context(), req.URL)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if threads == nil {
		threads = []discord.Thread{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"threads": threads})
}

type threadJoinRequest struct {
	ThreadID string `json:"threadId"`
}

func (s *Server) handleThreadJoin(w http.ResponseWriter, r *http.Request) {
	var req threadJoinRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.ThreadID = strings.TrimSpace(req.ThreadID)
	if req.ThreadID == "" {
		writeError(w, http.StatusBadRequest, "threadId is required")
		return
	}
	defer s.beginPhase("thread_join")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if err := ops.JoinThread(r.Context(), req.ThreadID); err != nil {
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
