package messaging

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestDeleteBatchPartialFailures(t *testing.T) {
	ids := []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10"}
	var progress []bool
	result, err := deleteBatch(ids, 0, func(done, total int, id string, ok bool) {
		progress = append(progress, ok)
	}, func(id string) (bool, error) {
		if id == "5" || id == "8" {
			return false, fmt.Errorf("api failure for %s", id)
		}
		return true, nil
	})
	if err == nil {
		t.Fatal("expected a wrapped first failure error, got nil")
	}
	if got := err.Error(); got == "" || !strings.Contains(got, "delete 5:") {
		t.Fatalf("err = %q, want it to name the first failed id (5)", got)
	}
	wantDeleted := []string{"1", "2", "3", "4", "6", "7", "9", "10"}
	if !reflect.DeepEqual(result.Deleted, wantDeleted) {
		t.Fatalf("Deleted = %v, want %v", result.Deleted, wantDeleted)
	}
	if !reflect.DeepEqual(result.Failed, []string{"5", "8"}) {
		t.Fatalf("Failed = %v, want [5 8]", result.Failed)
	}
	if len(progress) != 10 {
		t.Fatalf("progress calls = %d, want 10", len(progress))
	}
	for i, ok := range progress {
		want := ids[i] != "5" && ids[i] != "8"
		if ok != want {
			t.Errorf("progress[%d] (id %s) ok = %v, want %v", i, ids[i], ok, want)
		}
	}
}

func TestDeleteBatchAllFailAndAllOK(t *testing.T) {
	ids := []string{"1", "2", "3"}

	result, err := deleteBatch(ids, 0, nil, func(id string) (bool, error) {
		return false, errors.New("boom")
	})
	if err == nil {
		t.Fatal("all-fail: expected error, got nil")
	}
	if len(result.Deleted) != 0 || !reflect.DeepEqual(result.Failed, ids) {
		t.Fatalf("all-fail: result = %+v, want Deleted empty and Failed %v", result, ids)
	}

	result, err = deleteBatch(ids, 0, nil, func(id string) (bool, error) {
		return true, nil
	})
	if err != nil {
		t.Fatalf("all-ok: err = %v, want nil", err)
	}
	if !reflect.DeepEqual(result.Deleted, ids) || len(result.Failed) != 0 {
		t.Fatalf("all-ok: result = %+v, want Deleted %v and Failed empty", result, ids)
	}
}
