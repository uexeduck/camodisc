package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/export"
	"net/http"
	"strings"
	"time"
)

func (s *Server) handleWhoAmI(w http.ResponseWriter, r *http.Request) {
	defer s.beginPhase("whoami")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	user, err := ops.WhoAmI(r.Context())
	if err != nil {
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, user)
}

type readRequest struct {
	URL   string `json:"url"`
	Limit *int   `json:"limit"`
	API   bool   `json:"api"`
}

func (s *Server) handleRead(w http.ResponseWriter, r *http.Request) {
	var req readRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.Limit != nil && *req.Limit < 0 {
		writeError(w, http.StatusBadRequest, "limit must be non-negative")
		return
	}

	defer s.beginPhase("read")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	msgs, err := ops.Read(r.Context(), req.URL, req.Limit, req.API)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if msgs == nil {
		msgs = []discord.Message{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": msgs})
}

type urlRequest struct {
	URL string `json:"url"`
}

func (s *Server) handleLatest(w http.ResponseWriter, r *http.Request) {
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

	defer s.beginPhase("latest")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	msg, err := ops.Latest(r.Context(), req.URL)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if msg == nil {
		writeError(w, http.StatusNotFound, "no messages")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": msg})
}

type exportRequest struct {
	URL    string `json:"url"`
	Format string `json:"format"`
	Limit  *int   `json:"limit"`
	Source string `json:"source"`
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	var req exportRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format != "json" && format != "md" {
		writeError(w, http.StatusBadRequest, "format must be 'json' or 'md'")
		return
	}
	if req.Limit != nil && *req.Limit < 0 {
		writeError(w, http.StatusBadRequest, "limit must be non-negative")
		return
	}
	source := strings.ToLower(strings.TrimSpace(req.Source))
	if source == "" {
		source = "dom"
	}
	if source != "dom" && source != "api" {
		writeError(w, http.StatusBadRequest, "source must be 'dom' or 'api'")
		return
	}

	defer s.beginPhase("export")()
	ops, err := s.opsForRequest(true)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	content, meta, err := ops.Export(r.Context(), req.URL, format, req.Limit, source)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Content string      `json:"content"`
		Meta    export.Meta `json:"meta"`
	}{Content: content, Meta: meta})
}

type watchRequest struct {
	URL        string `json:"url"`
	Source     string `json:"source"`
	IntervalMs int    `json:"intervalMs"`
}

// handleWatch streams watcher events as Server-Sent Events:
//
//	data: {"type":"message","message":{...}}
//
// ops.Watch holds only this channel's page lock for the entire stream because
// watcher.WatchChannel drives the Playwright page inline on this goroutine.
// Other channels keep working concurrently; a second request for the same
// channel waits on its page lock. The client ends the stream by closing the
// connection (cancelling r.Context()).
func (s *Server) handleWatch(w http.ResponseWriter, r *http.Request) {
	var req watchRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	source := strings.ToLower(strings.TrimSpace(req.Source))
	if source == "" {
		source = "dom"
	}
	if source != "dom" && source != "api" {
		writeError(w, http.StatusBadRequest, "source must be 'dom' or 'api'")
		return
	}
	if req.IntervalMs < 0 {
		writeError(w, http.StatusBadRequest, "intervalMs must be non-negative")
		return
	}
	interval := 2 * time.Second
	if req.IntervalMs > 0 {
		interval = time.Duration(req.IntervalMs) * time.Millisecond
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming is not supported")
		return
	}

	defer s.beginPhase("watch")()
	ops, err := s.opsForRequest(false)
	if err != nil {
		writeRequestError(w, err)
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	emit := func(ev WatchEvent) {
		data, err := json.Marshal(ev)
		if err != nil {
			return
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			cancel()
			return
		}
		flusher.Flush()
	}

	if err := ops.Watch(ctx, req.URL, source, interval, emit); err != nil && ctx.Err() == nil {
		emit(WatchEvent{Type: "error", Message: err.Error()})
	}
}
