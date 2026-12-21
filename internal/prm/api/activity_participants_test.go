package api

import (
	"net/http"
	"net/url"
	"slices"
	"testing"

	"github.com/gnacho/ocapps/internal/prm/store"
)

// The end of #144 that a client actually touches: a lunch with two other people
// goes in as one activity naming three, and comes back naming three.
//
// Worth a test of its own rather than trusting the store's: nothing in the API
// refuses unknown fields, so a `participants` the server did not understand
// would be answered with 201 and a dropped guest list - the phone holding a
// three-person lunch and the server quietly returning a one-person one on the
// next sync, which is worse than a refusal.
func TestActivityCarriesItsGuestListThroughTheAPI(t *testing.T) {
	h := newTestRouter(t)

	const bob = "urn:uuid:bbbbbbbb-0000-0000-0000-000000000001"
	const carol = "urn:uuid:cccccccc-0000-0000-0000-000000000002"

	rec := do(t, h, http.MethodPost, scoped("activities"),
		`{"kind":"meeting","summary":"lunch","participants":["`+bob+`","`+carol+`"]}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST status = %d: %s", rec.Code, rec.Body.String())
	}
	created := decodeJSON[store.Activity](t, rec)

	want := []string{testUID, bob, carol}
	slices.Sort(want)
	got := slices.Clone(created.Participants)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("participants in the response = %v, want %v", got, want)
	}

	// And the guest reads it on their own timeline, which is the whole point:
	// before this, the lunch only existed under the contact it was filed under.
	guestPath := Base + "activities?" + url.Values{"book": {testBook}, "contact": {bob}}.Encode()
	rec = do(t, h, http.MethodGet, guestPath, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET as the guest status = %d: %s", rec.Code, rec.Body.String())
	}
	list := decodeJSON[[]store.Activity](t, rec)
	if len(list) != 1 {
		t.Fatalf("the guest sees %d activities, want 1", len(list))
	}
	if list[0].Summary != "lunch" {
		t.Fatalf("summary = %q, want %q", list[0].Summary, "lunch")
	}
}
