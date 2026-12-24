// Package auth handles the credentials file and Discord's login form.
package auth

import (
	"bufio"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/constants"
)

// Creds holds the credentials loaded from creds.txt.
type Creds struct {
	Site     string
	Email    string
	Password string
}

// LoadCreds loads credentials from a simple `key=value` file.
//
// Expected format:
//
//	site=https://discord.com/login
//	email=acc@example.com
//	password=hunter2
//
// Blank lines and `#` comments are ignored.
func LoadCreds(path string) (Creds, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Creds{}, fmt.Errorf("read creds %s: %w", path, err)
	}
	// Drop invalid UTF-8 bytes instead of failing; the credentials file may
	// have been written with a non-UTF-8 encoding.
	text := strings.ToValidUTF8(string(raw), "")
	data := make(map[string]string)
	for _, line := range splitLines(text) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
			continue
		}
		key, value, _ := strings.Cut(line, "=")
		data[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}
	return Creds{
		Site:     data["site"],
		Email:    data["email"],
		Password: data["password"],
	}, nil
}

// splitLines splits text on \r\n, \r, \n, \v, \f, \x1c-\x1f, \u0085, \u2028 and
// \u2029. Empty lines are dropped, which is fine because callers ignore them.
func splitLines(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool {
		switch r {
		case '\n', '\r', '\v', '\f', '\x1c', '\x1d', '\x1e', '\u0085', '\u2028', '\u2029':
			return true
		}
		return false
	})
}

// GotoLoginPage opens the login page and waits until the email field exists.
func GotoLoginPage(page playwright.Page, site string, timeoutS int) error {
	ms := float64(timeoutS) * 1000
	if _, err := page.Goto(site, playwright.PageGotoOptions{
		WaitUntil: playwright.WaitUntilStateDomcontentloaded,
		Timeout:   &ms,
	}); err != nil {
		return fmt.Errorf("goto login page %s: %w", site, err)
	}
	if _, err := page.WaitForSelector(constants.EmailSelector, playwright.PageWaitForSelectorOptions{
		Timeout: &ms,
	}); err != nil {
		return fmt.Errorf("wait for email field: %w", err)
	}
	return nil
}

// FillLogin fills the email and password fields.
func FillLogin(page playwright.Page, email, password string, timeoutS int) error {
	ms := float64(timeoutS) * 1000

	emailInput := page.Locator(constants.EmailSelector).First()
	if err := emailInput.WaitFor(playwright.LocatorWaitForOptions{
		State:   playwright.WaitForSelectorStateVisible,
		Timeout: &ms,
	}); err != nil {
		return fmt.Errorf("wait for email input: %w", err)
	}
	if err := emailInput.Fill(email); err != nil {
		return fmt.Errorf("fill email: %w", err)
	}

	passwordInput := page.Locator(constants.PasswordSelector).First()
	if err := passwordInput.WaitFor(playwright.LocatorWaitForOptions{
		State:   playwright.WaitForSelectorStateVisible,
		Timeout: &ms,
	}); err != nil {
		return fmt.Errorf("wait for password input: %w", err)
	}
	if err := passwordInput.Fill(password); err != nil {
		return fmt.Errorf("fill password: %w", err)
	}
	return nil
}

// SubmitLogin submits the login form.
//
// Clicks the submit button, then waits for the page to navigate away from the
// login URL. If it does not, falls back to pressing Enter in the password
// field (Discord's form is JS-bound, so the click alone sometimes no-ops).
//
// Returns True if the page navigated away, False otherwise.
func SubmitLogin(page playwright.Page, dryRun bool, timeoutS int) (bool, error) {
	ms := float64(timeoutS) * 1000

	submitBtn := page.Locator(constants.SubmitSelector).First()
	if err := submitBtn.WaitFor(playwright.LocatorWaitForOptions{
		State:   playwright.WaitForSelectorStateVisible,
		Timeout: &ms,
	}); err != nil {
		return false, fmt.Errorf("wait for submit button: %w", err)
	}

	if dryRun {
		emailValue, err := page.Locator(constants.EmailSelector).First().InputValue()
		if err != nil {
			return false, fmt.Errorf("read email value: %w", err)
		}
		passwordValue, err := page.Locator(constants.PasswordSelector).First().InputValue()
		if err != nil {
			return false, fmt.Errorf("read password value: %w", err)
		}
		hasPassword := passwordValue != ""
		visible, err := submitBtn.IsVisible()
		if err != nil {
			return false, fmt.Errorf("check submit button visibility: %w", err)
		}
		fmt.Println("[discordlib] dry run -- form was filled but NOT submitted")
		emailDisplay := emailValue
		if emailDisplay == "" {
			emailDisplay = "<empty>"
		}
		fmt.Printf("[discordlib]   email          : %s\n", emailDisplay)
		fmt.Printf("[discordlib]   password filled: %s\n", boolString(hasPassword))
		fmt.Printf("[discordlib]   submit visible : %s\n", boolString(visible))
		return false, nil
	}

	before := page.URL()
	if err := submitBtn.Click(); err != nil {
		return false, fmt.Errorf("click submit button: %w", err)
	}

	fiveSeconds := 5000.0
	if _, err := page.WaitForFunction("url => location.href !== url", before, playwright.PageWaitForFunctionOptions{
		Timeout: &fiveSeconds,
	}); err == nil {
		return true, nil
	}

	// Click did not navigate -- try Enter, which reliably submits this form
	// when the button's JS handler misbehaves under automation.
	passwordInput := page.Locator(constants.PasswordSelector).First()
	count, err := passwordInput.Count()
	if err != nil {
		return false, fmt.Errorf("count password inputs: %w", err)
	}
	if count > 0 {
		if err := passwordInput.Press("Enter"); err != nil {
			return false, fmt.Errorf("press Enter in password input: %w", err)
		}
		fifteenSeconds := 15000.0
		if _, err := page.WaitForFunction("url => location.href !== url", before, playwright.PageWaitForFunctionOptions{
			Timeout: &fifteenSeconds,
		}); err == nil {
			return true, nil
		}
		return false, nil
	}
	return false, nil
}

// WaitForUser blocks until the user is done, leaving the browser open.
func WaitForUser(msg string) {
	fmt.Fprintf(os.Stderr, "\n%s\n", msg)

	errCh := make(chan error, 1)
	go func() {
		_, err := bufio.NewReader(os.Stdin).ReadString('\n')
		errCh <- err
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	defer signal.Stop(sigCh)

	select {
	case err := <-errCh:
		if err != nil {
			fmt.Fprintln(os.Stderr, "\n[discordlib] resuming.")
		}
	case <-sigCh:
		fmt.Fprintln(os.Stderr, "\n[discordlib] resuming.")
	}
}

func boolString(v bool) string {
	if v {
		return "True"
	}
	return "False"
}
