// Command camodisc is the CLI for the Discord automation library.
//
// Commands try the camodisc daemon (state file camodiscd.json, flag --state) first via
// a 300ms /health probe. When the daemon is alive, requests are sent to it;
// otherwise the command falls back to one-shot direct mode using the internal
// browser and channel packages. --no-daemon forces direct mode.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/uexeduck/camodisc/internal/browser"
	"github.com/uexeduck/camodisc/internal/constants"
)

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }

func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

type options struct {
	read            string
	limit           int
	api             bool
	latest          bool
	full            bool
	send            string
	text            string
	attach          stringList
	whoami          bool
	purge           string
	deleteIDs       stringList
	channel         string
	url             string
	yes             bool
	react           string
	unreact         string
	messageID       string
	edit            string
	reply           string
	poll            string
	pollAnswers     stringList
	pollDuration    int
	pollMultiselect bool
	votePoll        string
	answerIDs       string
	pollResults     string
	pollVoters      string
	pin             string
	unpin           string
	pins            bool
	slash           string
	args            string
	typing          string
	watch           string
	duration        float64
	interval        float64
	export          string
	out             string
	format          string
	serve           bool
	stopServer      bool
	serverInfo      bool
	login           bool
	sessionInfo     bool
	clearSession    bool
	session         string
	creds           string
	headed          bool
	headless        bool
	humanize        bool
	site            string
	noReuse         bool
	noSave          bool
	noServer        bool
	noDaemon        bool
	state           string
	keepOpen        bool
	tool            string
	toolArgs        []string
	doctor          bool
	doctorLive      bool
	setup           bool
	noDownload      bool
	loginMode       string
	memory          bool
	trace           bool
	guilds          bool
	channels        string
	search          string
	guild           string
	dm              string
	groupDM         string
	sticker         string
	presence        string
	threadCreate    string
	threadFrom      string
	threads         bool
	threadJoin      string
	domMode         bool
}

func defaultOptions() *options {
	return &options{
		limit:        -1,
		interval:     2.0,
		pollDuration: 24,
		session:      browser.DefaultSessionPath(),
		creds:        "creds.txt",
		state:        "camodiscd.json",
		loginMode:    "existing",
	}
}

