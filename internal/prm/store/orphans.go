package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// Orphan is PRM state whose contact no longer exists in the address book.
// They appear because the contact lives in CardDAV and can be deleted by any
// client (a phone, Thunderbird) that knows nothing about this module. Rather
// than deleting silently on a failed lookup, which would turn one unreachable
// server into data loss, orphans are reported and purged on request.
type Orphan struct {
	Contact         string `json:"contact"`
	Notes           int    `json:"notes"`
	Dates           int    `json:"dates"`
	Reminders       int    `json:"reminders"`
	Activities      int    `json:"activities"`
	Tasks           int    `json:"tasks"`
	Relationships   int    `json:"relationships"`
	Gifts           int    `json:"gifts"`
	Debts           int    `json:"debts"`
	Pets            int    `json:"pets"`
	LifeEvents      int    `json:"life_events"`
	JournalMentions int    `json:"journal_mentions"`

	// ActivityGuests counts being named in somebody else's activity. A
	// contact's own encounters are in Activities; this is the lunch that was
	// filed under another guest.
	ActivityGuests int `json:"activity_guests"`
}

// prmTables are the tables scoped by (user, book, contact). Purging a contact
// means deleting from all of them.
//
// Three tables are NOT in the list, and each one has a companion statement
// wherever this list is looped over:
//
//   - `relationships` names a contact in two columns, so being in the list
//     would silently match only one of its two ends.
//   - `life_event_participants` and `journal_entry_contacts` have no `user`,
//     `book` or `updated_at` of their own: they reach them through their
//     parent, which is what makes a life event shared and a journal entry
//     about a day rather than about a person.
var prmTables = []string{
	"notes", "important_dates", "reminders", "activities", "tasks",
	"gifts", "debts", "pets",
}

// contactRef is a child table that names a contact through a parent row, which
// is the parent that carries the (user, book) scope.
//
// `into` picks the counter this table reports into. It is a function and not a
// position in a parallel slice because that is what this used to be: adding
// `activity_participants` to the list without adding a third counter in the
// same order panicked with an index out of range, and nothing in the types said
// the two lists had to agree. Now a table cannot be registered without saying
// where it counts.
type contactRef struct {
	table, parent, fk string

	// extra narrows the count and the purge to the rows that can be removed
	// without taking the parent with them. Empty for tables where every row is
	// such a row.
	extra string

	into func(*Orphan) *int
}

var contactRefs = []contactRef{
	{table: "life_event_participants", parent: "life_events", fk: "event_id",
		into: func(o *Orphan) *int { return &o.LifeEvents }},
	{table: "journal_entry_contacts", parent: "journal_entries", fk: "entry_id",
		into: func(o *Orphan) *int { return &o.JournalMentions }},

	// An activity's own contact is among its participants (007), and
	// `activities` is already counted by UID in prmTables, so counting every
	// participant row here would count a contact's own encounters twice. What
	// belongs to this list is the other case: being named in somebody else's
	// activity, which is a row a purge removes while the activity stays.
	{table: "activity_participants", parent: "activities", fk: "activity_id",
		extra: ` AND EXISTS (SELECT 1 FROM activities a
		                      WHERE a.id = activity_id AND a.contact <> activity_participants.contact)`,
		into: func(o *Orphan) *int { return &o.ActivityGuests }},
}

// inBook is the predicate that scopes a child table to one address book
// through its parent.
func inBook(ref contactRef) string {
	return ` ` + ref.fk + ` IN (SELECT id FROM ` + ref.parent + ` WHERE user = ? AND book = ?)` + ref.extra
}

// Contacts lists every contact UID with some PRM state in an address book.
func (s *Store) Contacts(b BookScope) ([]string, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}
	var union []string
	args := make([]any, 0, len(prmTables)*2+4)
	for _, t := range prmTables {
		union = append(union, `SELECT contact FROM `+t+` WHERE user = ? AND book = ?`)
		args = append(args, b.User, b.Book)
	}
	// Both ends of a relationship count as a contact with state, or deleting
	// the contact that was only ever somebody else's "other" would go unseen.
	union = append(union,
		`SELECT contact FROM relationships WHERE user = ? AND book = ?`,
		`SELECT other_contact FROM relationships WHERE user = ? AND book = ? AND other_contact IS NOT NULL`)
	args = append(args, b.User, b.Book, b.User, b.Book)

	// A participant of a life event and a contact a journal entry mentions are
	// references like any other: a UID deleted from CardDAV leaves them
	// pointing at nothing, and a scan that skipped them would report a clean
	// book while a wedding still names the person who is gone.
	for _, ref := range contactRefs {
		union = append(union,
			`SELECT contact FROM `+ref.table+` WHERE contact IS NOT NULL AND`+inBook(ref))
		args = append(args, b.User, b.Book)
	}

	rows, err := s.db.Query(strings.Join(union, " UNION ")+` ORDER BY contact`, args...)
	if err != nil {
		return nil, fmt.Errorf("prm: list contacts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]string, 0, 16)
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, fmt.Errorf("prm: list contacts: %w", err)
		}
		out = append(out, uid)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("prm: list contacts: %w", err)
	}
	return out, nil
}

