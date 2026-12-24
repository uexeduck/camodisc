package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
)

// Tool is one entry in the daemon's public tool registry. Handler receives the
// raw JSON request body from POST /tools/{name} and returns any JSON-encodable
// value, which becomes the 200 response body.
//
// Scope is "read" (the default when empty) or "write". Invoking a write-scope
// tool requires either the X-Camodisc-Allow-Write: true header or the server's
// AllowWriteTools option.
type Tool struct {
	Name        string
	Description string
	Scope       string
	Handler     func(ctx context.Context, input json.RawMessage) (any, error)
}

// ToolInfo is the public description of a registered tool returned by GET /tools.
type ToolInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Scope       string `json:"scope"`
}

// normalizeToolScope maps every non-"write" scope to the safe "read" default.
func normalizeToolScope(scope string) string {
	if strings.EqualFold(strings.TrimSpace(scope), "write") {
		return "write"
	}
	return "read"
}

// ToolRegistry is a thread-safe map of tool name to Tool.
type ToolRegistry struct {
	mu    sync.RWMutex
	tools map[string]Tool
}

// NewToolRegistry returns an empty ToolRegistry.
func NewToolRegistry() *ToolRegistry {
	return &ToolRegistry{tools: map[string]Tool{}}
}

// Register adds t to the registry, replacing any existing tool with the same
// name. Tools with an empty name are ignored.
func (r *ToolRegistry) Register(t Tool) {
	if r == nil || t.Name == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tools == nil {
		r.tools = map[string]Tool{}
	}
	r.tools[t.Name] = t
}

// Get returns the tool registered under name, if any.
func (r *ToolRegistry) Get(name string) (Tool, bool) {
	if r == nil {
		return Tool{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

// List returns descriptions of every registered tool, sorted by name.
func (r *ToolRegistry) List() []ToolInfo {
	if r == nil {
		return []ToolInfo{}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ToolInfo, 0, len(r.tools))
	for _, t := range r.tools {
		out = append(out, ToolInfo{Name: t.Name, Description: t.Description, Scope: normalizeToolScope(t.Scope)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (s *Server) toolRegistry() *ToolRegistry {
	if s.Tools == nil {
		return nil
	}
	return s.Tools
}

func (s *Server) handleToolsList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"tools": s.toolRegistry().List()})
}

func (s *Server) handleToolInvoke(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	tool, ok := s.toolRegistry().Get(name)
	if !ok {
		writeError(w, http.StatusNotFound, "unknown tool: "+name)
		return
	}
	// Write-scope tools need explicit confirmation: either the request carries
	// X-Camodisc-Allow-Write: true or the daemon was started with --allow-write-tools.
	if normalizeToolScope(tool.Scope) == "write" &&
		!s.AllowWriteTools &&
		!s.cfg.AllowWriteTools &&
		!strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Camodisc-Allow-Write")), "true") {
		writeError(w, http.StatusForbidden, "write-scope tool requires confirmation")
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	result, err := tool.Handler(r.Context(), json.RawMessage(body))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, result)
}