func defineFlags(fs *flag.FlagSet, o *options) {
	fs.StringVar(&o.read, "read", "", "Print the messages in a channel, then exit.")
	fs.IntVar(&o.limit, "limit", o.limit, "With --read/--purge/--export, keep only the most recent N messages.")
	fs.BoolVar(&o.api, "api", false, "Read through the REST API instead of the rendered page.")
	fs.BoolVar(&o.api, "watch-api", false, "Alias for --api.")
	fs.BoolVar(&o.latest, "latest", false, "With --read, print only the newest message.")
	fs.BoolVar(&o.latest, "read-latest", false, "Alias for --latest.")
	fs.BoolVar(&o.full, "full", false, "With --read, page back through the whole channel.")
	fs.StringVar(&o.send, "send", "", "Send --text (and any --attach files) to this channel URL, then exit.")
	fs.StringVar(&o.text, "text", "", "Message body for --send, --dm, --edit and --reply.")
	fs.Var(&o.attach, "attach", "Attach FILE to --send. Repeat for several files.")
	fs.BoolVar(&o.whoami, "whoami", false, "Show the logged-in account and exit.")
	fs.StringVar(&o.purge, "purge", "", "Delete your own recent messages in a channel (needs --yes).")
	fs.Var(&o.deleteIDs, "delete-ids", "Message ids to delete (comma-separated or repeated; needs --yes).")
	fs.StringVar(&o.channel, "channel", "", "Channel URL for --delete-ids.")
	fs.StringVar(&o.url, "url", "", "Channel URL for --react/--unreact/--edit/--reply/--poll/--vote-poll/--poll-results/--pin/--unpin/--slash/--typing/--export.")
	fs.BoolVar(&o.yes, "yes", false, "Confirm a destructive action (--purge, --delete-ids).")
	fs.StringVar(&o.react, "react", "", "React with EMOJI to --message-id (or the newest message).")
	fs.StringVar(&o.unreact, "unreact", "", "Remove your EMOJI reaction from --message-id (or the newest message).")
	fs.StringVar(&o.messageID, "message-id", "", "Message id for --react and --unreact.")
	fs.StringVar(&o.messageID, "id", "", "Alias for --message-id.")
	fs.StringVar(&o.edit, "edit", "", "Edit message ID to --text.")
	fs.StringVar(&o.reply, "reply", "", "Reply to message ID with --text.")
	fs.StringVar(&o.poll, "poll", "", "Create a poll with QUESTION in the channel from --url (use --poll-answer for each answer).")
	fs.Var(&o.pollAnswers, "poll-answer", "Poll answer: TEXT or EMOJI|TEXT. Repeat for each answer.")
	fs.IntVar(&o.pollDuration, "poll-duration", o.pollDuration, "Poll duration in hours for --poll (default 24).")
	fs.BoolVar(&o.pollMultiselect, "poll-multiselect", false, "Allow selecting multiple answers in --poll.")
	fs.StringVar(&o.votePoll, "vote-poll", "", "Vote on poll message ID using --answer-ids in the channel from --url.")
	fs.StringVar(&o.answerIDs, "answer-ids", "", "Comma-separated answer ids for --vote-poll (e.g. 1,2).")
	fs.StringVar(&o.pollResults, "poll-results", "", "Show poll results for message ID in the channel from --url.")
	fs.StringVar(&o.pollVoters, "poll-voters", "", "List voters for message ID and --answer-ids in the channel from --url.")
	fs.StringVar(&o.pin, "pin", "", "Pin message ID in the channel from --url.")
	fs.StringVar(&o.unpin, "unpin", "", "Unpin message ID in the channel from --url.")
	fs.BoolVar(&o.pins, "pins", false, "List pinned messages in the channel from --url.")
	fs.StringVar(&o.slash, "slash", "", "Invoke slash command CMD.")
	fs.StringVar(&o.args, "args", "", "Arguments for --slash (whitespace-separated).")
	fs.StringVar(&o.typing, "typing", "", "Show the typing indicator in this channel URL.")
	fs.StringVar(&o.watch, "watch", "", "Print new and edited messages in a channel until Ctrl+C.")
	fs.Float64Var(&o.duration, "duration", 0, "With --watch, stop after this many seconds.")
	fs.Float64Var(&o.interval, "interval", o.interval, "With --watch, seconds between polls (default 2).")
	fs.StringVar(&o.export, "export", "", "Export FILE destination (with --read URL) or channel URL (with --out FILE).")
	fs.StringVar(&o.out, "out", "", "Destination file for --export URL.")
	fs.StringVar(&o.format, "format", "", "Export format: json or md (default inferred from the extension).")
	fs.BoolVar(&o.serve, "serve", false, "Start a persistent browser in the background and print its endpoint.")
	fs.BoolVar(&o.stopServer, "stop-server", false, "Stop the persistent browser and exit.")
	fs.BoolVar(&o.serverInfo, "server-info", false, "Show whether a persistent browser is running.")
	fs.BoolVar(&o.login, "login", false, "Run the login flow.")
	fs.BoolVar(&o.sessionInfo, "session-info", false, "Show what the saved session contains.")
	fs.BoolVar(&o.clearSession, "clear-session", false, "Delete the saved session and exit.")
	fs.StringVar(&o.session, "session", o.session, "Path to the saved session file.")
	fs.StringVar(&o.creds, "creds", o.creds, "Path to creds.txt.")
	fs.BoolVar(&o.headed, "headed", false, "Show the browser window (the default).")
	fs.BoolVar(&o.headless, "headless", false, "Hide the browser window.")
	fs.BoolVar(&o.humanize, "humanize", false, "Move the mouse and type like a person.")
	fs.StringVar(&o.site, "site", "", "Override the login URL.")
	fs.BoolVar(&o.noReuse, "no-reuse", false, "Ignore the saved session and log in fresh.")
	fs.BoolVar(&o.noSave, "no-save", false, "Do not save a session after logging in.")
	fs.BoolVar(&o.noServer, "no-server", false, "Do not attach to a persistent browser for this run.")
	fs.BoolVar(&o.noDaemon, "no-daemon", false, "Force direct one-shot mode; never use the daemon.")
	fs.StringVar(&o.state, "state", o.state, "Daemon state file (default camodiscd.json).")
	fs.BoolVar(&o.keepOpen, "keep-open", false, "Wait for Enter before closing once the flow finishes.")
	fs.StringVar(&o.tool, "tool", "", "Generic daemon tool passthrough: POST /tools/{name}; trailing args are sent as args.")
	fs.BoolVar(&o.doctor, "doctor", false, "Run quick diagnostics (no browser, no network) and exit.")
	fs.BoolVar(&o.doctorLive, "doctor-live", false, "Run diagnostics plus a live headless browser check.")
	fs.BoolVar(&o.setup, "setup", false, "One-command setup: find/install browser, login, verify and save the session.")
	fs.BoolVar(&o.noDownload, "no-download", false, "With --setup, never download the browser automatically.")
	fs.StringVar(&o.loginMode, "login-mode", o.loginMode, "Login method for --setup/--login: existing (reuse valid session, else qr), qr, creds, manual.")
	fs.BoolVar(&o.memory, "memory", false, "Print memory statistics (daemon /debug/memory, or this process when no daemon runs).")
	fs.BoolVar(&o.trace, "trace", false, "Collect network/timing telemetry and print a compact summary to stderr.")
	fs.BoolVar(&o.guilds, "guilds", false, "List the guilds the logged-in account belongs to.")
	fs.StringVar(&o.channels, "channels", "", "List channels in guild GUILDID.")
	fs.StringVar(&o.search, "search", "", "Search guild messages for QUERY (requires --guild GUILDID).")
	fs.StringVar(&o.guild, "guild", "", "Guild ID for --search.")
	fs.StringVar(&o.dm, "dm", "", "Send --text as a direct message to user USERID.")
	fs.StringVar(&o.groupDM, "group-dm", "", "Create (or open) a group DM with comma-separated recipient USERIDs.")
	fs.StringVar(&o.sticker, "sticker", "", "Send sticker ID[,ID...] (1-3) to the channel from --url.")
	fs.StringVar(&o.presence, "presence", "", "Set presence status: online, idle, dnd or invisible.")
	fs.StringVar(&o.threadCreate, "thread-create", "", "Create a public thread NAME in the channel from --url.")
	fs.StringVar(&o.threadFrom, "thread-from", "", "Source message ID for --thread-create (required in dom-mode; daemon /threads/from).")
	fs.BoolVar(&o.threads, "threads", false, "List active threads in the channel from --url.")
	fs.StringVar(&o.threadJoin, "thread-join", "", "Join thread with ID.")
	fs.BoolVar(&o.domMode, "dom-mode", false, "Route message mutations through the Discord web UI instead of direct REST calls (direct mode; daemon ignores it -- restart camodiscd with --dom-mode).")
}

