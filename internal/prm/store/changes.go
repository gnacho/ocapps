package store

import (
	"errors"
	"fmt"
	"strings"
)

// Change is one entry of the per address book change log: a row of the module
// that an offline client has not seen yet.
//
// Item is the row itself, in the same shape the collection endpoints return,
// and it is absent for a delete. It is not stored in the log: it is read at
// request time, so a client can never be handed a stale copy and the mobile
// payload cannot drift from the REST one.
type Change struct {
	Seq  int64  `json:"seq"`
	Kind string `json:"kind"`
	Op   string `json:"op"`
	ID   int64  `json:"id"`
	Item any    `json:"item,omitempty"`
}

// ChangePage is a window of the log. Next is the cursor to come back with: it
// advances past every entry of the window, including the ones that resolved to
// nothing, so a page can never be served twice.
type ChangePage struct {
	Changes []Change `json:"changes"`
	Next    int64    `json:"next"`
	More    bool     `json:"more"`
}

// Operations recorded in the log.
const (
	OpUpsert = "upsert"
	OpDelete = "delete"
)

// Wire names of the entities in the log. They are part of the client contract:
// an entry whose kind an older client does not know is skipped by the client,
// which is why they are stable strings and not a position in a list.
const (
	KindNote         = "note"
	KindDate         = "date"
	KindReminder     = "reminder"
	KindActivity     = "activity"
	KindTask         = "task"
	KindRelationship = "relationship"
	KindGift         = "gift"
	KindDebt         = "debt"
	KindPet          = "pet"
	KindLifeEvent    = "life_event"
	KindJournalEntry = "journal_entry"
)

// Page sizes of the change log. The default is what a phone asks for when it
// says nothing; the maximum caps how much one request can be made to render.
const (
	DefaultChangeLimit = 500
	MaxChangeLimit     = 1000
)

// Changes returns the entries of one address book past `since`, oldest first.
//
// Reading one row per entry is deliberate: the log stores no payload, and the
// lookups are by primary key on a page of at most MaxChangeLimit entries.
func (s *Store) Changes(bs BookScope, since int64, limit int) (ChangePage, error) {
	if err := bs.Validate(); err != nil {
		return ChangePage{}, err
	}
	switch {
	case limit <= 0:
		limit = DefaultChangeLimit
	case limit > MaxChangeLimit:
		limit = MaxChangeLimit
	}
	if since < 0 {
		since = 0
	}

	// One row more than asked for, to tell "the page is full" from "there is
	// more after it" without a second count query.
	rows, err := s.db.Query(
		`SELECT seq, kind, id, op FROM changes
		  WHERE user = ? AND book = ? AND seq > ?
		  ORDER BY seq
		  LIMIT ?`,
		bs.User, bs.Book, since, limit+1)
	if err != nil {
		return ChangePage{}, fmt.Errorf("prm: list changes: %w", err)
	}
	defer func() { _ = rows.Close() }()

	type entry struct {
		seq  int64
		kind string
		id   int64
		op   string
	}
	entries := make([]entry, 0, limit)
	for rows.Next() {
		var e entry
		if err := rows.Scan(&e.seq, &e.kind, &e.id, &e.op); err != nil {
			return ChangePage{}, fmt.Errorf("prm: scan change: %w", err)
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return ChangePage{}, fmt.Errorf("prm: list changes: %w", err)
	}

	more := len(entries) > limit
	if more {
		entries = entries[:limit]
	}

	page := ChangePage{Changes: make([]Change, 0, len(entries)), Next: since, More: more}
	for _, e := range entries {
		// The cursor moves even when the entry resolves to nothing, otherwise
		// one unreadable row would make the client ask for the same page for
		// ever.
		page.Next = e.seq
		if e.op == OpDelete {
			page.Changes = append(page.Changes, Change{Seq: e.seq, Kind: e.kind, Op: OpDelete, ID: e.id})
			continue
		}
		item, err := s.changeItem(bs.User, e.kind, e.id)
		switch {
		case errors.Is(err, ErrNotFound):
			// The row went away between the log read and this one, or it
			// belongs to the other end of a move. The delete entry that
			// follows carries the news.
			continue
		case errors.Is(err, ErrInvalid):
			// A kind this build does not know: a downgrade over a database
			// written by a newer one. Skipping keeps the sync going.
			continue
		case err != nil:
			return ChangePage{}, err
		}
		page.Changes = append(page.Changes, Change{Seq: e.seq, Kind: e.kind, Op: OpUpsert, ID: e.id, Item: item})
	}
	return page, nil
}

// LatestChange is the highest sequence number of an address book, which is
// where a client that does not want the history starts from. Zero means the
// book has no state yet.
func (s *Store) LatestChange(bs BookScope) (int64, error) {
	if err := bs.Validate(); err != nil {
		return 0, err
	}
	var seq int64
	err := s.db.QueryRow(
		`SELECT coalesce(max(seq), 0) FROM changes WHERE user = ? AND book = ?`,
		bs.User, bs.Book).Scan(&seq)
	if err != nil {
		return 0, fmt.Errorf("prm: latest change: %w", err)
	}
	return seq, nil
}

// changeItem reads the current row an upsert entry points at, with the same
// accessors the collection endpoints use so that both serve the same JSON.
func (s *Store) changeItem(user, kind string, id int64) (any, error) {
	switch kind {
	case KindNote:
		return wrap(s.GetNote(user, id))
	case KindDate:
		return wrap(s.GetDate(user, id))
	case KindReminder:
		return wrap(s.GetReminder(user, id))
	case KindActivity:
		return wrap(s.GetActivity(user, id))
	case KindTask:
		return wrap(s.GetTask(user, id))
	case KindRelationship:
		// Stored direction, not flipped: the client keeps the row as the
		// server holds it and renders both ends itself.
		return wrap(s.GetRelationship(user, id, ""))
	case KindGift:
		return wrap(s.GetGift(user, id))
	case KindDebt:
		return wrap(s.GetDebt(user, id))
	case KindPet:
		return wrap(s.GetPet(user, id))
	case KindLifeEvent:
		return wrap(s.GetLifeEvent(user, id))
	case KindJournalEntry:
		return wrap(s.GetJournalEntry(user, id))
	default:
		return nil, fmt.Errorf("%w: unknown change kind %q", ErrInvalid, strings.TrimSpace(kind))
	}
}

// wrap turns a typed getter result into the untyped pair changeItem returns,
// so the switch above stays one line per kind.
func wrap[T any](v T, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return v, nil
}
