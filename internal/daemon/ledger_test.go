package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAuditLedgerDefaultsAndDisabled(t *testing.T) {
	if got := newAuditLedger("", false).Path(); got != DefaultAuditLogPath {
		t.Fatalf("default path = %q, want %q", got, DefaultAuditLogPath)
	}
	if newAuditLedger("", false).Enabled() != true {
		t.Fatal("default ledger should be enabled")
	}
	disabled := newAuditLedger("", true)
	if disabled.Enabled() || disabled.Path() != "" {
		t.Fatalf("disabled ledger enabled=%v path=%q, want false/empty", disabled.Enabled(), disabled.Path())
	}
	disabled.Record(AuditEntry{Op: "send", OK: true})
	var nilLedger *AuditLedger
	nilLedger.Record(AuditEntry{Op: "send", OK: true})
	if nilLedger.Enabled() || nilLedger.Path() != "" {
		t.Fatal("nil ledger should be disabled")
	}
}

func TestAuditLedgerEntryShapeAndDirs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "deeper", "audit.jsonl")
	l := newAuditLedger(path, false)
	fixed := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return fixed }

	l.Record(AuditEntry{Op: "send", ChannelURL: "https://discord.com/channels/1/2", MessageID: "123", OK: true, Via: "daemon"})
	l.Record(AuditEntry{Op: "edit", ChannelURL: "https://discord.com/channels/1/2", MessageID: "123", OK: false, Error: "boom"})

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read ledger: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("ledger lines = %d, want 2: %q", len(lines), raw)
	}
	var first map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("unmarshal first line: %v", err)
	}
	want := map[string]any{
		"ts":          "2026-12-24T12:00:00Z",
		"op":          "send",
		"channel_url": "https://discord.com/channels/1/2",
		"message_id":  "123",
		"ok":          true,
		"via":         "daemon",
	}
	for k, v := range want {
		if first[k] != v {
			t.Errorf("first line %s = %v, want %v", k, first[k], v)
		}
	}
	if _, hasErr := first["error"]; hasErr {
		t.Errorf("success entry should omit error, got %v", first)
	}
	var second AuditEntry
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatalf("unmarshal second line: %v", err)
	}
	if second.Op != "edit" || second.OK || second.Error != "boom" || second.Via != "daemon" {
		t.Fatalf("second entry = %+v, want edit failure with error boom", second)
	}
	if _, err := time.Parse(time.RFC3339, second.TS); err != nil {
		t.Fatalf("ts %q is not RFC3339: %v", second.TS, err)
	}
}

func TestAuditLedgerConcurrentAppends(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	l := newAuditLedger(path, false)
	const n = 40
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l.Record(AuditEntry{Op: "react", ChannelURL: "https://discord.com/channels/1/2", MessageID: "9", OK: true})
		}()
	}
	wg.Wait()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	count := 0
	for sc.Scan() {
		var e AuditEntry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatalf("line %d invalid JSON: %v", count+1, err)
		}
		if e.Op != "react" || !e.OK || e.Via != "daemon" || e.TS == "" {
			t.Fatalf("line %d entry = %+v", count+1, e)
		}
		count++
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan ledger: %v", err)
	}
	if count != n {
		t.Fatalf("lines = %d, want %d", count, n)
	}
}

func TestServerLedgerWiringAndLiveOpsFailureRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "srv-audit.jsonl")
	srv, err := New(Options{CredsPath: "creds.txt", AuditLogPath: path})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if srv.Ledger == nil || !srv.Ledger.Enabled() || srv.Ledger.Path() != path {
		t.Fatalf("Ledger = %+v, want enabled at %s", srv.Ledger, path)
	}

	// A session-less liveOps fails in page creation; the wrapper must still
	// record the failed send with its error text.
	ops := newLiveOps(nil, srv.Ledger)
	if _, err := ops.Send(context.Background(), "https://discord.com/channels/1/2", "hi"); err == nil {
		t.Fatal("Send with nil session succeeded, want error")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read ledger: %v", err)
	}
	var e AuditEntry
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &e); err != nil {
		t.Fatalf("unmarshal entry: %v (%q)", err, raw)
	}
	if e.Op != "send" || e.OK || e.ChannelURL != "https://discord.com/channels/1/2" || e.Via != "daemon" ||
		!strings.Contains(e.Error, "browser context is not available") {
		t.Fatalf("entry = %+v, want failed send record", e)
	}
}
