package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

// The body in this test is the one opencloud-contacts sent for months: the
// field name a task is read back under. The answer was 200 and the completion
// was gone, which is the failure this guards against.
func TestTaskCompletedAtIsAcceptedOverHTTP(t *testing.T) {
	h := newTestRouter(t)

	rec := do(t, h, http.MethodPost, scoped("tasks"), `{"title":"send the book"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d, body %s", rec.Code, rec.Body.String())
	}
	var created struct {
		ID          int64  `json:"id"`
		CompletedAt *int64 `json:"completed_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created: %v", err)
	}
	if created.CompletedAt != nil {
		t.Fatal("a new task should be open")
	}

	path := fmt.Sprintf("%stasks/%d", Base, created.ID)

	// Complete it the documented way.
	rec = do(t, h, http.MethodPut, path, `{"title":"send the book","completed":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("complete status = %d, body %s", rec.Code, rec.Body.String())
	}
	var done struct {
		CompletedAt *int64 `json:"completed_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &done); err != nil {
		t.Fatalf("decode done: %v", err)
	}
	if done.CompletedAt == nil {
		t.Fatal("task should be completed")
	}

	// Now send back what the API just returned, under the name it returned.
	body := fmt.Sprintf(`{"title":"send the book","completed_at":%d}`, *done.CompletedAt)
	rec = do(t, h, http.MethodPut, path, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("round-trip status = %d, body %s", rec.Code, rec.Body.String())
	}
	var again struct {
		CompletedAt *int64 `json:"completed_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &again); err != nil {
		t.Fatalf("decode round-trip: %v", err)
	}
	if again.CompletedAt == nil {
		t.Fatal("the record was answered 200 and the completion was discarded")
	}
	if *again.CompletedAt != *done.CompletedAt {
		t.Errorf("completion time moved: %d -> %d", *done.CompletedAt, *again.CompletedAt)
	}

	// Reopening still works: both names say open.
	rec = do(t, h, http.MethodPut, path, `{"title":"send the book","completed_at":null}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("reopen status = %d, body %s", rec.Code, rec.Body.String())
	}
	var reopened struct {
		CompletedAt *int64 `json:"completed_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reopened); err != nil {
		t.Fatalf("decode reopen: %v", err)
	}
	if reopened.CompletedAt != nil {
		t.Error("task should be open again")
	}
}
