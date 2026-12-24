# camodisc — remaining checklist

Status: Go rewrite complete and live-verified (see `docs/go-rewrite.md`).
This tracks everything still to sort out and test.

## Bug tests (live, no code changes — report only)

- [ ] Slash commands end-to-end (`SendSlash` + ephemeral readback) in #g9
- [ ] Attachments send via library + daemon `/attach` + CLI
- [ ] DM via daemon endpoint to alt `3333333333333333333` (after SendDM fix lands)
- [ ] Poll voters + `ListPins` live via Go functions/daemon
- [ ] Export JSON/MD live content eyeball (#g9, dom + api source)
- [ ] Watcher API-source mode live
- [ ] Daemon parallel sends across two channels (pool, concurrent)
- [ ] CLI live: `-guilds`, `-channels`, `-search`, `-threads`, `-thread-create`

## Cleanup (code debt)

- [ ] Slash local ephemeral/API duplicates -> use `reading`/`discord` directly
- [ ] Messaging local reading wrappers -> direct calls

## Quality / publish prep

- [x] Install + first run of `golangci-lint` (0 issues)
- [x] JS tools in `app/ren-bot/tools/` — deleted (dead code), eval data archived out of repo
- [x] License choice: MIT (LICENSE file + Camoufox data attribution)
- [x] Fresh git repo at root, initial commit, tags `v0.1.0` + `v0.2.0` (push pending user remote/identity)
- [ ] Optional: GoReleaser binaries + version stamping

## Feature implementation (entirely-unimplemented only — user call)

Library first, then daemon + CLI wiring for each:

- [x] Channel management: create/edit/delete text/voice/category channels
- [x] Thread moderation: archive/unarchive, lock, add/remove members
- [x] Presence: set status via browser UI (REST has no endpoint)
- [x] Sticker sends (standard + guild stickers)
- [x] Custom embed sends: NO-GO — Discord silently strips embeds for user tokens (probed live, not implemented)
- [x] Invite links: create/list/revoke
- [x] Webhooks: list/create/delete on own channels
- [x] Group DMs: create multi-recipient DM channels (UI flow; REST recipients route 50007s for user tokens)
- [x] Remove poll vote: implemented, but Discord returns 405 for user tokens (documented limitation)
- [x] Reactor lists (who reacted with emoji X)
- [x] Guild audit log reads (managed guilds)
- [x] Clean library facade: root `package camodisc` Client (Open/Read/Send/polls/DMs/presence/watch)

Skipped by user decision: partially-implemented items (CLI flags for
poll-voters/list-pins, humanize depth, fingerprint parity incl. synthetic
BrowserForge + geoip). Voice/gateway parked (Dyno later). Ren-bot removed from tree (user call).

## Deliberate deferrals (documented in docs/go-rewrite.md)

- [ ] Synthetic BrowserForge fingerprint generation (preset-only today)
- [ ] GeoIP/locale/timezone launch options
- [ ] `humanize` float `maxTime` / real mouse humanization verification
- [ ] Voice channels / gateway Identify (parked by user)
- [ ] Export `None` edge-case divergences (documented, minor)

## Done recently (for context)

- [x] Polls: create / vote (PUT) / results / voters + pins (Go, daemon, CLI) — live
- [x] Multi-page concurrent sends (pre-nav + `BringToFront`) — live
- [x] Guilds/channels/search/threads library + daemon + CLI wiring — live
- [x] SendDM proper open + `@me` URL parsing + `Unreact` + edit-path fix — in flight
- [x] Composer focus-guard (modal focusLock) + slow-mount goto wait — live
- [x] Doctor / memory profiler / per-site memory + idle eviction — live
- [x] Telemetry (timings + redacted network capture) — live
- [x] Audit ledger, tool scopes, crash supervision, page pool — live
