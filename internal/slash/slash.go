// Package slash runs slash commands the way the client does.
//
// A user account cannot register commands or receive interactions -- those need
// a bot application. It can invoke a command an app in the channel exposes, and
// it can do that through the browser: type `/name` into the composer, pick the
// entry Discord offers, and send. No gateway, no hand-built `POST /interactions`
// payload -- the same three steps the client takes.
//
// The composer is also the only dependable signal that a command is armed.
// Picking a row replaces the plain text with an `applicationCommand` node
// holding the command's own name, so ComposerCommand reads back exactly what is
// about to be sent, and Enter is never pressed on a half-typed query -- which
// would post `/coin` as ordinary text.
//
// Everything here is keyboard- and JS-driven, with no Playwright clicks on the
// composer itself. That is a speed decision as much as a robustness one:
// Playwright waits for an element to stop moving and to actually receive the
// pointer before clicking, and the command listbox sitting over the composer
// makes that wait last as long as its timeout. Typing into a focused editor has
// no such wait.
//
// Two things to know:
//
//   - The command list comes from the channel's own autocomplete, so this only
//     sees what the account can already use there. A name Discord does not
//     offer is refused where it is typed, with the close matches in the error.
//   - An app can answer ephemerally. Those replies exist only for the invoker
//     and never appear in the channel, so they are read back from the rendered
//     list instead, and come through as match="ephemeral". Silence is not the
//     only shape a refusal takes: an app on cooldown says so in an ephemeral.
//
// Composer focus/clear/read operations are delegated to internal/composer;
// the slash-specific pieces (reading the applicationCommand node, listbox
// picking, the send flow, and ephemeral readback) live here.
package slash

import (
	"errors"
	"fmt"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/reading"
	"github.com/uexeduck/camodisc/internal/utils"
	"os"
	"strings"

	"github.com/mxschmitt/playwright-go"
)

// CommandRow is one entry in the slash-command autocomplete listbox.
type CommandRow struct {
	Command     string `json:"command"`
	Description string `json:"description"`
	App         string `json:"app"`
	Icon        string `json:"icon"`
	ID          string `json:"id"`
	ListID      string `json:"list_id"`
	Selected    bool   `json:"selected"`
}

// Interaction is Discord's interaction block on a message: the command name
// and the invoking interaction's id.
type Interaction struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

// Reply is the message returned by SendSlash. It is the shared message contract
// plus the fields a slash answer adds: Match, and for interaction replies the
// interaction block; for ephemeral replies Ephemeral and Text (the whole
// rendered line, footer included).
type Reply struct {
	discord.Message
	Match       string       `json:"match"`
	Interaction *Interaction `json:"interaction,omitempty"`
	Ephemeral   bool         `json:"ephemeral,omitempty"`
	Text        string       `json:"text,omitempty"`
}

// SlashCommandsOptions configures SlashCommands.
type SlashCommandsOptions struct {
	// TimeoutS is how long to wait for the listbox to settle (default 6).
	TimeoutS float64
}

// SendSlashOptions configures SendSlash.
type SendSlashOptions struct {
	// App names the application ("Carl-bot") as a preference when two apps
	// offer the same command path; empty means the first matching row wins.
	App string
	// TimeoutS bounds navigation and awaiting the answer (default 60).
	TimeoutS int
	// Confirm waits for the app's reply; nil defaults to true.
	Confirm *bool
}

