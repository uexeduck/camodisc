# camodisc (Go)

Drive a real Discord client in a Camoufox (Firefox fork) browser: read/send/watch channels, slash commands, exports, and a long-lived daemon with a tool registry — no Discord bot token, just your logged-in session.

> **Warning: account ban risk.** Camodisc automates a real Discord user account through a browser. Discord's Terms of Service prohibit automating user accounts, and accounts used this way may be banned or terminated, especially for bulk or high-frequency actions. Use it only on accounts you are willing to lose, at your own risk. The maintainers are not liable for bans or other consequences. Camodisc is not affiliated with Discord or Camoufox.

**Who this is for:** developers who need user-account actions a Discord bot cannot perform — posting and reading as a user, invoking installed apps' slash commands as a user, reacting, and voting in polls — as a Go library, CLI, or daemon.

**Features:** messages (send/edit/reply/delete, attachments, stickers), reactions, polls (create/vote/results), pins, threads, guild/channel listing, search, DMs and group DMs, presence, live watching (event-driven), Markdown/JSON export — via CLI, daemon HTTP API, or the Go library. Concurrent multi-channel operation through a per-channel page pool, with timings/network telemetry, audit ledger, and doctor/memory diagnostics.

## Requirements

- Go 1.27+
- Camoufox binary (the Firefox fork). The finder checks, in order:
  1. `CAMOUFOX_EXECUTABLE_PATH`, then `CAMOUFOX_BIN`
  2. `$XDG_DATA_HOME/camodisc-bin/camoucat-bin`
  3. `~/.local/share/camodisc-bin/camoucat-bin`
  4. legacy `~/.local/share/camoufox-bin/camoucat-bin`
  5. `camoufox`, `camoucat`, `camoufox-bin`, `camoucat-bin` on `PATH`
- Playwright driver pinned to 1.62.1 (matches `playwright-go v0.6201.1`); installed automatically on first use

## Setup (one command)

```sh
camodisc -setup                 # find/install binary, login, verify whoami, save session
camodisc -setup -no-download    # same, but never download the browser
```

`-setup` runs four steps and prints a final `ready` summary (binary path, session path, account, and next commands):

1. **binary** — found with the finder above, or downloaded from Camoufox v159.0-beta.52 (parallel Range requests, verified size, extracted to `$XDG_DATA_HOME/camodisc-bin` / `~/.local/share/camodisc-bin`) unless `-no-download`.
2. **session** — resolved path (see below).
3. **login** — a valid saved session is reused and skipped (`already logged in as …`). Otherwise the default flow opens a visible browser and shows a **QR code** (`-login-mode qr`). Other modes: `-login-mode creds` fills the password form from environment credentials first, then `creds.txt`; `-login-mode manual` leaves the login page to you. `-login-mode existing` (the default) tries the saved session first then falls back to QR.
4. **verify + save** — `whoami` confirms the account and the session is saved atomically with `0600` permissions.

Environment credentials (preferred over `creds.txt`):

```sh
export CAMODISC_EMAIL='you@example.com'
export CAMODISC_PASSWORD='…'
export CAMODISC_LOGIN_SITE='https://discord.com/login'   # optional
camodisc -setup -login-mode creds
```

`creds.txt` still works (`site=`, `email=`, `password=` lines). `camodisc -login` runs the same login step standalone (it also tries a session token refresh once before falling back to QR/creds/manual).

Interactive QR requires a display: run `camodisc -setup -login-mode qr` in a desktop terminal and scan the code with the Discord mobile app. (The QR poll loop, timeout and cancellation are unit-tested; the headed QR scan itself is pending manual visual verification.)

### Session locations

`CAMODISC_SESSION_PATH` if set → `./session.json` when it already exists in the working directory (compat) → `$XDG_DATA_HOME/camodisc/session.json` (or `~/.local/share/camodisc/session.json`). Saved sessions are written atomically and forced to `0600`; parent directories are created `0700`.

> **Treat your session file like a password.** Anyone who obtains `session.json` or the token inside it may be able to use your Discord account without your password or 2FA. Never share it, upload it, or include it in bug reports, screenshots, or logs. If it may have leaked, log out all sessions in Discord (User Settings > Devices > Log out of all devices), then run `camodisc -setup` or `camodisc -login` to save a fresh session. Apply the same care to `creds.txt` and the daemon token file (`camodiscd.json`).

## Build

```sh
go build -o camodisc ./cmd/camodisc
go build -o camodiscd ./cmd/camodiscd
```

