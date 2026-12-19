package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/gnacho/ocapps/internal/prm/store"
)

// The other two people these tests need. `testUID` is the contact whose page
// everything is read from.
const (
	testUID2 = "urn:uuid:aaaaaaaa-2222-3333-4444-555555555555"
	testUID3 = "urn:uuid:bbbbbbbb-2222-3333-4444-555555555555"
)

// weddingBody is the shared event: two contacts of the book and one guest with
// no contact sheet.
const weddingBody = `{"type":"married","title":"The wedding","place":"a ballroom",
	"date":{"year":2010,"month":5,"day":15},
	"participants":[{"contact":"urn:uuid:11111111-2222-3333-4444-555555555555"},
	                {"contact":"urn:uuid:aaaaaaaa-2222-3333-4444-555555555555","role":"best man"},
	                {"name":"Joey","role":"officiant"}]}`

// forContact builds a book-scoped URL with a contact filter. The distinction
// matters here: `contact` is a filter on these two collections and not part of
// the scope, which is why they are wired by hand.
func forContact(collection, contact string) string {
	q := url.Values{"book": {testBook}, "contact": {contact}}
	return Base + collection + "?" + q.Encode()
}

// TestLifeEventRoutesAreWired walks the whole verb set through the mux, which
// is the part a store test cannot see: a handler that is written but not
// registered is a 404 with green unit tests behind it.
func TestLifeEventRoutesAreWired(t *testing.T) {
	h := newTestRouter(t)

	rec := do(t, h, http.MethodPost, bookOnly("life-events"), weddingBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST life-events = %d: %s", rec.Code, rec.Body.String())
	}
	created := decodeJSON[store.LifeEvent](t, rec)
	if created.ID == 0 {
		t.Fatalf("created event has no id: %+v", created)
	}
	if len(created.Participants) != 3 {
		t.Fatalf("participants = %d, want 3", len(created.Participants))
	}

	// Listing a book with no contact is the vault's own history, and it is
	// how the journal and the life events differ from every phase 1
	// collection: asking without naming somebody is a valid question.
	all := decodeJSON[[]store.LifeEvent](t, mustOK(t, do(t, h, http.MethodGet, bookOnly("life-events"), "")))
	if len(all) != 1 {
		t.Fatalf("the book lists %d events, want 1", len(all))
	}

	// And both participants read the same row, through HTTP.
	for _, who := range []string{testUID, testUID2} {
		list := decodeJSON[[]store.LifeEvent](t, mustOK(t, do(t, h, http.MethodGet, forContact("life-events", who), "")))
		if len(list) != 1 || list[0].ID != created.ID {
			t.Fatalf("%s reads %+v, want the shared event %d", who, list, created.ID)
		}
	}
	none := decodeJSON[[]store.LifeEvent](t, mustOK(t, do(t, h, http.MethodGet, forContact("life-events", testUID3), "")))
	if len(none) != 0 {
		t.Fatalf("a contact who was not there reads %d events", len(none))
	}

	id := itoa(created.ID)
	moved := `{"type":"moved","title":"They moved","date":{"year":2011},
		"participants":[{"contact":"` + testUID + `"}]}`
	rec = do(t, h, http.MethodPut, Base+"life-events/"+id+"?book="+url.QueryEscape(testBook), moved)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT life-events/%s = %d: %s", id, rec.Code, rec.Body.String())
	}
	updated := decodeJSON[store.LifeEvent](t, rec)
	if updated.Type != "moved" || updated.Date.Year != 2011 || updated.Date.Month != nil {
		t.Fatalf("update did not take: %+v", updated)
	}
	if len(updated.Participants) != 1 {
		t.Fatalf("the guest list was merged instead of replaced: %+v", updated.Participants)
	}
}

// TestDeletingALifeEventAnswersWithWhoLostIt is the one delete in this module
// that is not a 204, and the body is the reason: the row was shared, so the
// request took the event off other pages too. A client that is told which ones
// can warn before asking and refresh after.
func TestDeletingALifeEventAnswersWithWhoLostIt(t *testing.T) {
	h := newTestRouter(t)

	created := decodeJSON[store.LifeEvent](t,
		mustStatus(t, do(t, h, http.MethodPost, bookOnly("life-events"), weddingBody), http.StatusCreated))

	rec := do(t, h, http.MethodDelete, Base+"life-events/"+itoa(created.ID), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE life-events = %d, want 200 with a body: %s", rec.Code, rec.Body.String())
	}
	out := decodeJSON[struct {
		Participants []store.LifeEventParticipant `json:"participants"`
	}](t, rec)
	if len(out.Participants) != 3 {
		t.Fatalf("the delete reported %d participants, want the 3 it removed it from", len(out.Participants))
	}

	for _, who := range []string{testUID, testUID2} {
		list := decodeJSON[[]store.LifeEvent](t, mustOK(t, do(t, h, http.MethodGet, forContact("life-events", who), "")))
		if len(list) != 0 {
			t.Fatalf("%s still reads the deleted event", who)
		}
	}
	if rec := do(t, h, http.MethodDelete, Base+"life-events/"+itoa(created.ID), ""); rec.Code != http.StatusNotFound {
		t.Fatalf("second delete = %d, want 404", rec.Code)
	}
}

