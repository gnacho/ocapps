package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// NoteInput is the writable part of a note.
type NoteInput struct {
	Title   string `json:"title"`
	Body    string `json:"body"`
	Emotion string `json:"emotion"`
	Pinned  bool   `json:"pinned"`
}

const noteColumns = `id, book, contact, title, body, emotion, pinned, created_at, updated_at`

// CreateNote stores a new note for a contact. An entirely empty note is
// refused: it would only add noise to the timeline.
func (s *Store) CreateNote(sc Scope, in NoteInput) (Note, error) {
	if err := sc.Validate(); err != nil {
		return Note{}, err
	}
	if strings.TrimSpace(in.Title) == "" && strings.TrimSpace(in.Body) == "" {
		return Note{}, fmt.Errorf("%w: a note needs a title or a body", ErrInvalid)
	}
	now := s.nowUnix()
	res, err := s.db.Exec(
		`INSERT INTO notes (user, book, contact, title, body, emotion, pinned, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sc.User, sc.Book, sc.Contact, in.Title, in.Body, in.Emotion, boolInt(in.Pinned), now, now)
	if err != nil {
		return Note{}, fmt.Errorf("prm: insert note: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Note{}, fmt.Errorf("prm: insert note: %w", err)
	}
	return s.GetNote(sc.User, id)
}

// ListNotes returns the notes of a contact, pinned ones first and then newest
// first.
func (s *Store) ListNotes(sc Scope) ([]Note, error) {
	if err := sc.Validate(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(
		`SELECT `+noteColumns+` FROM notes
		  WHERE user = ? AND book = ? AND contact = ?
		  ORDER BY pinned DESC, created_at DESC, id DESC`,
		sc.User, sc.Book, sc.Contact)
	if err != nil {
		return nil, fmt.Errorf("prm: list notes: %w", err)
	}
	defer func() { _ = rows.Close() }()

	notes := make([]Note, 0, 8)
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			return nil, err
		}
		notes = append(notes, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("prm: list notes: %w", err)
	}
	return notes, nil
}

// GetNote reads one note of an owner.
func (s *Store) GetNote(user string, id int64) (Note, error) {
	if strings.TrimSpace(user) == "" {
		return Note{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	row := s.db.QueryRow(`SELECT `+noteColumns+` FROM notes WHERE id = ? AND user = ?`, id, user)
	n, err := scanNote(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Note{}, ErrNotFound
	}
	return n, err
}

// UpdateNote replaces the writable fields of a note.
func (s *Store) UpdateNote(user string, id int64, in NoteInput) (Note, error) {
	if strings.TrimSpace(user) == "" {
		return Note{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	if strings.TrimSpace(in.Title) == "" && strings.TrimSpace(in.Body) == "" {
		return Note{}, fmt.Errorf("%w: a note needs a title or a body", ErrInvalid)
	}
	res, err := s.db.Exec(
		`UPDATE notes SET title = ?, body = ?, emotion = ?, pinned = ?, updated_at = ?
		  WHERE id = ? AND user = ?`,
		in.Title, in.Body, in.Emotion, boolInt(in.Pinned), s.nowUnix(), id, user)
	if err != nil {
		return Note{}, fmt.Errorf("prm: update note: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return Note{}, fmt.Errorf("prm: update note: %w", err)
	} else if n == 0 {
		return Note{}, ErrNotFound
	}
	return s.GetNote(user, id)
}

// DeleteNote removes a note of an owner.
func (s *Store) DeleteNote(user string, id int64) error {
	return s.deleteByID("notes", user, id)
}

// scanner is satisfied by both *sql.Row and *sql.Rows.
type scanner interface{ Scan(dest ...any) error }

func scanNote(sc scanner) (Note, error) {
	var n Note
	var pinned int64
	if err := sc.Scan(&n.ID, &n.Book, &n.Contact, &n.Title, &n.Body, &n.Emotion, &pinned, &n.CreatedAt, &n.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Note{}, err
		}
		return Note{}, fmt.Errorf("prm: scan note: %w", err)
	}
	n.Pinned = pinned != 0
	return n, nil
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
