# camodisc

Control your own Discord account from code or the terminal. camodisc runs the real Discord website in [Camoufox](https://github.com/daijro/camoufox) (a modified Firefox) and does things for you: read, send, watch channels, and more. No bot token needed, just your normal login.

> [!WARNING]
> **You can get banned.** Discord's Terms of Service don't allow automating user accounts. Your account may be banned or terminated, especially if you send a lot or send fast. Only use an account you are willing to lose. You use camodisc at your own risk, and the maintainers are not responsible for what happens. camodisc is not affiliated with Discord or Camoufox.

## Is this for you?

It's for developers who need to do things a Discord bot can't, such as posting as a user, using other apps' slash commands, or voting in polls. You can use it as a command-line tool, a background service, or a Go library.

## What it can do

- **Messages:** send, edit, reply, delete, attach files, send stickers
- **Interact:** reactions, polls, pins, threads
- **Browse:** list servers and channels, search, read history
- **Direct messages:** one-to-one and group
- **Extras:** set your status, watch channels live, export to Markdown or JSON

## Getting started

### 1. Get camodisc

Download a ready-made build for Linux, macOS or Windows (amd64 or arm64) from [Releases](https://github.com/uexeduck/camodisc/releases).

Or build it yourself (needs Go 1.27 or newer):

```sh
go build -o camodisc ./cmd/camodisc
go build -o camodiscd ./cmd/camodiscd
```

### 2. Run setup

```sh
camodisc -setup
```

This does everything in one go:

1. Finds Camoufox, or downloads it (v159.0-beta.52)
2. Picks where to save your login
3. Opens a browser with a QR code (scan it with the Discord mobile app)
4. Checks which account you're on and saves the session

If you're already logged in, the login step is skipped. Playwright, which controls the browser, installs itself the first time.

### 3. Try it

```sh
camodisc -read <channel-url> -limit 20
camodisc -send <channel-url> -text "hello"
```

A channel URL looks like `https://discord.com/channels/<server-id>/<channel-id>`.

## Keep your login safe

> [!CAUTION]
> **Treat `session.json` like a password.** Anyone who has it may be able to use your account without your password or 2FA. Never share or upload it, and keep it out of bug reports, screenshots and logs. The same goes for `creds.txt` and `camodiscd.json`.

**If it leaks:** in Discord, go to User Settings > Devices > Log out of all devices. Then run `camodisc -login` to save a new session.

## Common commands

| What you want | Command |
|---|---|
| Read messages | `camodisc -read <channel-url> -limit 20` |
| Send a message | `camodisc -send <channel-url> -text "hello"` |
| Watch a channel | `camodisc -watch <channel-url>` |
| Send a DM | `camodisc -dm <user-id> -text "hi"` |
| List your servers | `camodisc -guilds` |
| List a server's channels | `camodisc -channels <server-id>` |
| Search a server | `camodisc -search <words> -guild <server-id>` |
| Create a poll | `camodisc -poll "Lunch?" -poll-answer "Red" -poll-answer "Blue" -url <channel-url>` |
| Set your status | `camodisc -presence idle` |
| Check for problems | `camodisc -doctor` |

Run `camodisc -help` to see everything else.

## Background service (recommended)

`camodiscd` keeps the browser open, so commands don't have to start it each time.

```sh
camodiscd                      # start the service
camodisc -read <channel-url>   # uses the service automatically
```

- Add `--headless` to hide the browser window.
- If you're not logged in, requests return `401 login_required`. Run `camodisc -setup`.
- You can register your own tools and run them with `camodisc -tool <name>`. Tools that change things need `--allow-write-tools` on the service, or the `X-Camodisc-Allow-Write: true` header.

## Use it in Go

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/uexeduck/camodisc"
)

func main() {
	ctx := context.Background()

	// Uses the session saved by `camodisc -setup`.
	client, err := camodisc.Open(ctx, camodisc.Options{})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	sent, err := client.Send(ctx, "https://discord.com/channels/<server-id>/<channel-id>", "hello from camodisc")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(sent.ID)
}
```

`Open` never stops to ask for input. If you need to log in, it returns `camodisc.ErrLoginRequired`.

## Dom mode

Dom mode routes message mutations through the Discord web UI instead of direct REST calls. Enable it with `camodisc.Options{DomMode: true}`, run the daemon with `camodiscd --dom-mode`, or pass `-dom-mode` to the CLI in direct mode. In daemon mode the CLI `-dom-mode` flag only prints a warning: restart `camodiscd --dom-mode` and the CLI uses the daemon settings.

Routed through the web UI:

- edit and delete messages
- reply, react and unreact
- pin and unpin
- create and vote on polls
- create a thread from a source message (`CreateThreadFrom`; the CLI uses `-thread-create NAME -thread-from MSGID`, and the daemon exposes `POST /threads/from`)

These operations remain REST even in dom mode: guild and channel listing, search, channel management, invites, webhooks, audit log, DM-open (`POST /users/@me/channels`), and token refresh. Verification readbacks may still use REST reads.

Notes:

- Poll captions/content are not supported by the web UI poll flow in dom mode. Omit content or disable dom mode; a non-empty caption returns an error (HTTP 400 from the daemon).
- Thread creation in dom mode requires a source message. `CreateThread` is rejected in dom mode; use `CreateThreadFrom` (channel thread creation via REST ignores the source message id).

## Advanced

<details>
<summary>Other ways to log in</summary>

Choose with `-login-mode`:

- `existing` (default): use the saved session, or fall back to QR
- `qr`: scan a QR code (needs a screen)
- `creds`: fill in email and password automatically
- `manual`: log in yourself in the browser

For `creds`, set environment variables:

```sh
export CAMODISC_EMAIL='you@example.com'
export CAMODISC_PASSWORD='…'
export CAMODISC_LOGIN_SITE='https://discord.com/login'   # optional
camodisc -setup -login-mode creds
```

A `creds.txt` file with `site=`, `email=` and `password=` lines also works.

The QR screen is tested in code but has not yet been checked by eye.

</details>

<details>
<summary>Where your session is saved</summary>

The first match wins:

1. `CAMODISC_SESSION_PATH`, if set
2. `./session.json`, if it already exists
3. `$XDG_DATA_HOME/camodisc/session.json`, or `~/.local/share/camodisc/session.json`

The file is readable only by you (`0600`).

</details>

<details>
<summary>How camodisc finds Camoufox</summary>

It checks, in order:

1. `CAMOUFOX_EXECUTABLE_PATH`, then `CAMOUFOX_BIN`
2. `$XDG_DATA_HOME/camodisc-bin/camoucat-bin`
3. `~/.local/share/camodisc-bin/camoucat-bin`
4. `~/.local/share/camoufox-bin/camoucat-bin` (old location)
5. `camoufox`, `camoucat`, `camoufox-bin` or `camoucat-bin` on your `PATH`

Use `camodisc -setup -no-download` to stop it downloading the browser.

</details>

<details>
<summary>Project layout and tests</summary>

- `cmd/camodisc`: command-line tool
- `cmd/camodiscd`: background service
- `internal/browser`: browser launch, login and install
- `internal/fingerprint`: browser fingerprint generation
- `internal/reading`, `composer`, `messaging`, `slash`, `watcher`: working the Discord page
- `internal/discord`: REST client
- `internal/daemon`: service API
- `internal/telemetry`: timings and network capture

Run tests with `go test ./...`. Live tests use the `live` build tag.

</details>

## License

MIT, see [LICENSE](LICENSE). The fingerprint data comes from the Camoufox project (MIT).