// TestLifeEventTypeCatalogueIsServed: the client turns these slugs into labels
// and icons, and renders them as the sections the group column defines.
func TestLifeEventTypeCatalogueIsServed(t *testing.T) {
	h := newTestRouter(t)

	rec := do(t, h, http.MethodGet, Base+"life-event-types", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET life-event-types = %d: %s", rec.Code, rec.Body.String())
	}
	list := decodeJSON[[]store.LifeEventType](t, rec)
	if len(list) < 2 {
		t.Fatalf("the catalogue is empty: %+v", list)
	}
	if last := list[len(list)-1]; last.Slug != "other" {
		t.Fatalf("the catalogue ends with %q, want other last", last.Slug)
	}
	for _, e := range list {
		if e.Slug == "" || e.Group == "" {
			t.Fatalf("an entry has no slug or no group: %+v", e)
		}
	}
}

// TestJournalPeriodsRouteDoesNotShadowTheCollection is the same trap the debt
// balances fell into: `journal/periods` lives under the prefix of
// `journal/{id}`, and a mux that matched the id first would read it as a
// request for an entry called "periods".
func TestJournalPeriodsRouteDoesNotShadowTheCollection(t *testing.T) {
	h := newTestRouter(t)

	for _, body := range []string{
		`{"date":{"year":2026,"month":3,"day":14},"title":"A good Saturday"}`,
		`{"date":{"year":2026,"month":7,"day":1},"title":"A hot Wednesday"}`,
		`{"date":{"year":2024,"month":1,"day":2},"title":"Back then"}`,
	} {
		if rec := do(t, h, http.MethodPost, bookOnly("journal"), body); rec.Code != http.StatusCreated {
			t.Fatalf("seed entry: %d %s", rec.Code, rec.Body.String())
		}
	}

	rec := do(t, h, http.MethodGet, bookOnly("journal/periods"), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET journal/periods = %d: %s", rec.Code, rec.Body.String())
	}
	periods := decodeJSON[[]store.JournalPeriod](t, rec)
	if len(periods) != 2 {
		t.Fatalf("periods = %+v, want one per year holding entries", periods)
	}
	if periods[0].Year != 2026 || periods[0].Entries != 2 {
		t.Fatalf("first period = %+v, want 2026 with 2, newest first", periods[0])
	}
}

// TestJournalRoutesAreWired covers the verbs, the filters the view sends and
// the 204 that tells a journal entry apart from a life event.
func TestJournalRoutesAreWired(t *testing.T) {
	h := newTestRouter(t)

	body := `{"date":{"year":2026,"month":3,"day":14},"title":"A good Saturday",
		"body":"We walked up the hill.","mood":"good",
		"mentions":["` + testUID + `"]}`
	rec := do(t, h, http.MethodPost, bookOnly("journal"), body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST journal = %d: %s", rec.Code, rec.Body.String())
	}
	created := decodeJSON[store.JournalEntry](t, rec)
	if created.Mood != "good" || len(created.Mentions) != 1 {
		t.Fatalf("created entry = %+v", created)
	}

	// Mentioned, so it is on the contact's page; and in the book's journal,
	// which is where it is read from almost always.
	mine := decodeJSON[[]store.JournalEntry](t, mustOK(t, do(t, h, http.MethodGet, forContact("journal", testUID), "")))
	if len(mine) != 1 {
		t.Fatalf("the mentioned contact reads %d entries, want 1", len(mine))
	}
	not := decodeJSON[[]store.JournalEntry](t, mustOK(t, do(t, h, http.MethodGet, forContact("journal", testUID2), "")))
	if len(not) != 0 {
		t.Fatalf("an entry reached a contact it does not mention")
	}

	// The filters the view sends as query parameters.
	q := url.Values{"book": {testBook}, "year": {"2026"}, "month": {"3"}, "q": {"hill"}}
	hits := decodeJSON[[]store.JournalEntry](t,
		mustOK(t, do(t, h, http.MethodGet, Base+"journal?"+q.Encode(), "")))
	if len(hits) != 1 {
		t.Fatalf("year+month+q returned %d entries, want 1", len(hits))
	}
	// An unusable filter is not a 400: a stale bookmark should not be an
	// error page, so the parameter simply does not apply.
	q.Set("year", "last")
	q.Del("q")
	lenient := decodeJSON[[]store.JournalEntry](t,
		mustOK(t, do(t, h, http.MethodGet, Base+"journal?"+q.Encode(), "")))
	if len(lenient) != 1 {
		t.Fatalf("an unparseable year returned %d entries, want the filter ignored", len(lenient))
	}

	id := itoa(created.ID)
	edit := `{"date":{"year":2026,"month":3,"day":15},"title":"A good Sunday","body":"Still walking."}`
	rec = do(t, h, http.MethodPut, Base+"journal/"+id, edit)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT journal/%s = %d: %s", id, rec.Code, rec.Body.String())
	}
	updated := decodeJSON[store.JournalEntry](t, rec)
	if updated.Date.Day != 15 || updated.Mood != "" || len(updated.Mentions) != 0 {
		t.Fatalf("update did not replace the entry: %+v", updated)
	}

	// 204, unlike a life event: nobody else's record changes.
	if rec := do(t, h, http.MethodDelete, Base+"journal/"+id, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE journal/%s = %d, want 204: %s", id, rec.Code, rec.Body.String())
	}
}

