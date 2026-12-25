package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/uexeduck/camodisc/internal/browser"
)

type recordedRequest struct {
	Method string
	Path   string
	Auth   string
	Body   map[string]any
	Raw    string
}

type stubDaemon struct {
	server   *httptest.Server
	mu       sync.Mutex
	requests []recordedRequest
	handlers map[string]func(w http.ResponseWriter, r *http.Request, body []byte)
}

func newStubDaemon(t *testing.T, handlers map[string]func(w http.ResponseWriter, r *http.Request, body []byte)) (*stubDaemon, string) {
	t.Helper()
	stub := &stubDaemon{handlers: handlers}
	stub.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec := recordedRequest{Method: r.Method, Path: r.URL.Path, Auth: r.Header.Get("Authorization"), Raw: string(body)}
		if len(body) > 0 {
			_ = json.Unmarshal(body, &rec.Body)
		}
		stub.mu.Lock()
		stub.requests = append(stub.requests, rec)
		stub.mu.Unlock()

		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
			return
		}
		if r.URL.Path == "/health" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		if h, ok := stub.handlers[r.URL.Path]; ok {
			h(w, r, body)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"not found"}`))
	}))
	t.Cleanup(stub.server.Close)

	addr := stub.server.Listener.Addr().(*net.TCPAddr)
	statePath := filepath.Join(t.TempDir(), "camodiscd.json")
	state := fmt.Sprintf(`{"port":%d,"pid":4242,"token":"tok"}`, addr.Port)
	if err := os.WriteFile(statePath, []byte(state), 0o600); err != nil {
		t.Fatalf("write state: %v", err)
	}
	return stub, statePath
}

func (s *stubDaemon) find(path string) []recordedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []recordedRequest
	for _, r := range s.requests {
		if r.Path == path {
			out = append(out, r)
		}
	}
	return out
}

func (s *stubDaemon) allNonHealth() []recordedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []recordedRequest
	for _, r := range s.requests {
		if r.Path != "/health" {
			out = append(out, r)
		}
	}
	return out
}

func jsonReply(body string) func(http.ResponseWriter, *http.Request, []byte) {
	return func(w http.ResponseWriter, r *http.Request, _ []byte) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}
}

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := run(context.Background(), args, &out, &errOut, strings.NewReader("\n"))
	return code, out.String(), errOut.String()
}

func TestParseArgsDefaultsAndFlags(t *testing.T) {
	o, err := parseArgs(nil)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if o.state != "camodiscd.json" || o.session != browser.DefaultSessionPath() || o.creds != "creds.txt" || o.interval != 2.0 || o.limit != -1 || o.noDaemon {
		t.Fatalf("unexpected defaults: %+v", o)
	}

	o, err = parseArgs([]string{
		"--read", "https://discord.com/channels/1/2",
		"--limit", "7", "--api", "--latest", "--full",
		"--no-daemon", "--state", "/tmp/camodiscd.json",
		"--headed", "--headless", "--humanize",
		"--attach", "a.txt", "--attach", "b.txt",
		"--delete-ids", "1,2", "--delete-ids", "3",
	})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if o.read != "https://discord.com/channels/1/2" || o.limit != 7 || !o.api || !o.latest || !o.full {
		t.Fatalf("read flags not parsed: %+v", o)
	}
	if !o.noDaemon || o.state != "/tmp/camodiscd.json" || !o.headless || !o.humanize {
		t.Fatalf("mode flags not parsed: %+v", o)
	}
	if len(o.attach) != 2 || o.attach[0] != "a.txt" || o.attach[1] != "b.txt" {
		t.Fatalf("attach = %v", o.attach)
	}
	ids := splitIDList(o.deleteIDs)
	if len(ids) != 3 || ids[0] != "1" || ids[1] != "2" || ids[2] != "3" {
		t.Fatalf("ids = %v", ids)
	}

	o, err = parseArgs([]string{"--unreact", "🔥", "--message-id", "42", "--url", "https://discord.com/channels/@me/123"})
	if err != nil {
		t.Fatalf("parseArgs unreact: %v", err)
	}
	if o.unreact != "🔥" || o.messageID != "42" || o.url != "https://discord.com/channels/@me/123" {
		t.Fatalf("unreact flags not parsed: %+v", o)
	}
	o, err = parseArgs([]string{"--unreact", "+1", "--id", "43"})
	if err != nil {
		t.Fatalf("parseArgs unreact --id: %v", err)
	}
	if o.unreact != "+1" || o.messageID != "43" {
		t.Fatalf("unreact --id alias not parsed: %+v", o)
	}

	o, err = parseArgs([]string{"--state", "s.json", "--tool", "echo", "a", "b"})
	if err != nil {
		t.Fatalf("parseArgs tool: %v", err)
	}
	if o.tool != "echo" || len(o.toolArgs) != 2 || o.toolArgs[0] != "a" {
		t.Fatalf("tool args = %+v", o)
	}

	if _, err := parseArgs([]string{"stray"}); err == nil {
		t.Fatal("expected error for positional arg without --tool")
	}
	if _, err := parseArgs([]string{"--help"}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("--help err = %v, want flag.ErrHelp", err)
	}
}

func TestDaemonReadShapingAndAuth(t *testing.T) {
	url := "https://discord.com/channels/1/2"
	stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
		"/read": jsonReply(`{"messages":[{"id":"1","author":"alice","content":"hello"},{"id":"2","author":"bob","content":"hi"}]}`),
	})
	code, out, errOut := runCLI(t, "--read", url, "--limit", "5", "--api", "--state", state)
	if code != 0 {
		t.Fatalf("code=%d stderr=%q", code, errOut)
	}
	if out != "alice: hello\nbob: hi\n" {
		t.Fatalf("stdout=%q", out)
	}
	if errOut != "\n2 message(s)\n" {
		t.Fatalf("stderr=%q", errOut)
	}
	reqs := stub.find("/read")
	if len(reqs) != 1 {
		t.Fatalf("/read calls = %d", len(reqs))
	}
	req := reqs[0]
	if req.Method != http.MethodPost || req.Auth != "Bearer tok" {
		t.Fatalf("method=%s auth=%q", req.Method, req.Auth)
	}
	if req.Body["url"] != url || req.Body["limit"] != float64(5) || req.Body["api"] != true {
		t.Fatalf("body=%v", req.Body)
	}
}

func TestDaemonLatest(t *testing.T) {
	url := "https://discord.com/channels/1/2"
	stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
		"/latest": jsonReply(`{"message":{"id":"9","author":"alice","content":"newest"}}`),
	})
	code, out, errOut := runCLI(t, "--read", url, "--latest", "--state", state)
	if code != 0 || out != "alice: newest\n" || errOut != "\n1 message(s)\n" {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
	reqs := stub.find("/latest")
	if len(reqs) != 1 || reqs[0].Body["url"] != url {
		t.Fatalf("/latest reqs=%v", reqs)
	}
}

func TestDaemonSend(t *testing.T) {
	url := "https://discord.com/channels/1/2"
	stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
		"/send": jsonReply(`{"message":{"id":"42","author":"me","content":"hi"}}`),
	})
	code, out, errOut := runCLI(t, "--send", url, "--text", "hi", "--state", state)
	if code != 0 || out != "Sent 42 as me: 'hi'\n" || errOut != "" {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
	reqs := stub.find("/send")
	if len(reqs) != 1 || reqs[0].Body["url"] != url || reqs[0].Body["text"] != "hi" {
		t.Fatalf("/send reqs=%v", reqs)
	}
}

func TestDaemonWhoami(t *testing.T) {
	_, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
		"/whoami": jsonReply(`{"id":"9","username":"me","display_name":"Me","bot":false}`),
	})
	code, out, errOut := runCLI(t, "--whoami", "--state", state)
	want := "username : me\ndisplay  : Me\nid       : 9\nbot      : False\n"
	if code != 0 || out != want || errOut != "" {
		t.Fatalf("code=%d out=%q err=%q want=%q", code, out, errOut, want)
	}
}

func TestDaemonDeleteIDsConfirmationAndShaping(t *testing.T) {
	url := "https://discord.com/channels/1/2"
	stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
		"/delete": jsonReply(`{"deleted":2}`),
	})

	code, out, errOut := runCLI(t, "--channel", url, "--delete-ids", "1,2", "--delete-ids", "3", "--state", state)
	if code != 0 || out != "Would delete 3 message(s). Re-run with --yes to do it.\n" || errOut != "" {
		t.Fatalf("dry-run code=%d out=%q err=%q", code, out, errOut)
	}
	if got := len(stub.find("/delete")); got != 0 {
		t.Fatalf("dry-run called /delete %d times", got)
	}

	code, out, errOut = runCLI(t, "--channel", url, "--delete-ids", "1,2", "--delete-ids", "3", "--yes", "--state", state)
	if code != 1 || out != "Deleted 2, failed 1\n" || errOut != "" {
		t.Fatalf("yes code=%d out=%q err=%q", code, out, errOut)
	}
	reqs := stub.find("/delete")
	if len(reqs) != 1 {
		t.Fatalf("/delete calls = %d", len(reqs))
	}
	body := reqs[0].Body
	ids, _ := body["ids"].([]any)
	if body["url"] != url || body["yes"] != true || len(ids) != 3 || ids[0] != "1" || ids[2] != "3" {
		t.Fatalf("/delete body=%v", body)
	}
}

func TestDaemonReactEditReplySlashTyping(t *testing.T) {
	url := "https://discord.com/channels/1/2"
	t.Run("react", func(t *testing.T) {
		stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
			"/react": jsonReply(`{}`),
		})
		code, out, errOut := runCLI(t, "--react", "+1", "--message-id", "42", "--url", url, "--state", state)
		if code != 0 || out != "Reacted +1 to 42\n" || errOut != "" {
			t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
		}
		reqs := stub.find("/react")
		if len(reqs) != 1 || reqs[0].Body["url"] != url || reqs[0].Body["messageId"] != "42" || reqs[0].Body["emoji"] != "+1" {
			t.Fatalf("reqs=%v", reqs)
		}
	})
	t.Run("unreact", func(t *testing.T) {
		stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
			"/unreact": jsonReply(`{"ok":true}`),
		})
		code, out, errOut := runCLI(t, "--unreact", "🔥", "--message-id", "42", "--url", url, "--state", state)
		if code != 0 || out != "Unreacted 🔥 from 42\n" || errOut != "" {
			t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
		}
		reqs := stub.find("/unreact")
		if len(reqs) != 1 || reqs[0].Body["url"] != url || reqs[0].Body["messageId"] != "42" || reqs[0].Body["emoji"] != "🔥" {
			t.Fatalf("reqs=%v", reqs)
		}
	})
	t.Run("edit", func(t *testing.T) {
		stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
			"/edit": jsonReply(`{}`),
		})
		code, out, errOut := runCLI(t, "--edit", "42", "--text", "new", "--url", url, "--state", state)
		if code != 0 || out != "Edited 42\n" || errOut != "" {
			t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
		}
		reqs := stub.find("/edit")
		if len(reqs) != 1 || reqs[0].Body["url"] != url || reqs[0].Body["messageId"] != "42" || reqs[0].Body["text"] != "new" {
			t.Fatalf("reqs=%v", reqs)
		}
	})
	t.Run("reply", func(t *testing.T) {
		stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
			"/reply": jsonReply(`{}`),
		})
		code, out, errOut := runCLI(t, "--reply", "42", "--text", "yo", "--url", url, "--state", state)
		if code != 0 || out != "Replied to 42\n" || errOut != "" {
			t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
		}
		reqs := stub.find("/reply")
		if len(reqs) != 1 || reqs[0].Body["url"] != url || reqs[0].Body["messageId"] != "42" || reqs[0].Body["text"] != "yo" {
			t.Fatalf("reqs=%v", reqs)
		}
	})
	t.Run("slash", func(t *testing.T) {
		stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
			"/slash": jsonReply(`{"content":"heads","type":"reply"}`),
		})
		code, out, errOut := runCLI(t, "--slash", "coin", "--args", "a b", "--url", url, "--state", state)
		if code != 0 || out != "heads\n" || errOut != "" {
			t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
		}
		reqs := stub.find("/slash")
		if len(reqs) != 1 {
			t.Fatalf("/slash calls=%d", len(reqs))
		}
		args, _ := reqs[0].Body["args"].([]any)
		if reqs[0].Body["url"] != url || reqs[0].Body["command"] != "coin" || len(args) != 2 || args[0] != "a" || args[1] != "b" {
			t.Fatalf("body=%v", reqs[0].Body)
		}
	})
	t.Run("typing", func(t *testing.T) {
		stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
			"/typing": jsonReply(`{"ok":true}`),
		})
		code, out, errOut := runCLI(t, "--typing", url, "--state", state)
		if code != 0 || out != "" || errOut != "" {
			t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
		}
		reqs := stub.find("/typing")
		if len(reqs) != 1 || reqs[0].Body["url"] != url {
			t.Fatalf("reqs=%v", reqs)
		}
	})
}

func TestDaemonExportWritesFile(t *testing.T) {
	url := "https://discord.com/channels/1/2"
	content := `{"meta":{"count":2},"messages":[{},{}]}`
	stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
		"/export": func(w http.ResponseWriter, r *http.Request, _ []byte) {
			resp, _ := json.Marshal(map[string]string{"content": content})
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(resp)
		},
	})
	outPath := filepath.Join(t.TempDir(), "history.json")
	code, out, errOut := runCLI(t, "--read", url, "--export", outPath, "--format", "json", "--state", state)
	if code != 0 {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read out: %v", err)
	}
	if string(got) != content {
		t.Fatalf("file=%q want=%q", got, content)
	}
	want := fmt.Sprintf("Wrote 2 message(s) to %s (json, %d bytes)\n", outPath, len(content))
	if out != want || errOut != "" {
		t.Fatalf("out=%q want=%q err=%q", out, want, errOut)
	}
	reqs := stub.find("/export")
	if len(reqs) != 1 || reqs[0].Body["url"] != url || reqs[0].Body["format"] != "json" || reqs[0].Body["source"] != "dom" {
		t.Fatalf("reqs=%v", reqs)
	}
	if _, hasLimit := reqs[0].Body["limit"]; hasLimit {
		t.Fatalf("unexpected limit in %v", reqs[0].Body)
	}

	outPath2 := filepath.Join(t.TempDir(), "history2.json")
	code, _, errOut = runCLI(t, "--read", url, "--export", outPath2, "--format", "json", "--api", "--state", state)
	if code != 0 {
		t.Fatalf("api export code=%d err=%q", code, errOut)
	}
	apiReqs := stub.find("/export")
	if len(apiReqs) != 2 || apiReqs[1].Body["source"] != "api" {
		t.Fatalf("api export reqs=%v", apiReqs)
	}
}

func TestDaemonWatchSSE(t *testing.T) {
	url := "https://discord.com/channels/1/2"
	stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
		"/watch": func(w http.ResponseWriter, r *http.Request, _ []byte) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintln(w, `data: {"type":"new","message":{"id":"10","author":"alice","content":"hello","timestamp":"2026-12-24T12:34:56.000Z"}}`)
			fmt.Fprintln(w, `data: {"type":"edit","before":{"id":"10","author":"alice","content":"hello"},"after":{"id":"10","author":"alice","content":"bye"}}`)
			fmt.Fprintln(w, `data: [DONE]`)
		},
	})
	code, out, errOut := runCLI(t, "--watch", url, "--state", state, "--interval", "2")
	if code != 0 {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
	wantOut := "new  12:34:56  alice: hello\nedit          alice: 'hello' -> 'bye'\n"
	if out != wantOut {
		t.Fatalf("out=%q want=%q", out, wantOut)
	}
	if !strings.Contains(errOut, "Watching "+url+" via page, every 2.0s. Ctrl+C to stop.\n") {
		t.Fatalf("stderr missing banner: %q", errOut)
	}
	if !strings.HasSuffix(errOut, "\n1 message(s) seen.\n") {
		t.Fatalf("stderr missing summary: %q", errOut)
	}
	reqs := stub.find("/watch")
	if len(reqs) != 1 {
		t.Fatalf("/watch calls=%d", len(reqs))
	}
	if reqs[0].Body["url"] != url || reqs[0].Body["source"] != "dom" || reqs[0].Body["intervalMs"] != float64(2000) {
		t.Fatalf("body=%v", reqs[0].Body)
	}
}

func TestDaemonErrorBody(t *testing.T) {
	url := "https://discord.com/channels/1/2"
	_, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
		"/read": func(w http.ResponseWriter, r *http.Request, _ []byte) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
		},
	})
	code, out, errOut := runCLI(t, "--read", url, "--state", state)
	if code != 1 || out != "" || errOut != "boom\n" {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestDaemonToolPassthrough(t *testing.T) {
	stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
		"/tools/echo": jsonReply(`{"ok":true,"args":["a","b"]}`),
	})
	code, out, errOut := runCLI(t, "--state", state, "--tool", "echo", "a", "b")
	if code != 0 || out != `{"ok":true,"args":["a","b"]}`+"\n" || errOut != "" {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
	reqs := stub.find("/tools/echo")
	if len(reqs) != 1 {
		t.Fatalf("/tools/echo calls=%d", len(reqs))
	}
	args, _ := reqs[0].Body["args"].([]any)
	if len(args) != 2 || args[0] != "a" || args[1] != "b" {
		t.Fatalf("body=%v", reqs[0].Body)
	}

	missing := filepath.Join(t.TempDir(), "missing.json")
	code, out, errOut = runCLI(t, "--tool", "echo", "--state", missing)
	if code != 1 || out != "" || !strings.Contains(errOut, `requires a running daemon`) {
		t.Fatalf("missing daemon code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestDaemonPurgeListAndDelete(t *testing.T) {
	url := "https://discord.com/channels/1/2"
	stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
		"/whoami": jsonReply(`{"id":"9","username":"me","display_name":"Me"}`),
		"/read":   jsonReply(`{"messages":[{"id":"11","author":"me","author_id":"9","content":"mine"},{"id":"12","author":"other","author_id":"10","content":"theirs"}]}`),
		"/delete": jsonReply(`{"deleted":1}`),
	})
	code, out, errOut := runCLI(t, "--purge", url, "--limit", "5", "--state", state)
	want := "Would delete 1 message(s). Re-run with --yes to do it.\n  11  'mine'\n"
	if code != 0 || out != want || errOut != "" {
		t.Fatalf("code=%d out=%q want=%q err=%q", code, out, want, errOut)
	}
	if len(stub.find("/delete")) != 0 {
		t.Fatal("dry-run called /delete")
	}
	readReqs := stub.find("/read")
	if len(readReqs) != 1 || readReqs[0].Body["limit"] != float64(5) || readReqs[0].Body["api"] != true {
		t.Fatalf("read reqs=%v", readReqs)
	}

	code, out, errOut = runCLI(t, "--purge", url, "--yes", "--state", state)
	if code != 0 || out != "Deleted 1, failed 0\n" || errOut != "" {
		t.Fatalf("yes code=%d out=%q err=%q", code, out, errOut)
	}
	delReqs := stub.find("/delete")
	if len(delReqs) != 1 {
		t.Fatalf("/delete calls=%d", len(delReqs))
	}
	ids, _ := delReqs[0].Body["ids"].([]any)
	if len(ids) != 1 || ids[0] != "11" || delReqs[0].Body["yes"] != true {
		t.Fatalf("delete body=%v", delReqs[0].Body)
	}
}

func TestAttachUsesDaemonAndFallsBackDirect(t *testing.T) {
	url := "https://discord.com/channels/1/2"
	stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
		"/attach": jsonReply(`{"ok":true}`),
	})
	missingSession := filepath.Join(t.TempDir(), "session.json")
	code, out, errOut := runCLI(t, "--send", url, "--attach", "file.txt", "--attach", "two.txt",
		"--text", "cap", "--session", missingSession, "--state", state)
	if code != 0 || out != "Uploaded 2 file(s) to "+url+"\n" || errOut != "" {
		t.Fatalf("daemon attach code=%d out=%q err=%q", code, out, errOut)
	}
	reqs := stub.find("/attach")
	if len(reqs) != 1 || reqs[0].Method != http.MethodPost || reqs[0].Auth != "Bearer tok" {
		t.Fatalf("/attach reqs = %+v", reqs)
	}
	paths, _ := reqs[0].Body["paths"].([]any)
	if reqs[0].Body["url"] != url || len(paths) != 2 || paths[0] != "file.txt" || paths[1] != "two.txt" {
		t.Fatalf("/attach body = %v", reqs[0].Body)
	}

	// Daemon down: direct mode is tried and reports the missing session, with
	// no stale direct-only note.
	missingState := filepath.Join(t.TempDir(), "missing-state.json")
	code, out, errOut = runCLI(t, "--send", url, "--attach", "file.txt",
		"--session", missingSession, "--state", missingState)
	if code != 1 || out != "" || errOut != "No session at "+missingSession+". Run --login first.\n" {
		t.Fatalf("direct attach code=%d out=%q err=%q", code, out, errOut)
	}
	if strings.Contains(errOut, "not supported by the daemon") {
		t.Fatalf("stale attach note: %q", errOut)
	}
	before := len(stub.allNonHealth())
	code, out, errOut = runCLI(t, "--no-daemon", "--send", url, "--attach", "file.txt",
		"--session", missingSession, "--state", state)
	if code != 1 || out != "" || errOut != "No session at "+missingSession+". Run --login first.\n" {
		t.Fatalf("no-daemon attach code=%d out=%q err=%q", code, out, errOut)
	}
	if after := len(stub.allNonHealth()); after != before {
		t.Fatalf("no-daemon attach hit daemon: %d calls", after-before)
	}
}

func TestDirectFallbackWhenDaemonDownOrDisabled(t *testing.T) {
	// A state file pointing at a closed port fails the health probe and drops
	// to direct mode, where the missing session is reported before any browser
	// launch.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	state := filepath.Join(t.TempDir(), "camodiscd.json")
	if err := os.WriteFile(state, []byte(fmt.Sprintf(`{"port":%d,"pid":1,"token":"tok"}`, port)), 0o600); err != nil {
		t.Fatalf("write state: %v", err)
	}
	missingSession := filepath.Join(t.TempDir(), "session.json")
	url := "https://discord.com/channels/1/2"
	for _, args := range [][]string{
		{"--read", url, "--session", missingSession, "--state", state},
		{"--no-daemon", "--read", url, "--session", missingSession, "--state", state},
	} {
		code, out, errOut := runCLI(t, args...)
		if code != 1 || out != "" || errOut != "No session at "+missingSession+". Run --login first.\n" {
			t.Fatalf("args=%v code=%d out=%q err=%q", args, code, out, errOut)
		}
	}
}

func TestDirectOnlyCommandsNeverCallDaemonActions(t *testing.T) {
	stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){})

	sessionPath := filepath.Join(t.TempDir(), "missing-session.json")
	code, out, errOut := runCLI(t, "--clear-session", "--session", sessionPath, "--state", state)
	if code != 0 || out != "Nothing to remove at "+sessionPath+"\n" || errOut != "" {
		t.Fatalf("clear-session code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = runCLI(t, "--session-info", "--session", sessionPath, "--state", state)
	if code != 0 || out != "No usable session at "+sessionPath+"\n" || errOut != "" {
		t.Fatalf("session-info code=%d out=%q err=%q", code, out, errOut)
	}
	if got := stub.allNonHealth(); len(got) != 0 {
		t.Fatalf("direct-only commands hit daemon actions: %v", got)
	}
}

func TestNothingToDoAndNoDaemonValidation(t *testing.T) {
	code, out, errOut := runCLI(t, "--no-daemon")
	if code != 0 || !strings.Contains(out, "Nothing to do.") || errOut != "" {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = runCLI(t, "--no-daemon", "--send", "https://discord.com/channels/1/2", "--text", "")
	if code != 1 || out != "" || errOut != "--send requires --text\n" {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestPollAnswerAndIDParsing(t *testing.T) {
	answers := []struct {
		in        string
		wantEmoji string
		wantText  string
		wantErr   bool
	}{
		{"Red", "", "Red", false},
		{"🔴|Red", "🔴", "Red", false},
		{"|Blue", "", "Blue", false},
		{"a|b|c", "a", "b|c", false},
		{"  🙂 | spaced text ", "🙂", "spaced text", false},
		{"", "", "", true},
		{"🔴|", "", "", true},
		{"|", "", "", true},
	}
	for _, tc := range answers {
		got, err := parsePollAnswer(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("parsePollAnswer(%q) succeeded, want error", tc.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("parsePollAnswer(%q): %v", tc.in, err)
			continue
		}
		if got.Emoji != tc.wantEmoji || got.Text != tc.wantText {
			t.Errorf("parsePollAnswer(%q) = %+v, want emoji %q text %q", tc.in, got, tc.wantEmoji, tc.wantText)
		}
	}

	ids, err := parseAnswerIDs("1, 2")
	if err != nil || len(ids) != 2 || ids[0] != 1 || ids[1] != 2 {
		t.Errorf("parseAnswerIDs(1, 2) = %v, %v", ids, err)
	}
	for _, bad := range []string{"", " ", "0", "-1", "1,x", "1,,x"} {
		if _, err := parseAnswerIDs(bad); err == nil {
			t.Errorf("parseAnswerIDs(%q) succeeded, want error", bad)
		}
	}
}

func TestParseArgsPollFlags(t *testing.T) {
	o, err := parseArgs(nil)
	if err != nil {
		t.Fatalf("parseArgs defaults: %v", err)
	}
	if o.pollDuration != 24 {
		t.Fatalf("default pollDuration = %d, want 24", o.pollDuration)
	}
	o, err = parseArgs([]string{
		"--poll", "Pick one",
		"--poll-answer", "🔴|Red",
		"--poll-answer", "Blue",
		"--poll-duration", "6",
		"--poll-multiselect",
		"--vote-poll", "77",
		"--answer-ids", "1,2",
		"--poll-results", "77",
		"--poll-voters", "77",
		"--pin", "88",
		"--unpin", "89",
		"--pins",
		"--url", "https://discord.com/channels/1/2",
	})
	if err != nil {
		t.Fatalf("parseArgs poll flags: %v", err)
	}
	if o.poll != "Pick one" || len(o.pollAnswers) != 2 ||
		o.pollAnswers[0] != "🔴|Red" || o.pollAnswers[1] != "Blue" ||
		o.pollDuration != 6 || !o.pollMultiselect || o.votePoll != "77" ||
		o.answerIDs != "1,2" || o.pollResults != "77" || o.pollVoters != "77" ||
		o.pin != "88" || o.unpin != "89" || !o.pins {
		t.Fatalf("poll flags = %+v", o)
	}
}

func TestParseArgsFeatureFlags(t *testing.T) {
	o, err := parseArgs([]string{
		"--guilds",
		"--channels", "1111111111111111111",
		"--search", "probe", "--guild", "1111111111111111111",
		"--dm", "4444444444444444444", "--text", "hello",
		"--thread-create", "probe thread",
		"--threads",
		"--thread-join", "2222222222222222222",
		"--url", "https://discord.com/channels/1/2",
	})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if !o.guilds || o.channels != "1111111111111111111" ||
		o.search != "probe" || o.guild != "1111111111111111111" ||
		o.dm != "4444444444444444444" || o.text != "hello" ||
		o.threadCreate != "probe thread" || !o.threads ||
		o.threadJoin != "2222222222222222222" {
		t.Fatalf("feature flags = %+v", o)
	}
}

func TestDaemonFeatureShapes(t *testing.T) {
	url := "https://discord.com/channels/1/2"
	stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
		"/guilds":       jsonReply(`{"guilds":[{"id":"1111111111111111111","name":"example-guild","icon":"ic"}]}`),
		"/channels":     jsonReply(`{"channels":[{"id":"2222222222222222222","name":"g9","type":0,"parentId":"10","nsfw":false,"topic":"probe"}]}`),
		"/search":       jsonReply(`{"total":3,"messages":[{"id":"900","author":"alice","content":"probe one"}]}`),
		"/dm":           jsonReply(`{"message":{"id":"dm-9","author":"me","content":"hello"}}`),
		"/threads":      jsonReply(`{"thread":{"id":"th-9","name":"probe thread","parent_id":"2222222222222222222","archived":false},"channelId":"2222222222222222222"}`),
		"/threads/list": jsonReply(`{"threads":[{"id":"th-9","name":"probe thread","parent_id":"2222222222222222222","archived":false}]}`),
		"/threads/join": jsonReply(`{"ok":true}`),
	})

	code, out, errOut := runCLI(t, "--guilds", "--state", state)
	if code != 0 || out != "1111111111111111111  example-guild\n" || errOut != "" {
		t.Fatalf("guilds code=%d out=%q err=%q", code, out, errOut)
	}
	if reqs := stub.find("/guilds"); len(reqs) != 1 || reqs[0].Method != http.MethodPost || reqs[0].Auth != "Bearer tok" {
		t.Fatalf("/guilds reqs=%v", reqs)
	}

	code, out, errOut = runCLI(t, "--channels", "1111111111111111111", "--state", state)
	if code != 0 || out != "2222222222222222222  g9  type=0\n" || errOut != "" {
		t.Fatalf("channels code=%d out=%q err=%q", code, out, errOut)
	}
	if reqs := stub.find("/channels"); len(reqs) != 1 || reqs[0].Body["guildId"] != "1111111111111111111" {
		t.Fatalf("/channels reqs=%v", reqs)
	}

	code, out, errOut = runCLI(t, "--search", "probe", "--guild", "1111111111111111111", "--limit", "5", "--state", state)
	if code != 0 || out != "alice: probe one\n" || errOut != "\n1 result(s) (total 3)\n" {
		t.Fatalf("search code=%d out=%q err=%q", code, out, errOut)
	}
	if reqs := stub.find("/search"); len(reqs) != 1 ||
		reqs[0].Body["guildId"] != "1111111111111111111" || reqs[0].Body["query"] != "probe" || reqs[0].Body["limit"] != float64(5) {
		t.Fatalf("/search reqs=%v", reqs)
	}

	code, out, errOut = runCLI(t, "--dm", "4444444444444444444", "--text", "hello", "--state", state)
	if code != 0 || out != "Sent DM dm-9 as me: 'hello'\n" || errOut != "" {
		t.Fatalf("dm code=%d out=%q err=%q", code, out, errOut)
	}
	if reqs := stub.find("/dm"); len(reqs) != 1 ||
		reqs[0].Body["userId"] != "4444444444444444444" || reqs[0].Body["text"] != "hello" {
		t.Fatalf("/dm reqs=%v", reqs)
	}

	code, out, errOut = runCLI(t, "--thread-create", "probe thread", "--url", url, "--state", state)
	if code != 0 || out != "Created thread th-9 in 2222222222222222222: probe thread\n" || errOut != "" {
		t.Fatalf("thread-create code=%d out=%q err=%q", code, out, errOut)
	}
	thReqs := stub.find("/threads")
	if len(thReqs) != 1 || thReqs[0].Body["url"] != url || thReqs[0].Body["name"] != "probe thread" {
		t.Fatalf("/threads reqs=%v", thReqs)
	}
	if _, has := thReqs[0].Body["autoArchiveMinutes"]; has {
		t.Fatalf("unexpected autoArchiveMinutes in %v", thReqs[0].Body)
	}

	code, out, errOut = runCLI(t, "--threads", "--url", url, "--state", state)
	if code != 0 || out != "th-9  probe thread\n" || errOut != "\n1 thread(s)\n" {
		t.Fatalf("threads code=%d out=%q err=%q", code, out, errOut)
	}
	if reqs := stub.find("/threads/list"); len(reqs) != 1 || reqs[0].Body["url"] != url {
		t.Fatalf("/threads/list reqs=%v", reqs)
	}

	code, out, errOut = runCLI(t, "--thread-join", "th-9", "--state", state)
	if code != 0 || out != "Joined thread th-9\n" || errOut != "" {
		t.Fatalf("thread-join code=%d out=%q err=%q", code, out, errOut)
	}
	if reqs := stub.find("/threads/join"); len(reqs) != 1 || reqs[0].Body["threadId"] != "th-9" {
		t.Fatalf("/threads/join reqs=%v", reqs)
	}

	// Validation failures never hit the daemon.
	before := len(stub.allNonHealth())
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--search", "probe"}, "--search requires --guild"},
		{[]string{"--dm", "1"}, "--dm requires --text"},
		{[]string{"--thread-create", "x"}, "--thread-create requires --url"},
		{[]string{"--threads"}, "--threads requires --url"},
	} {
		code, out, errOut = runCLI(t, append(append([]string{}, tc.args...), "--state", state)...)
		if code != 1 || out != "" || !strings.Contains(errOut, tc.want) {
			t.Errorf("args=%v code=%d out=%q err=%q want %q", tc.args, code, out, errOut, tc.want)
		}
	}
	if after := len(stub.allNonHealth()); after != before {
		t.Fatalf("validation failures hit daemon %d times", after-before)
	}
}

func TestDaemonPollPinShapes(t *testing.T) {
	url := "https://discord.com/channels/1/2"
	stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
		"/poll":         jsonReply(`{"message":{"id":"555","author":"me","content":"ctx","poll":{"question":{"text":"Q?"},"answers":[{"answer_id":1,"poll_media":{"text":"Red","emoji":{"name":"🔴"}}},{"answer_id":2,"poll_media":{"text":"Blue"}}],"allow_multiselect":false,"layout_type":1,"expiry":"2026-12-25T00:00:00+00:00"}}}`),
		"/poll/vote":    jsonReply(`{"ok":true}`),
		"/poll/results": jsonReply(`{"poll":{"question":{"text":"Q?"},"answers":[{"answer_id":1,"poll_media":{"text":"Red","emoji":{"name":"🔴"}}},{"answer_id":2,"poll_media":{"text":"Blue"}}],"allow_multiselect":false,"layout_type":1,"expiry":"","results":{"answer_counts":[{"id":1,"count":1,"me_voted":true},{"id":2,"count":0,"me_voted":false}],"is_finalized":false}}}`),
		"/poll/voters":  jsonReply(`{"users":[{"id":"111111111111111111","username":"alice"}]}`),
		"/pin":          jsonReply(`{"ok":true}`),
		"/pins":         jsonReply(`{"pins":[{"id":"555","author":"me","content":"ctx"}]}`),
	})

	code, out, errOut := runCLI(t,
		"--poll", "Q?", "--poll-answer", "🔴|Red", "--poll-answer", "Blue",
		"--poll-duration", "1", "--url", url, "--state", state)
	if code != 0 {
		t.Fatalf("poll code=%d stderr=%q", code, errOut)
	}
	for _, want := range []string{"Created poll 555", "question : Q?", "[1] 🔴 Red", "[2] Blue"} {
		if !strings.Contains(out, want) {
			t.Errorf("poll stdout missing %q: %q", want, out)
		}
	}
	reqs := stub.find("/poll")
	if len(reqs) != 1 || reqs[0].Method != http.MethodPost || reqs[0].Auth != "Bearer tok" {
		t.Fatalf("/poll reqs = %+v", reqs)
	}
	body := reqs[0].Body
	if body["url"] != url || body["question"] != "Q?" || body["durationHours"] != float64(1) ||
		body["allowMultiselect"] != false {
		t.Fatalf("/poll body = %v", body)
	}
	if _, has := body["content"]; has {
		t.Errorf("/poll body should omit content when --text empty: %v", body)
	}
	ans, _ := body["answers"].([]any)
	if len(ans) != 2 || ans[0].(map[string]any)["text"] != "Red" ||
		ans[0].(map[string]any)["emoji"] != "🔴" || ans[1].(map[string]any)["text"] != "Blue" {
		t.Fatalf("/poll answers = %v", body["answers"])
	}
	if _, has := ans[1].(map[string]any)["emoji"]; has {
		t.Errorf("/poll answer without emoji should omit key: %v", ans[1])
	}

	code, out, errOut = runCLI(t, "--vote-poll", "555", "--answer-ids", "1,2", "--url", url, "--state", state)
	if code != 0 || !strings.Contains(out, "Voted on poll 555: answers 1,2") {
		t.Fatalf("vote code=%d out=%q err=%q", code, out, errOut)
	}
	voteReqs := stub.find("/poll/vote")
	if len(voteReqs) != 1 || voteReqs[0].Body["messageId"] != "555" || voteReqs[0].Body["url"] != url {
		t.Fatalf("vote reqs = %+v", voteReqs)
	}
	ids, _ := voteReqs[0].Body["answerIds"].([]any)
	if len(ids) != 2 || ids[0] != float64(1) || ids[1] != float64(2) {
		t.Fatalf("vote answerIds = %v", voteReqs[0].Body["answerIds"])
	}

	code, out, errOut = runCLI(t, "--poll-results", "555", "--url", url, "--state", state)
	if code != 0 {
		t.Fatalf("results code=%d err=%q", code, errOut)
	}
	for _, want := range []string{
		"Poll 555", "question : Q?", "[1] 🔴 Red: 1 vote(s) (me voted)",
		"[2] Blue: 0 vote(s)", "finalized: False",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("results stdout missing %q: %q", want, out)
		}
	}
	resReqs := stub.find("/poll/results")
	if len(resReqs) != 1 || resReqs[0].Body["messageId"] != "555" {
		t.Fatalf("results reqs = %+v", resReqs)
	}

	code, out, errOut = runCLI(t, "--pin", "555", "--url", url, "--state", state)
	if code != 0 || !strings.Contains(out, "Pinned 555") {
		t.Fatalf("pin code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = runCLI(t, "--unpin", "555", "--url", url, "--state", state)
	if code != 0 || !strings.Contains(out, "Unpinned 555") {
		t.Fatalf("unpin code=%d out=%q err=%q", code, out, errOut)
	}
	pinReqs := stub.find("/pin")
	if len(pinReqs) != 2 || pinReqs[0].Body["action"] != "pin" || pinReqs[1].Body["action"] != "unpin" ||
		pinReqs[0].Body["messageId"] != "555" || pinReqs[1].Body["messageId"] != "555" {
		t.Fatalf("pin reqs = %+v", pinReqs)
	}

	// Missing url is rejected before any daemon call is made.
	before := len(stub.find("/pin"))
	code, _, errOut = runCLI(t, "--pin", "555", "--state", state)
	if code != 1 || !strings.Contains(errOut, "--pin requires a channel URL") {
		t.Fatalf("pin without url code=%d err=%q", code, errOut)
	}
	if after := len(stub.find("/pin")); after != before {
		t.Fatalf("pin without url hit daemon %d times", after-before)
	}

	code, out, errOut = runCLI(t, "--poll-voters", "111111111111111111", "--answer-ids", "1", "--url", url, "--state", state)
	if code != 0 {
		t.Fatalf("poll-voters code=%d out=%q err=%q", code, out, errOut)
	}
	if !strings.Contains(out, "111111111111111111\talice") {
		t.Fatalf("poll-voters stdout = %q, want voter row", out)
	}
	votersReqs := stub.find("/poll/voters")
	if len(votersReqs) != 1 || votersReqs[0].Body["messageId"] != "111111111111111111" || votersReqs[0].Body["answerId"] != float64(1) {
		t.Fatalf("poll-voters reqs = %+v", votersReqs)
	}

	code, out, errOut = runCLI(t, "--pins", "--url", url, "--state", state)
	if code != 0 {
		t.Fatalf("pins code=%d out=%q err=%q", code, out, errOut)
	}
	if !strings.Contains(out, "555\t") {
		t.Fatalf("pins stdout = %q, want pin row", out)
	}
	pinsReqs := stub.find("/pins")
	if len(pinsReqs) != 1 || pinsReqs[0].Body["url"] != url {
		t.Fatalf("pins reqs = %+v", pinsReqs)
	}
}

func TestParseArgsDomModeFlags(t *testing.T) {
	o, err := parseArgs([]string{
		"--dom-mode",
		"--thread-create", "probe thread",
		"--thread-from", "7777777777777777777",
		"--url", "https://discord.com/channels/1/2",
	})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if !o.domMode || o.threadFrom != "7777777777777777777" || o.threadCreate != "probe thread" {
		t.Fatalf("dom-mode flags = %+v", o)
	}
	def, err := parseArgs(nil)
	if err != nil {
		t.Fatalf("parseArgs defaults: %v", err)
	}
	if def.domMode || def.threadFrom != "" {
		t.Fatalf("dom-mode defaults = %+v", def)
	}
}

func TestDomModeThreadCreateRequiresSourceInDirectMode(t *testing.T) {
	code, out, errOut := runCLI(t,
		"--no-daemon", "--dom-mode",
		"--thread-create", "probe thread",
		"--url", "https://discord.com/channels/1/2",
		"--session", filepath.Join(t.TempDir(), "missing-session.json"))
	if code != 1 || out != "" {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
	if !strings.Contains(errOut, "thread creation in dom-mode requires a source message; use --thread-from MSGID with --thread-create") {
		t.Fatalf("err = %q, want --thread-from directive", errOut)
	}
}

func TestDaemonDomModeThreadFromAndWarning(t *testing.T) {
	url := "https://discord.com/channels/1/2"
	stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
		"/threads/from": jsonReply(`{"threadId":"th-from-9"}`),
	})

	code, out, errOut := runCLI(t,
		"--dom-mode", "--thread-create", "probe thread", "--thread-from", "777",
		"--url", url, "--state", state)
	if code != 0 {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
	if out != "Created thread th-from-9: probe thread\n" {
		t.Fatalf("out = %q", out)
	}
	const wantWarn = "dom-mode applies to the daemon process; restart camodiscd with --dom-mode (CLI will use daemon settings)\n"
	if errOut != wantWarn {
		t.Fatalf("errOut = %q, want warning %q", errOut, wantWarn)
	}
	reqs := stub.find("/threads/from")
	if len(reqs) != 1 || reqs[0].Method != http.MethodPost {
		t.Fatalf("/threads/from reqs = %+v", reqs)
	}
	if reqs[0].Body["url"] != url || reqs[0].Body["messageId"] != "777" || reqs[0].Body["name"] != "probe thread" {
		t.Fatalf("/threads/from body = %v", reqs[0].Body)
	}
}

func TestParseArgsSocialFlags(t *testing.T) {
	o, err := parseArgs([]string{
		"--group-dm", "3333333333333333333,5555555555555555555",
		"--sticker", "9999999999999999999,9999999999999999998",
		"--url", "https://discord.com/channels/1/2",
		"--presence", "idle",
	})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if o.groupDM != "3333333333333333333,5555555555555555555" ||
		o.sticker != "9999999999999999999,9999999999999999998" ||
		o.url != "https://discord.com/channels/1/2" || o.presence != "idle" {
		t.Fatalf("social flags = %+v", o)
	}
}

func TestDaemonGroupDMStickerPresenceShapes(t *testing.T) {
	url := "https://discord.com/channels/1111111111111111111/2222222222222222222"
	stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
		"/dm/group": jsonReply(`{"groupId":"6666666666666666666"}`),
		"/sticker":  jsonReply(`{"message":{"id":"st-7","author":"me","content":""}}`),
		"/presence": jsonReply(`{"ok":true}`),
	})

	code, out, errOut := runCLI(t, "--group-dm", "3333333333333333333,5555555555555555555", "--state", state)
	if code != 0 || out != "Group DM 6666666666666666666\n" || errOut != "" {
		t.Fatalf("group-dm code=%d out=%q err=%q", code, out, errOut)
	}
	reqs := stub.find("/dm/group")
	if len(reqs) != 1 || reqs[0].Method != http.MethodPost || reqs[0].Auth != "Bearer tok" {
		t.Fatalf("/dm/group reqs=%v", reqs)
	}
	recips, _ := reqs[0].Body["recipientIds"].([]any)
	if len(recips) != 2 || recips[0] != "3333333333333333333" || recips[1] != "5555555555555555555" {
		t.Fatalf("/dm/group recipientIds = %v", reqs[0].Body["recipientIds"])
	}

	code, out, errOut = runCLI(t, "--sticker", "9999999999999999999,9999999999999999998", "--url", url, "--state", state)
	if code != 0 || out != "Sent sticker st-7 as me\n" || errOut != "" {
		t.Fatalf("sticker code=%d out=%q err=%q", code, out, errOut)
	}
	stReqs := stub.find("/sticker")
	if len(stReqs) != 1 || stReqs[0].Method != http.MethodPost || stReqs[0].Auth != "Bearer tok" {
		t.Fatalf("/sticker reqs=%v", stReqs)
	}
	ids, _ := stReqs[0].Body["stickerIds"].([]any)
	if stReqs[0].Body["url"] != url || len(ids) != 2 || ids[0] != "9999999999999999999" || ids[1] != "9999999999999999998" {
		t.Fatalf("/sticker body = %v", stReqs[0].Body)
	}

	code, out, errOut = runCLI(t, "--presence", "IDLE", "--state", state)
	if code != 0 || out != "Presence: idle\n" || errOut != "" {
		t.Fatalf("presence code=%d out=%q err=%q", code, out, errOut)
	}
	prReqs := stub.find("/presence")
	if len(prReqs) != 1 || prReqs[0].Method != http.MethodPost || prReqs[0].Auth != "Bearer tok" ||
		prReqs[0].Body["status"] != "idle" {
		t.Fatalf("/presence reqs=%v", prReqs)
	}

	// Validation failures never hit the daemon; direct fallback reports the
	// missing session without calling it.
	before := len(stub.allNonHealth())
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--group-dm", "1"}, "--group-dm requires at least 2 unique recipient IDs"},
		{[]string{"--group-dm", "1,1"}, "--group-dm requires at least 2 unique recipient IDs"},
		{[]string{"--sticker", "123"}, "--sticker requires --url CHANNEL"},
		{[]string{"--presence", "away"}, "--presence must be one of: online, idle, dnd, invisible"},
	} {
		code, out, errOut = runCLI(t, append(append([]string{}, tc.args...), "--state", state)...)
		if code != 1 || out != "" || !strings.Contains(errOut, tc.want) {
			t.Errorf("args=%v code=%d out=%q err=%q want %q", tc.args, code, out, errOut, tc.want)
		}
	}
	if after := len(stub.allNonHealth()); after != before {
		t.Fatalf("validation failures hit daemon %d times", after-before)
	}

	missingSession := filepath.Join(t.TempDir(), "session.json")
	for _, args := range [][]string{
		{"--no-daemon", "--group-dm", "1,2", "--session", missingSession},
		{"--no-daemon", "--sticker", "123", "--url", url, "--session", missingSession},
		{"--no-daemon", "--presence", "idle", "--session", missingSession},
	} {
		code, out, errOut = runCLI(t, args...)
		if code != 1 || out != "" || !strings.Contains(errOut, "No session at "+missingSession) {
			t.Fatalf("direct args=%v code=%d out=%q err=%q", args, code, out, errOut)
		}
	}
}
