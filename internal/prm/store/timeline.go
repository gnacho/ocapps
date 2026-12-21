package store

import (
	"fmt"
)

// Timeline entry kinds.
const (
	TimelineNote          = "note"
	TimelineActivity      = "activity"
	TimelineTaskCompleted = "task_completed"
	TimelineLifeEvent     = "life_event"
	TimelineJournal       = "journal"
)

// TimelineEntry is one event in the merged history of a contact. It is a
// read-only projection: editing goes through the entity's own endpoint, which
// is why the entry carries its source kind and id.
type TimelineEntry struct {
	Kind  string `json:"kind"`
	ID    int64  `json:"id"`
	At    int64  `json:"at"`
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
	Meta  string `json:"meta,omitempty"`
}

// TimelineCursor points at the last entry of a page. An entry is identified by
// the triple (at, kind, id) because ids are only unique inside their own
// table, so (at, id) alone could hide or repeat an entry when two sources
// share a timestamp.
type TimelineCursor struct {
	At   int64  `json:"at"`
	Kind string `json:"kind"`
	ID   int64  `json:"id"`
}

// TimelinePage is a page of entries plus the cursor to continue from, nil when
// the history is exhausted.
type TimelinePage struct {
	Entries []TimelineEntry `json:"entries"`
	Next    *TimelineCursor `json:"next"`
}

// timelineQuery merges the sources that represent something that happened:
// notes as they were written, activities as they were logged, tasks as they
// were completed, the life events this contact was at and the journal entries
// that mention them. Important dates are deliberately absent: they are a
// recurring property of the contact, not a point in its history, and they have
// their own panel.
//
// Three of the sources are reached through a child table rather than a contact
// column, because none of them belongs to one contact: a life event is shared
// by its participants, a journal entry is about a day, and since 007 (#144) an
// activity names everybody who was there. `at` of the last two is the derived
// sort key of their civil date, which is why it can sit in the same ordering as
// a real timestamp.
const timelineQuery = `
	SELECT 'note' AS kind, id, created_at AS at, title, body, emotion AS meta
	  FROM notes
	 WHERE user = ? AND book = ? AND contact = ?
	UNION ALL
	SELECT 'activity' AS kind, a.id, a.happened_at AS at, a.summary AS title, a.description AS body, a.kind AS meta
	  FROM activities a
	 WHERE a.user = ? AND a.book = ?
	   AND EXISTS (SELECT 1 FROM activity_participants p
	                WHERE p.activity_id = a.id AND p.contact = ?)
	UNION ALL
	SELECT 'task_completed' AS kind, id, completed_at AS at, title, description AS body, '' AS meta
	  FROM tasks
	 WHERE user = ? AND book = ? AND contact = ? AND completed_at IS NOT NULL
	UNION ALL
	SELECT 'life_event' AS kind, e.id, e.at AS at, e.title, e.description AS body, e.type AS meta
	  FROM life_events e
	 WHERE e.user = ? AND e.book = ?
	   AND EXISTS (SELECT 1 FROM life_event_participants p
	                WHERE p.event_id = e.id AND p.contact = ?)
	UNION ALL
	SELECT 'journal' AS kind, j.id, j.at AS at, j.title, j.body, COALESCE(j.mood, '') AS meta
	  FROM journal_entries j
	 WHERE j.user = ? AND j.book = ?
	   AND EXISTS (SELECT 1 FROM journal_entry_contacts m
	                WHERE m.entry_id = j.id AND m.contact = ?)
`

// Timeline returns one page of the merged history of a contact, newest first.
// A limit of 0 falls back to 50, and anything above 200 is capped: the page is
// assembled from five sources, so an unbounded limit would read the whole
// history of the contact into memory.
func (s *Store) Timeline(sc Scope, cursor *TimelineCursor, limit int) (TimelinePage, error) {
	if err := sc.Validate(); err != nil {
		return TimelinePage{}, err
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}

	args := []any{
		sc.User, sc.Book, sc.Contact,
		sc.User, sc.Book, sc.Contact,
		sc.User, sc.Book, sc.Contact,
		sc.User, sc.Book, sc.Contact,
		sc.User, sc.Book, sc.Contact,
	}
	query := `SELECT kind, id, at, title, body, meta FROM (` + timelineQuery + `)`
	if cursor != nil {
		// Row value comparison keeps the keyset pagination in one indexed
		// predicate instead of an OFFSET that would drift as entries are added.
		query += ` WHERE (at, kind, id) < (?, ?, ?)`
		args = append(args, cursor.At, cursor.Kind, cursor.ID)
	}
	// One extra row tells us whether there is a further page without a second
	// count query.
	query += ` ORDER BY at DESC, kind DESC, id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return TimelinePage{}, fmt.Errorf("prm: timeline: %w", err)
	}
	defer func() { _ = rows.Close() }()

	entries := make([]TimelineEntry, 0, limit)
	for rows.Next() {
		var e TimelineEntry
		if err := rows.Scan(&e.Kind, &e.ID, &e.At, &e.Title, &e.Body, &e.Meta); err != nil {
			return TimelinePage{}, fmt.Errorf("prm: scan timeline entry: %w", err)
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return TimelinePage{}, fmt.Errorf("prm: timeline: %w", err)
	}

	page := TimelinePage{Entries: entries}
	if len(entries) > limit {
		last := entries[limit-1]
		page.Entries = entries[:limit]
		page.Next = &TimelineCursor{At: last.At, Kind: last.Kind, ID: last.ID}
	}
	return page, nil
}