func parseArgs(args []string) (*options, error) {
	o := defaultOptions()
	fs := flag.NewFlagSet("camodisc", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	defineFlags(fs, o)
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 {
		if o.tool == "" {
			return nil, fmt.Errorf("unexpected argument: %s", fs.Arg(0))
		}
		o.toolArgs = fs.Args()
	}
	return o, nil
}

func printHelp(w io.Writer) {
	fmt.Fprintln(w, "Discord automation library CLI.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Usage: camodisc [flags]")
	fmt.Fprintln(w)
	fs := flag.NewFlagSet("camodisc", flag.ContinueOnError)
	fs.SetOutput(w)
	defineFlags(fs, defaultOptions())
	fs.PrintDefaults()
}

// cliFail is a validation message printed as-is to stderr with exit 1.
type cliFail struct{ msg string }

func (e *cliFail) Error() string { return e.msg }

func failf(format string, args ...any) error {
	return &cliFail{msg: fmt.Sprintf(format, args...)}
}

// silentExit returns an exit code without printing anything else.
type silentExit struct{ code int }

func (e *silentExit) Error() string { return "" }

// interruptError signals an interrupt (exit 130).
type interruptError struct{}

func (e *interruptError) Error() string { return "interrupted" }

type app struct {
	opts   *options
	out    io.Writer
	errOut io.Writer
	in     io.Reader
	ctx    context.Context
	daemon *daemonClient
}

func run(ctx context.Context, cliArgs []string, stdout, stderr io.Writer, stdin io.Reader) int {
	opts, err := parseArgs(cliArgs)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printHelp(stdout)
			return 0
		}
		fmt.Fprintln(stderr, err)
		return 1
	}
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	a := &app{opts: opts, out: stdout, errOut: stderr, in: stdin, ctx: ctx}
	if !opts.noDaemon && !opts.doctor && !opts.doctorLive {
		a.daemon = newDaemonClient(opts.state)
	}
	if opts.domMode && a.daemon != nil {
		fmt.Fprintln(stderr, "dom-mode applies to the daemon process; restart camodiscd with --dom-mode (CLI will use daemon settings)")
	}
	err = a.dispatch()
	if opts.trace && a.daemon != nil {
		if terr := a.printDaemonTelemetry(ctx); terr != nil {
			fmt.Fprintf(stderr, "[cli] telemetry: %v\n", terr)
		}
	}
	if err == nil {
		return 0
	}
	var se *silentExit
	if errors.As(err, &se) {
		return se.code
	}
	var ie *interruptError
	if errors.As(err, &ie) {
		fmt.Fprintln(a.errOut, "\n[cli] interrupted.")
		return 130
	}
	var cf *cliFail
	if errors.As(err, &cf) {
		fmt.Fprintln(a.errOut, cf.msg)
		return 1
	}
	var de *daemonAPIError
	if errors.As(err, &de) {
		fmt.Fprintln(a.errOut, de.Msg)
		return 1
	}
	fmt.Fprintf(a.errOut, "[cli] failed: %v\n", err)
	return 1
}

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr, os.Stdin))
}

