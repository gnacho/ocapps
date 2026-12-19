package store

import (
	"fmt"
	"time"
)

// DueReminder is a reminder whose day has arrived and which has not been
// delivered for that day yet.
//
// It carries no contact name, and cannot: prm stores a contact's vCard UID and
// nothing else about its identity, because CardDAV is the source of truth for
// that. The module also holds no credential able to read a vCard on the user's
// behalf, so the text the user gets is the Label they wrote themselves.
type DueReminder struct {
	ID         int64
	User       string
	Book       string
	Contact    string
	Label      string
	Frequency  string
	RecurEvery int
	Year       *int
	Month      int
	Day        int
	NextAt     int64
}

// DueReminders lists the reminders due at or before `until`, oldest first,
// across every user: the delivery engine runs for the whole instance.
//
// `last_fired_at < next_at` is what makes a tick idempotent. The column has
// been in the schema since migration 001 and nothing wrote it until now.
//
// The limit is a safety valve, not paging: a database that has been offline for
// a month should not try to publish thousands of notifications in one tick. The
// rest are picked up by the next one, because an undelivered reminder stays
// due.
func (s *Store) DueReminders(until time.Time, limit int) ([]DueReminder, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.Query(`
		SELECT id, user, book, contact, label, frequency, recur_every, year, month, day, next_at
		  FROM reminders
		 WHERE next_at IS NOT NULL
		   AND next_at <= ?
		   AND (last_fired_at IS NULL OR last_fired_at < next_at)
		 ORDER BY next_at, id
		 LIMIT ?`, until.UTC().Unix(), limit)
	if err != nil {
		return nil, fmt.Errorf("prm: due reminders: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []DueReminder
	for rows.Next() {
		var d DueReminder
		if err := rows.Scan(&d.ID, &d.User, &d.Book, &d.Contact, &d.Label,
			&d.Frequency, &d.RecurEvery, &d.Year, &d.Month, &d.Day, &d.NextAt); err != nil {
			return nil, fmt.Errorf("prm: due reminders: %w", err)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("prm: due reminders: %w", err)
	}
	return out, nil
}

// AdvanceReminder moves a reminder on to its next occurrence **without**
// recording a delivery, and returns the new next_at.
//
// This is what happens to an occurrence that is too old to be worth sending:
// writing last_fired_at for a notification nobody received would be a lie in
// the data, and leaving next_at where it is would make the same stale
// occurrence show up on every tick for ever.
func (s *Store) AdvanceReminder(d DueReminder, now time.Time) (*int64, error) {
	next, err := s.advanceFrom(d)
	if err != nil {
		return nil, err
	}
	if _, err := s.db.Exec(
		`UPDATE reminders SET next_at = ?, updated_at = ? WHERE id = ? AND user = ?`,
		next, now.UTC().Unix(), d.ID, d.User); err != nil {
		return nil, fmt.Errorf("prm: advance reminder %d: %w", d.ID, err)
	}
	return next, nil
}

// advanceFrom computes the occurrence after the one that is currently due.
//
// The advance starts from the day after it. NextOccurrence returns the first
// occurrence on a day at or after the one it is given, so asking from the same
// day would return the same day again and the reminder would never move.
func (s *Store) advanceFrom(d DueReminder) (*int64, error) {
	day := time.Unix(d.NextAt, 0).UTC().AddDate(0, 0, 1)
	next, err := NextOccurrence(d.Frequency, d.RecurEvery, d.Year, d.Month, d.Day, day)
	if err != nil {
		return nil, fmt.Errorf("prm: advance reminder %d: %w", d.ID, err)
	}
	return next, nil
}

// MarkReminderFired records a delivery and moves the reminder on to its next
// occurrence, returning the new next_at (nil when there is no next one, which
// is how a one-off that has happened is represented).
func (s *Store) MarkReminderFired(d DueReminder, firedAt time.Time) (*int64, error) {
	next, err := s.advanceFrom(d)
	if err != nil {
		return nil, err
	}
	fired := firedAt.UTC().Unix()
	// No rows affected is not an error: the user deleted the reminder between
	// the query and this update, and the notification that already went out
	// cannot be recalled anyway.
	if _, err := s.db.Exec(
		`UPDATE reminders SET last_fired_at = ?, next_at = ?, updated_at = ?
		  WHERE id = ? AND user = ?`,
		fired, next, fired, d.ID, d.User); err != nil {
		return nil, fmt.Errorf("prm: mark reminder %d fired: %w", d.ID, err)
	}
	return next, nil
}
