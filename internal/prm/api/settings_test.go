package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

func readSettings(t *testing.T, body []byte) string {
	t.Helper()
	var out struct {
		NtfyTopic string `json:"ntfy_topic"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode settings: %v (body %s)", err, body)
	}
	return out.NtfyTopic
}

// TestSettingsUnsetIsNotAnError: a user who has configured nothing is a state
// of the system, not a missing resource, so the endpoint answers 200 with an
// empty topic rather than 404. The client needs that to render the form.
func TestSettingsUnsetIsNotAnError(t *testing.T) {
	h := newTestRouter(t)

	rec := do(t, h, http.MethodGet, Base+"settings", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET settings = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if got := readSettings(t, rec.Body.Bytes()); got != "" {
		t.Fatalf("ntfy_topic = %q, want empty", got)
	}
}

func TestSettingsRoundTripAndClear(t *testing.T) {
	h := newTestRouter(t)

	rec := do(t, h, http.MethodPut, Base+"settings", `{"ntfy_topic":"k7Qm-prm_42"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT settings = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if got := readSettings(t, rec.Body.Bytes()); got != "k7Qm-prm_42" {
		t.Fatalf("PUT echoed %q", got)
	}

	rec = do(t, h, http.MethodGet, Base+"settings", "")
	if got := readSettings(t, rec.Body.Bytes()); got != "k7Qm-prm_42" {
		t.Fatalf("after the write, ntfy_topic = %q", got)
	}

	// An empty topic is how delivery is turned off, so it has to be accepted
	// and has to actually clear the stored one.
	rec = do(t, h, http.MethodPut, Base+"settings", `{"ntfy_topic":""}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT empty = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	rec = do(t, h, http.MethodGet, Base+"settings", "")
	if got := readSettings(t, rec.Body.Bytes()); got != "" {
		t.Fatalf("after clearing, ntfy_topic = %q, want empty", got)
	}
}

// TestSettingsRejectsAnUnusableTopic: the value ends up in a URL path, and a
// topic ntfy will not accept is a delivery that silently never arrives. Better
// a 400 while the user is looking at the form.
func TestSettingsRejectsAnUnusableTopic(t *testing.T) {
	for _, bad := range []string{
		`{"ntfy_topic":"with/slash"}`,
		`{"ntfy_topic":"with space"}`,
		`{"ntfy_topic":"dots.are.not.allowed"}`,
		`{"ntfy_topic":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`, // 69 chars
	} {
		h := newTestRouter(t)
		rec := do(t, h, http.MethodPut, Base+"settings", bad)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("PUT %s = %d, want 400 (body %s)", bad, rec.Code, rec.Body.String())
			continue
		}
		// And nothing was stored on the way to the error.
		rec = do(t, h, http.MethodGet, Base+"settings", "")
		if got := readSettings(t, rec.Body.Bytes()); got != "" {
			t.Errorf("after rejecting %s, ntfy_topic = %q", bad, got)
		}
	}
}

// TestSettingsAreNotSharedBetweenUsers is the reason this is a table and not an
// environment variable: one topic for the instance would deliver a reminder out
// of one address book to another person's phone.
func TestSettingsAreNotSharedBetweenUsers(t *testing.T) {
	h := newTestRouter(t)

	if rec := do(t, h, http.MethodPut, Base+"settings", `{"ntfy_topic":"alice-only"}`); rec.Code != http.StatusOK {
		t.Fatalf("alice PUT = %d", rec.Code)
	}
	rec := doAs(t, h, bobUser, bobToken, http.MethodGet, Base+"settings", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("bob GET = %d (body %s)", rec.Code, rec.Body.String())
	}
	if got := readSettings(t, rec.Body.Bytes()); got != "" {
		t.Fatalf("bob sees %q, which is alice's topic", got)
	}

	// And bob writing his own does not disturb alice's.
	if rec := doAs(t, h, bobUser, bobToken, http.MethodPut, Base+"settings", `{"ntfy_topic":"bob-only"}`); rec.Code != http.StatusOK {
		t.Fatalf("bob PUT = %d", rec.Code)
	}
	rec = do(t, h, http.MethodGet, Base+"settings", "")
	if got := readSettings(t, rec.Body.Bytes()); got != "alice-only" {
		t.Fatalf("alice's topic is now %q", got)
	}
}

func TestSettingsRequireAuthentication(t *testing.T) {
	h := newTestRouter(t)
	for _, m := range []string{http.MethodGet, http.MethodPut} {
		body := ""
		if m == http.MethodPut {
			body = `{"ntfy_topic":"nope"}`
		}
		if rec := doAs(t, h, "", "", m, Base+"settings", body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s settings unauthenticated = %d, want 401", m, rec.Code)
		}
	}
}
