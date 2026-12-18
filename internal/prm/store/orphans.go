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
	Contact    string `json:"contact"`
	Notes      int    `json:"notes"`
	Dates      int    `json:"dates"`
	Reminders  int    `json:"reminders"`
	Activities int    `json:"activities"`
	Tasks      int    `json:"tasks"`
}

// prmTables are the tables scoped by (user, book, contact). Purging a contact
// means deleting from all of them.
var prmTables = []string{"notes", "important_dates", "reminders", "activities", "tasks"}

// Contacts lists every contact UID with some PRM state in an address book.
func (s *Store) Contacts(b BookScope) ([]string, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}
	var union []string
	args := make([]any, 0, len(prmTables)*2)
	for _, t := range prmTables {
		union = append(union, `SELECT contact FROM `+t+` WHERE user = ? AND book = ?`)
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
		o := Orphan{Contact: uid}
		counts, err := s.countsOf(b, uid)
		if err != nil {
			return nil, err
		}
		o.Notes, o.Dates, o.Reminders, o.Activities, o.Tasks = counts[0], counts[1], counts[2], counts[3], counts[4]
		out = append(out, o)
	}
	return out, nil
}

// countsOf returns how many rows a contact has in each table of prmTables, in
// that order.
func (s *Store) countsOf(b BookScope, contact string) ([5]int, error) {
	var counts [5]int
	for i, t := range prmTables {
		var n int
		err := s.db.QueryRow(
			`SELECT COUNT(*) FROM `+t+` WHERE user = ? AND book = ? AND contact = ?`,
			b.User, b.Book, contact).Scan(&n)
		if err != nil {
			return counts, fmt.Errorf("prm: count %s: %w", t, err)
		}
		counts[i] = n
	}
	return counts, nil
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
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("prm: move contact: %w", err)
	}
	return total, nil
}
