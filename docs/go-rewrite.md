# Go rewrite status (`camodisc`)

This document describes camodisc: a Go library, CLI, and daemon that drive
Discord in a Camoufox (Firefox fork) browser, launching Camoufox directly
with Go-generated preset fingerprints.

## What exists

### Commands (`cmd/*`)

| path | purpose |
|---|---|
| `cmd/camodisc` | CLI for Discord automation. Probes the daemon (`camodiscd.json` via `--state`, 300 ms `/health`) and forwards to it when alive; otherwise falls back to one-shot direct mode. `--no-daemon` forces direct mode. Diagnostics: `--doctor` (quick checks, no browser or network), `--doctor-live` (quick checks plus a live headless browser check against the DOM fixture), `--memory` (daemon `/debug/memory`, or this process when no daemon runs), `--trace` (collect network/timing telemetry and print a compact summary to stderr). Commands are registered through an ordered `Command` registry. |
| `cmd/camodiscd` | Long-lived HTTP daemon. Owns one lazy browser session (bot profile, images blocked), writes `camodiscd.json` (`port`, `pid`, `token`, mode 0600), binds `127.0.0.1:0`, requires `Authorization: Bearer <token>` on everything except `GET /health`, and serves read/write/export/watch, debug/pprof routes, and the tool registry. Flags include `--login-on-start`, `--allow-write-tools`, `--audit-log`, and `--trace-network`. |

### Packages (`internal/*`)

