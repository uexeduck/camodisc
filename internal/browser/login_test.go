package browser

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPollQRLogin(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		calls := 0
		err := pollQRLogin(context.Background(), time.Millisecond, time.Second, func() (string, bool) {
			calls++
			if calls < 3 {
				return "", false
			}
			return "token-1", true
		})
		if err != nil {
			t.Fatalf("pollQRLogin success returned %v", err)
		}
		if calls != 3 {
			t.Fatalf("check calls = %d, want 3", calls)
		}
	})

	t.Run("token without ok is not success", func(t *testing.T) {
		calls := 0
		err := pollQRLogin(context.Background(), time.Millisecond, 5*time.Millisecond, func() (string, bool) {
			calls++
			return "token-without-auth", false
		})
		if err == nil || !IsLoginRequired(err) || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("pollQRLogin = %v, want login-required timeout error", err)
		}
		if calls < 2 {
			t.Fatalf("check calls = %d, want repeated polls", calls)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		err := pollQRLogin(context.Background(), time.Millisecond, 5*time.Millisecond, func() (string, bool) {
			return "", false
		})
		if err == nil {
			t.Fatal("pollQRLogin timeout returned nil")
		}
		if !IsLoginRequired(err) {
			t.Fatalf("timeout error does not wrap ErrLoginRequired: %v", err)
		}
	})

	t.Run("ctx canceled before start", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := pollQRLogin(ctx, time.Millisecond, time.Second, func() (string, bool) {
			t.Fatal("check called on canceled context")
			return "", false
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("pollQRLogin canceled = %v, want context.Canceled", err)
		}
	})

	t.Run("ctx canceled mid-poll", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		calls := 0
		err := pollQRLogin(ctx, time.Millisecond, time.Second, func() (string, bool) {
			calls++
			if calls == 2 {
				cancel()
			}
			return "", false
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("pollQRLogin mid-cancel = %v, want context.Canceled", err)
		}
	})
}

func TestLoginCredsEnvResolution(t *testing.T) {
	dir := t.TempDir()
	credsPath := filepath.Join(dir, "creds.txt")
	fileCreds := "site=https://example.test/login\nemail=file@example.com\npassword=file-pass\n"
	if err := os.WriteFile(credsPath, []byte(fileCreds), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("env wins", func(t *testing.T) {
		t.Setenv("CAMODISC_EMAIL", "env@example.com")
		t.Setenv("CAMODISC_PASSWORD", "env-pass")
		t.Setenv("CAMODISC_LOGIN_SITE", "https://env.example/login")
		creds, source, err := LoginCredsEnv(credsPath)
		if err != nil {
			t.Fatalf("LoginCredsEnv: %v", err)
		}
		if source != "environment" || creds.Email != "env@example.com" || creds.Password != "env-pass" || creds.Site != "https://env.example/login" {
			t.Fatalf("creds=%+v source=%q", creds, source)
		}
	})

	t.Run("file fallback", func(t *testing.T) {
		t.Setenv("CAMODISC_EMAIL", "")
		t.Setenv("CAMODISC_PASSWORD", "")
		t.Setenv("CAMODISC_LOGIN_SITE", "")
		creds, source, err := LoginCredsEnv(credsPath)
		if err != nil {
			t.Fatalf("LoginCredsEnv: %v", err)
		}
		if source != credsPath || creds.Email != "file@example.com" || creds.Password != "file-pass" || creds.Site != "https://example.test/login" {
			t.Fatalf("creds=%+v source=%q", creds, source)
		}
	})

	t.Run("partial env errors", func(t *testing.T) {
		t.Setenv("CAMODISC_EMAIL", "only@example.com")
		t.Setenv("CAMODISC_PASSWORD", "")
		t.Setenv("CAMODISC_LOGIN_SITE", "")
		if _, _, err := LoginCredsEnv(credsPath); err == nil {
			t.Fatal("expected error for partial env credential pair")
		}
	})
}
