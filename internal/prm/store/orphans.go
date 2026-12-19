package store

import (
	"fmt"
	"strings"
)

// Orphan is PRM state whose contact no longer exists in the address book.
// They appear because the contact lives in CardDAV and can be deleted by any
// client (a phone, Thunderbird) that knows nothing about this module. Rather
// than deleting silently on a failed lookup, which would turn one unreachable
// server into data loss, orphans are reported and purged on request.
type Orphan struct {
	Contact       string `json:"contact"`
	Notes         int    `json:"notes"`
	Dates         int    `json:"dates"`
	Reminders     int    `json:"reminders"`
	Activities    int    `json:"activities"`
	Tasks         int    `json:"tasks"`
	Relationships int    `json:"relationships"`
	Gifts         int    `json:"gifts"`
	Debts         int    `json:"debts"`
	Pets          int    `json:"pets"`
	LifeEvents    int    `json:"life_events"`
	Mentions      int    `json:"mentions"`
}

// prmTables are the tables scoped by (user, book, contact). Purging a contact
// means deleting from all of them.
//
// `relationships` is NOT one of them: it names a contact in two columns, so
// every loop over prmTables has a companion statement for it. Adding it here
// would silently match only one of its two ends.
var prmTables = []string{
	"notes", "important_dates", "reminders", "activities", "tasks",
	"gifts", "debts", "pets", "life_events",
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
	// A journal mention counts too: a contact that only ever appears as
	// somebody named in a journal entry still has state, joined through the
	// entry that carries the (user, book) scope.
	union = append(union,
		`SELECT jm.contact FROM journal_mentions jm JOIN journal_entries je ON je.id = jm.entry_id WHERE je.user = ? AND je.book = ?`)
	args = append(args, b.User, b.Book)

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
		"life_events":     &o.LifeEvents,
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
	// A journal mention counts for the contact it names, joined through the
	// entry that carries the scope.
	if err := s.db.QueryRow(
		`SELECT COUNT(*) FROM journal_mentions jm
		  JOIN journal_entries je ON je.id = jm.entry_id
		  WHERE je.user = ? AND je.book = ? AND jm.contact = ?`,
		b.User, b.Book, contact).Scan(&o.Mentions); err != nil {
		return o, fmt.Errorf("prm: count journal mentions: %w", err)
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
	// A journal mention dies with the contact it names. The entry stays: it is
	// scoped to the book and not to any one person, but the pointer to a vCard
	// that no longer exists has to go.
	for _, uid := range contacts {
		res, err := tx.Exec(
			`DELETE FROM journal_mentions
			  WHERE contact = ? AND entry_id IN (SELECT id FROM journal_entries WHERE user = ? AND book = ?)`,
			uid, b.User, b.Book)
		if err != nil {
			return 0, fmt.Errorf("prm: purge journal mentions: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("prm: purge journal mentions: %w", err)
		}
		total += n
	}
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

	// Journal mentions, which name the contact in a single column. A mention
	// travels only within its entry's book: the entry is scoped to a book, and
	// repointing a mention across books would leave an entry in one vault
	// pointing at a contact in another. Across books the row stays behind and
	// shows up in the origin book's orphan scan, like a relationship pair.
	//
	// OR REPLACE because the key is (entry_id, contact): an entry that named
	// both the contact being moved and the one it is being merged into would be
	// asked to hold the same mention twice, and a plain UPDATE fails the whole
	// move with a UNIQUE violation (measured, it is not hypothetical). Two
	// mentions that turn out to be the same person collapse into one, which is
	// what the entry means now. REPLACE is safe here precisely because the row
	// is nothing but its key: there is no column left to lose.
	if from.Book == to.Book {
		res, err := tx.Exec(
			`UPDATE OR REPLACE journal_mentions SET contact = ?
			  WHERE contact = ? AND entry_id IN (SELECT id FROM journal_entries WHERE user = ? AND book = ?)`,
			to.Contact, from.Contact, user, from.Book)
		if err != nil {
			return 0, fmt.Errorf("prm: move contact in journal_mentions: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("prm: move contact in journal_mentions: %w", err)
		}
		total += n
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("prm: move contact: %w", err)
	}
	return total, nil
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
