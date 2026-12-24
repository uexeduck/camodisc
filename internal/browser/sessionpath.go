package browser

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/uexeduck/camodisc/internal/constants"
)

// ErrLoginRequired marks failures that need an interactive login (or a valid
// saved session) before the API can be used.
var ErrLoginRequired = errors.New("login required")

// IsLoginRequired reports whether err is or wraps ErrLoginRequired.
func IsLoginRequired(err error) bool {
	return errors.Is(err, ErrLoginRequired)
}

// DefaultSessionPath resolves where the saved Playwright storage state lives:
//
//  1. CAMODISC_SESSION_PATH when set;
//  2. ./session.json when that file already exists in the current directory
//     (compatibility with the original repo-local flow);
//  3. $XDG_DATA_HOME/camodisc/session.json, or
//     $HOME/.local/share/camodisc/session.json when XDG_DATA_HOME is unset.
//
// When no home directory is known it falls back to ./session.json.
func DefaultSessionPath() string {
	if env := filepath.Clean(os.Getenv("CAMODISC_SESSION_PATH")); os.Getenv("CAMODISC_SESSION_PATH") != "" && env != "." {
		return env
	}
	if info, err := os.Stat(constants.DefaultSession); err == nil && !info.IsDir() {
		return constants.DefaultSession
	}
	dataHome := xdgDataHome()
	if dataHome == "" {
		return constants.DefaultSession
	}
	return filepath.Join(dataHome, "camodisc", "session.json")
}

// DefaultCredsPath resolves the key=value credentials file used for a fresh
// login:
//
//  1. CAMODISC_CREDS_PATH when set;
//  2. ./creds.txt when that file already exists in the current directory;
//  3. $XDG_DATA_HOME/camodisc/creds.txt, or
//     $HOME/.local/share/camodisc/creds.txt when XDG_DATA_HOME is unset.
//
// When no home directory is known it falls back to ./creds.txt.
func DefaultCredsPath() string {
	if env := filepath.Clean(os.Getenv("CAMODISC_CREDS_PATH")); os.Getenv("CAMODISC_CREDS_PATH") != "" && env != "." {
		return env
	}
	if info, err := os.Stat("creds.txt"); err == nil && !info.IsDir() {
		return "creds.txt"
	}
	dataHome := xdgDataHome()
	if dataHome == "" {
		return "creds.txt"
	}
	return filepath.Join(dataHome, "camodisc", "creds.txt")
}

// xdgDataHome returns $XDG_DATA_HOME or ~/.local/share, or "" if no home
// directory can be determined.
func xdgDataHome() string {
	if dataHome := os.Getenv("XDG_DATA_HOME"); dataHome != "" {
		return dataHome
	}
	home := os.Getenv("HOME")
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = h
		}
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".local", "share")
}

// EnsureSessionDir creates the parent directory of path with 0700 permissions.
func EnsureSessionDir(path string) error {
	if path == "" {
		return errors.New("empty session path")
	}
	dir := filepath.Dir(path)
	if dir == "" || dir == "." {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return nil
}
