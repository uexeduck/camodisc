// Package constants holds selectors and default paths.
//
// Prefer attribute and prefix hooks over Discord's hashed class names, which
// change between builds.
package constants

const (
	DefaultSite    = "https://discord.com/login"
	DefaultSession = "session.json"

	// DefaultHeadless controls whether to hide the browser window. Off by
	// default: a visible window is what you want while watching a run work,
	// and it is the only way to answer a captcha or 2FA prompt. Pass
	// headless=true (CLI: --headless) for an unattended run.
	DefaultHeadless = false

	// DefaultBrowserState is the endpoint of a persistent browser started
	// with start_browser_server(), so later runs can attach instead of paying
	// the browser launch again.
	DefaultBrowserState = "browser.json"

	BrowserServerLog = "browser-server.log"
)

// Selectors for the Discord login form (see htmlfiles/loginscreen.htm).
const (
	EmailSelector    = `input[name="email"]`
	PasswordSelector = `input[name="password"]`
	SubmitSelector   = `button[type="submit"]`
)

// Selectors for the channel view. Prefer attribute/prefix hooks over hashed
// class names, which change between Discord builds.
const (
	ComposerSelector        = `div[role="textbox"][data-slate-editor="true"]`
	MessageListSelector     = `ol[data-list-id="chat-messages"]`
	MessageItemSelector     = `li[id^="chat-messages-"]`
	MessageContentSelector  = `div[id^="message-content-"]`
	MessageUsernameSelector = `span[id^="message-username-"]`

	// CommandListboxSelector is the slash-command autocomplete. Discord raises
	// it under the composer while a query is typed; `channel-autocomplete` is
	// its own list id, which is what separates it from the mention and emoji
	// pickers that use the same shape.
	CommandListboxSelector = `[role="listbox"][data-list-id="channel-autocomplete"]`

	// CommandNodeSelector is a picked command: it is not text any more.
	// Discord replaces it with this node, whose own label holds the command
	// path. It is the proof that the composer is holding an invocation rather
	// than a message that starts with a slash.
	CommandNodeSelector = `[class*="applicationCommand"]`

	FileInputSelector = `input.file-input[type="file"]`
)

// Browser geometry.
//
// The browser window follows the *screen* Camoufox reports for the
// fingerprint, and an unpinned draw is often wider than the monitor (measured
// here: a 3072px screen on a 2580px display, so the window hung off the edge).
// The screen is pinned to a standard desktop size instead.
//
// Not every size is available -- BrowserForge refuses some outright ("no
// headers based on this input can be generated": 1366x768 and 1536x864 both
// fail, while 1920x1080, 1600x900 and 2560x1440 generate) -- so this is a
// size known to work.
//
// Override with DISCORDLIB_WINDOW=<width>x<height>, or DISCORDLIB_WINDOW=off to
// go back to letting Camoufox generate the geometry.
//
// Python's WINDOW_SIZE = (1920, 1080) is split into two consts rather than a
// struct: callers need width and height as plain numbers for viewport and
// window sizing, and a struct would be a var, not a const.
const (
	WindowWidth  = 1920
	WindowHeight = 1080
)
