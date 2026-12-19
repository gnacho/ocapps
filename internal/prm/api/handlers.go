package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gnacho/ocapps/internal/common/httpx"
	"github.com/gnacho/ocapps/internal/prm/store"
)

// --- Notes -----------------------------------------------------------------

func (s *Server) createNote(sc store.Scope, r *http.Request) (any, error) {
	var in store.NoteInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.CreateNote(sc, in)
}

func (s *Server) updateNote(user string, id int64, r *http.Request) (any, error) {
	var in store.NoteInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.UpdateNote(user, id, in)
}

// --- Important dates --------------------------------------------------------

func (s *Server) createDate(sc store.Scope, r *http.Request) (any, error) {
	var in store.DateInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.CreateDate(sc, in)
}

func (s *Server) updateDate(user string, id int64, r *http.Request) (any, error) {
	var in store.DateInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.UpdateDate(user, id, in)
}

// --- Reminders --------------------------------------------------------------

func (s *Server) createReminder(sc store.Scope, r *http.Request) (any, error) {
	var in store.ReminderInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.CreateReminder(sc, in)
}

func (s *Server) updateReminder(user string, id int64, r *http.Request) (any, error) {
	var in store.ReminderInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.UpdateReminder(user, id, in)
}

// handleDismissReminder marks a reminder as fired and advances a recurring one
// to its next occurrence. It is a POST and not a PUT because it is not
// idempotent: dismissing twice moves the reminder two cycles forward.
func (s *Server) handleDismissReminder(w http.ResponseWriter, r *http.Request) {
	user, id, err := s.itemRef(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	out, err := s.store.DismissReminder(user, id)
	s.respond(w, r, http.StatusOK, out, err)
}

// handleUpcoming lists the reminders of an address book due in a window.
// Without parameters the window is from today to thirty days ahead, which is
// what the dashboard asks for.
func (s *Server) handleUpcoming(w http.ResponseWriter, r *http.Request) {
	b, err := s.bookScope(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	q := r.URL.Query()
	now := s.store.Now()
	from := intQuery(q.Get("from"), time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).Unix())
	until := intQuery(q.Get("until"), from+30*24*3600)
	if until < from {
		httpx.ErrorStatus(w, r, httpx.NewError(http.StatusBadRequest, "invalid_window", "until must not be earlier than from"))
		return
	}
	out, err := s.store.UpcomingReminders(b, from, until, int(intQuery(q.Get("limit"), 0)))
	s.respond(w, r, http.StatusOK, out, err)
}

// --- Activities ---------------------------------------------------------------

func (s *Server) createActivity(sc store.Scope, r *http.Request) (any, error) {
	var in store.ActivityInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.CreateActivity(sc, in)
}

func (s *Server) updateActivity(user string, id int64, r *http.Request) (any, error) {
	var in store.ActivityInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.UpdateActivity(user, id, in)
}

// --- Tasks ---------------------------------------------------------------------

func (s *Server) createTask(sc store.Scope, r *http.Request) (any, error) {
	var in store.TaskInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.CreateTask(sc, in)
}

func (s *Server) updateTask(user string, id int64, r *http.Request) (any, error) {
	var in store.TaskInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.UpdateTask(user, id, in)
}

// handleOpenTasks lists the unfinished tasks of a whole address book.
func (s *Server) handleOpenTasks(w http.ResponseWriter, r *http.Request) {
	b, err := s.bookScope(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	out, err := s.store.OpenTasks(b, int(intQuery(r.URL.Query().Get("limit"), 0)))
	s.respond(w, r, http.StatusOK, out, err)
}

// --- Read-only views --------------------------------------------------------

// handleTimeline returns a page of the merged history of a contact. The cursor
// is passed back verbatim as three parameters instead of an opaque token: the
// client does not have to decode anything, and a stale cursor degrades into an
// older page rather than an error.
func (s *Server) handleTimeline(w http.ResponseWriter, r *http.Request) {
	sc, err := s.scope(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	q := r.URL.Query()
	var cursor *store.TimelineCursor
	if raw := strings.TrimSpace(q.Get("cursor_at")); raw != "" {
		at, convErr := strconv.ParseInt(raw, 10, 64)
		id, idErr := strconv.ParseInt(strings.TrimSpace(q.Get("cursor_id")), 10, 64)
		kind := strings.TrimSpace(q.Get("cursor_kind"))
		if convErr != nil || idErr != nil || kind == "" {
			httpx.ErrorStatus(w, r, httpx.NewError(http.StatusBadRequest, "invalid_cursor",
				"cursor_at, cursor_kind and cursor_id must be provided together"))
			return
		}
		cursor = &store.TimelineCursor{At: at, Kind: kind, ID: id}
	}
	out, err := s.store.Timeline(sc, cursor, int(intQuery(q.Get("limit"), 0)))
	s.respond(w, r, http.StatusOK, out, err)
}

// handleSummary returns the PRM digest of a whole address book, keyed by
// contact UID, so the app can decorate its list in one round trip.
func (s *Server) handleSummary(w http.ResponseWriter, r *http.Request) {
	b, err := s.bookScope(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	out, err := s.store.Summary(b)
	s.respond(w, r, http.StatusOK, out, err)
}

// handleContacts lists the contact UIDs with some PRM state in an address book.
func (s *Server) handleContacts(w http.ResponseWriter, r *http.Request) {
	b, err := s.bookScope(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	out, err := s.store.Contacts(b)
	s.respond(w, r, http.StatusOK, map[string]any{"contacts": out}, err)
}

// --- Orphan maintenance ------------------------------------------------------

// orphanRequest carries the UIDs the client just read from CardDAV. The server
// cannot read the address book itself: it has no CardDAV credentials of the
// user, only a Graph token, so the authoritative list comes from the client.
type orphanRequest struct {
	Contacts []string `json:"contacts"`
}

// handleScanOrphans reports PRM state whose contact is not in the submitted
// list. It is a POST because the list travels in the body, not because it
// changes anything: nothing is deleted here.
func (s *Server) handleScanOrphans(w http.ResponseWriter, r *http.Request) {
	b, err := s.bookScope(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	var in orphanRequest
	if err := decode(r, &in); err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	out, err := s.store.Orphans(b, in.Contacts)
	s.respond(w, r, http.StatusOK, map[string]any{"orphans": out}, err)
}

// handlePurgeOrphans deletes the PRM state of the given contacts. The caller
// names them explicitly: the server never derives the list to delete from a
// scan it did not see, so an empty or failed CardDAV read can never cascade
// into a wipe.
func (s *Server) handlePurgeOrphans(w http.ResponseWriter, r *http.Request) {
	b, err := s.bookScope(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	var in orphanRequest
	if err := decode(r, &in); err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	if len(in.Contacts) == 0 {
		httpx.ErrorStatus(w, r, httpx.NewError(http.StatusBadRequest, "invalid",
			"the list of contacts to purge cannot be empty"))
		return
	}
	removed, err := s.store.PurgeContacts(b, in.Contacts)
	s.respond(w, r, http.StatusOK, map[string]any{"removed": removed}, err)
}

// moveRequest repoints PRM state when a contact changes address book or UID.
type moveRequest struct {
	FromBook    string `json:"from_book"`
	FromContact string `json:"from_contact"`
	ToBook      string `json:"to_book"`
	ToContact   string `json:"to_contact"`
}

// handleMoveContact reattaches the history of a contact that moved between
// address books or was recreated with a new UID.
func (s *Server) handleMoveContact(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	if user == "" {
		httpx.ErrorStatus(w, r, httpx.NewError(http.StatusUnauthorized, "unauthorized", "missing authenticated user"))
		return
	}
	var in moveRequest
	if err := decode(r, &in); err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	moved, err := s.store.MoveContact(user,
		store.Scope{Book: in.FromBook, Contact: in.FromContact},
		store.Scope{Book: in.ToBook, Contact: in.ToContact})
	s.respond(w, r, http.StatusOK, map[string]any{"moved": moved}, err)
}

// --- Relationships ----------------------------------------------------------

func (s *Server) createRelationship(sc store.Scope, r *http.Request) (any, error) {
	var in store.RelationshipInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.CreateRelationship(sc, in)
}

func (s *Server) updateRelationship(user string, id int64, r *http.Request) (any, error) {
	var in store.RelationshipInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.UpdateRelationship(user, id, in)
}

// handleRelationshipTypes returns the relationship catalogue: every slug with
// the slug it inverts to and the group it belongs to.
//
// It is served rather than hardcoded in the client so that the two copies
// cannot disagree about what a type inverts to, which would show a contact as
// its own grandparent. The answer only depends on the build, so it is
// cacheable and needs no scope.
func (s *Server) handleRelationshipTypes(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, store.RelationshipTypes())
}

// handleRelationshipGraph returns the family neighbourhood of a contact as
// nodes and edges. Layout is the client's job and names come from the vCards
// it already holds, so only UIDs travel.
func (s *Server) handleRelationshipGraph(w http.ResponseWriter, r *http.Request) {
	sc, err := s.scope(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	depth := int(intQuery(r.URL.Query().Get("depth"), 0))
	out, err := s.store.RelationshipGraph(sc, depth)
	s.respond(w, r, http.StatusOK, out, err)
}

func (s *Server) createGift(sc store.Scope, r *http.Request) (any, error) {
	var in store.GiftInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.CreateGift(sc, in)
}

func (s *Server) updateGift(user string, id int64, r *http.Request) (any, error) {
	var in store.GiftInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.UpdateGift(user, id, in)
}

func (s *Server) createDebt(sc store.Scope, r *http.Request) (any, error) {
	var in store.DebtInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.CreateDebt(sc, in)
}

func (s *Server) updateDebt(user string, id int64, r *http.Request) (any, error) {
	var in store.DebtInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.UpdateDebt(user, id, in)
}

// handleDebtBalances returns the outstanding totals of a contact, one entry per
// currency.
//
// The totals are computed here rather than in the client because the client
// would have to re-derive them on every edit, and because the rule that
// currencies are never added together has to live where the money does. There
// is no grand total for the same reason: this module has no exchange rates.
func (s *Server) handleDebtBalances(w http.ResponseWriter, r *http.Request) {
	sc, err := s.scope(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	out, err := s.store.DebtBalances(sc)
	s.respond(w, r, http.StatusOK, out, err)
}

func (s *Server) createPet(sc store.Scope, r *http.Request) (any, error) {
	var in store.PetInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.CreatePet(sc, in)
}

func (s *Server) updatePet(user string, id int64, r *http.Request) (any, error) {
	var in store.PetInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.UpdatePet(user, id, in)
}

// handlePetSpecies returns the pet species catalogue.
//
// Served for the same reason as the relationship types: the client turns a slug
// into a translated label and an icon, and a slug it has no wording for is
// shown as itself. The answer depends only on the build, so it needs no scope.
func (s *Server) handlePetSpecies(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, store.PetSpeciesCatalogue())
}

// --- Life events ------------------------------------------------------------

func (s *Server) createLifeEvent(sc store.Scope, r *http.Request) (any, error) {
	var in store.LifeEventInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.CreateLifeEvent(sc, in)
}

func (s *Server) updateLifeEvent(user string, id int64, r *http.Request) (any, error) {
	var in store.LifeEventInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.UpdateLifeEvent(user, id, in)
}

// handleLifeEventKinds returns the life event catalogue.
//
// Served for the same reason as the relationship types and the pet species: the
// client turns a slug into a translated label, and a slug it has no wording for
// is shown as itself. The answer depends only on the build, so it needs no
// scope.
func (s *Server) handleLifeEventKinds(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, store.LifeEventKindCatalogue())
}

// --- Journal ----------------------------------------------------------------

func (s *Server) createJournalEntry(b store.BookScope, r *http.Request) (any, error) {
	var in store.JournalEntryInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.CreateJournalEntry(b, in)
}

func (s *Server) updateJournalEntry(user string, id int64, r *http.Request) (any, error) {
	var in store.JournalEntryInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.store.UpdateJournalEntry(user, id, in)
}

// intQuery parses an integer query parameter, falling back to def when it is
// absent or malformed. A bad limit degrades into the default instead of a 400:
// it is a hint, not part of the contract.
func intQuery(raw string, def int64) int64 {
	v, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return def
	}
	return v
}