func (a *app) serve() error {
	state, err := browser.StartBrowserServer(browser.ServerOptions{
		Headless: a.opts.headless,
		Humanize: a.opts.humanize,
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Persistent browser running at %s\n", state.Endpoint)
	fmt.Fprintf(a.out, "(pid %d; stop it with --stop-server)\n", state.PID)
	return nil
}

func (a *app) serverInfo() error {
	state := browser.BrowserServerState()
	if state == nil {
		fmt.Fprintf(a.out, "No persistent browser. Start one with --serve (state file: %s).\n", constants.DefaultBrowserState)
		return nil
	}
	alive := browser.BrowserServerAlive(browser.AliveOptions{State: state})
	fmt.Fprintf(a.out, "Endpoint : %s\n", state.Endpoint)
	fmt.Fprintf(a.out, "Pid      : %d\n", state.PID)
	fmt.Fprintf(a.out, "Started  : %s\n", state.Started)
	fmt.Fprintf(a.out, "Headless : %s\n", boolString(state.Headless))
	fmt.Fprintf(a.out, "Humanize : %s\n", boolString(state.Humanize))
	fmt.Fprintf(a.out, "Running  : %s\n", boolString(alive))
	return nil
}

func showSessionInfo(w io.Writer, path string) {
	info := browser.DescribeSession(path)
	exists, _ := info["exists"].(bool)
	if !exists {
		fmt.Fprintf(w, "No usable session at %s\n", path)
		return
	}
	fmt.Fprintf(w, "Session file : %v\n", info["path"])
	fmt.Fprintf(w, "Size         : %v bytes\n", info["size_bytes"])
	fmt.Fprintf(w, "Cookies      : %v\n", info["cookies"])
	fmt.Fprintf(w, "Origins      : %s\n", listRepr(info["origins"]))
	fmt.Fprintf(w, "localStorage : %s\n", listRepr(info["local_storage_keys"]))
	hasToken, _ := info["has_token"].(bool)
	fmt.Fprintf(w, "Has token    : %s\n", boolString(hasToken))
}

func (a *app) login() error {
	return a.runLogin(a.ctx)
}

func (a *app) waitEnter() {
	fmt.Fprint(a.out, "\nPress Enter to close the browser...")
	reader := bufio.NewReader(a.in)
	_, _ = reader.ReadString('\n')
}

// --- Output helpers --------------------------------------------------------

// boolString formats a bool as True or False.
func boolString(v bool) string {
	if v {
		return "True"
	}
	return "False"
}

// reprString formats s as a quoted literal: it prefers single quotes, switches
// to double quotes when s contains a single quote but no double quote, and
// escapes backslashes and whitespace control characters.
func reprString(s string) string {
	quote := byte('\'')
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		quote = '"'
	}
	var b strings.Builder
	b.WriteByte(quote)
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r == rune(quote) {
				b.WriteByte('\\')
			}
			b.WriteRune(r)
		}
	}
	b.WriteByte(quote)
	return b.String()
}

// objRepr formats a JSON-like value as a literal: None for nil, True/False for
// bools, a quoted literal for strings, and fmt.Sprint otherwise.
func objRepr(v any) string {
	switch t := v.(type) {
	case nil:
		return "None"
	case string:
		return reprString(t)
	case bool:
		return boolString(t)
	default:
		return fmt.Sprint(t)
	}
}

// listRepr formats a list value as "[a, b]" with its items rendered by
// objRepr/reprString; nil renders as None and other values via fmt.Sprint.
func listRepr(v any) string {
	switch t := v.(type) {
	case []any:
		parts := make([]string, 0, len(t))
		for _, item := range t {
			parts = append(parts, objRepr(item))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case []string:
		parts := make([]string, 0, len(t))
		for _, item := range t {
			parts = append(parts, reprString(item))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case nil:
		return "None"
	default:
		return fmt.Sprint(t)
	}
}

// floatString formats a float with a trailing ".0" when the %g form has no
// decimal point or exponent.
func floatString(v float64) string {
	s := fmt.Sprintf("%g", v)
	if !strings.ContainsAny(s, ".eE") {
		s += ".0"
	}
	return s
}

func truncRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func splitIDList(items []string) []string {
	var ids []string
	for _, item := range items {
		for _, part := range strings.Split(item, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				ids = append(ids, trimmed)
			}
		}
	}
	return ids
}

func splitArgs(s string) []string {
	if strings.TrimSpace(s) == "" {
		return []string{}
	}
	return strings.Fields(s)
}

func sliceTimestamp(ts string) string {
	if len(ts) <= 11 {
		return ""
	}
	end := 19
	if len(ts) < end {
		end = len(ts)
	}
	return ts[11:end]
}
