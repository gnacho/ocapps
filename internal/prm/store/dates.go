package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// DateInput is the writable part of an important date. Year is a pointer
// because "unknown year" is a real answer, not a zero.
type DateInput struct {
	Label string `json:"label"`
	Kind  string `json:"kind"`
	Year  *int   `json:"year"`
	Month int    `json:"month"`
	Day   int    `json:"day"`
}

const dateColumns = `id, book, contact, label, kind, year, month, day, created_at, updated_at`

// CreateDate stores an important date for a contact.
func (s *Store) CreateDate(sc Scope, in DateInput) (ImportantDate, error) {
	if err := sc.Validate(); err != nil {
		return ImportantDate{}, err
	}
	kind, err := normaliseDateKind(in.Kind)
	if err != nil {
		return ImportantDate{}, err
	}
	if err := validateCivilDate(in.Year, in.Month, in.Day); err != nil {
		return ImportantDate{}, err
	}
	now := s.nowUnix()
	res, err := s.db.Exec(
		`INSERT INTO important_dates (user, book, contact, label, kind, year, month, day, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sc.User, sc.Book, sc.Contact, in.Label, kind, nullInt(in.Year), in.Month, in.Day, now, now)
	if err != nil {
		return ImportantDate{}, fmt.Errorf("prm: insert important date: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return ImportantDate{}, fmt.Errorf("prm: insert important date: %w", err)
	}
	return s.GetDate(sc.User, id)
}

// ListDates returns the important dates of a contact in calendar order.
func (s *Store) ListDates(sc Scope) ([]ImportantDate, error) {
	if err := sc.Validate(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(
		`SELECT `+dateColumns+` FROM important_dates
		  WHERE user = ? AND book = ? AND contact = ?
		  ORDER BY month, day, id`,
		sc.User, sc.Book, sc.Contact)
	if err != nil {
		return nil, fmt.Errorf("prm: list important dates: %w", err)
	}
	defer func() { _ = rows.Close() }()

	dates := make([]ImportantDate, 0, 4)
	for rows.Next() {
		d, err := scanDate(rows)
		if err != nil {
			return nil, err
		}
		dates = append(dates, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("prm: list important dates: %w", err)
	}
	return dates, nil
}

// GetDate reads one important date of an owner.
func (s *Store) GetDate(user string, id int64) (ImportantDate, error) {
	if strings.TrimSpace(user) == "" {
		return ImportantDate{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	row := s.db.QueryRow(`SELECT `+dateColumns+` FROM important_dates WHERE id = ? AND user = ?`, id, user)
	d, err := scanDate(row)
	if errors.Is(err, sql.ErrNoRows) {
		return ImportantDate{}, ErrNotFound
	}
	return d, err
}

// UpdateDate replaces the writable fields of an important date. Reminders
// anchored on it are realigned so they do not keep firing on the old day.
func (s *Store) UpdateDate(user string, id int64, in DateInput) (ImportantDate, error) {
	if strings.TrimSpace(user) == "" {
		return ImportantDate{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	kind, err := normaliseDateKind(in.Kind)
	if err != nil {
		return ImportantDate{}, err
	}
	if err := validateCivilDate(in.Year, in.Month, in.Day); err != nil {
		return ImportantDate{}, err
	}
	res, err := s.db.Exec(
		`UPDATE important_dates SET label = ?, kind = ?, year = ?, month = ?, day = ?, updated_at = ?
		  WHERE id = ? AND user = ?`,
		in.Label, kind, nullInt(in.Year), in.Month, in.Day, s.nowUnix(), id, user)
	if err != nil {
		return ImportantDate{}, fmt.Errorf("prm: update important date: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return ImportantDate{}, fmt.Errorf("prm: update important date: %w", err)
	} else if n == 0 {
		return ImportantDate{}, ErrNotFound
	}
	if err := s.realignRemindersOfDate(user, id, in); err != nil {
		return ImportantDate{}, err
	}
	return s.GetDate(user, id)
}

// DeleteDate removes an important date. Reminders anchored on it go with it
// through the ON DELETE CASCADE of the schema.
func (s *Store) DeleteDate(user string, id int64) error {
	return s.deleteByID("important_dates", user, id)
}

// realignRemindersOfDate moves the reminders anchored on an important date to
// its new civil date and recomputes their next occurrence.
func (s *Store) realignRemindersOfDate(user string, dateID int64, in DateInput) error {
	rows, err := s.db.Query(`SELECT id, frequency, recur_every FROM reminders WHERE user = ? AND date_id = ?`, user, dateID)
	if err != nil {
		return fmt.Errorf("prm: realign reminders: %w", err)
	}
	type pending struct {
		id    int64
		freq  string
		every int
	}
	var list []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.id, &p.freq, &p.every); err != nil {
			_ = rows.Close()
			return fmt.Errorf("prm: realign reminders: %w", err)
		}
		list = append(list, p)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("prm: realign reminders: %w", err)
	}
	_ = rows.Close()

	for _, p := range list {
		next, err := NextOccurrence(p.freq, p.every, in.Year, in.Month, in.Day, s.now())
		if err != nil {
			return err
		}
		if _, err := s.db.Exec(
			`UPDATE reminders SET year = ?, month = ?, day = ?, next_at = ?, updated_at = ? WHERE id = ? AND user = ?`,
			nullInt(in.Year), in.Month, in.Day, nullInt64(next), s.nowUnix(), p.id, user); err != nil {
			return fmt.Errorf("prm: realign reminders: %w", err)
		}
	}
	return nil
}

func scanDate(sc scanner) (ImportantDate, error) {
	var d ImportantDate
	var year sql.NullInt64
	if err := sc.Scan(&d.ID, &d.Book, &d.Contact, &d.Label, &d.Kind, &year, &d.Month, &d.Day, &d.CreatedAt, &d.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ImportantDate{}, err
		}
		return ImportantDate{}, fmt.Errorf("prm: scan important date: %w", err)
	}
	d.Year = intPtr(year)
	return d, nil
}