// SendSlash invokes an app command in the channel at url.
//
//	SendSlash(page, url, "about", nil, SendSlashOptions{})
//	SendSlash(page, url, "about", []string{"credits"}, SendSlashOptions{})
//	SendSlash(page, url, "coin", nil, SendSlashOptions{App: "examplebot"})
//
// Subcommands and options are found the way a person finds them: the whole
// invocation is typed, and the longest prefix Discord offers as a row is the
// one that gets picked. Whatever is left over is then typed as free text, which
// is what a plain string option wants.
//
// With confirm, the app's reply is awaited and returned as a Reply whose Match
// says how it was identified: an interaction-tagged message is the answer,
// match="bot" means it was taken as one on the grace timeout, and
// match="ephemeral" means the app replied privately -- a cooldown refusal reads
// that way, with the app's wording in Content and its whole line in Text.
//
// App names the application ("Carl-bot"), which matters when two apps offer the
// same command path; without it the first matching row wins.
//
// Returns nil with a nil error when the invocation could not be armed or typed
// (nothing was sent), and also when confirm is false or nothing answered. It
// returns an error when command is empty, when Discord does not offer it (with
// the close matches), or when the command list could not be read at all.
func SendSlash(page playwright.Page, url, command string, args []string, opts SendSlashOptions) (*Reply, error) {
	name := strings.TrimLeft(utils.Norm(command), "/")
	if name == "" {
		return nil, errors.New("command must be a command name, e.g. 'about' or '/about'")
	}

	tokens := []string{name}
	for _, arg := range args {
		if trimmed := strings.TrimSpace(arg); trimmed != "" {
			tokens = append(tokens, trimmed)
		}
	}

	channelID := ""
	if ref, ok := utils.ParseChannelURL(url); ok {
		channelID = ref.ChannelID
	}

	timeoutS := opts.TimeoutS
	if timeoutS <= 0 {
		timeoutS = 60
	}
	confirm := true
	if opts.Confirm != nil {
		confirm = *opts.Confirm
	}

	since := int64(0)
	if confirm && channelID != "" {
		since = newestID(page, channelID)
	}
	// Whatever is already on screen is not this command's answer.
	seenNotes := map[string]struct{}{}
	if confirm {
		notes, _ := reading.EphemeralMessages(page)
		for _, note := range notes {
			if note.ID != "" {
				seenNotes[note.ID] = struct{}{}
			}
		}
	}

	if err := reading.GotoChannel(page, url, reading.GotoChannelOptions{TimeoutS: timeoutS}); err != nil {
		return nil, err
	}

	var armed *CommandRow
	var leftover []string
	// Longest invocation first: '/about credits' is a command of its own, and
	// trying the short form first would pick the wrong one.
	for take := len(tokens); take >= 1; take-- {
		row := pickCommand(page, strings.Join(tokens[:take], " "), opts.App, 8.0, 250)
		if row != nil {
			armed = row
			leftover = tokens[take:]
			break
		}
	}

	if armed == nil {
		firstWord := name
		if fields := strings.Fields(name); len(fields) > 0 {
			firstWord = fields[0]
		}
		available := SlashCommands(page, "/"+firstWord, SlashCommandsOptions{TimeoutS: 6.0})
		limit := len(available)
		if limit > 6 {
			limit = 6
		}
		lines := make([]string, 0, limit)
		for _, row := range available[:limit] {
			lines = append(lines, fmt.Sprintf("%s [%s]", row.Command, row.App))
		}
		closeMatches := strings.Join(lines, ", ")
		resetComposer(page)
		if len(available) == 0 {
			// No list at all is not the same as a list without the command:
			// the query could not be placed, so say that rather than claim
			// Discord refused a name nothing was asked about.
			return nil, fmt.Errorf(
				"could not read the command list for %s (the query could not be typed into the composer, or the page is not on a channel)",
				reprString("/"+name),
			)
		}
		message := fmt.Sprintf("Discord does not offer %s in this channel", reprString("/"+strings.Join(tokens, " ")))
		if closeMatches != "" {
			message += ". Close matches: " + closeMatches
		}
		return nil, errors.New(message)
	}

	for _, extra := range leftover {
		if !appendText(page, extra) {
			fmt.Fprintf(
				os.Stderr,
				"[discordlib] could not type %s after %s; not sending\n",
				reprString(extra), reprString(armed.Command),
			)
			resetComposer(page)
			return nil, nil
		}
	}

	// The composer is the last word on whether anything is armed: pressing
	// Enter without a command node would post "/coin" as ordinary text, which
	// is worse than not sending.
	if ComposerCommand(page) == nil {
		fmt.Fprintf(
			os.Stderr,
			"[discordlib] %s was picked but the composer never armed it; not sending\n",
			reprString(armed.Command),
		)
		resetComposer(page)
		return nil, nil
	}

	// Sent from the keyboard, not by pressing the element: locator.press waits
	// for the same actionability a click does, so on a composer that sits below
	// the fold it times out instead of sending. The composer is focused, so the
	// keystroke goes to it.
	if err := page.Keyboard().Press("Enter"); err != nil {
		return nil, err
	}
	if !confirm || channelID == "" {
		return nil, nil
	}

	answered := confirmInvocation(page, channelID, name, confirmInvocationOptions{
		sinceID:    since,
		timeoutS:   float64(timeoutS),
		pollMs:     1500,
		botGraceMs: 4000,
		seenNotes:  seenNotes,
	})
	if answered == nil {
		fmt.Fprintf(
			os.Stderr,
			"[discordlib] /%s was sent but nothing answered it within %ds (no channel reply, and no ephemeral notice either)\n",
			name, timeoutS,
		)
	}
	return answered, nil
}

// InvokeSlash is SendSlash for a whole invocation in one string or list.
//
//	InvokeSlash(page, url, "/about credits", SendSlashOptions{})
//	InvokeSlash(page, url, []string{"reminder", "remindme", "5m", "call mum"}, SendSlashOptions{})
func InvokeSlash(page playwright.Page, url string, invocation any, opts SendSlashOptions) (*Reply, error) {
	var parts []string
	switch inv := invocation.(type) {
	case string:
		parts = strings.Fields(inv)
	case []string:
		parts = append([]string(nil), inv...)
	case []any:
		parts = make([]string, 0, len(inv))
		for _, item := range inv {
			parts = append(parts, fmt.Sprint(item))
		}
	default:
		return nil, errors.New("invocation must be a string or list of strings")
	}
	if len(parts) == 0 {
		return nil, errors.New("empty invocation")
	}
	return SendSlash(page, url, parts[0], parts[1:], opts)
}
