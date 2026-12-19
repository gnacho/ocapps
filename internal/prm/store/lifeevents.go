package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// LifeEvent is a point in a contact's history: "moved to Madrid in 2019",
// "graduated", "we met in 2005". Unlike an important date, which recurs every
// year, a life event happened once, which is why it joins the timeline and the
// important dates stay in their own panel.
//
// The date is partial: the year is required, the month and the day are not. An
// event known only as "2019" is a first class fact, not a date with missing
// digits, and the precision is not invented anywhere: the timeline sorts it at
// the start of the year, but the client renders it from these columns, which
// still say "2019" and nothing more.
type LifeEvent struct {
	ID          int64  `json:"id"`
	Book        string `json:"book"`
	Contact     string `json:"contact"`
	Kind        string `json:"kind"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Year        int    `json:"year"`
	Month       *int   `json:"month,omitempty"`
	Day         *int   `json:"day,omitempty"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
}

// LifeEventInput is the writable part of a life event. Month and Day are
// pointers because "known only by year" and "known to the month" are real
// answers, not zeros.
type LifeEventInput struct {
	Kind        string `json:"kind"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Year        int    `json:"year"`
	Month       *int   `json:"month"`
	Day         *int   `json:"day"`
}

const lifeEventColumns = `id, book, contact, kind, title, description, year, month, day, created_at, updated_at`

// normaliseLifeEvent validates the input of a life event. The kind comes from
// the catalogue and the date is checked against the real calendar, which is the
// only place that knows 2019-02-30 is not a date.
func normaliseLifeEvent(in LifeEventInput) (LifeEventInput, error) {
	out := in
	out.Title = strings.TrimSpace(in.Title)
	if out.Title == "" {
		return LifeEventInput{}, fmt.Errorf("%w: a life event needs a title", ErrInvalid)
	}
	kind, err := validateLifeEventKind(in.Kind)
	if err != nil {
		return LifeEventInput{}, err
	}
	out.Kind = kind
	if err := validatePartialDate(in.Year, in.Month, in.Day); err != nil {
		return LifeEventInput{}, err
	}
	return out, nil
}

// CreateLifeEvent stores a life event for a contact.
func (s *Store) CreateLifeEvent(sc Scope, in LifeEventInput) (LifeEvent, error) {
	if err := sc.Validate(); err != nil {
		return LifeEvent{}, err
	}
	norm, err := normaliseLifeEvent(in)
	if err != nil {
		return LifeEvent{}, err
	}
	now := s.nowUnix()
	res, err := s.db.Exec(
		`INSERT INTO life_events (user, book, contact, kind, title, description, year, month, day, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sc.User, sc.Book, sc.Contact, norm.Kind, norm.Title, norm.Description,
		norm.Year, nullInt(norm.Month), nullInt(norm.Day), now, now)
	if err != nil {
		return LifeEvent{}, fmt.Errorf("prm: insert life event: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return LifeEvent{}, fmt.Errorf("prm: insert life event id: %w", err)
	}
	return s.GetLifeEvent(sc.User, id)
}

// ListLifeEvents returns the life events of a contact in chronological order,
// the oldest first. It is a history, and a history reads forward; within one
// year an event known only by that year comes before one known to the month,
// which comes before one known to the day, matching the timeline.
func (s *Store) ListLifeEvents(sc Scope) ([]LifeEvent, error) {
	if err := sc.Validate(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(
		`SELECT `+lifeEventColumns+` FROM life_events
		  WHERE user = ? AND book = ? AND contact = ?
		  ORDER BY year, month IS NULL DESC, month, day IS NULL DESC, day, id`,
		sc.User, sc.Book, sc.Contact)
	if err != nil {
		return nil, fmt.Errorf("prm: list life events: %w", err)
	}
	return collectLifeEvents(rows)
}

// GetLifeEvent reads one life event of an owner.
func (s *Store) GetLifeEvent(user string, id int64) (LifeEvent, error) {
	if strings.TrimSpace(user) == "" {
		return LifeEvent{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	row := s.db.QueryRow(`SELECT `+lifeEventColumns+` FROM life_events WHERE id = ? AND user = ?`, id, user)
	e, err := scanLifeEvent(row)
	if errors.Is(err, sql.ErrNoRows) {
		return LifeEvent{}, ErrNotFound
	}
	return e, err
}

// UpdateLifeEvent replaces the writable fields of a life event.
func (s *Store) UpdateLifeEvent(user string, id int64, in LifeEventInput) (LifeEvent, error) {
	if strings.TrimSpace(user) == "" {
		return LifeEvent{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	norm, err := normaliseLifeEvent(in)
	if err != nil {
		return LifeEvent{}, err
	}
	if _, err := s.GetLifeEvent(user, id); err != nil {
		return LifeEvent{}, err
	}
	if _, err := s.db.Exec(
		`UPDATE life_events SET kind = ?, title = ?, description = ?, year = ?, month = ?, day = ?, updated_at = ?
		  WHERE id = ? AND user = ?`,
		norm.Kind, norm.Title, norm.Description, norm.Year, nullInt(norm.Month), nullInt(norm.Day),
		s.nowUnix(), id, user); err != nil {
		return LifeEvent{}, fmt.Errorf("prm: update life event: %w", err)
	}
	return s.GetLifeEvent(user, id)
}

// DeleteLifeEvent removes a life event of an owner.
func (s *Store) DeleteLifeEvent(user string, id int64) error {
	return s.deleteByID("life_events", user, id)
}

func collectLifeEvents(rows *sql.Rows) ([]LifeEvent, error) {
	defer func() { _ = rows.Close() }()
	list := make([]LifeEvent, 0, 8)
	for rows.Next() {
		e, err := scanLifeEvent(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("prm: read life events: %w", err)
	}
	return list, nil
}

func scanLifeEvent(sc scanner) (LifeEvent, error) {
	var e LifeEvent
	var month, day sql.NullInt64
	if err := sc.Scan(&e.ID, &e.Book, &e.Contact, &e.Kind, &e.Title, &e.Description,
		&e.Year, &month, &day, &e.CreatedAt, &e.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return LifeEvent{}, err
		}
		return LifeEvent{}, fmt.Errorf("prm: scan life event: %w", err)
	}
	e.Month = intPtr(month)
	e.Day = intPtr(day)
	return e, nil
}
