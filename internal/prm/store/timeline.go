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
// were completed, life events as they occurred and journal entries that
// mention the contact. Important dates are deliberately absent: they are a
// recurring property of the contact, not a point in its history, and they have
// their own panel.
//
// A life event's partial date produces its instant from the stored parts,
// defaulting a missing month or day to the first of January / the first of the
// month: an event known only as "2019" sorts at the start of that year, and
// the client still renders "2019" from the columns. The instant is only a sort
// key, so the missing precision is never invented as a date.
const timelineQuery = `
	SELECT 'note' AS kind, id, created_at AS at, title, body, emotion AS meta
	  FROM notes
	 WHERE user = ? AND book = ? AND contact = ?
	UNION ALL
	SELECT 'activity' AS kind, id, happened_at AS at, summary AS title, description AS body, kind AS meta
	  FROM activities
	 WHERE user = ? AND book = ? AND contact = ?
	UNION ALL
	SELECT 'task_completed' AS kind, id, completed_at AS at, title, description AS body, '' AS meta
	  FROM tasks
	 WHERE user = ? AND book = ? AND contact = ? AND completed_at IS NOT NULL
	UNION ALL
	SELECT 'life_event' AS kind, id,
	       CAST(strftime('%s', printf('%04d-%02d-%02d', year, COALESCE(month, 1), COALESCE(day, 1))) AS INTEGER) AS at,
	       title, description AS body, kind AS meta
	  FROM life_events
	 WHERE user = ? AND book = ? AND contact = ?
	UNION ALL
	SELECT 'journal' AS kind, je.id,
	       CAST(strftime('%s', printf('%04d-%02d-%02d', je.year, je.month, je.day)) AS INTEGER) AS at,
	       je.title, je.body, '' AS meta
	  FROM journal_entries je
	  JOIN journal_mentions jm ON jm.entry_id = je.id
	 WHERE je.user = ? AND je.book = ? AND jm.contact = ?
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
		sc.User, sc.Book, sc.Contact, // notes
		sc.User, sc.Book, sc.Contact, // activities
		sc.User, sc.Book, sc.Contact, // tasks
		sc.User, sc.Book, sc.Contact, // life events
		sc.User, sc.Book, sc.Contact, // journal mentions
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
