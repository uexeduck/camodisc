package main

import (
	"context"
	"fmt"
	"github.com/uexeduck/camodisc/internal/browser"
	"github.com/uexeduck/camodisc/internal/discord"
	"strings"
)

func isURLish(s string) bool {
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		return true
	}
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
func targetURL(o *options) string {
	exp := ""
	if isURLish(o.export) {
		exp = o.export
	}
	return firstNonEmpty(o.read, o.send, o.watch, o.purge, o.channel, exp, o.url)
}
func actionURL(o *options) string {
	return firstNonEmpty(o.url, o.read, o.send, o.watch, o.purge, o.channel)
}
func limitPtr(o *options) *int {
	if o.limit < 0 {
		return nil
	}
	v := o.limit
	return &v
}

// directDoc opens a one-shot browser session using the saved session, then
// closes it when fn returns.
func (a *app) directDoc(fn func(session *browser.Session) error) error {
	o := a.opts
	if !browser.SessionExists(o.session) {
		return failf("No session at %s. Run --login first.", o.session)
	}
	col := traceCollector(o)
	loginOpts := browser.LoginOptions{
		CredsPath:      o.creds,
		Headless:       o.headless,
		Humanize:       o.humanize,
		NoWait:         true,
		SessionPath:    o.session,
		NoReuseSession: false,
		NoSave:         true,
		NoServer:       o.noServer,
		AttachGoto:     targetURL(o),
	}
	if col != nil {
		loginOpts.Launch.Telemetry = col
	}
	session, err := browser.LoginFromCreds(loginOpts)
	if err != nil {
		return err
	}
	defer session.Close()
	if !session.LoggedIn {
		return failf("Session is not valid; run --login again.")
	}
	if col != nil {
		end := col.BeginPhase(tracePhaseName(o))
		defer func() {
			end()
			printTelemetry(a.errOut, col.Summary())
		}()
	}
	return fn(session)
}

// --- whoami ----------------------------------------------------------------

func (a *app) runWhoami(ctx context.Context) error {
	if a.daemon != nil {
		user, err := a.daemon.Whoami(ctx)
		if err != nil {
			return err
		}
		if user.ID == "" && user.Username == "" {
			return failf("Could not read the account from Discord.")
		}
		a.printWhoami(user.Username, user.DisplayName, user.ID, user.Bot)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		client := &discord.Client{Token: browser.LocalToken(s.Page)}
		me, ok := client.WhoAmI(ctx)
		if !ok {
			return failf("Could not read the account from Discord.")
		}
		a.printWhoami(me.Username, me.DisplayName, me.ID, me.Bot)
		return nil
	})
}
func (a *app) printWhoami(username, display, id string, bot bool) {
	fmt.Fprintf(a.out, "username : %s\n", username)
	fmt.Fprintf(a.out, "display  : %s\n", display)
	fmt.Fprintf(a.out, "id       : %s\n", id)
	fmt.Fprintf(a.out, "bot      : %s\n", boolString(bot))
}