// TestNarrativeValidationIsA400 keeps a refused input from reaching the client
// as a 500. The store returns ErrInvalid; this is the translation layer, and a
// CHECK constraint escaping as a server error is what validating in Go is for.
func TestNarrativeValidationIsA400(t *testing.T) {
	h := newTestRouter(t)

	bad := map[string]struct{ path, body string }{
		"an event with nobody at it": {bookOnly("life-events"),
			`{"type":"married","date":{"year":2010}}`},
		"an event with no year": {bookOnly("life-events"),
			`{"type":"married","date":{"month":5,"day":15},"participants":[{"name":"Joey"}]}`},
		"an unknown event type": {bookOnly("life-events"),
			`{"type":"bar_mitzvah","date":{"year":2010},"participants":[{"name":"Joey"}]}`},
		"a participant named twice over": {bookOnly("life-events"),
			`{"type":"married","date":{"year":2010},"participants":[{"contact":"x","name":"Joey"}]}`},
		"a journal entry with no day": {bookOnly("journal"),
			`{"date":{"year":2026,"month":3},"title":"A month"}`},
		"a journal entry with nothing in it": {bookOnly("journal"),
			`{"date":{"year":2026,"month":3,"day":14}}`},
		"an unknown mood": {bookOnly("journal"),
			`{"date":{"year":2026,"month":3,"day":14},"title":"ok","mood":"fine"}`},
	}
	for name, c := range bad {
		if rec := do(t, h, http.MethodPost, c.path, c.body); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d, want 400: %s", name, rec.Code, rec.Body.String())
		}
	}
}

// TestNarrativeIsNotReachableByAnotherUser. Another account's row is not found
// rather than forbidden, so the API does not confirm that an id exists.
func TestNarrativeIsNotReachableByAnotherUser(t *testing.T) {
	h := newTestRouter(t)

	event := decodeJSON[store.LifeEvent](t,
		mustStatus(t, do(t, h, http.MethodPost, bookOnly("life-events"), weddingBody), http.StatusCreated))
	diary := decodeJSON[store.JournalEntry](t,
		mustStatus(t, do(t, h, http.MethodPost, bookOnly("journal"),
			`{"date":{"year":2026,"month":3,"day":14},"title":"Mine"}`), http.StatusCreated))

	// The bodies are valid, so a 404 can only come from the ownership check
	// and not from validation refusing the request first.
	eventBody := `{"type":"moved","title":"stolen","date":{"year":2011},"participants":[{"name":"Joey"}]}`
	diaryBody := `{"date":{"year":2026,"month":3,"day":14},"title":"stolen"}`
	cases := []struct{ method, path, body string }{
		{http.MethodPut, Base + "life-events/" + itoa(event.ID), eventBody},
		{http.MethodDelete, Base + "life-events/" + itoa(event.ID), ""},
		{http.MethodPut, Base + "journal/" + itoa(diary.ID), diaryBody},
		{http.MethodDelete, Base + "journal/" + itoa(diary.ID), ""},
	}
	for _, c := range cases {
		rec := doAs(t, h, bobUser, bobToken, c.method, c.path, c.body)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s as bob = %d, want 404: %s", c.method, c.path, rec.Code, rec.Body.String())
		}
	}

	// And bob's own book is empty, rather than showing alice's rows.
	bobsBook := bookOnly("life-events")
	rec := doAs(t, h, bobUser, bobToken, http.MethodGet, bobsBook, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET as bob = %d: %s", rec.Code, rec.Body.String())
	}
	if list := decodeJSON[[]store.LifeEvent](t, rec); len(list) != 0 {
		t.Fatalf("bob listed %d of alice's events", len(list))
	}
}

// mustStatus fails the test unless the response carries the expected status,
// and returns it so a seeding request reads as one line.
func mustStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) *httptest.ResponseRecorder {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status %d, want %d: %s", rec.Code, want, rec.Body.String())
	}
	return rec
}

func mustOK(t *testing.T, rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	return mustStatus(t, rec, http.StatusOK)
}