// Orphans returns the PRM state of an address book whose contact UID is not in
// `alive`, the list of UIDs the caller just read from CardDAV.
//
// An empty `alive` is refused: it is indistinguishable from a failed CardDAV
// read, and answering "everything is an orphan" to that would invite a purge
// that wipes the whole vault.
func (s *Store) Orphans(b BookScope, alive []string) ([]Orphan, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}
	if len(alive) == 0 {
		return nil, fmt.Errorf("%w: the list of existing contacts cannot be empty", ErrInvalid)
	}
	known := make(map[string]bool, len(alive))
	for _, uid := range alive {
		known[uid] = true
	}
	contacts, err := s.Contacts(b)
	if err != nil {
		return nil, err
	}

	out := make([]Orphan, 0)
	for _, uid := range contacts {
		if known[uid] {
			continue
		}
		o, err := s.countsOf(b, uid)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, nil
}

// countsOf returns how many rows of each kind a contact has, as the Orphan
// the caller reports. The counters are addressed by name rather than by index
// so that adding a table cannot silently shift them.
func (s *Store) countsOf(b BookScope, contact string) (Orphan, error) {
	o := Orphan{Contact: contact}
	into := map[string]*int{
		"notes":           &o.Notes,
		"important_dates": &o.Dates,
		"reminders":       &o.Reminders,
		"activities":      &o.Activities,
		"tasks":           &o.Tasks,
		"gifts":           &o.Gifts,
		"debts":           &o.Debts,
		"pets":            &o.Pets,
	}
	for _, t := range prmTables {
		dst, ok := into[t]
		if !ok {
			return o, fmt.Errorf("prm: count %s: no counter for that table", t)
		}
		if err := s.db.QueryRow(
			`SELECT COUNT(*) FROM `+t+` WHERE user = ? AND book = ? AND contact = ?`,
			b.User, b.Book, contact).Scan(dst); err != nil {
			return o, fmt.Errorf("prm: count %s: %w", t, err)
		}
	}
	// A relationship counts for the contact at either of its two ends.
	if err := s.db.QueryRow(
		`SELECT COUNT(*) FROM relationships
		  WHERE user = ? AND book = ? AND (contact = ? OR other_contact = ?)`,
		b.User, b.Book, contact, contact).Scan(&o.Relationships); err != nil {
		return o, fmt.Errorf("prm: count relationships: %w", err)
	}
	// The child tables count their own rows, not their parents': what a purge
	// removes from a life event is one participant, and the event itself only
	// goes if that was the last one.
	for _, ref := range contactRefs {
		if err := s.db.QueryRow(
			`SELECT COUNT(*) FROM `+ref.table+` WHERE contact = ? AND`+inBook(ref),
			contact, b.User, b.Book).Scan(ref.into(&o)); err != nil {
			return o, fmt.Errorf("prm: count %s: %w", ref.table, err)
		}
	}
	return o, nil
}

