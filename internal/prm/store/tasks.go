package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// TaskInput is the writable part of a task. DueAt nil means no due date.
type TaskInput struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	DueAt       *int64 `json:"due_at"`
	Completed   bool   `json:"completed"`
	// CompletedAt accepts the name a task is read back under, so a client can
	// send the record it was given without losing the completion. Any non-null
	// value means done; the value itself is ignored, because the server owns
	// the clock and completing a done task keeps its original time.
	CompletedAt *int64 `json:"completed_at"`
}

// done reports whether the input asks for a completed task, under either name.
func (in TaskInput) done() bool {
	return in.Completed || in.CompletedAt != nil
}

const taskColumns = `id, book, contact, title, description, due_at, completed_at, created_at, updated_at`

// CreateTask stores a to-do for a contact.
func (s *Store) CreateTask(sc Scope, in TaskInput) (Task, error) {
	if err := sc.Validate(); err != nil {
		return Task{}, err
	}
	if strings.TrimSpace(in.Title) == "" {
		return Task{}, fmt.Errorf("%w: a task needs a title", ErrInvalid)
	}
	now := s.nowUnix()
	var completed *int64
	if in.done() {
		completed = &now
	}
	res, err := s.db.Exec(
		`INSERT INTO tasks (user, book, contact, title, description, due_at, completed_at, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sc.User, sc.Book, sc.Contact, in.Title, in.Description,
		nullInt64(in.DueAt), nullInt64(completed), now, now)
	if err != nil {
		return Task{}, fmt.Errorf("prm: insert task: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Task{}, fmt.Errorf("prm: insert task: %w", err)
	}
	return s.GetTask(sc.User, id)
}

// ListTasks returns the tasks of a contact: open ones first, by due date, then
// the completed ones most recent first.
func (s *Store) ListTasks(sc Scope) ([]Task, error) {
	if err := sc.Validate(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(
		`SELECT `+taskColumns+` FROM tasks
		  WHERE user = ? AND book = ? AND contact = ?
		  ORDER BY completed_at IS NOT NULL, due_at IS NULL, due_at, completed_at DESC, id`,
		sc.User, sc.Book, sc.Contact)
	if err != nil {
		return nil, fmt.Errorf("prm: list tasks: %w", err)
	}
	return collectTasks(rows)
}

// OpenTasks lists the unfinished tasks of a whole address book, soonest due
// first. It backs the dashboard, so tasks with no due date come last.
func (s *Store) OpenTasks(b BookScope, limit int) ([]Task, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(
		`SELECT `+taskColumns+` FROM tasks
		  WHERE user = ? AND book = ? AND completed_at IS NULL
		  ORDER BY due_at IS NULL, due_at, id
		  LIMIT ?`,
		b.User, b.Book, limit)
	if err != nil {
		return nil, fmt.Errorf("prm: open tasks: %w", err)
	}
	return collectTasks(rows)
}

// GetTask reads one task of an owner.
func (s *Store) GetTask(user string, id int64) (Task, error) {
	if strings.TrimSpace(user) == "" {
		return Task{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	row := s.db.QueryRow(`SELECT `+taskColumns+` FROM tasks WHERE id = ? AND user = ?`, id, user)
	t, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, ErrNotFound
	}
	return t, err
}

// UpdateTask replaces the writable fields of a task. Completion is idempotent:
// completing an already completed task keeps the original completion time, so
// the timeline does not move. A task is done when the input says so under
// either name, so sending back a record that carries completed_at does not
// reopen it.
func (s *Store) UpdateTask(user string, id int64, in TaskInput) (Task, error) {
	if strings.TrimSpace(user) == "" {
		return Task{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	if strings.TrimSpace(in.Title) == "" {
		return Task{}, fmt.Errorf("%w: a task needs a title", ErrInvalid)
	}
	current, err := s.GetTask(user, id)
	if err != nil {
		return Task{}, err
	}
	now := s.nowUnix()
	completed := current.CompletedAt
	switch {
	case in.done() && completed == nil:
		completed = &now
	case !in.done():
		completed = nil
	}
	if _, err := s.db.Exec(
		`UPDATE tasks SET title = ?, description = ?, due_at = ?, completed_at = ?, updated_at = ?
		  WHERE id = ? AND user = ?`,
		in.Title, in.Description, nullInt64(in.DueAt), nullInt64(completed), now, id, user); err != nil {
		return Task{}, fmt.Errorf("prm: update task: %w", err)
	}
	return s.GetTask(user, id)
}

// DeleteTask removes a task of an owner.
func (s *Store) DeleteTask(user string, id int64) error {
	return s.deleteByID("tasks", user, id)
}

func collectTasks(rows *sql.Rows) ([]Task, error) {
	defer func() { _ = rows.Close() }()
	list := make([]Task, 0, 8)
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("prm: read tasks: %w", err)
	}
	return list, nil
}

func scanTask(sc scanner) (Task, error) {
	var t Task
	var due, completed sql.NullInt64
	if err := sc.Scan(&t.ID, &t.Book, &t.Contact, &t.Title, &t.Description,
		&due, &completed, &t.CreatedAt, &t.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Task{}, err
		}
		return Task{}, fmt.Errorf("prm: scan task: %w", err)
	}
	t.DueAt = int64Ptr(due)
	t.CompletedAt = int64Ptr(completed)
	return t, nil
}
