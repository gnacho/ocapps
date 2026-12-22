package api

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// postForm sends a form-urlencoded body, the shape the tolerant decoder used to
// wave through. Content-Type is set to match, so this is a request a client
// genuinely meant as a form rather than a JSON body with the wrong header.
func postForm(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(aliceUser, aliceToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestFormEncodedBodyIsRejectedAsABody is the regression for #156.
//
// Every one of these answered 400 before the switch to DecodeJSON as well, so
// the status alone proves nothing. What it did NOT do was read the body: the
// tolerant decoder left it for a ParseForm this module never calls, handed the
// handler a zero-valued input, and the 400 came from whichever field the entity
// happens to require. Two things followed from that. The diagnosis was wrong -
// a client that sent a title was told it needed one - and the rejection was an
// accident of validation, so a collection that required nothing would have
// stored an empty row and answered 201 with no test to notice.
//
// Asserting the invalid_body code is what distinguishes "the body was not read"
// from "the body was read and the entity was not happy".
func TestFormEncodedBodyIsRejectedAsABody(t *testing.T) {
	cases := []struct {
		collection string
		path       string
		form       string
	}{
		{"notes", scoped("notes"), "title=Lunch&body=at+the+usual+place"},
		{"dates", scoped("dates"), "label=Birthday&month=4&day=11"},
		{"reminders", scoped("reminders"), "label=Call+back&month=4&day=11"},
		{"activities", scoped("activities"), "summary=Coffee"},
		{"tasks", scoped("tasks"), "title=Send+the+invoice"},
		{"relationships", scoped("relationships"), "type=friend&targetUid=other"},
		{"gifts", scoped("gifts"), "name=Book"},
		{"debts", scoped("debts"), "direction=owed&amount=20"},
		{"pets", scoped("pets"), "name=Laika"},
		{"life-events", bookOnly("life-events"), "title=Moved+house&year=2019"},
		{"journal", bookOnly("journal"), "body=A+good+day"},
	}

	for _, tc := range cases {
		t.Run(tc.collection, func(t *testing.T) {
			rec := postForm(t, newTestRouter(t), http.MethodPost, tc.path, tc.form)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %q)", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "invalid_body") {
				t.Fatalf("body = %q, want invalid_body: a form body has to be reported as a body "+
					"that was not JSON, not as a field the handler never got to read", rec.Body.String())
			}
		})
	}
}

// TestEveryCollectionRejectsAnEmptyObject is the other half of #156, and the
// half that outlives the decoder change.
//
// `{}` is perfectly good JSON, so DecodeJSON passes it on, as it should: a
// client that sends it meant to send it, and refusing it is validation's job,
// not the decoder's. Today all eleven refuse it - but only because each of
// these entities happens to require something, which was nobody's decision and
// nothing checked. A twelfth collection that validated nothing would store an
// empty row and answer 201, and the only thing standing in the way was a
// coincidence.
//
// This does not prevent that. It makes it visible: a collection added without
// validation fails here instead of being discovered in the database. It does
// have to be kept in step with the routes, which is the price of stating an
// invariant rather than hoping for one.
func TestEveryCollectionRejectsAnEmptyObject(t *testing.T) {
	for _, path := range []string{
		scoped("notes"), scoped("dates"), scoped("reminders"), scoped("activities"),
		scoped("tasks"), scoped("relationships"), scoped("gifts"), scoped("debts"),
		scoped("pets"), bookOnly("life-events"), bookOnly("journal"),
	} {
		t.Run(path, func(t *testing.T) {
			rec := do(t, newTestRouter(t), http.MethodPost, path, `{}`)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: an entity that validates nothing stores an "+
					"empty row and answers 201 (body %q)", rec.Code, rec.Body.String())
			}
		})
	}
}

// TestFormEncodedUpdateLeavesTheRowIntact: the same mistake on a PUT must not
// be able to blank a stored row. It could not before either - the required
// field rejected it first - but that was the entity's doing, not the decoder's,
// and this is the half where getting it wrong costs data rather than a 201.
func TestFormEncodedUpdateLeavesTheRowIntact(t *testing.T) {
	router := newTestRouter(t)

	created := do(t, router, http.MethodPost, scoped("notes"), `{"title":"Lunch","body":"at the usual place"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create: status = %d (body %q)", created.Code, created.Body.String())
	}
	note := decodeJSON[struct {
		ID    int64  `json:"id"`
		Title string `json:"title"`
		Body  string `json:"body"`
	}](t, created)

	rec := postForm(t, router, http.MethodPut, Base+"notes/"+strconv.FormatInt(note.ID, 10), "title=&body=")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("update: status = %d, want 400 (body %q)", rec.Code, rec.Body.String())
	}

	after := do(t, router, http.MethodGet, scoped("notes"), "")
	if !strings.Contains(after.Body.String(), "Lunch") || !strings.Contains(after.Body.String(), "at the usual place") {
		t.Fatalf("the stored note changed: %q", after.Body.String())
	}
}

// TestEmptyBodyIsRejected: no body at all used to decode as success, leaving
// the handler with a zero-valued input it believed had been filled in. This is
// the case the nine collections were never asked about, because no test sent it
// and no client sends it.
func TestEmptyBodyIsRejected(t *testing.T) {
	rec := do(t, newTestRouter(t), http.MethodPost, scoped("notes"), "")

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body %q)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "invalid_body") {
		t.Fatalf("body = %q, want invalid_body", rec.Body.String())
	}
}

// TestJSONBodyWithAFormContentTypeIsStillAccepted pins down what the switch is
// NOT. The tolerant decoder chose by content rather than by Content-Type for a
// reason worth keeping: `curl -d '{"title":"x"}'` sends a JSON body under
// application/x-www-form-urlencoded, and refusing that would break a request
// that is perfectly well formed.
//
// DecodeJSON ignores the header entirely instead of requiring a correct one, so
// this keeps working. The requirement added here is about the body being JSON,
// not about the client announcing it.
func TestJSONBodyWithAFormContentTypeIsStillAccepted(t *testing.T) {
	rec := postForm(t, newTestRouter(t), http.MethodPost, scoped("notes"), `{"title":"Lunch"}`)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (body %q)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Lunch") {
		t.Fatalf("body = %q, want the note that was sent", rec.Body.String())
	}
}
