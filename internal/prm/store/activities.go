package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ActivityInput is the writable part of a logged encounter.
type ActivityInput struct {
	Kind        string `json:"kind"`
	Summary     string `json:"summary"`
	Description string `json:"description"`
	HappenedAt  int64  `json:"happened_at"`
}

const activityColumns = `id, book, contact, kind, summary, description, happened_at, created_at, updated_at`

// CreateActivity logs an encounter with a contact. An activity with no date
// defaults to now, which is the common case ("I just called her").
func (s *Store) CreateActivity(sc Scope, in ActivityInput) (Activity, error) {
	if err := sc.Validate(); err != nil {
		return Activity{}, err
	}
	kind, err := normaliseActivityKind(in.Kind)
	if err != nil {
		return Activity{}, err
	}
	if strings.TrimSpace(in.Summary) == "" {
		return Activity{}, fmt.Errorf("%w: an activity needs a summary", ErrInvalid)
	}
	now := s.nowUnix()
	happened := in.HappenedAt
	if happened == 0 {
		happened = now
	}
	res, err := s.db.Exec(
		`INSERT INTO activities (user, book, contact, kind, summary, description, happened_at, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sc.User, sc.Book, sc.Contact, kind, in.Summary, in.Description, happened, now, now)
	if err != nil {
		return Activity{}, fmt.Errorf("prm: insert activity: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Activity{}, fmt.Errorf("prm: insert activity: %w", err)
	}
	return s.GetActivity(sc.User, id)
}

// ListActivities returns the logged encounters of a contact, newest first.
func (s *Store) ListActivities(sc Scope) ([]Activity, error) {
	if err := sc.Validate(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(
		`SELECT `+activityColumns+` FROM activities
		  WHERE user = ? AND book = ? AND contact = ?
		  ORDER BY happened_at DESC, id DESC`,
		sc.User, sc.Book, sc.Contact)
	if err != nil {
		return nil, fmt.Errorf("prm: list activities: %w", err)
	}
	defer func() { _ = rows.Close() }()

	list := make([]Activity, 0, 8)
	for rows.Next() {
		a, err := scanActivity(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("prm: list activities: %w", err)
	}
	return list, nil
}

// GetActivity reads one logged encounter of an owner.
func (s *Store) GetActivity(user string, id int64) (Activity, error) {
	if strings.TrimSpace(user) == "" {
		return Activity{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	row := s.db.QueryRow(`SELECT `+activityColumns+` FROM activities WHERE id = ? AND user = ?`, id, user)
	a, err := scanActivity(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Activity{}, ErrNotFound
	}
	return a, err
}

// UpdateActivity replaces the writable fields of a logged encounter.
func (s *Store) UpdateActivity(user string, id int64, in ActivityInput) (Activity, error) {
	if strings.TrimSpace(user) == "" {
		return Activity{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	kind, err := normaliseActivityKind(in.Kind)
	if err != nil {
		return Activity{}, err
	}
	if strings.TrimSpace(in.Summary) == "" {
		return Activity{}, fmt.Errorf("%w: an activity needs a summary", ErrInvalid)
	}
	current, err := s.GetActivity(user, id)
	if err != nil {
		return Activity{}, err
	}
	happened := in.HappenedAt
	if happened == 0 {
		happened = current.HappenedAt
	}
	if _, err := s.db.Exec(
		`UPDATE activities SET kind = ?, summary = ?, description = ?, happened_at = ?, updated_at = ?
		  WHERE id = ? AND user = ?`,
		kind, in.Summary, in.Description, happened, s.nowUnix(), id, user); err != nil {
		return Activity{}, fmt.Errorf("prm: update activity: %w", err)
	}
	return s.GetActivity(user, id)
}

// DeleteActivity removes a logged encounter of an owner.
func (s *Store) DeleteActivity(user string, id int64) error {
	return s.deleteByID("activities", user, id)
}

func scanActivity(sc scanner) (Activity, error) {
	var a Activity
	if err := sc.Scan(&a.ID, &a.Book, &a.Contact, &a.Kind, &a.Summary, &a.Description,
		&a.HappenedAt, &a.CreatedAt, &a.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Activity{}, err
		}
		return Activity{}, fmt.Errorf("prm: scan activity: %w", err)
	}
	return a, nil
}