// PurgeContacts deletes every PRM row of the given contacts in one
// transaction. It returns how many rows were removed in total.
func (s *Store) PurgeContacts(b BookScope, contacts []string) (int64, error) {
	if err := b.Validate(); err != nil {
		return 0, err
	}
	if len(contacts) == 0 {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("prm: purge: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var total int64
	for _, t := range prmTables {
		for _, uid := range contacts {
			res, err := tx.Exec(
				`DELETE FROM `+t+` WHERE user = ? AND book = ? AND contact = ?`,
				b.User, b.Book, uid)
			if err != nil {
				return 0, fmt.Errorf("prm: purge %s: %w", t, err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return 0, fmt.Errorf("prm: purge %s: %w", t, err)
			}
			total += n
		}
	}
	// A relationship dies with either of its ends: the surviving contact would
	// otherwise keep a link to a vCard that no longer exists.
	for _, uid := range contacts {
		res, err := tx.Exec(
			`DELETE FROM relationships
			  WHERE user = ? AND book = ? AND (contact = ? OR other_contact = ?)`,
			b.User, b.Book, uid, uid)
		if err != nil {
			return 0, fmt.Errorf("prm: purge relationships: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("prm: purge relationships: %w", err)
		}
		total += n
	}

	// The child tables lose the rows that name the purged contact, and the two
	// of them part company here.
	//
	// A life event needs at least one participant, so an event whose last
	// participant has just gone is unreachable from every page and is removed
	// with them. An event that still has somebody at it stays, with one fewer
	// name: the wedding happened, and the guest list is now shorter.
	//
	// A journal entry needs nobody at all. Losing a mention loses the link to
	// that contact's timeline and nothing else: the entry is somebody's
	// writing about a day, and deleting it because the person it named is gone
	// would be the module destroying a diary to tidy up an index.
	for _, ref := range contactRefs {
		for _, uid := range contacts {
			res, err := tx.Exec(
				`DELETE FROM `+ref.table+` WHERE contact = ? AND`+inBook(ref),
				uid, b.User, b.Book)
			if err != nil {
				return 0, fmt.Errorf("prm: purge %s: %w", ref.table, err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return 0, fmt.Errorf("prm: purge %s: %w", ref.table, err)
			}
			total += n
		}
	}
	res, err := tx.Exec(
		`DELETE FROM life_events
		  WHERE user = ? AND book = ?
		    AND NOT EXISTS (SELECT 1 FROM life_event_participants p WHERE p.event_id = life_events.id)`,
		b.User, b.Book)
	if err != nil {
		return 0, fmt.Errorf("prm: purge empty life events: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("prm: purge empty life events: %w", err)
	}
	total += n

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("prm: purge: %w", err)
	}
	return total, nil
}

// MoveContact repoints the PRM state of a contact to another address book or
// UID. It is what keeps the history attached when a contact is moved between
// vaults, which otherwise would read as a delete plus an empty new contact.
func (s *Store) MoveContact(user string, from Scope, to Scope) (int64, error) {
	if strings.TrimSpace(user) == "" {
		return 0, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	from.User, to.User = user, user
	if err := from.Validate(); err != nil {
		return 0, err
	}
	if err := to.Validate(); err != nil {
		return 0, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("prm: move contact: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var total int64
	for _, t := range prmTables {
		res, err := tx.Exec(
			`UPDATE `+t+` SET book = ?, contact = ?, updated_at = ?
			  WHERE user = ? AND book = ? AND contact = ?`,
			to.Book, to.Contact, s.nowUnix(), user, from.Book, from.Contact)
		if err != nil {
			return 0, fmt.Errorf("prm: move contact in %s: %w", t, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("prm: move contact in %s: %w", t, err)
		}
		total += n
	}

	// Relationships, where the contact can sit in either column.
	//
	// Within one address book both ends are repointed, so a renamed UID keeps
	// its family. Across books only the links to a free text name travel: the
	// other end stays behind, and a vault is a closed world, so dragging the
	// pair along would create an edge between two books. Those rows are left
	// where they are rather than deleted, and the contact that left shows up
	// in the origin book's orphan scan, which is visible and reversible.
	relUpdates := []struct {
		sql  string
		args []any
	}{
		{`UPDATE relationships SET book = ?, contact = ?, updated_at = ?
		   WHERE user = ? AND book = ? AND contact = ?` + sameBookOnly(from, to, "other_contact"),
			[]any{to.Book, to.Contact, s.nowUnix(), user, from.Book, from.Contact}},
		{`UPDATE relationships SET book = ?, other_contact = ?, updated_at = ?
		   WHERE user = ? AND book = ? AND other_contact = ?` + sameBookOnly(from, to, "contact"),
			[]any{to.Book, to.Contact, s.nowUnix(), user, from.Book, from.Contact}},
	}
	for _, u := range relUpdates {
		res, err := tx.Exec(u.sql, u.args...)
		if err != nil {
			return 0, fmt.Errorf("prm: move contact in relationships: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("prm: move contact in relationships: %w", err)
		}
		total += n
	}

	// Life event participants and journal mentions.
	//
	// Only within one address book, for the reason relationships give: the
	// parent row belongs to the origin book and may name people who are still
	// in it, so following the contact across books would drag an event out of
	// the vault it happened in. Those rows stay where they are and surface in
	// the origin book's orphan scan, which is visible and reversible.
	//
	// UPDATE OR IGNORE and then a delete, rather than a plain update, because
	// of the unique index: moving a UID onto one that is already at the same
	// event would violate it and fail the whole move. The row that cannot move
	// is then removed, since the fact it carried is already recorded by the row
	// that was in the way.
	if from.Book == to.Book {
		for _, ref := range contactRefs {
			moved, err := execCount(tx,
				`UPDATE OR IGNORE `+ref.table+` SET contact = ? WHERE contact = ? AND`+inBook(ref),
				to.Contact, from.Contact, user, from.Book)
			if err != nil {
				return 0, fmt.Errorf("prm: move contact in %s: %w", ref.table, err)
			}
			total += moved
			if _, err := execCount(tx,
				`DELETE FROM `+ref.table+` WHERE contact = ? AND`+inBook(ref),
				from.Contact, user, from.Book); err != nil {
				return 0, fmt.Errorf("prm: move contact in %s: %w", ref.table, err)
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("prm: move contact: %w", err)
	}
	return total, nil
}

// execCount runs a statement and reports how many rows it touched.
func execCount(tx *sql.Tx, query string, args ...any) (int64, error) {
	res, err := tx.Exec(query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// sameBookOnly adds the clause that keeps a cross book move from dragging the
// other end of a relationship into a different address book. Moving within one
// book adds nothing.
func sameBookOnly(from, to Scope, otherEnd string) string {
	if from.Book == to.Book {
		return ""
	}
	if otherEnd == "contact" {
		// The row is being moved by its `other_contact`; its `contact` end
		// cannot follow, so there is nothing safe to move.
		return " AND 0"
	}
	return " AND other_contact IS NULL"
}
