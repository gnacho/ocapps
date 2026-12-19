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

func readLanguage(t *testing.T, body []byte) string {
	t.Helper()
	var out struct {
		Language string `json:"language"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode settings: %v (body %s)", err, body)
	}
	return out.Language
}

// Issue #138: reminders were delivered in English to users reading the app in
// Spanish. Delivery runs on a timer with no Accept-Language, so the language is
// captured here, where the user configures the channel, and read back at
// delivery time.
func TestSettingsCarryTheLanguageOfTheUser(t *testing.T) {
	h := newTestRouter(t)

	// A user who has chosen nothing reads as "auto" and not as an empty
	// string: a client binds a selector to this and an empty option would be a
	// fourth state that means the same as the third.
	rec := do(t, h, http.MethodGet, Base+"settings", "")
	if got := readLanguage(t, rec.Body.Bytes()); got != "auto" {
		t.Fatalf("language of a fresh user = %q, want auto", got)
	}

	rec = do(t, h, http.MethodPut, Base+"settings", `{"ntfy_topic":"k7Qm-prm_42","language":"es"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if got := readLanguage(t, rec.Body.Bytes()); got != "es" {
		t.Fatalf("PUT echoed language %q", got)
	}
	rec = do(t, h, http.MethodGet, Base+"settings", "")
	if got := readLanguage(t, rec.Body.Bytes()); got != "es" {
		t.Fatalf("after the write, language = %q", got)
	}
	// The topic has to survive a write that also carries a language: these are
	// two keys of the same row and a bad upsert loses one of them.
	if got := readSettings(t, rec.Body.Bytes()); got != "k7Qm-prm_42" {
		t.Fatalf("after writing the language, ntfy_topic = %q", got)
	}

	// "auto" is how a user gives the choice back, and it reads as auto rather
	// than as a stored literal.
	rec = do(t, h, http.MethodPut, Base+"settings", `{"ntfy_topic":"k7Qm-prm_42","language":"auto"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT auto = %d (body %s)", rec.Code, rec.Body.String())
	}
	rec = do(t, h, http.MethodGet, Base+"settings", "")
	if got := readLanguage(t, rec.Body.Bytes()); got != "auto" {
		t.Fatalf("after clearing, language = %q, want auto", got)
	}
}

// A language the backend cannot word a reminder in is refused while the user is
// looking at the form, instead of becoming a notification in no language.
func TestSettingsRejectAnUnsupportedLanguage(t *testing.T) {
	for _, bad := range []string{
		`{"language":"pt"}`,
		`{"language":"es-ES"}`,
		`{"language":"english"}`,
	} {
		h := newTestRouter(t)
		rec := do(t, h, http.MethodPut, Base+"settings", bad)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("PUT %s = %d, want 400 (body %s)", bad, rec.Code, rec.Body.String())
			continue
		}
		rec = do(t, h, http.MethodGet, Base+"settings", "")
		if got := readLanguage(t, rec.Body.Bytes()); got != "auto" {
			t.Errorf("after rejecting %s, language = %q", bad, got)
		}
	}
}

// The language is per user, like the topic: one person choosing Spanish does
// not reword another person's reminders.
func TestLanguageIsNotSharedBetweenUsers(t *testing.T) {
	h := newTestRouter(t)
	if rec := do(t, h, http.MethodPut, Base+"settings", `{"language":"es"}`); rec.Code != http.StatusOK {
		t.Fatalf("alice PUT = %d", rec.Code)
	}
	rec := doAs(t, h, bobUser, bobToken, http.MethodGet, Base+"settings", "")
	if got := readLanguage(t, rec.Body.Bytes()); got != "auto" {
		t.Fatalf("bob's language = %q, which is alice's choice", got)
	}
}
