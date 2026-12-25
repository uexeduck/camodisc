package main

import (
	"context"
	"fmt"

	"github.com/uexeduck/camodisc/internal/browser"
)

// Command is one CLI action. Match selects it from the parsed flags; Run
// executes it. Phase 3 custom-tools work can plug in through Register.
type Command struct {
	Name  string
	Usage string
	Match func(o *options) bool
	Run   func(ctx context.Context, a *app) error
}

// Registry is an ordered table of commands. The first command whose Match
// returns true wins, so registration order defines precedence.
type Registry struct {
	cmds []Command
}

func NewRegistry() *Registry { return &Registry{} }

// Register appends a command to the registry.
func (r *Registry) Register(cmd Command) { r.cmds = append(r.cmds, cmd) }

// Resolve returns the first command matching the parsed options.
func (r *Registry) Resolve(o *options) (Command, bool) {
	for _, cmd := range r.cmds {
		if cmd.Match != nil && cmd.Match(o) {
			return cmd, true
		}
	}
	return Command{}, false
}

// Commands returns a copy of the registered command table.
func (r *Registry) Commands() []Command {
	out := make([]Command, len(r.cmds))
	copy(out, r.cmds)
	return out
}

var registry = NewRegistry()

// Register is the package-level seam for adding commands (custom tools).
func Register(cmd Command) { registry.Register(cmd) }

func defaultRegistry() *Registry { return registry }

func init() {
	registerBuiltinCommands()
}

