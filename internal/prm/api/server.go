// Package api serves the prm module over JSON: notes, important dates,
// reminders, logged activities and tasks attached to a CardDAV contact, plus
// the read-only views built on top of them (timeline, address book summary).
//
// Scoping: every request is authenticated with the shared Graph validator and
// every row is filtered by the caller's graph id. The contact a request refers
// to is identified by two query parameters, `book` (the CardDAV address book,
// which acts as a vault) and `contact` (the vCard UID). They travel as query
// parameters rather than path segments because an address book path and a
// vCard UID are arbitrary strings, and embedding them in the path turns every
// slash or colon into a routing accident.
package api

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/gnacho/ocapps/internal/common/auth"
	"github.com/gnacho/ocapps/internal/common/httpx"
	"github.com/gnacho/ocapps/internal/prm/store"
)

// Base is the public namespace of the module.
const Base = "/index.php/apps/prm/api/v1/"

// Server is the prm HTTP API.
type Server struct {
	base      string
	store     *store.Store
	validator *auth.GraphValidator
	log       *slog.Logger
}

// NewServer builds the prm API server.
func NewServer(base string, s *store.Store, v *auth.GraphValidator, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	return &Server{base: base, store: s, validator: v, log: log}
}

// Router returns the authenticated handler of the module. The OPTIONS
// preflight is answered by the CORS middleware without reaching auth.
func (s *Server) Router() http.Handler {
	mux := http.NewServeMux()
	b := s.base

	// Collections. The more specific literal routes ("reminders/upcoming")
	// are registered alongside the "{id}" ones: the mux prefers the most
	// specific pattern, so they do not shadow each other.
	s.collection(mux, "notes", collectionHandlers{
		list:   func(sc store.Scope) (any, error) { return s.store.ListNotes(sc) },
		create: func(sc store.Scope, r *http.Request) (any, error) { return s.createNote(sc, r) },
		update: func(user string, id int64, r *http.Request) (any, error) { return s.updateNote(user, id, r) },
		remove: s.store.DeleteNote,
	})
	s.collection(mux, "dates", collectionHandlers{
		list:   func(sc store.Scope) (any, error) { return s.store.ListDates(sc) },
		create: func(sc store.Scope, r *http.Request) (any, error) { return s.createDate(sc, r) },
		update: func(user string, id int64, r *http.Request) (any, error) { return s.updateDate(user, id, r) },
		remove: s.store.DeleteDate,
	})
	s.collection(mux, "reminders", collectionHandlers{
		list:   func(sc store.Scope) (any, error) { return s.store.ListReminders(sc) },
		create: func(sc store.Scope, r *http.Request) (any, error) { return s.createReminder(sc, r) },
		update: func(user string, id int64, r *http.Request) (any, error) { return s.updateReminder(user, id, r) },
		remove: s.store.DeleteReminder,
	})
	s.collection(mux, "activities", collectionHandlers{
		list:   func(sc store.Scope) (any, error) { return s.store.ListActivities(sc) },
		create: func(sc store.Scope, r *http.Request) (any, error) { return s.createActivity(sc, r) },
		update: func(user string, id int64, r *http.Request) (any, error) { return s.updateActivity(user, id, r) },
		remove: s.store.DeleteActivity,
	})
	s.collection(mux, "tasks", collectionHandlers{
		list:   func(sc store.Scope) (any, error) { return s.store.ListTasks(sc) },
		create: func(sc store.Scope, r *http.Request) (any, error) { return s.createTask(sc, r) },
		update: func(user string, id int64, r *http.Request) (any, error) { return s.updateTask(user, id, r) },
		remove: s.store.DeleteTask,
	})

	s.collection(mux, "relationships", collectionHandlers{
		list:   func(sc store.Scope) (any, error) { return s.store.ListRelationships(sc) },
		create: func(sc store.Scope, r *http.Request) (any, error) { return s.createRelationship(sc, r) },
		update: func(user string, id int64, r *http.Request) (any, error) { return s.updateRelationship(user, id, r) },
		remove: s.store.DeleteRelationship,
	})

	s.collection(mux, "gifts", collectionHandlers{
		list:   func(sc store.Scope) (any, error) { return s.store.ListGifts(sc) },
		create: func(sc store.Scope, r *http.Request) (any, error) { return s.createGift(sc, r) },
		update: func(user string, id int64, r *http.Request) (any, error) { return s.updateGift(user, id, r) },
		remove: s.store.DeleteGift,
	})
	s.collection(mux, "debts", collectionHandlers{
		list:   func(sc store.Scope) (any, error) { return s.store.ListDebts(sc) },
		create: func(sc store.Scope, r *http.Request) (any, error) { return s.createDebt(sc, r) },
		update: func(user string, id int64, r *http.Request) (any, error) { return s.updateDebt(user, id, r) },
		remove: s.store.DeleteDebt,
	})
	s.collection(mux, "pets", collectionHandlers{
		list:   func(sc store.Scope) (any, error) { return s.store.ListPets(sc) },
		create: func(sc store.Scope, r *http.Request) (any, error) { return s.createPet(sc, r) },
		update: func(user string, id int64, r *http.Request) (any, error) { return s.updatePet(user, id, r) },
		remove: s.store.DeletePet,
	})
	s.collection(mux, "life-events", collectionHandlers{
		list:   func(sc store.Scope) (any, error) { return s.store.ListLifeEvents(sc) },
		create: func(sc store.Scope, r *http.Request) (any, error) { return s.createLifeEvent(sc, r) },
		update: func(user string, id int64, r *http.Request) (any, error) { return s.updateLifeEvent(user, id, r) },
		remove: s.store.DeleteLifeEvent,
	})

	// The journal is scoped to a whole address book rather than to a contact,
	// so it is registered through its own helper.
	s.bookCollection(mux, "journal", bookCollectionHandlers{
		list:   func(b store.BookScope) (any, error) { return s.store.ListJournalEntries(b) },
		create: func(b store.BookScope, r *http.Request) (any, error) { return s.createJournalEntry(b, r) },
		update: func(user string, id int64, r *http.Request) (any, error) { return s.updateJournalEntry(user, id, r) },
		remove: s.store.DeleteJournalEntry,
	})

	mux.HandleFunc("POST "+b+"reminders/{id}/dismiss", s.handleDismissReminder)
	mux.HandleFunc("GET "+b+"reminders/upcoming", s.handleUpcoming)
	mux.HandleFunc("GET "+b+"tasks/open", s.handleOpenTasks)
	mux.HandleFunc("GET "+b+"relationships/graph", s.handleRelationshipGraph)
	mux.HandleFunc("GET "+b+"relationship-types", s.handleRelationshipTypes)
	mux.HandleFunc("GET "+b+"debts/balances", s.handleDebtBalances)
	mux.HandleFunc("GET "+b+"pet-species", s.handlePetSpecies)
	mux.HandleFunc("GET "+b+"life-event-kinds", s.handleLifeEventKinds)
	mux.HandleFunc("GET "+b+"timeline", s.handleTimeline)
	mux.HandleFunc("GET "+b+"summary", s.handleSummary)
	mux.HandleFunc("GET "+b+"contacts", s.handleContacts)
	mux.HandleFunc("POST "+b+"orphans/scan", s.handleScanOrphans)
	mux.HandleFunc("POST "+b+"orphans/purge", s.handlePurgeOrphans)
	mux.HandleFunc("POST "+b+"contacts/move", s.handleMoveContact)

	return httpx.CORS(auth.Middleware(s.validator, mux))
}

