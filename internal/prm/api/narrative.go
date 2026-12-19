package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gnacho/ocapps/internal/common/httpx"
	"github.com/gnacho/ocapps/internal/prm/store"
)

// The narrative endpoints are wired by hand rather than through the collection
// helper, because both of these collections belong to an address book and not
// to a contact. `contact` is a filter here, not part of the scope: asking for
// the life events of a book without naming anybody is the vault timeline, and a
// journal is read that way almost always.

// --- Life events ------------------------------------------------------------

// handleListLifeEvents lists the events of a book, or of one contact in it.
func (s *Server) handleListLifeEvents(w http.ResponseWriter, r *http.Request) {
	b, err := s.bookScope(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	out, err := s.store.ListLifeEvents(b, r.URL.Query().Get("contact"))
	s.respond(w, r, http.StatusOK, out, err)
}

// handleCreateLifeEvent records an event and everybody who was at it.
func (s *Server) handleCreateLifeEvent(w http.ResponseWriter, r *http.Request) {
	b, err := s.bookScope(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	var in store.LifeEventInput
	if err := decode(r, &in); err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	out, err := s.store.CreateLifeEvent(b, in)
	s.respond(w, r, http.StatusCreated, out, err)
}

// handleUpdateLifeEvent replaces an event, participants included.
func (s *Server) handleUpdateLifeEvent(w http.ResponseWriter, r *http.Request) {
	user, id, err := s.itemRef(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	var in store.LifeEventInput
	if err := decode(r, &in); err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	out, err := s.store.UpdateLifeEvent(user, id, in)
	s.respond(w, r, http.StatusOK, out, err)
}

// handleDeleteLifeEvent removes an event and answers with who it was removed
// from.
//
// It is the one delete in this module that answers 200 with a body instead of
// 204, and the body is the reason: the event was shared, so this request took
// the wedding off four other pages. A client that is told which ones can say so
// before asking, and can refresh the pages it has open afterwards. A 204 would
// make "deleted from everybody" indistinguishable from "deleted from here".
func (s *Server) handleDeleteLifeEvent(w http.ResponseWriter, r *http.Request) {
	user, id, err := s.itemRef(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	people, err := s.store.DeleteLifeEvent(user, id)
	if err != nil {
		httpx.ErrorStatus(w, r, translate(err))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"participants": people})
}

// handleLifeEventTypes serves the catalogue of event types.
func (s *Server) handleLifeEventTypes(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, store.LifeEventTypeCatalogue())
}

// --- Journal ----------------------------------------------------------------

// handleListJournal lists journal entries, newest day first.
func (s *Server) handleListJournal(w http.ResponseWriter, r *http.Request) {
	b, err := s.bookScope(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	q := r.URL.Query()
	f := store.JournalFilter{
		Contact: q.Get("contact"),
		Year:    positiveInt(q.Get("year")),
		Month:   positiveInt(q.Get("month")),
		Query:   q.Get("q"),
		Limit:   positiveInt(q.Get("limit")),
		Offset:  positiveInt(q.Get("offset")),
	}
	out, err := s.store.ListJournalEntries(b, f)
	s.respond(w, r, http.StatusOK, out, err)
}

// handleJournalPeriods lists the years that hold entries, with their counts. It
// is what the journal lists down its side, and it is why the listing endpoint
// does not report a total.
func (s *Server) handleJournalPeriods(w http.ResponseWriter, r *http.Request) {
	b, err := s.bookScope(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	out, err := s.store.JournalPeriods(b)
	s.respond(w, r, http.StatusOK, out, err)
}

// handleCreateJournalEntry writes an entry.
func (s *Server) handleCreateJournalEntry(w http.ResponseWriter, r *http.Request) {
	b, err := s.bookScope(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	var in store.JournalInput
	if err := decode(r, &in); err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	out, err := s.store.CreateJournalEntry(b, in)
	s.respond(w, r, http.StatusCreated, out, err)
}

// handleUpdateJournalEntry replaces an entry, mentions included.
func (s *Server) handleUpdateJournalEntry(w http.ResponseWriter, r *http.Request) {
	user, id, err := s.itemRef(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	var in store.JournalInput
	if err := decode(r, &in); err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	out, err := s.store.UpdateJournalEntry(user, id, in)
	s.respond(w, r, http.StatusOK, out, err)
}

// handleDeleteJournalEntry removes an entry. 204, unlike a life event: nobody
// else's record changes, because the entry was never theirs.
func (s *Server) handleDeleteJournalEntry(w http.ResponseWriter, r *http.Request) {
	user, id, err := s.itemRef(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	if err := s.store.DeleteJournalEntry(user, id); err != nil {
		httpx.ErrorStatus(w, r, translate(err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// positiveInt reads an optional positive query parameter, answering 0 for an
// absent or unusable one. A year of "last" is not a 400: the filter simply does
// not apply, and refusing it would turn a stale bookmark into an error page.
func positiveInt(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}