func registerBuiltinCommands() {
	Register(Command{
		Name:  "setup",
		Usage: "--setup [-no-download] [-login-mode existing|qr|creds|manual] [--session PATH]",
		Match: func(o *options) bool { return o.setup },
		Run:   func(ctx context.Context, a *app) error { return a.runSetup(ctx) },
	})
	Register(Command{
		Name:  "doctor",
		Usage: "--doctor [--session PATH] [--state PATH] | --doctor-live [--headed]",
		Match: func(o *options) bool { return o.doctor || o.doctorLive },
		Run:   func(ctx context.Context, a *app) error { return a.runDoctor(ctx) },
	})
	Register(Command{
		Name:  "memory",
		Usage: "--memory [--state PATH]",
		Match: func(o *options) bool { return o.memory },
		Run:   func(ctx context.Context, a *app) error { return a.runMemory(ctx) },
	})
	Register(Command{
		Name:  "clear-session",
		Usage: "--clear-session [--session PATH]",
		Match: func(o *options) bool { return o.clearSession },
		Run: func(ctx context.Context, a *app) error {
			removed := browser.ClearSession(a.opts.session)
			if removed {
				fmt.Fprintf(a.out, "Removed %s\n", a.opts.session)
			} else {
				fmt.Fprintf(a.out, "Nothing to remove at %s\n", a.opts.session)
			}
			return nil
		},
	})
	Register(Command{
		Name:  "stop-server",
		Usage: "--stop-server",
		Match: func(o *options) bool { return o.stopServer },
		Run: func(ctx context.Context, a *app) error {
			if browser.StopBrowserServer() {
				fmt.Fprintln(a.out, "Stopped the persistent browser.")
			} else {
				fmt.Fprintln(a.out, "No persistent browser was running.")
			}
			return nil
		},
	})
	Register(Command{
		Name:  "server-info",
		Usage: "--server-info",
		Match: func(o *options) bool { return o.serverInfo },
		Run:   func(ctx context.Context, a *app) error { return a.serverInfo() },
	})
	Register(Command{
		Name:  "serve",
		Usage: "--serve [--headless] [--humanize]",
		Match: func(o *options) bool { return o.serve },
		Run:   func(ctx context.Context, a *app) error { return a.serve() },
	})
	Register(Command{
		Name:  "session-info",
		Usage: "--session-info [--session PATH]",
		Match: func(o *options) bool { return o.sessionInfo },
		Run: func(ctx context.Context, a *app) error {
			showSessionInfo(a.out, a.opts.session)
			return nil
		},
	})
	Register(Command{
		Name:  "whoami",
		Usage: "--whoami",
		Match: func(o *options) bool { return o.whoami },
		Run:   func(ctx context.Context, a *app) error { return a.runWhoami(ctx) },
	})
	Register(Command{
		Name:  "purge",
		Usage: "--purge URL [--limit N] [--yes]",
		Match: func(o *options) bool { return o.purge != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runPurge(ctx) },
	})
	Register(Command{
		Name:  "delete-ids",
		Usage: "--delete-ids ID... --channel URL [--yes]",
		Match: func(o *options) bool { return len(o.deleteIDs) > 0 },
		Run:   func(ctx context.Context, a *app) error { return a.runDeleteIDs(ctx) },
	})
	Register(Command{
		Name:  "export",
		Usage: "--export URL --out FILE [--format md|json] | --read URL --export FILE [--format md|json]",
		Match: func(o *options) bool { return o.export != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runExport(ctx) },
	})
	Register(Command{
		Name:  "watch",
		Usage: "--watch URL [--duration S] [--interval S] [--api]",
		Match: func(o *options) bool { return o.watch != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runWatch(ctx) },
	})
	Register(Command{
		Name:  "poll",
		Usage: "--poll QUESTION --poll-answer SPEC... [--poll-duration H] [--poll-multiselect] [--text TEXT] [--url URL] (SPEC is TEXT or EMOJI|TEXT)",
		Match: func(o *options) bool { return o.poll != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runPoll(ctx) },
	})
	Register(Command{
		Name:  "vote-poll",
		Usage: "--vote-poll MSGID --answer-ids 1,2 [--url URL]",
		Match: func(o *options) bool { return o.votePoll != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runVotePoll(ctx) },
	})
	Register(Command{
		Name:  "poll-results",
		Usage: "--poll-results MSGID [--url URL]",
		Match: func(o *options) bool { return o.pollResults != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runPollResults(ctx) },
	})
	Register(Command{
		Name:  "poll-voters",
		Usage: "--poll-voters MSGID --answer-ids ID [--url URL]",
		Match: func(o *options) bool { return o.pollVoters != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runPollVoters(ctx) },
	})
	Register(Command{
		Name:  "pin",
		Usage: "--pin MSGID [--url URL]",
		Match: func(o *options) bool { return o.pin != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runPin(ctx) },
	})
	Register(Command{
		Name:  "unpin",
		Usage: "--unpin MSGID [--url URL]",
		Match: func(o *options) bool { return o.unpin != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runUnpin(ctx) },
	})
	Register(Command{
		Name:  "pins",
		Usage: "--pins [--url URL]",
		Match: func(o *options) bool { return o.pins },
		Run:   func(ctx context.Context, a *app) error { return a.runListPins(ctx) },
	})
	Register(Command{
		Name:  "react",
		Usage: "--react EMOJI [--message-id ID] [--url URL | --read URL]",
		Match: func(o *options) bool { return o.react != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runReact(ctx) },
	})
	Register(Command{
		Name:  "unreact",
		Usage: "--unreact EMOJI [--message-id ID] [--url URL | --read URL]",
		Match: func(o *options) bool { return o.unreact != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runUnreact(ctx) },
	})
	Register(Command{
		Name:  "edit",
		Usage: "--edit ID --text TEXT [--url URL | --read URL]",
		Match: func(o *options) bool { return o.edit != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runEdit(ctx) },
	})
	Register(Command{
		Name:  "reply",
		Usage: "--reply ID --text TEXT [--url URL | --read URL]",
		Match: func(o *options) bool { return o.reply != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runReply(ctx) },
	})
	Register(Command{
		Name:  "slash",
		Usage: "--slash CMD [--args S] [--url URL | --read URL]",
		Match: func(o *options) bool { return o.slash != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runSlash(ctx) },
	})
	Register(Command{
		Name:  "typing",
		Usage: "--typing URL",
		Match: func(o *options) bool { return o.typing != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runTyping(ctx) },
	})
	Register(Command{
		Name:  "guilds",
		Usage: "--guilds",
		Match: func(o *options) bool { return o.guilds },
		Run:   func(ctx context.Context, a *app) error { return a.runGuilds(ctx) },
	})
	Register(Command{
		Name:  "channels",
		Usage: "--channels GUILDID",
		Match: func(o *options) bool { return o.channels != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runChannels(ctx) },
	})
	Register(Command{
		Name:  "search",
		Usage: "--search QUERY --guild GUILDID [--limit N]",
		Match: func(o *options) bool { return o.search != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runSearch(ctx) },
	})
	Register(Command{
		Name:  "dm",
		Usage: "--dm USERID --text TEXT",
		Match: func(o *options) bool { return o.dm != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runDM(ctx) },
	})
	Register(Command{
		Name:  "group-dm",
		Usage: "--group-dm ID,ID",
		Match: func(o *options) bool { return o.groupDM != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runGroupDM(ctx) },
	})
	Register(Command{
		Name:  "sticker",
		Usage: "--sticker ID[,ID...] --url CHANNEL",
		Match: func(o *options) bool { return o.sticker != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runSticker(ctx) },
	})
	Register(Command{
		Name:  "presence",
		Usage: "--presence online|idle|dnd|invisible",
		Match: func(o *options) bool { return o.presence != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runPresence(ctx) },
	})
	Register(Command{
		Name:  "thread-create",
		Usage: "--thread-create NAME [--thread-from MSGID] --url CHANNEL",
		Match: func(o *options) bool { return o.threadCreate != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runThreadCreate(ctx) },
	})
	Register(Command{
		Name:  "threads",
		Usage: "--threads --url CHANNEL",
		Match: func(o *options) bool { return o.threads },
		Run:   func(ctx context.Context, a *app) error { return a.runThreads(ctx) },
	})
	Register(Command{
		Name:  "thread-join",
		Usage: "--thread-join THREADID",
		Match: func(o *options) bool { return o.threadJoin != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runThreadJoin(ctx) },
	})
	Register(Command{
		Name:  "read",
		Usage: "--read URL [--limit N] [--latest] [--full] [--api]",
		Match: func(o *options) bool { return o.read != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runRead(ctx) },
	})
	Register(Command{
		Name:  "attach",
		Usage: "--send URL --attach FILE [--text TEXT]",
		Match: func(o *options) bool { return len(o.attach) > 0 },
		Run:   func(ctx context.Context, a *app) error { return a.runAttach(ctx) },
	})
	Register(Command{
		Name:  "send",
		Usage: "--send URL --text TEXT",
		Match: func(o *options) bool { return o.send != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runSend(ctx) },
	})
	Register(Command{
		Name:  "tool",
		Usage: "--tool NAME [ARG...]",
		Match: func(o *options) bool { return o.tool != "" },
		Run:   func(ctx context.Context, a *app) error { return a.runTool(ctx) },
	})
	Register(Command{
		Name:  "login",
		Usage: "--login [--login-mode existing|qr|creds|manual] [--session PATH] [--headless] [--humanize]",
		Match: func(o *options) bool { return o.login },
		Run:   func(ctx context.Context, a *app) error { return a.login() },
	})
}

func (a *app) dispatch() error {
	cmd, ok := defaultRegistry().Resolve(a.opts)
	if !ok {
		fmt.Fprintln(a.out, "Nothing to do. Use --login, --read, --send, --whoami, --purge, --delete-ids, or --clear-session.")
		return nil
	}
	return cmd.Run(a.ctx, a)
}
