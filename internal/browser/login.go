package browser

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/auth"
)

const (
	refreshSiteURL  = "https://discord.com/channels/@me"
	qrLoginURL      = "https://discord.com/login"
	defaultQRWait   = 5 * time.Minute
	qrPollInterval  = time.Second
	qrAuthProbeWait = 5.0
)

// ProbeAuthenticated is the lightweight daemon health probe: it reads the
// page's stored token and validates it with the existing whoami helper.
func ProbeAuthenticated(page playwright.Page) bool {
	return whoami(page)
}

// RefreshSessionToken reloads https://discord.com/channels/@me, waits up to
// 30 seconds for Discord to rotate the localStorage token, then validates the
// new token with whoami. It is used before declaring a pingable session dead.
func RefreshSessionToken(page playwright.Page) error {
	if page == nil {
		return fmt.Errorf("refresh session token: nil page: %w", ErrLoginRequired)
	}
	gotoOpts := playwright.PageGotoOptions{
		WaitUntil: playwright.WaitUntilStateDomcontentloaded,
		Timeout:   durationPtr(60000),
	}
	if _, err := page.Goto(refreshSiteURL, gotoOpts); err != nil {
		if _, err2 := page.Goto(refreshSiteURL, gotoOpts); err2 != nil {
			return fmt.Errorf("refresh session token: goto %s: %w", refreshSiteURL, err2)
		}
	}
	if token := WaitForToken(page, 30.0); token == "" {
		return fmt.Errorf("refresh session token: no token within 30s: %w", ErrLoginRequired)
	}
	if !waitUntilAuthenticated(page) {
		return fmt.Errorf("refresh session token: whoami rejected the token: %w", ErrLoginRequired)
	}
	return nil
}

// pollQRLogin polls check until it reports a non-empty token with ok=true,
// the timeout expires, or ctx is canceled.
func pollQRLogin(ctx context.Context, interval, timeout time.Duration, check func() (string, bool)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if interval <= 0 {
		interval = qrPollInterval
	}
	if timeout <= 0 {
		timeout = defaultQRWait
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if token, ok := check(); token != "" && ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("QR login timed out after %s: %w", timeout, ErrLoginRequired)
		case <-ticker.C:
		}
	}
}

func clickQRToggle(page playwright.Page) error {
	// Discord's login page toggles between QR and password via a button whose
	// text/aria-label includes "Log in with QR code". Wait for React to render
	// it, click once, and report a clear error if it never appears.
	const js = `() => {
		const els = Array.from(document.querySelectorAll('button, [role="button"], a'));
		for (const el of els) {
			const text = ((el.innerText || el.textContent || '') + ' ' +
				(el.getAttribute('aria-label') || '') + ' ' + (el.getAttribute('title') || '')).toLowerCase();
			if (text.includes('qr code') && (text.includes('log in') || text.includes('login') || text.includes('qr'))) {
				el.click();
				return true;
			}
		}
		return false;
	}`
	timeout := 15000.0
	if _, err := page.WaitForFunction(js, nil, playwright.PageWaitForFunctionOptions{Timeout: &timeout}); err != nil {
		return fmt.Errorf("login QR: 'Log in with QR code' toggle not found: %w", err)
	}
	return nil
}

// LoginQR opens Discord's login page, switches to QR login, and waits until
// Discord writes a token that whoami accepts. timeout <= 0 defaults to 5
// minutes; ctx cancellation returns ctx.Err(). The poll loop is factored into
// pollQRLogin for unit tests.
func LoginQR(ctx context.Context, page playwright.Page, timeout time.Duration) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if page == nil {
		return errors.New("login QR: nil page")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if timeout <= 0 {
		timeout = defaultQRWait
	}
	if _, err := page.Goto(qrLoginURL, playwright.PageGotoOptions{
		WaitUntil: playwright.WaitUntilStateDomcontentloaded,
		Timeout:   durationPtr(60000),
	}); err != nil {
		return fmt.Errorf("login QR: goto %s: %w", qrLoginURL, err)
	}
	if err := clickQRToggle(page); err != nil {
		return err
	}
	check := func() (string, bool) {
		token := LocalToken(page)
		if token == "" {
			return "", false
		}
		return token, waitUntilAuthenticated(page, qrAuthProbeWait)
	}
	return pollQRLogin(ctx, qrPollInterval, timeout, check)
}

// LoginCredsEnv resolves credentials for the password login form. The
// environment wins when CAMODISC_EMAIL and CAMODISC_PASSWORD are both set
// (CAMODISC_LOGIN_SITE optionally overrides the site); otherwise credsPath is
// parsed with auth.LoadCreds. A partial env pair is an error rather than a
// silent mix with the file.
func LoginCredsEnv(credsPath string) (auth.Creds, string, error) {
	email := strings.TrimSpace(os.Getenv("CAMODISC_EMAIL"))
	password := os.Getenv("CAMODISC_PASSWORD")
	site := strings.TrimSpace(os.Getenv("CAMODISC_LOGIN_SITE"))
	if email != "" || password != "" {
		if email == "" || password == "" {
			return auth.Creds{}, "environment", errors.New("CAMODISC_EMAIL and CAMODISC_PASSWORD must both be set")
		}
		return auth.Creds{Email: email, Password: password, Site: site}, "environment", nil
	}
	creds, err := auth.LoadCreds(credsPath)
	if err != nil {
		return creds, "", err
	}
	if site != "" {
		creds.Site = site
	}
	return creds, credsPath, nil
}