Prebuilt binaries for Linux/macOS/Windows (amd64/arm64) are attached to
[GitHub Releases](https://github.com/uexeduck/camodisc/releases) for each
tag — no Go toolchain needed. You still need a Camoufox binary (see
Requirements; `camodisc -setup` can download it) and a Discord login session.

## Use

Direct one-shot CLI:

```sh
camodisc -read https://discord.com/channels/<guild>/<channel> -limit 20
camodisc -send <channel-url> -text "hello"
camodisc -watch <channel-url>
camodisc -doctor
camodisc -guilds
camodisc -channels <guild-id>
camodisc -search probe -guild <guild-id>
camodisc -dm <user-id> -text "hi"
camodisc -poll "Lunch?" -poll-answer "Red" -poll-answer "Blue" -url <channel-url>
camodisc -presence idle
```

More flags (`-help`): threads (`-thread-create`, `-threads`), pins (`-pin`/`-unpin`), reactions (`-react`/`-unreact`), stickers, exports (`-export`), tracing (`-trace`), memory (`-memory`).

Long-lived daemon (recommended — holds a warm browser page, channels multitask via a page pool):

```sh
camodiscd                          # zero flags: starts, serves /health, opens default session when present
camodiscd --headless --trace-network --allow-write-tools
camodisc -read <channel-url>       # auto-attaches to the daemon when running
camodisc -memory                   # heap/process/per-page memory
```

If the daemon has no valid session, requests fail fast with `401 {"error":"login_required: run camodisc setup"}` instead of hanging on stdin. Before declaring a pingable session dead the daemon tries one `RefreshSessionToken` (token rotation); if the token still fails, dead-session recovery logs in through the stored options and returns `401 login_required` without looping.

Custom tools: register a `read`- or `write`-scoped tool in the daemon registry and call it from any client with `camodisc -tool <name> [args...]` (`POST /tools/{name}`). Write tools additionally require the `X-Camodisc-Allow-Write: true` header or `--allow-write-tools` on the daemon.

## Library usage

Import the root package and drive everything through one `Client`; no Playwright types appear in the public API. With a saved session at the resolved default path and a discoverable binary, no options are required:

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/uexeduck/camodisc"
)

func main() {
	ctx := context.Background()
	client, err := camodisc.Open(ctx, camodisc.Options{})
	if err != nil {
		if errors.Is(err, camodisc.ErrLoginRequired) {
			log.Fatal("no usable session: run `camodisc -setup`")
		}
		log.Fatal(err)
	}
	defer client.Close()

	const channelURL = "https://discord.com/channels/<guild>/<channel>"
	msgs, err := client.Read(ctx, channelURL, 5)
	if err != nil {
		log.Fatal(err)
	}

	sent, err := client.Send(ctx, channelURL, "hello from camodisc")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(len(msgs), sent.ID)
}
```

`Open` reuses the saved session when valid (refreshing a rotated token once) and returns an error wrapping `camodisc.ErrLoginRequired` (check `errors.Is` or `camodisc.IsLoginRequired`) when a login is needed; it never blocks on stdin. Optional fields (`SessionPath`, `CredsPath`, `ExecutablePath`, `Headless`, `Humanize`, `Profile`, `TraceNetwork`) override the defaults.

Other methods cover REST reads (`ReadAPI`), DMs (`SendDM`), reactions, edits, replies, deletes, polls, pins, presence (`SetPresence`), guilds/channels/search, threads, long-running `Watch`, and Markdown/JSON `Export`. Errors are wrapped as `camodisc.<Op>: <err>`; operations after `Close` fail with `client closed`.

The module path is `github.com/uexeduck/camodisc`.

## Layout

- `cmd/camodisc` — CLI (daemon-first, direct fallback, setup/login/doctor)
- `cmd/camodiscd` — daemon HTTP service
- `internal/browser` — Camoufox launch/attach, sessions, login/QR, binary finder + installer, persistent server
- `internal/fingerprint` — Go-native Camoufox fingerprint generation (real presets, fonts/voices, WebGL, fontconfig)
- `internal/reading`, `internal/composer`, `internal/messaging`, `internal/slash`, `internal/watcher` — Discord DOM driving
- `internal/discord` — typed REST client
- `internal/daemon` — HTTP API, page pool, audit ledger, tool registry, debug endpoints
- `internal/telemetry` — timings + redacted network capture (`/debug/network`)

See `docs/go-rewrite.md` for architecture notes, `docs/CHECKLIST.md` for the remaining-work list, and testing (`go test ./...`, live smoke under the `live` build tag).

Secrets (`creds.txt`, `session.json`, `camodiscd.json`, `.env`) are gitignored — never commit them.

## License

MIT — see [LICENSE](LICENSE). Embedded fingerprint data files are derived from the Camoufox project (MIT); see the notice in `LICENSE`.