| package | purpose |
|---|---|
| `internal/auth` | Loads `creds.txt` and drives Discord's login form. |
| `internal/browser` | Playwright/Camoufox session, login, saved storage state, persistent browser server (`launch_server.js` via the playwright-go driver's Node), browser executable resolution, fingerprint env wiring, and Linux `FONTCONFIG_FILE` generation. |
| `internal/composer` | Slate `contenteditable` message composer: atomic insert, verification, typing. |
| `internal/constants` | DOM selectors, default paths, window defaults. |
| `internal/daemon` | HTTP daemon server, page-backed `Ops` backend with a per-channel page pool, SSE `/watch`, and the public tool registry (`/tools`). |
| `internal/discord` | Discord REST client, rate-limit handling, API message types and normalization to the shared message struct, plus guild/channel/search/thread endpoints. |
| `internal/export` | Channel export to JSON or Markdown, with the shared metadata header. |
| `internal/fingerprint` | Go fingerprint generator following the Camoufox preset pipeline: embedded presets/fonts/voices/WebGL data, launch-option fixes, WebGL sampling, and `CAMOU_CONFIG_<n>` `ChunkedEnv` encoding. |
| `internal/messaging` | Send/attach/DM through the composer; edit/reply/react/delete and polls/pins through REST; guild/channel/search/thread wrappers. |
| `internal/reading` | DOM reads of a channel: rendered messages, paged history, scrolling, navigation, ephemeral messages. |
| `internal/slash` | App slash commands: autocomplete listing, keyboard/JS invocation, confirmation including ephemeral notices. |
| `internal/utils` | Shared helpers (normalization, channel URL parsing, Markdown timestamps, Python-compatible line splitting). |
| `internal/watcher` | Polls a channel for new and edited messages via a caller-owned goroutine and `context.Context` cancellation. |

## Phase 0 spike verdict

**Verdict: feasible.** The spike proved that `github.com/mxschmitt/playwright-go`
v0.6201.1 can drive the Camoufox Firefox build in both modes:

- attach with `Firefox.Connect` to the websocket endpoint printed by a
  Camoufox `launchServer`;
- launch the Camoufox executable directly with `Firefox.Launch` using
  `ExecutablePath` (tested with the `camoucat-bin` binary).

The spike loaded the local channel fixture and read its title, user agent,
message nodes and message text. The resulting port therefore uses plain
playwright-go against the Camoufox binary rather than the Python `camoufox`
wrapper. The important constraint is the driver pin: playwright-go v0.6201.1
uses Playwright driver **1.62.1** (`internal/browser/server.go` hardcodes that
version), which sits on the same Playwright 1.62 line as the Python environment
(venv: camoufox 0.5.6, playwright 1.62.0). Upgrade one side only after checking
the other and updating the constant.

## Build and run

Requirements:

- Go 1.27 (`go.mod` declares `go 1.27`).
- `github.com/mxschmitt/playwright-go` v0.6201.1 (pinned in `go.mod`/`go.sum`).
- Playwright driver 1.62.1 cached at the platform default
  (`~/.cache/ms-playwright-go/1.62.1` on Linux, with sibling-version fallback),
  or point `PLAYWRIGHT_DRIVER_PATH` at a driver root containing `node` and
  `package/index.js`. `PLAYWRIGHT_NODEJS_PATH` and `PLAYWRIGHT_CLI_PATH` can
  override the Node binary and package directory. Go starts Playwright with
  `SkipInstallBrowsers: true`, so it does not download browsers itself.
- A Camoufox Firefox binary. Resolution order in `internal/browser`:
  explicit `LaunchOptions.ExecutablePath`, then `CAMOUFOX_EXECUTABLE_PATH`,
  then `camoufox`/`camoucat` on `PATH`. `CAMOUFOX_BIN` is read separately by
  the daemon for its login browser and by the live smoke test; it is not part
  of the executable resolver order.
- `creds.txt` (gitignored) with `site`, `email`, `password`; saved sessions live
  in `session.json` (gitignored).

Fingerprints are now generated in Go by `internal/fingerprint` using the preset
path (`GetRandomPreset` + `FromPreset` + launch-option fixes). Embedded data
lives in `internal/fingerprint/data` (`fingerprint-presets.json`,
`fingerprint-presets-v150.json`, `fonts.json`, `voices.json`, `webgl.json`).
The default FF version `159` selects the v150 preset bundle. The generated
config is encoded into `CAMOU_CONFIG_<n>` chunks by `fingerprint.ChunkedEnv`;
caller-supplied `CAMOU_CONFIG_*` variables skip generation. On Linux,
`internal/browser/fontconfig.go` renders the bundle's `fonts.conf` template and
sets `FONTCONFIG_FILE`, caching hashed copies under
`~/.cache/camoufox/fontconfig`.

Build:

```bash
go build -o camodisc   ./cmd/camodisc
go build -o camodiscd  ./cmd/camodiscd
```

### Daemon and CLI sketch

```bash
# Start the daemon (browser opens lazily on first page operation).
./camodiscd --state camodiscd.json --creds creds.txt

# CLI picks up camodiscd.json and forwards automatically.
./camodisc --read https://discord.com/channels/<guild>/<channel>
./camodisc --send https://discord.com/channels/<guild>/<channel> --text "hello"
./camodisc --export https://discord.com/channels/<guild>/<channel> --out notes.md
./camodisc --watch https://discord.com/channels/<guild>/<channel> --duration 30
./camodisc --url https://discord.com/channels/<guild>/<channel> \
  --poll "Lunch?" --poll-answer "pizza" --poll-answer "sushi"
./camodisc --url https://discord.com/channels/<guild>/<channel> --pin <message-id>
./camodisc --guilds

# One-shot direct mode without a daemon.
./camodisc --no-daemon --login --local
./camodisc --no-daemon --whoami

# Generic daemon tool passthrough (requires a running daemon).
./camodisc --tool <name> <args...>
```

Daemon endpoints: `GET /health`; `POST /login`, `/whoami`, `/read`, `/latest`,
`/send`, `/typing`, `/delete`, `/react`, `/edit`, `/reply`, `/poll`,
`/poll/vote`, `/poll/results`, `/poll/voters`, `/pin`, `/pins`, `/guilds`,
`/channels`, `/search`, `/dm`, `/attach`, `/threads`, `/threads/list`,
`/threads/join`, `/slash`, `/export`, `/watch` (SSE); `GET /session-info`,
`GET /tools`, `POST /tools/{name}`; `GET /debug/network` and
`GET /debug/memory`; `GET /debug/pprof/heap` and `GET /debug/pprof/profile`.
Every endpoint except `GET /health` requires the bearer token, including the
debug and pprof routes. The first read/watch/write request opens the session;
`--login-on-start` does it at boot. `camodisc` returns to direct mode whenever the
daemon is absent or `--no-daemon` is passed; `--tool` has no direct fallback.

- **Telemetry and memory:** `--trace-network` enables request/timing telemetry
  and `GET /debug/network`; when disabled that endpoint returns
  `{"enabled":false}`. `GET /debug/memory` returns Go runtime stats, daemon and
  browser RSS plus process count (Linux `/proc`), `pooledPages`,
  `idleEvictable`, and `pages[]` per pooled channel page with `key`, `url`,
  `idleSeconds`, `domNodes`, `domHTMLBytes`, `images`, `imagePixels`,
  `resourceTransferBytes`, and `locked`. Locked or unreadable pages report zero
  measurement fields and never fail the request. The pprof routes use direct
  `net/http/pprof` handlers on the daemon mux, not the default mux.
- **Tools and scopes:** `GET /tools` lists each tool's `name`, `description`,
  and `scope` (`read` by default, or `write`). Invoking a `write`-scope tool on
  `POST /tools/{name}` requires `X-Camodisc-Allow-Write: true` unless the daemon
  was started with `--allow-write-tools` (`daemon.Options.AllowWriteTools`);
  otherwise it returns 403.
- **Audit ledger:** send-side operations (send, edit, reply, react, delete,
  poll_create, poll_vote, pin, unpin, slash, typing) append one JSON object
  per line to `camodisc-audit.jsonl` by
  default. `--audit-log PATH` (`daemon.Options.AuditLogPath`) overrides the
  path; `daemon.Options.AuditLogDisabled` disables the ledger entirely (no CLI
  flag). Ledger write failures never fail the operation.
- **Crash supervision:** before each request the daemon pings the session; a
  dead session is closed and replaced via the stored login options. Read-only
  handlers retry once on the fresh session. Mutating handlers never run twice:
  when recovery happened during their request they receive
  `errSessionRecovered` instead, so a mutation cannot double-send.
- **Page pool:** the daemon keeps one page per channel URL, capped at 8
  (`maxPooledPages = 8`). At the cap, acquire evicts the least-recently-used
  idle page (if every page is busy the pool temporarily exceeds the cap).
  Unused pages older than the idle TTL (default 5 minutes,
  `daemon.Options.IdlePageTTL`; zero selects 5m, negative disables idle
  eviction) are closed on the next acquire sweep.

## Architecture notes

### Page safety and the mutex model

Playwright's Go binding is a synchronous API and a page must not be used from
multiple goroutines at once.

- **Daemon:** one lazily created browser session sits behind `Server.mu`, which
  guards session lifecycle (login, close, recovery) only. Channel operations
  use a per-channel page pool (`internal/daemon/ops.go`): each channel has its
  own page and per-page mutex, so operations on different channels run
  concurrently while operations on the same channel stay serialized. `/watch`
  holds only its channel's page lock for the whole stream duration; other
  channels keep working concurrently. Shutdown waits for in-flight handlers;
  after the 5 s graceful window `httpSrv.Close` force-closes a still-running
  `/watch` stream so the watcher context cancels and the page lock releases.
- **Direct CLI:** one-shot commands use a single page on one goroutine.
- **Multi-page sends:** concurrent sends to distinct channels were verified
  live against Discord using pre-navigated pages plus a best-effort
  `page.BringToFront()` in `TypeMessage` (hidden pages drop synthetic input);
  when pages cannot be fronted independently, sends fall back to sequential
  order. The daemon's per-channel page pool keeps one page per channel and
  serializes same-channel operations, so cross-channel sends overlap while
  same-channel sends queue. Direct CLI sends remain sequential on one page.
- **Watcher:** `WatchChannel` runs its whole poll loop on the calling goroutine
  and uses `context.Context` for cancellation instead of a worker goroutine
  touching the page. For `Source="dom"` (default), a MutationObserver hybrid
  attaches one observer to the rendered message list that flips a window dirty
  flag on subtree changes; the wait loop wakes on observer ticks (up to 250 ms)
  when dirty and polls early, while the normal `Interval` poll still runs as a
  safety fallback. Observer install/evaluate failures silently fall back to
  pure polling; `Source="api"` is unchanged and polls REST only.
### Browser profiles and composer focus guard

- **`ProfileBot` vs `ProfileInteractive`:** daemon sessions
  launch with `browser.LaunchOptions{}.WithProfile(browser.ProfileBot)`, which
  blocks images/media via Firefox pref `permissions.default.image=2` (and
  carries the profile's WebGL prefs). Direct CLI `camodisc` launches keep the
  zero-value `ProfileInteractive`, where images and media load normally. An
  explicit `LaunchOptions.Fingerprint` (including `BlockImages`) wins over the
  profile.
- **Composer focus guard:** on a fresh (especially headless) load, Discord's
  Nitro promo dialog runs a focus lock that pulls focus back to its button
  milliseconds after the composer is focused. `TypeMessage` and
  `ClearComposer` wrap their work in a temporary capture-phase `focusin` guard
  (`startFocusGuard`) that re-focuses the composer once per steal and removes
  itself after its TTL, so the caret and Enter stay in Slate.

### Tool registry seam

- The daemon exposes a thread-safe `daemon.ToolRegistry` (`internal/daemon/tools.go`):
  `GET /tools` lists tool names/descriptions sorted, `POST /tools/{name}` invokes
  `Handler(ctx, json.RawMessage)`. Embedders register tools with
  `Server.Tools.Register(...)` at startup; no tools are registered by default.
- The CLI has a matching ordered command registry (`cmd/camodisc/registry.go`).
  `Register(Command{...})` is the package-level seam for adding commands; the
  first command whose `Match` returns true wins. `--tool NAME [ARG...]` sends
  `{"args":[...]}` to the daemon and requires a live daemon.
- The persistent browser server is launched from the embedded
  `internal/browser/launch_server.js` through the Node binary in the
  playwright-go driver cache, detached with `Setsid` (POSIX; a Windows build
  needs a platform helper). Its state is `browser.json` and its log is
  `browser-server.log`; stop it with `camodisc --stop-server`.

### Polls, pins, and messaging robustness

- **Polls:** `internal/messaging` exposes `CreatePoll`, `VotePoll`,
  `PollResults`, and `PollVoters`; the daemon exposes `POST /poll`,
  `/poll/vote`, `/poll/results`, and `/poll/voters`; the CLI exposes
  `--poll QUESTION` with repeatable `--poll-answer "TEXT"` or
  `--poll-answer "EMOJI|TEXT"`, `--poll-duration HOURS` (default 24),
  `--poll-multiselect`, optional `--text` content, `--vote-poll MESSAGE_ID`
  with `--answer-ids 1,2`, and `--poll-results MESSAGE_ID` (channel from
  `--url` or `--read`). A poll has at most 10 answers.
- **Vote semantics and payload requirement:** voting sends
  `PUT /channels/{id}/polls/{messageId}/answers/@me` with
  `{"answer_ids":[...]}`; PUT replaces the caller's vote set rather than
  appending, so each request must list the full desired selection. Discord
  requires non-empty `poll_media.text` on every answer; the emoji is optional
  (`poll_media.emoji.name`).
- **Pins:** `internal/messaging` exposes `PinMessage`, `UnpinMessage`, and
  `ListPins` (`PUT`/`DELETE /channels/{id}/pins/{mid}` and
  `GET /channels/{id}/pins`); the daemon exposes `POST /pin` (`action` is
  `pin` or `unpin`) and `POST /pins`; the CLI exposes `--pin MESSAGE_ID` and
  `--unpin MESSAGE_ID`. Listing pins has no CLI flag (daemon+lib only; see
  deferred work).
- **Snowflakes and API errors:** snowflake validation rejects empty or
  non-numeric channel/message IDs (and guild IDs in the page feature wrappers)
  before any DOM or REST call. Discord REST failures propagate their HTTP
  status and reason through the messaging, poll, and pin wrappers instead of
  being swallowed.

### Feature endpoints and CLI wiring

- **Guilds, channels, search, DM, threads:** the daemon exposes `POST /guilds`
  (list the account's guilds), `/channels` (list a guild's channels),
  `/search` (guild message search), `/dm` (open a DM and send through the
  composer), `/threads` (create a public thread and join it), `/threads/list`
  (list active threads; falls back to scanning recent parent-channel messages
  for thread-starter system messages when Discord refuses the active-threads
  endpoint for user tokens), and `/threads/join` (join a thread). The matching
  CLI flags are `--guilds`, `--channels`, `--search`, `--dm`,
  `--thread-create`, and `--threads`.
- **Export source field:** `POST /export` accepts `source` (`dom`, the
  default, or `api`) and `export.ExportChannel` honors it; CLI `--api` selects
  `api` for daemon and direct exports. `export.Result` reports the `source`
  used.
- **Attach daemon-host paths:** `POST /attach` uploads files through the
  daemon page's file input. File paths are resolved on the daemon host, not
  the caller's machine: pass paths that exist on the daemon filesystem (same
  host, or a shared mount visible to the daemon); a client-local path the
  daemon cannot open fails.

## Testing

```bash
go test ./...
```

The unit suite covers CLI parsing and daemon forwarding, daemon
HTTP/auth/tools/polls/pins, composer, Discord types and feature
endpoints, export, `fingerprint` preset/WebGL/`ChunkedEnv` generation, browser
fingerprint-env and fontconfig wiring, reading fixtures, utils, and watcher.

The live browser smoke test is behind the `live` build tag
(`internal/browser/live_smoke_test.go`):

```bash
CAMOUFOX_BIN=/path/to/camoucat-bin \
  go test -tags live ./internal/browser -run TestLiveFixtureSmoke
```

It starts Camoufox headless against a minimal channel DOM fixture generated
inline by the test, checks that `ReadMessages` returns 5 messages with first
content `first message`, and checks `GotoChannel` is a no-op on the current URL; set
`FIXTURE_CHANNEL_URL` to point at a different fixture instead. When `CAMOUFOX_BIN` is
unset the test skips unless `camoucat`, `camoufox`, `camoucat-bin`, or
`camoufox-bin` is on `PATH`. An advisory golangci-lint v2 configuration lives
in `.golangci.yml`.

## Known deferred work and divergences

1. **`PollVoters` and `ListPins` have no CLI flag.** `messaging.PollVoters` /
   `messaging.ListPins` and daemon `POST /poll/voters` / `POST /pins` exist,
   but the CLI exposes only poll create/vote/results and pin/unpin; poll voters
   and pin listing are daemon+lib only.
2. **Synthetic BrowserForge generation is not ported (preset-only).**
   `internal/fingerprint` implements only the embedded preset path
   (`GetRandomPreset`/`FromPreset`/`Generate`); there is no BrowserForge
   `Screen`/synthetic fingerprint generator, so Python's non-preset path has
   no Go equivalent.
3. **GeoIP/locale/timezone-from-IP launch options are not ported.**
   `fingerprint.GenerateOptions` exposes OS/FFVersion/Screen/Window/UserConfig/
   RandSeed only; there are no GeoIP/Timezone/Locale options. The preset struct
   has a `Timezone` field, but both bundled preset JSON files carry zero
   `timezone` entries, so generated configs carry no timezone.
4. **`ensure_browser_profile_dir` (`~/.camoufox` creation) is not ported.**
   Go does not create or populate `~/.camoufox`; its only Camoufox cache is the
   fontconfig runtime directory under `~/.cache/camoufox/fontconfig`.
5. **Humanize float `maxTime` is not exposed.** `LaunchOptions.Humanize` is a
   bool only and sets `config["humanize"]=true`; there is no numeric max-time
   knob.
8. **Slash keeps local duplicates of the ephemeral parser and API helpers.**
   `internal/slash/slash.go` has its own `ephemeralJS`/`ephemeralMessages`
   duplicating `internal/reading/reading.go`'s `EphemeralMessages`, plus local
   `apiMessages`/`rawAPIMessage` helpers; these must be kept in sync manually.
9. **Messaging keeps local wrappers around reading.** `internal/messaging`
   defines `readMessages` and `gotoChannel` wrappers over `internal/reading`;
   they can be consolidated later.
10. **Export has zero-value vs Python `None` divergences on unset fields.** Go
    `export.Meta` uses pointer fields so Python `None` values (`title`, `url`,
    `first`, `last`) still marshal as JSON `null`; `MessagesToJSON*`,
    `MessagesToMarkdown`, and `ExportChannel` normalize nil message slices to an
    empty list `[]`. Python's `messages_to_json(None)` would emit `null` and
    `messages_to_markdown(None)` would fail iterating `None`. `ExportChannel`
    returns a typed `Result` with non-nil resolved title/url strings (Python
    returns a dict of resolved strings). Do not expect byte-for-byte equality
    on nil/None edge cases.
11. **WebGL missing-pair fallback is a documented deviation.** Python's
    `sample_webgl` raises `ValueError` when a preset's explicit vendor/renderer
    pair is absent from `webgl_data.db` for the target OS; when the pair came
    from a preset, Go falls back to a screen-coherent weighted sample and
    replaces the pair. A caller-supplied pair still returns an error.
12. **Live Discord verification.** Browser auth, channel read, and send were
    verified live against #g9 and PalaceHub using the Go path with
    Go-generated presets. Concurrent multi-page sends to distinct channels were
    verified live with pre-navigated pages plus `page.BringToFront()` in
    `TypeMessage`.
13. **Per-page RSS is not attributable via the OS.** OS RSS is only aggregated
    for the daemon and the browser process group (`daemonRSSBytes`,
    `browserRSSBytes`, `browserProcessCount`) because browser pages can share
    renderer processes; `/debug/memory` `pages[]` uses in-page proxies (DOM
    nodes/HTML bytes, image pixels, resource transfer bytes) for per-page
    attribution.
14. **pprof endpoints have no disable flag.** `GET /debug/pprof/heap` and
    `GET /debug/pprof/profile` are always registered on the daemon mux (behind
    bearer auth); there is no option or CLI flag to turn them off.
