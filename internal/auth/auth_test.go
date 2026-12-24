package auth

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCreds(t *testing.T, content []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "creds.txt")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write creds: %v", err)
	}
	return path
}

func TestLoadCreds(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    Creds
	}{
		{
			name:    "basic fields",
			content: "site=https://discord.com/login\nemail=acc@example.com\npassword=hunter2\n",
			want:    Creds{Site: "https://discord.com/login", Email: "acc@example.com", Password: "hunter2"},
		},
		{
			name:    "comments, blanks and lines without equals are skipped",
			content: "# comment\n\n   \nnot a pair\n  # indented comment\nemail=acc@example.com\n",
			want:    Creds{Email: "acc@example.com"},
		},
		{
			name:    "first equals splits key and value",
			content: "password=a=b=c\n",
			want:    Creds{Password: "a=b=c"},
		},
		{
			name:    "keys and values are trimmed",
			content: "  site  =  https://discord.com/login  \n email\t=\tacc@example.com\n",
			want:    Creds{Site: "https://discord.com/login", Email: "acc@example.com"},
		},
		{
			name:    "later duplicate wins",
			content: "email=first@example.com\nemail=second@example.com\n",
			want:    Creds{Email: "second@example.com"},
		},
		{
			name:    "unknown keys ignored and missing keys empty",
			content: "other=value\nemail=only@example.com\n",
			want:    Creds{Email: "only@example.com"},
		},
		{
			name:    "crlf and unicode line separators",
			content: "site=https://discord.com/login\r\nemail=acc@example.com\u2028password=secret\n",
			want:    Creds{Site: "https://discord.com/login", Email: "acc@example.com", Password: "secret"},
		},
		{
			name:    "invalid UTF-8 bytes are dropped",
			content: "email=a\xffb@example.com\npassword=se\xfecret\n",
			want:    Creds{Email: "ab@example.com", Password: "secret"},
		},
		{
			name:    "empty file yields zero creds",
			content: "",
			want:    Creds{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeCreds(t, []byte(tt.content))
			got, err := LoadCreds(path)
			if err != nil {
				t.Fatalf("LoadCreds returned error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("LoadCreds = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestLoadCredsMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "does-not-exist.txt")
	_, err := LoadCreds(path)
	if err == nil {
		t.Fatal("expected error for missing file, got nil")
	}
	if !strings.Contains(err.Error(), "read creds") || !strings.Contains(err.Error(), path) {
		t.Fatalf("error %q should mention read creds and path %s", err, path)
	}
}

func TestSplitLines(t *testing.T) {
	got := splitLines("a\nb\rc\vd\fe\x1cf\x1dg\x1eh\u0085i\u2028j\u2029k")
	want := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k"}
	if len(got) != len(want) {
		t.Fatalf("splitLines returned %d parts %q, want %d", len(got), got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("splitLines[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}
