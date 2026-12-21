package store

import (
	"database/sql"
	"fmt"
)

// ContactSummary is the per-contact digest the app overlays on the CardDAV
// list: how long since the last encounter, what is coming up and how much is
// pending. The contact's name is NOT here on purpose: it lives in the vCard,
// and duplicating it would mean two sources of truth drifting apart.
type ContactSummary struct {
	Contact        string `json:"contact"`
	LastActivityAt *int64 `json:"last_activity_at"`
	NextReminderAt *int64 `json:"next_reminder_at"`
	OpenTasks      int    `json:"open_tasks"`
	Notes          int    `json:"notes"`
	Activities     int    `json:"activities"`
	Relationships  int    `json:"relationships"`
	GiftIdeas      int    `json:"gift_ideas"`
	OpenDebts      int    `json:"open_debts"`
	Pets           int    `json:"pets"`
	LifeEvents     int    `json:"life_events"`
	JournalEntries int    `json:"journal_entries"`
}

// BookSummary answers for a whole address book (a vault) in one round trip.
type BookSummary struct {
	Book     string                     `json:"book"`
	Contacts map[string]*ContactSummary `json:"contacts"`
}

// Summary aggregates the PRM state of an address book, keyed by contact UID.
// Only contacts with some state appear: the app joins this against the CardDAV
// list, so a contact with nothing recorded simply has no entry.
func (s *Store) Summary(b BookScope) (BookSummary, error) {
	if err := b.Validate(); err != nil {
		return BookSummary{}, err
	}
	out := BookSummary{Book: b.Book, Contacts: map[string]*ContactSummary{}}

	entry := func(contact string) *ContactSummary {
		if c, ok := out.Contacts[contact]; ok {
			return c
		}
		c := &ContactSummary{Contact: contact}
		out.Contacts[contact] = c
		return c
	}

	// Activities: last encounter and how many were logged.
	//
	// Counted per participant, not per owner (007). "You have not talked to X
	// in five months" has to count the lunch X was at, whoever it was filed
	// under, or it reports a silence that did not happen. The owner is among
	// the participants by schema, so a one-person activity still counts once.
	rows, err := s.db.Query(
		`SELECT p.contact, MAX(a.happened_at), COUNT(*)
		   FROM activity_participants p
		   JOIN activities a ON a.id = p.activity_id
		  WHERE a.user = ? AND a.book = ? GROUP BY p.contact`, b.User, b.Book)
	if err != nil {
		return BookSummary{}, fmt.Errorf("prm: summary activities: %w", err)
	}
	for rows.Next() {
		var contact string
		var last sql.NullInt64
		var count int
		if err := rows.Scan(&contact, &last, &count); err != nil {
			_ = rows.Close()
			return BookSummary{}, fmt.Errorf("prm: summary activities: %w", err)
		}
		c := entry(contact)
		c.LastActivityAt = int64Ptr(last)
		c.Activities = count
	}
	if err := closeRows(rows); err != nil {
		return BookSummary{}, fmt.Errorf("prm: summary activities: %w", err)
	}

	// Reminders: the soonest pending occurrence.
	rows, err = s.db.Query(
		`SELECT contact, MIN(next_at) FROM reminders
		  WHERE user = ? AND book = ? AND next_at IS NOT NULL GROUP BY contact`, b.User, b.Book)
	if err != nil {
		return BookSummary{}, fmt.Errorf("prm: summary reminders: %w", err)
	}
	for rows.Next() {
		var contact string
		var next sql.NullInt64
		if err := rows.Scan(&contact, &next); err != nil {
			_ = rows.Close()
			return BookSummary{}, fmt.Errorf("prm: summary reminders: %w", err)
		}
		entry(contact).NextReminderAt = int64Ptr(next)
	}
	if err := closeRows(rows); err != nil {
		return BookSummary{}, fmt.Errorf("prm: summary reminders: %w", err)
	}

	// Open tasks.
	if err := s.countInto(b, `SELECT contact, COUNT(*) FROM tasks
	        WHERE user = ? AND book = ? AND completed_at IS NULL GROUP BY contact`,
		func(c *ContactSummary, n int) { c.OpenTasks = n }, entry); err != nil {
		return BookSummary{}, err
	}

	// Notes.
	if err := s.countInto(b, `SELECT contact, COUNT(*) FROM notes
	        WHERE user = ? AND book = ? GROUP BY contact`,
		func(c *ContactSummary, n int) { c.Notes = n }, entry); err != nil {
		return BookSummary{}, err
	}

	// Relationships. A row counts for the contact at each of its two ends, so
	// the book is scoped once in a CTE and the two ends are then unioned: the
	// aggregate stays a plain "contact, count" with the same two parameters
	// every other counter here takes.
	if err := s.countInto(b, `WITH scoped AS (
	            SELECT contact, other_contact FROM relationships WHERE user = ? AND book = ?
	        )
	        SELECT contact, COUNT(*) FROM (
	            SELECT contact FROM scoped
	            UNION ALL
	            SELECT other_contact AS contact FROM scoped WHERE other_contact IS NOT NULL
	        ) GROUP BY contact`,
		func(c *ContactSummary, n int) { c.Relationships = n }, entry); err != nil {
		return BookSummary{}, err
	}

	// Gift ideas, not gifts. A count of everything ever given is history and
	// belongs on the contact's own page; an idea still pending is the thing
	// worth surfacing next to a name when a birthday is coming.
	if err := s.countInto(b, `SELECT contact, COUNT(*) FROM gifts
	        WHERE user = ? AND book = ? AND status = 'idea' GROUP BY contact`,
		func(c *ContactSummary, n int) { c.GiftIdeas = n }, entry); err != nil {
		return BookSummary{}, err
	}

	// Outstanding debts, counted and not totalled. A single number cannot
	// total debts in two currencies without inventing a rate, and summing the
	// two directions into a net would report zero for an account with two open
	// debts in it. The amounts are read per currency from DebtBalances.
	if err := s.countInto(b, `SELECT contact, COUNT(*) FROM debts
	        WHERE user = ? AND book = ? AND status = 'outstanding' GROUP BY contact`,
		func(c *ContactSummary, n int) { c.OpenDebts = n }, entry); err != nil {
		return BookSummary{}, err
	}

	// Pets.
	if err := s.countInto(b, `SELECT contact, COUNT(*) FROM pets
	        WHERE user = ? AND book = ? GROUP BY contact`,
		func(c *ContactSummary, n int) { c.Pets = n }, entry); err != nil {
		return BookSummary{}, err
	}

	// Life events the contact was at. Counted through the participants, so an
	// event with four people in it counts once for each of them: it is one
	// event, and it is in four histories.
	if err := s.countInto(b, `SELECT p.contact, COUNT(*) FROM life_event_participants p
	        JOIN life_events e ON e.id = p.event_id
	        WHERE e.user = ? AND e.book = ? AND p.contact IS NOT NULL
	        GROUP BY p.contact`,
		func(c *ContactSummary, n int) { c.LifeEvents = n }, entry); err != nil {
		return BookSummary{}, err
	}

	// Journal entries that mention the contact. Entries that mention nobody,
	// which is most of them, are in no contact's summary: the journal is read
	// from the journal.
	if err := s.countInto(b, `SELECT m.contact, COUNT(*) FROM journal_entry_contacts m
	        JOIN journal_entries j ON j.id = m.entry_id
	        WHERE j.user = ? AND j.book = ?
	        GROUP BY m.contact`,
		func(c *ContactSummary, n int) { c.JournalEntries = n }, entry); err != nil {
		return BookSummary{}, err
	}

	return out, nil
}

// countInto runs a "contact, count" aggregate and folds it into the summary.
func (s *Store) countInto(b BookScope, query string, set func(*ContactSummary, int), entry func(string) *ContactSummary) error {
	rows, err := s.db.Query(query, b.User, b.Book)
	if err != nil {
		return fmt.Errorf("prm: summary counts: %w", err)
	}
	for rows.Next() {
		var contact string
		var n int
		if err := rows.Scan(&contact, &n); err != nil {
			_ = rows.Close()
			return fmt.Errorf("prm: summary counts: %w", err)
		}
		set(entry(contact), n)
	}
	if err := closeRows(rows); err != nil {
		return fmt.Errorf("prm: summary counts: %w", err)
	}
	return nil
}

// closeRows reports the iteration error and the close error as one.
func closeRows(rows *sql.Rows) error {
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	return rows.Close()
}
