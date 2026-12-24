package messaging

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestValidateGroupDMRecipients(t *testing.T) {
	// Build stable unique snowflakes for the limit cases.
	many := make([]string, 0, 11)
	for i := 1; i <= 11; i++ {
		many = append(many, fmt.Sprintf("1253435020236951%02d", i))
	}
	ten := many[:10]

	t.Run("zero recipients", func(t *testing.T) {
		_, err := validateGroupDMRecipients(nil)
		if err == nil || !strings.Contains(err.Error(), "at least 2") {
			t.Fatalf("err = %v, want at least 2", err)
		}
	})

	t.Run("one recipient directs to SendDM", func(t *testing.T) {
		_, err := validateGroupDMRecipients([]string{"3333333333333333333"})
		if err == nil || !strings.Contains(err.Error(), "SendDM") {
			t.Fatalf("err = %v, want SendDM guidance", err)
		}
	})

	t.Run("eleven recipients", func(t *testing.T) {
		_, err := validateGroupDMRecipients(many)
		if err == nil || !strings.Contains(err.Error(), "at most 10") {
			t.Fatalf("err = %v, want at most 10", err)
		}
	})

	t.Run("ten recipients accepted", func(t *testing.T) {
		got, err := validateGroupDMRecipients(ten)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !reflect.DeepEqual(got, ten) {
			t.Fatalf("got %v, want %v", got, ten)
		}
	})

	t.Run("duplicates deduped in order", func(t *testing.T) {
		got, err := validateGroupDMRecipients([]string{
			" 3333333333333333333 ", "5555555555555555555", "3333333333333333333",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []string{"3333333333333333333", "5555555555555555555"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("duplicates reduce to one recipient", func(t *testing.T) {
		_, err := validateGroupDMRecipients([]string{"3333333333333333333", "3333333333333333333"})
		if err == nil || !strings.Contains(err.Error(), "SendDM") {
			t.Fatalf("err = %v, want SendDM guidance", err)
		}
	})

	t.Run("duplicate among eleven raw recipients dedupes to ten", func(t *testing.T) {
		eleven := append(append([]string{}, ten...), ten[0])
		got, err := validateGroupDMRecipients(eleven)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 10 {
			t.Fatalf("got %d unique, want 10", len(got))
		}
	})

	for _, tc := range []struct {
		name string
		id   string
	}{
		{"empty", ""},
		{"spaces", "   "},
		{"non numeric", "125343502023695165x"},
		{"negative", "-3333333333333333333"},
		{"at me", "@me"},
	} {
		t.Run("bad snowflake "+tc.name, func(t *testing.T) {
			_, err := validateGroupDMRecipients([]string{"3333333333333333333", tc.id})
			if err == nil || !strings.Contains(err.Error(), "recipientIDs[1]") {
				t.Fatalf("err = %v, want recipientIDs[1] named", err)
			}
		})
	}
}

func TestGroupDMSearchQueries(t *testing.T) {
	if got := groupDMSearchQueries(" alice ", ""); !reflect.DeepEqual(got, []string{"alice"}) {
		t.Errorf("username only = %v", got)
	}
	if got := groupDMSearchQueries("alice", "Molly"); !reflect.DeepEqual(got, []string{"alice", "Molly"}) {
		t.Errorf("username + global = %v", got)
	}
	if got := groupDMSearchQueries("alice", "Alice"); !reflect.DeepEqual(got, []string{"alice"}) {
		t.Errorf("case-insensitive duplicate = %v", got)
	}
	if got := groupDMSearchQueries("", "Molly"); !reflect.DeepEqual(got, []string{"Molly"}) {
		t.Errorf("global only = %v", got)
	}
	if got := groupDMSearchQueries("", ""); len(got) != 0 {
		t.Errorf("empty = %v, want none", got)
	}
}

func TestMatchGroupDMRow(t *testing.T) {
	t.Run("prefers data-list-item-id user id", func(t *testing.T) {
		rows := []groupDMRow{
			{ID: "NO_LIST___111", Text: "@bob"},
			{ID: "NO_LIST___222", Text: "Bob Display", X: 10, Y: 20},
		}
		got, ok := matchGroupDMRow(rows, "222", "bob", "")
		if !ok || got.ID != "NO_LIST___222" {
			t.Fatalf("got %+v ok=%v, want id 222", got, ok)
		}
	})

	t.Run("fallback matches @username case-insensitively", func(t *testing.T) {
		rows := []groupDMRow{{ID: "row-1", Text: "Alice @Alice_1", X: 5, Y: 6}}
		got, ok := matchGroupDMRow(rows, "999", "alice_1", "")
		if !ok || got.ID != "row-1" {
			t.Fatalf("got %+v ok=%v, want row-1", got, ok)
		}
	})

	t.Run("fallback matches global name", func(t *testing.T) {
		rows := []groupDMRow{{ID: "row-2", Text: "b.unnimimi Molly", X: 7, Y: 8}}
		got, ok := matchGroupDMRow(rows, "999", "b.unnimimi", "Molly")
		if !ok || got.ID != "row-2" {
			t.Fatalf("got %+v ok=%v, want row-2", got, ok)
		}
	})

	t.Run("username token is not matched inside a longer handle", func(t *testing.T) {
		rows := []groupDMRow{{ID: "row-3", Text: "xbobx"}}
		if _, ok := matchGroupDMRow(rows, "999", "bob", ""); ok {
			t.Fatal("matched substring handle, want no match")
		}
		rows = []groupDMRow{{ID: "row-4", Text: "bob_alt"}}
		if _, ok := matchGroupDMRow(rows, "999", "bob", ""); ok {
			t.Fatal("matched prefix handle, want no match")
		}
	})

	t.Run("no match", func(t *testing.T) {
		rows := []groupDMRow{{ID: "NO_LIST___111", Text: "@someone"}}
		if _, ok := matchGroupDMRow(rows, "222", "bob", "Bob"); ok {
			t.Fatal("unexpected match")
		}
		if _, ok := matchGroupDMRow(nil, "222", "bob", "Bob"); ok {
			t.Fatal("unexpected match on empty rows")
		}
	})
}
