// Package store holds the SQLite persistence of the prm module: the personal
// relationship management state that cannot be expressed in a vCard (notes,
// important dates, reminders, logged activities and tasks).
//
// Contact identity is NOT stored here. It lives in CardDAV, and every row
// points at it with the triple (user, book, contact): the owner's graph id,
// the address book the contact belongs to (Monica's "vault") and the vCard
// UID. There is therefore no foreign key towards the contact: rows whose
// contact has been deleted elsewhere become orphans, which are listed and
// purged explicitly (see orphans.go).
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrNotFound is returned when an id does not exist for the requesting owner.
// A row that belongs to another owner is reported as not found, never as
// forbidden: whether it exists is already information we do not owe them.
var ErrNotFound = errors.New("prm: not found")

// ErrInvalid marks input the store refuses to persist (a day outside the
// month, an unknown kind, an empty scope). It maps to 400 in the API layer.
var ErrInvalid = errors.New("prm: invalid")

// Store is the prm persistence layer over a single SQLite file.
type Store struct {
	db *sql.DB
	// now is the clock used for created_at/updated_at and for resolving the
	// next occurrence of a reminder. It is a field so tests can pin "today"
	// instead of asserting against a moving target.
	now func() time.Time
}

// Open runs the pending migrations (with a verified pre-migration backup) and
// returns the store. It must be called before the HTTP server starts.
func Open(db *sql.DB, dbPath string) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("prm: nil database")
	}
	if err := migrate(db, dbPath); err != nil {
		return nil, err
	}
	return &Store{db: db, now: time.Now}, nil
}

// DB exposes the underlying handle for the module health check.
func (s *Store) DB() *sql.DB { return s.db }

// Close releases the underlying database handle.
func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

// SetClock replaces the store clock. Intended for tests.
func (s *Store) SetClock(now func() time.Time) {
	if now != nil {
		s.now = now
	}
}

// Now is the current time according to the store clock. The API layer uses it
// instead of time.Now so that both sides of the module agree on what "today"
// is, which is what makes the reminder windows testable.
func (s *Store) Now() time.Time { return s.now().UTC() }

// nowUnix is the current time in unix seconds according to the store clock.
func (s *Store) nowUnix() int64 { return s.now().Unix() }

// Scope is the ownership triple every row carries. An empty field is never
// accepted: a row with an empty scope would be invisible to its owner and
// visible to a listing that forgot to filter.
type Scope struct {
	User    string // graph id of the owner
	Book    string // CardDAV address book (vault)
	Contact string // vCard UID
}

// Validate checks that the scope identifies exactly one contact of one owner.
func (s Scope) Validate() error {
	switch {
	case strings.TrimSpace(s.User) == "":
		return fmt.Errorf("%w: missing owner", ErrInvalid)
	case strings.TrimSpace(s.Book) == "":
		return fmt.Errorf("%w: missing address book", ErrInvalid)
	case strings.TrimSpace(s.Contact) == "":
		return fmt.Errorf("%w: missing contact uid", ErrInvalid)
	}
	return nil
}

// BookScope is the owner plus address book, used by the views that answer for
// a whole vault (dashboard, orphans) instead of a single contact.
type BookScope struct {
	User string
	Book string
}

// Validate checks that the book scope identifies one vault of one owner.
func (b BookScope) Validate() error {
	switch {
	case strings.TrimSpace(b.User) == "":
		return fmt.Errorf("%w: missing owner", ErrInvalid)
	case strings.TrimSpace(b.Book) == "":
		return fmt.Errorf("%w: missing address book", ErrInvalid)
	}
	return nil
}

// nullInt64 converts an optional unix timestamp into a SQL argument.
func nullInt64(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

// nullInt converts an optional integer (a year that may be unknown) into a SQL
// argument.
func nullInt(v *int) any {
	if v == nil {
		return nil
	}
	return *v
}

// intPtr reads an optional integer column.
func intPtr(n sql.NullInt64) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int64)
	return &v
}

// int64Ptr reads an optional unix timestamp column.
func int64Ptr(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}

// deleteByID removes one row of a table by id, scoped to its owner. Tables are
// never user input: callers pass a constant from this package.
func (s *Store) deleteByID(table string, user string, id int64) error {
	if strings.TrimSpace(user) == "" {
		return fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	res, err := s.db.Exec(`DELETE FROM `+table+` WHERE id = ? AND user = ?`, id, user)
	if err != nil {
		return fmt.Errorf("prm: delete from %s: %w", table, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("prm: delete from %s: %w", table, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
