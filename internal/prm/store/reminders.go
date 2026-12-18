package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ReminderInput is the writable part of a reminder. DateID anchors it to an
// important date, so editing that date moves the reminder with it.
type ReminderInput struct {
	Label      string `json:"label"`
	Frequency  string `json:"frequency"`
	RecurEvery int    `json:"recur_every"`
	Year       *int   `json:"year"`
	Month      int    `json:"month"`
	Day        int    `json:"day"`
	DateID     *int64 `json:"date_id"`
}

const reminderColumns = `id, book, contact, label, frequency, recur_every, year, month, day, next_at, last_fired_at, date_id, created_at, updated_at`

// CreateReminder stores a reminder and precomputes its next occurrence.
func (s *Store) CreateReminder(sc Scope, in ReminderInput) (Reminder, error) {
	if err := sc.Validate(); err != nil {
		return Reminder{}, err
	}
	freq, every, next, err := s.resolveReminder(in)
	if err != nil {
		return Reminder{}, err
	}
	if in.DateID != nil {
		if _, err := s.GetDate(sc.User, *in.DateID); err != nil {
			return Reminder{}, fmt.Errorf("prm: reminder anchor: %w", err)
		}
	}
	now := s.nowUnix()
	res, err := s.db.Exec(
		`INSERT INTO reminders (user, book, contact, label, frequency, recur_every, year, month, day, next_at, date_id, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sc.User, sc.Book, sc.Contact, in.Label, freq, every,
		nullInt(in.Year), in.Month, in.Day, nullInt64(next), nullInt64(in.DateID), now, now)
	if err != nil {
		return Reminder{}, fmt.Errorf("prm: insert reminder: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Reminder{}, fmt.Errorf("prm: insert reminder: %w", err)
	}
	return s.GetReminder(sc.User, id)
}

// ListReminders returns the reminders of a contact, soonest first. Reminders
// with no next occurrence (a one-off that already fired) come last.
func (s *Store) ListReminders(sc Scope) ([]Reminder, error) {
	if err := sc.Validate(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(
		`SELECT `+reminderColumns+` FROM reminders
		  WHERE user = ? AND book = ? AND contact = ?
		  ORDER BY next_at IS NULL, next_at, id`,
		sc.User, sc.Book, sc.Contact)
	if err != nil {
		return nil, fmt.Errorf("prm: list reminders: %w", err)
	}
	return collectReminders(rows)
}

// UpcomingReminders lists the reminders of a whole address book due between
// `from` and `until` (unix seconds), soonest first. This is the query the
// dashboard runs, which is why next_at is stored instead of being derived.
func (s *Store) UpcomingReminders(b BookScope, from, until int64, limit int) ([]Reminder, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(
		`SELECT `+reminderColumns+` FROM reminders
		  WHERE user = ? AND book = ? AND next_at IS NOT NULL AND next_at >= ? AND next_at <= ?
		  ORDER BY next_at, id
		  LIMIT ?`,
		b.User, b.Book, from, until, limit)
	if err != nil {
		return nil, fmt.Errorf("prm: upcoming reminders: %w", err)
	}
	return collectReminders(rows)
}

// GetReminder reads one reminder of an owner.
func (s *Store) GetReminder(user string, id int64) (Reminder, error) {
	if strings.TrimSpace(user) == "" {
		return Reminder{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	row := s.db.QueryRow(`SELECT `+reminderColumns+` FROM reminders WHERE id = ? AND user = ?`, id, user)
	r, err := scanReminder(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Reminder{}, ErrNotFound
	}
	return r, err
}

// UpdateReminder replaces the writable fields and recomputes the next
// occurrence.
func (s *Store) UpdateReminder(user string, id int64, in ReminderInput) (Reminder, error) {
	if strings.TrimSpace(user) == "" {
		return Reminder{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	freq, every, next, err := s.resolveReminder(in)
	if err != nil {
		return Reminder{}, err
	}
	if in.DateID != nil {
		if _, err := s.GetDate(user, *in.DateID); err != nil {
			return Reminder{}, fmt.Errorf("prm: reminder anchor: %w", err)
		}
	}
	res, err := s.db.Exec(
		`UPDATE reminders SET label = ?, frequency = ?, recur_every = ?, year = ?, month = ?, day = ?,
		        next_at = ?, date_id = ?, updated_at = ?
		  WHERE id = ? AND user = ?`,
		in.Label, freq, every, nullInt(in.Year), in.Month, in.Day,
		nullInt64(next), nullInt64(in.DateID), s.nowUnix(), id, user)
	if err != nil {
		return Reminder{}, fmt.Errorf("prm: update reminder: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return Reminder{}, fmt.Errorf("prm: update reminder: %w", err)
	} else if n == 0 {
		return Reminder{}, ErrNotFound
	}
	return s.GetReminder(user, id)
}

// DismissReminder marks a reminder as fired and advances it to the following
// occurrence. A one-off reminder ends with next_at NULL, a recurring one is
// rescheduled past today.
func (s *Store) DismissReminder(user string, id int64) (Reminder, error) {
	r, err := s.GetReminder(user, id)
	if err != nil {
		return Reminder{}, err
	}
	now := s.nowUnix()
	var next *int64
	if r.Frequency != "once" {
		// Advance strictly past today, otherwise a reminder dismissed on its
		// own due date would immediately reappear as due.
		next, err = NextOccurrence(r.Frequency, r.RecurEvery, r.Year, r.Month, r.Day, s.now().AddDate(0, 0, 1))
		if err != nil {
			return Reminder{}, err
		}
	}
	if _, err := s.db.Exec(
		`UPDATE reminders SET next_at = ?, last_fired_at = ?, updated_at = ? WHERE id = ? AND user = ?`,
		nullInt64(next), now, now, id, user); err != nil {
		return Reminder{}, fmt.Errorf("prm: dismiss reminder: %w", err)
	}
	return s.GetReminder(user, id)
}

// DeleteReminder removes a reminder of an owner.
func (s *Store) DeleteReminder(user string, id int64) error {
	return s.deleteByID("reminders", user, id)
}

// resolveReminder validates the input and computes the next occurrence.
func (s *Store) resolveReminder(in ReminderInput) (freq string, every int, next *int64, err error) {
	freq, err = normaliseFrequency(in.Frequency)
	if err != nil {
		return "", 0, nil, err
	}
	every = in.RecurEvery
	if every == 0 {
		every = 1
	}
	next, err = NextOccurrence(freq, every, in.Year, in.Month, in.Day, s.now())
	if err != nil {
		return "", 0, nil, err
	}
	return freq, every, next, nil
}

func collectReminders(rows *sql.Rows) ([]Reminder, error) {
	defer func() { _ = rows.Close() }()
	list := make([]Reminder, 0, 8)
	for rows.Next() {
		r, err := scanReminder(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("prm: read reminders: %w", err)
	}
	return list, nil
}

func scanReminder(sc scanner) (Reminder, error) {
	var r Reminder
	var year, next, fired, dateID sql.NullInt64
	if err := sc.Scan(&r.ID, &r.Book, &r.Contact, &r.Label, &r.Frequency, &r.RecurEvery,
		&year, &r.Month, &r.Day, &next, &fired, &dateID, &r.CreatedAt, &r.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Reminder{}, err
		}
		return Reminder{}, fmt.Errorf("prm: scan reminder: %w", err)
	}
	r.Year = intPtr(year)
	r.NextAt = int64Ptr(next)
	r.LastFiredAt = int64Ptr(fired)
	r.DateID = int64Ptr(dateID)
	return r, nil
}
