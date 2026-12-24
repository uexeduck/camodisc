package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// DefaultAuditLogPath is where the send-side audit ledger lives when Options
// leaves AuditLogPath empty and AuditLogDisabled is false.
const DefaultAuditLogPath = "camodisc-audit.jsonl"

// AuditEntry is one confirmed send-side operation appended to the audit
// ledger as a single JSON line.
//
// Op is one of "send", "edit", "reply", "react", "unreact", "delete", "slash", "typing".
// MessageID is set when the operation had a target message or returned one.
// OK is false and Error is non-empty when the underlying messaging call
// failed. Via identifies the caller ("daemon").
type AuditEntry struct {
	TS         string `json:"ts"`
	Op         string `json:"op"`
	ChannelURL string `json:"channel_url"`
	MessageID  string `json:"message_id,omitempty"`
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
	Via        string `json:"via"`
}

// AuditLedger appends AuditEntry lines to a JSONL file. It is safe for
// concurrent use; a nil or disabled ledger drops records. Ledger write
// failures never fail the messaging operation that produced the entry.
type AuditLedger struct {
	mu       sync.Mutex
	path     string
	disabled bool
	now      func() time.Time
}

func newAuditLedger(path string, disabled bool) *AuditLedger {
	if disabled {
		return &AuditLedger{disabled: true}
	}
	if path == "" {
		path = DefaultAuditLogPath
	}
	return &AuditLedger{path: path, now: time.Now}
}

// Path returns the ledger's file path, or "" when disabled.
func (l *AuditLedger) Path() string {
	if l == nil || l.disabled {
		return ""
	}
	return l.path
}

// Enabled reports whether the ledger writes entries.
func (l *AuditLedger) Enabled() bool {
	return l != nil && !l.disabled
}

// Record stamps and appends e to the ledger. Zero TS, Via and non-OK Error
// fields are filled in from the entry itself.
func (l *AuditLedger) Record(e AuditEntry) {
	if l == nil || l.disabled {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if e.TS == "" {
		now := time.Now
		if l.now != nil {
			now = l.now
		}
		e.TS = now().UTC().Format(time.RFC3339)
	}
	if e.Via == "" {
		e.Via = "daemon"
	}
	if e.OK {
		e.Error = ""
	}
	line, err := json.Marshal(e)
	if err != nil {
		return
	}
	line = append(line, '\n')
	dir := filepath.Dir(l.path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return
		}
	}
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(line)
	_ = f.Close()
}
