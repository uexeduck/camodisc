package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/uexeduck/camodisc/internal/browser"
	"github.com/uexeduck/camodisc/internal/constants"
	"github.com/uexeduck/camodisc/internal/discord"
)

func normalizeLoginMode(mode string) (string, error) {
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "" {
		m = "existing"
	}
	switch m {
	case "existing", "qr", "creds", "manual":
		return m, nil
	}
	return "", fmt.Errorf("invalid -login-mode %q: want existing, qr, creds or manual", mode)
}

func progressPrinter(w io.Writer) func(float64) {
	lastBucket := -1
	return func(frac float64) {
		if frac < 0 {
			frac = 0
		}
		if frac > 1 {
			frac = 1
		}
		pct := int(frac * 100)
		bucket := pct / 10
		if bucket != lastBucket {
			lastBucket = bucket
			fmt.Fprintf(w, "  download %d%%\n", pct)
		}
	}
}

func sessionUsername(ctx context.Context, sess *browser.Session) (string, error) {
	if sess == nil || sess.Page == nil {
		return "", errors.New("no browser session")
	}
	token := browser.LocalToken(sess.Page)
	if token == "" {
		return "", errors.New("no Discord token found on the browser page")
	}
	client := &discord.Client{Token: token}
	user, ok := client.WhoAmI(ctx)
	if !ok || (user.ID == "" && user.Username == "") {
		return "", errors.New("could not verify the account with Discord whoami")
	}
	if user.Username != "" {
		return user.Username, nil
	}
	return user.ID, nil
}

// loginStep validates an existing session first when mode is "existing" and
// otherwise runs the requested interactive login. It returns whether the
// saved session was reused.
func (a *app) loginStep(ctx context.Context, mode, sessionPath, bin string) (*browser.Session, bool, error) {
	o := a.opts
	build := func() browser.LoginOptions {
		return browser.LoginOptions{
			CredsPath:        o.creds,
			Site:             o.site,
			Humanize:         o.humanize,
			SessionPath:      sessionPath,
			BrowserStatePath: constants.DefaultBrowserState,
			NoSave:           true,
			NoServer:         true,
			Launch:           browser.LaunchOptions{ExecutablePath: bin},
		}
	}
	if mode == "existing" {
		if browser.SessionExists(sessionPath) {
			opts := build()
			opts.Headless = true
			opts.NoWait = true
			sess, err := browser.LoginFromCreds(opts)
			if err == nil {
				return sess, true, nil
			}
			if !browser.IsLoginRequired(err) {
				return nil, false, err
			}
		}
		mode = "qr"
	}
	opts := build()
	opts.Interactive = true
	opts.NoWait = false
	opts.Headless = false
	switch mode {
	case "qr":
		opts.QRCode = true
	case "creds":
		opts.QRCode = false
	case "manual":
		opts.Manual = true
		opts.QRCode = false
	}
	sess, err := browser.LoginFromCreds(opts)
	if err != nil {
		return nil, false, err
	}
	return sess, false, nil
}

func (a *app) runSetup(ctx context.Context) error {
	o := a.opts
	mode, err := normalizeLoginMode(o.loginMode)
	if err != nil {
		return failf("%v", err)
	}
	sessionPath := o.session
	if sessionPath == "" {
		sessionPath = browser.DefaultSessionPath()
	}

	// [1/4] binary: find it, or download/install it when missing.
	bin, berr := browser.FindBrowserBinary()
	if berr != nil {
		if o.noDownload {
			return failf("[1/4] binary: not found (%v); rerun without -no-download to install", berr)
		}
		dest := browser.DefaultInstallDir()
		if dest == "" {
			return failf("[1/4] binary: not found (%v); set HOME/XDG_DATA_HOME or install manually", berr)
		}
		fmt.Fprintf(a.out, "[1/4] binary: not found; downloading Camoufox v159.0-beta.52 to %s\n", dest)
		if derr := browser.DownloadCamoufox(ctx, dest, progressPrinter(a.out)); derr != nil {
			return failf("[1/4] binary: download failed: %v", derr)
		}
		bin, berr = browser.FindBrowserBinary()
		if berr != nil {
			return failf("[1/4] binary: still not found after install: %v", berr)
		}
	}
	fmt.Fprintf(a.out, "[1/4] binary: %s\n", bin)
	fmt.Fprintf(a.out, "[2/4] session: %s\n", sessionPath)

	// [3/4] login: reuse a valid saved session or run the selected flow.
	sess, reused, err := a.loginStep(ctx, mode, sessionPath, bin)
	if err != nil {
		return failf("[3/4] login failed: %v", err)
	}
	defer sess.Close()
	if reused {
		name, nerr := sessionUsername(ctx, sess)
		if nerr != nil {
			return failf("[3/4] login: reused session but whoami failed: %v", nerr)
		}
		fmt.Fprintf(a.out, "[3/4] login: already logged in as %s (skipped)\n", name)
	} else {
		label := mode
		if label == "existing" {
			label = "qr"
		}
		fmt.Fprintf(a.out, "[3/4] login: %s login complete\n", label)
	}

	// [4/4] verify whoami and persist the session at 0600.
	username, err := sessionUsername(ctx, sess)
	if err != nil {
		return failf("[4/4] verify whoami: %v", err)
	}
	saved, err := browser.SaveSession(sess.Ctx, sessionPath)
	if err != nil {
		return failf("[4/4] save session: %v", err)
	}
	fmt.Fprintf(a.out, "[4/4] verify: whoami ok as %s; session saved %s (0600)\n", username, saved)
	fmt.Fprintf(a.out, "\nready\n  binary : %s\n  session: %s\n  account: %s\n\nnext:\n  camodiscd\n  camodisc --read https://discord.com/channels/<guild>/<channel> --limit 10\n", bin, saved, username)
	return nil
}

func (a *app) runLogin(ctx context.Context) error {
	o := a.opts
	mode, err := normalizeLoginMode(o.loginMode)
	if err != nil {
		return failf("%v", err)
	}
	sessionPath := o.session
	if sessionPath == "" {
		sessionPath = browser.DefaultSessionPath()
	}
	bin, err := browser.FindBrowserBinary()
	if err != nil {
		return failf("browser not found: %v (run camodisc -setup to install)", err)
	}
	sess, reused, err := a.loginStep(ctx, mode, sessionPath, bin)
	if err != nil {
		return err
	}
	defer sess.Close()
	username, err := sessionUsername(ctx, sess)
	if err != nil {
		return failf("login failed: %v", err)
	}
	saved, err := browser.SaveSession(sess.Ctx, sessionPath)
	if err != nil {
		return err
	}
	if reused {
		fmt.Fprintf(a.out, "already logged in as %s (session %s)\n", username, saved)
	} else {
		fmt.Fprintf(a.out, "logged in as %s (session %s)\n", username, saved)
	}
	if o.keepOpen {
		a.waitEnter()
	}
	return nil
}