// collectionHandlers is the per entity wiring of the five CRUD routes.
type collectionHandlers struct {
	list   func(store.Scope) (any, error)
	create func(store.Scope, *http.Request) (any, error)
	update func(user string, id int64, r *http.Request) (any, error)
	remove func(user string, id int64) error
}

// collection registers GET/POST on the collection and PUT/DELETE on one item.
func (s *Server) collection(mux *http.ServeMux, name string, h collectionHandlers) {
	path := s.base + name

	mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		sc, err := s.scope(r)
		if err != nil {
			httpx.ErrorStatus(w, r, err)
			return
		}
		out, err := h.list(sc)
		s.respond(w, r, http.StatusOK, out, err)
	})

	mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
		sc, err := s.scope(r)
		if err != nil {
			httpx.ErrorStatus(w, r, err)
			return
		}
		out, err := h.create(sc, r)
		s.respond(w, r, http.StatusCreated, out, err)
	})

	mux.HandleFunc("PUT "+path+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		user, id, err := s.itemRef(r)
		if err != nil {
			httpx.ErrorStatus(w, r, err)
			return
		}
		out, err := h.update(user, id, r)
		s.respond(w, r, http.StatusOK, out, err)
	})

	mux.HandleFunc("DELETE "+path+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		user, id, err := s.itemRef(r)
		if err != nil {
			httpx.ErrorStatus(w, r, err)
			return
		}
		if err := h.remove(user, id); err != nil {
			httpx.ErrorStatus(w, r, translate(err))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// bookCollectionHandlers is the per entity wiring of the CRUD routes for a
// collection scoped to a whole address book rather than to a single contact.
type bookCollectionHandlers struct {
	list   func(store.BookScope) (any, error)
	create func(store.BookScope, *http.Request) (any, error)
	update func(user string, id int64, r *http.Request) (any, error)
	remove func(user string, id int64) error
}

// bookCollection registers GET/POST on the collection and PUT/DELETE on one
// item, scoped by address book. The journal is the collection that needs it:
// an entry belongs to a vault, not to one contact, so the `contact` query
// parameter that every other collection takes would be meaningless here.
func (s *Server) bookCollection(mux *http.ServeMux, name string, h bookCollectionHandlers) {
	path := s.base + name

	mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		b, err := s.bookScope(r)
		if err != nil {
			httpx.ErrorStatus(w, r, err)
			return
		}
		out, err := h.list(b)
		s.respond(w, r, http.StatusOK, out, err)
	})

	mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
		b, err := s.bookScope(r)
		if err != nil {
			httpx.ErrorStatus(w, r, err)
			return
		}
		out, err := h.create(b, r)
		s.respond(w, r, http.StatusCreated, out, err)
	})

	mux.HandleFunc("PUT "+path+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		user, id, err := s.itemRef(r)
		if err != nil {
			httpx.ErrorStatus(w, r, err)
			return
		}
		out, err := h.update(user, id, r)
		s.respond(w, r, http.StatusOK, out, err)
	})

	mux.HandleFunc("DELETE "+path+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		user, id, err := s.itemRef(r)
		if err != nil {
			httpx.ErrorStatus(w, r, err)
			return
		}
		if err := h.remove(user, id); err != nil {
			httpx.ErrorStatus(w, r, translate(err))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// respond writes the handler result, translating store errors into HTTP ones.
func (s *Server) respond(w http.ResponseWriter, r *http.Request, code int, out any, err error) {
	if err != nil {
		httpx.ErrorStatus(w, r, translate(err))
		return
	}
	httpx.WriteJSON(w, code, out)
}

// currentUser is the authenticated owner's graph id. It is the scoping key of
// every row, and it must never be the username, which can be empty.
func currentUser(r *http.Request) string {
	if u := auth.UserFrom(r); u != nil {
		return u.ID
	}
	return ""
}

// scope builds the (user, book, contact) triple from the request.
func (s *Server) scope(r *http.Request) (store.Scope, error) {
	sc := store.Scope{
		User:    currentUser(r),
		Book:    strings.TrimSpace(r.URL.Query().Get("book")),
		Contact: strings.TrimSpace(r.URL.Query().Get("contact")),
	}
	if sc.User == "" {
		return store.Scope{}, httpx.NewError(http.StatusUnauthorized, "unauthorized", "missing authenticated user")
	}
	if sc.Book == "" || sc.Contact == "" {
		return store.Scope{}, httpx.NewError(http.StatusBadRequest, "invalid_scope", "book and contact query parameters are required")
	}
	return sc, nil
}

// bookScope builds the (user, book) pair for the whole-vault views.
func (s *Server) bookScope(r *http.Request) (store.BookScope, error) {
	b := store.BookScope{
		User: currentUser(r),
		Book: strings.TrimSpace(r.URL.Query().Get("book")),
	}
	if b.User == "" {
		return store.BookScope{}, httpx.NewError(http.StatusUnauthorized, "unauthorized", "missing authenticated user")
	}
	if b.Book == "" {
		return store.BookScope{}, httpx.NewError(http.StatusBadRequest, "invalid_scope", "book query parameter is required")
	}
	return b, nil
}

// itemRef reads the owner and the row id of an item route.
func (s *Server) itemRef(r *http.Request) (string, int64, error) {
	user := currentUser(r)
	if user == "" {
		return "", 0, httpx.NewError(http.StatusUnauthorized, "unauthorized", "missing authenticated user")
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return "", 0, httpx.NewError(http.StatusBadRequest, "invalid_id", "invalid id")
	}
	return user, id, nil
}

// decode reads a JSON body into dst, reporting a malformed one as 400.
func decode(r *http.Request, dst any) error {
	if err := httpx.DecodeBody(r, dst); err != nil {
		return httpx.NewError(http.StatusBadRequest, "invalid_body", "malformed JSON body")
	}
	return nil
}

// translate maps store errors onto HTTP ones. Anything else stays a 500 and is
// logged by ErrorStatus without leaking its message.
func translate(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrNotFound):
		return httpx.NewError(http.StatusNotFound, "not_found", "not found")
	case errors.Is(err, store.ErrInvalid):
		return httpx.NewError(http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), "prm: "))
	default:
		return err
	}
}
