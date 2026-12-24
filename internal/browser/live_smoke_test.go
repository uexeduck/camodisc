//go:build live

package browser

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/reading"
)

func TestLiveFixtureSmoke(t *testing.T) {
	bin := os.Getenv("CAMOUFOX_BIN")
	if bin == "" {
		for _, name := range []string{"camoucat", "camoufox", "camoucat-bin", "camoufox-bin"} {
			if p, err := exec.LookPath(name); err == nil {
				bin = p
				break
			}
		}
	}
	if bin == "" {
		t.Skip("no Camoufox binary: set CAMOUFOX_BIN or put camoucat/camoufox on PATH")
	}
	session, err := StartBrowser(LaunchOptions{
		ExecutablePath: bin,
		Headless:       true,
	})
	if err != nil {
		t.Fatalf("StartBrowser: %v", err)
	}
	defer session.Close()

	fixtureURL := os.Getenv("FIXTURE_CHANNEL_URL")
	if fixtureURL == "" {
		path := filepath.Join(t.TempDir(), "fixture_channel.html")
		if err := os.WriteFile(path, []byte(fixtureHTML), 0o644); err != nil {
			t.Fatalf("write fixture: %v", err)
		}
		fixtureURL = "file://" + filepath.ToSlash(path)
	}
	if _, err := session.Page.Goto(fixtureURL, playwright.PageGotoOptions{
		WaitUntil: playwright.WaitUntilStateDomcontentloaded,
	}); err != nil {
		t.Fatalf("Goto fixture: %v", err)
	}

	msgs, err := reading.ReadMessages(session.Page, nil)
	if err != nil {
		t.Fatalf("ReadMessages: %v", err)
	}
	if len(msgs) != 5 {
		t.Fatalf("ReadMessages returned %d messages, want 5", len(msgs))
	}
	if msgs[0].Content != "first message" {
		t.Fatalf("first message content = %q, want %q", msgs[0].Content, "first message")
	}

	if err := reading.GotoChannel(session.Page, fixtureURL); err != nil {
		t.Fatalf("GotoChannel no-op: %v", err)
	}
}

// fixtureHTML is a minimal Discord channel DOM (trimmed from live markup)
// exercising the hooks reading relies on: message list/items, username
// headers (including a grouped follow-up with none), timestamps, content,
// and the Slate composer. First message content must stay "first message".
const fixtureHTML = `<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><title>Channel fixture</title></head>
<body>
<ol data-list-id="chat-messages" role="list" tabindex="0">
  <li id="chat-messages-2222222222222222222-2222222222222222001">
    <div>
      <h3>
        <span id="message-username-2222222222222222001"><span role="button">alice</span></span>
        <span><time id="message-timestamp-2222222222222222001" datetime="2026-09-21T15:47:09.063Z">6:47 PM</time></span>
      </h3>
      <div id="message-content-2222222222222222001"><span>first message</span></div>
    </div>
  </li>
  <li id="chat-messages-2222222222222222222-2222222222222222002">
    <div>
      <span><time id="message-timestamp-2222222222222222002" datetime="2026-09-21T15:47:09.582Z">6:47 PM</time></span>
      <div id="message-content-2222222222222222002"><span>second message</span></div>
    </div>
  </li>
  <li id="chat-messages-2222222222222222222-2222222222222222003">
    <div>
      <h3>
        <span id="message-username-2222222222222222003"><span role="button">bob</span></span>
        <span><time id="message-timestamp-2222222222222222003" datetime="2026-09-21T17:43:54.910Z">8:43 PM</time></span>
      </h3>
      <div id="message-content-2222222222222222003"><span>third message</span></div>
    </div>
  </li>
  <li id="chat-messages-2222222222222222222-2222222222222222004">
    <div>
      <h3>
        <span id="message-username-2222222222222222004"><span role="button">carol</span></span>
        <span><time id="message-timestamp-2222222222222222004" datetime="2026-09-21T18:10:00.000Z">6:10 PM</time></span>
      </h3>
      <div id="message-content-2222222222222222004"><span>fourth message</span></div>
      <div id="message-accessories-2222222222222222004">
        <a download="build.log" href="https://cdn.discordapp.com/attachments/2222222222222222222/2222222222222222006/build.log">build.log</a>
      </div>
    </div>
  </li>
  <li id="chat-messages-2222222222222222222-2222222222222222005">
    <div>
      <h3>
        <span id="message-username-2222222222222222005"><span role="button">examplebot</span><span>BOT</span></span>
        <span><time id="message-timestamp-2222222222222222005" datetime="2026-09-21T19:05:00.000Z">7:05 PM</time></span>
      </h3>
      <div id="message-content-2222222222222222005"><span>fifth message</span></div>
    </div>
  </li>
</ol>
<div role="textbox" data-slate-editor="true" aria-label="Message #fixture" style="width:600px;height:40px"></div>
</body>
</html>
`
