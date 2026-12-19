package api

import (
	"net/http"

	"github.com/gnacho/ocapps/internal/common/httpx"
)

// The change log is how a client that keeps an offline copy of the module
// finds out what moved: one request per address book instead of walking every
// contact of it. The collection endpoints answer "what is there"; these two
// answer "what is different since I last asked".

// handleChanges serves a page of the change log of one address book.
//
// `since` is the cursor the client stored from the previous page, zero on a
// first sync, which returns the whole current state and not only the recent
// activity: the log carries an entry per existing row, so there is no separate
// bootstrap endpoint to get wrong.
func (s *Server) handleChanges(w http.ResponseWriter, r *http.Request) {
	b, err := s.bookScope(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	q := r.URL.Query()
	out, err := s.store.Changes(b, intQuery(q.Get("since"), 0), int(intQuery(q.Get("limit"), 0)))
	s.respond(w, r, http.StatusOK, out, err)
}

// handleLatestChange returns the newest cursor of an address book.
//
// It is also how a client tells whether the module is deployed at all: the
// route answers 404 when it is not there, so the client can fall back to plain
// CardDAV instead of showing an error.
func (s *Server) handleLatestChange(w http.ResponseWriter, r *http.Request) {
	b, err := s.bookScope(r)
	if err != nil {
		httpx.ErrorStatus(w, r, err)
		return
	}
	seq, err := s.store.LatestChange(b)
	s.respond(w, r, http.StatusOK, latestChange{Seq: seq, Next: seq}, err)
}

// latestChange carries the cursor twice: `seq` reads as what it is, and `next`
// is the name the paging response uses, so a client can store either field
// without special casing this route.
type latestChange struct {
	Seq  int64 `json:"seq"`
	Next int64 `json:"next"`
}
