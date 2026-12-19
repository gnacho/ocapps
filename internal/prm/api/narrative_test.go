package api

import (
	"net/http"
	"testing"

	"github.com/gnacho/ocapps/internal/prm/store"
)

// TestNarrativeRoutesAreWired walks the CRUD routes of the two phase 4
// collections. Life events follow the contact-scoped `collection` helper while
// the journal uses the book-scoped one, so what this checks is the wiring: a
// collection registered under the wrong name answers 404 while every store test
// still passes.
func TestNarrativeRoutesAreWired(t *testing.T) {
	h := newTestRouter(t)

	// Life events: contact-scoped, like gifts and pets.
	rec := do(t, h, http.MethodPost, scoped("life-events"), `{"kind":"moved","title":"moved to Madrid","year":2019}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST life-events = %d: %s", rec.Code, rec.Body.String())
	}
	created := decodeJSON[store.LifeEvent](t, rec)
	if created.ID == 0 || created.Year != 2019 || created.Month != nil {
		t.Fatalf("created life event = %+v", created)
	}
	rec = do(t, h, http.MethodGet, scoped("life-events"), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET life-events = %d: %s", rec.Code, rec.Body.String())
	}
	if list := decodeJSON[[]store.LifeEvent](t, rec); len(list) != 1 {
		t.Fatalf("GET life-events returned %d rows, want 1", len(list))
	}
	rec = do(t, h, http.MethodPut, itemPath("life-events", created.ID), `{"kind":"moved","title":"moved to Berlin","year":2020}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT life-events = %d: %s", rec.Code, rec.Body.String())
	}
	rec = do(t, h, http.MethodDelete, itemPath("life-events", created.ID), "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE life-events = %d: %s", rec.Code, rec.Body.String())
	}

	// Journal: book-scoped, so `bookOnly` rather than `scoped`.
	rec = do(t, h, http.MethodPost, bookOnly("journal"), `{"year":2020,"month":5,"day":6,"title":"lunch","mentions":["`+testUID+`"]}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST journal = %d: %s", rec.Code, rec.Body.String())
	}
	entry := decodeJSON[store.JournalEntry](t, rec)
	if entry.ID == 0 || len(entry.Mentions) != 1 || entry.Mentions[0] != testUID {
		t.Fatalf("created journal entry = %+v", entry)
	}
	rec = do(t, h, http.MethodGet, bookOnly("journal"), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET journal = %d: %s", rec.Code, rec.Body.String())
	}
	if list := decodeJSON[[]store.JournalEntry](t, rec); len(list) != 1 {
		t.Fatalf("GET journal returned %d rows, want 1", len(list))
	}
	rec = do(t, h, http.MethodPut, itemPath("journal", entry.ID), `{"year":2020,"month":5,"day":6,"title":"dinner","mentions":[]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT journal = %d: %s", rec.Code, rec.Body.String())
	}
	rec = do(t, h, http.MethodDelete, itemPath("journal", entry.ID), "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE journal = %d: %s", rec.Code, rec.Body.String())
	}
}

// TestLifeEventKindsCatalogueIsServed: the client turns these slugs into
// translated labels, so the endpoint existing is what keeps the vocabulary in
// one place. `other` is checked to be last, since the client renders the list
// in order.
func TestLifeEventKindsCatalogueIsServed(t *testing.T) {
	h := newTestRouter(t)

	rec := do(t, h, http.MethodGet, Base+"life-event-kinds", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET life-event-kinds = %d: %s", rec.Code, rec.Body.String())
	}
	list := decodeJSON[[]store.LifeEventKind](t, rec)
	if len(list) < 2 {
		t.Fatalf("the catalogue is empty: %+v", list)
	}
	if last := list[len(list)-1]; last.Slug != "other" {
		t.Fatalf("the catalogue ends with %q, want other last", last.Slug)
	}
	for _, k := range list[:len(list)-1] {
		if k.Slug == "other" {
			t.Fatalf("other appears before the end: %+v", list)
		}
	}
}

// TestNarrativeValidationIsA400 checks that rejected input reaches the client
// as a bad request rather than a 500. This is what validating the partial date
// in Go is for: SQLite would silently store 2019-02-30 as 2 March.
func TestNarrativeValidationIsA400(t *testing.T) {
	h := newTestRouter(t)

	cases := []struct {
		name, path, body string
	}{
		{"life event on 30 February", scoped("life-events"), `{"kind":"met","title":"x","year":2019,"month":2,"day":30}`},
		{"life event with a day but no month", scoped("life-events"), `{"kind":"met","title":"x","year":2019,"day":15}`},
		{"life event with no kind", scoped("life-events"), `{"title":"x","year":2019}`},
		{"journal on 31 April", bookOnly("journal"), `{"year":2019,"month":4,"day":31,"title":"x"}`},
		{"journal with no date", bookOnly("journal"), `{"title":"x"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := do(t, h, http.MethodPost, c.path, c.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
		})
	}
}
