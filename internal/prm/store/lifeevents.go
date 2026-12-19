package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// LifeEventInput is the writable part of a life event.
//
// Participants are part of the input rather than a separate endpoint: an event
// with nobody at it is not an event, so creating one in two requests would make
// a row that is invalid between them, and a failed second request would leave
// it that way.
type LifeEventInput struct {
	Type         string             `json:"type"`
	Title        string             `json:"title"`
	Description  string             `json:"description"`
	Place        string             `json:"place"`
	Date         EventDate          `json:"date"`
	Participants []ParticipantInput `json:"participants"`
}

// ParticipantInput names somebody who was there. Exactly one of Contact (a
// vCard UID of the same address book) and Name (free text, for somebody with no
// contact sheet) is expected.
type ParticipantInput struct {
	Contact string `json:"contact"`
	Name    string `json:"name"`
	Role    string `json:"role"`
}

const lifeEventColumns = `id, book, type, title, description, place, year, month, day, created_at, updated_at`

// CreateLifeEvent stores an event and everybody who was at it, in one
// transaction: an event whose participants failed to insert would be invisible
// to every contact and reachable only by its id.
func (s *Store) CreateLifeEvent(b BookScope, in LifeEventInput) (LifeEvent, error) {
	if err := b.Validate(); err != nil {
		return LifeEvent{}, err
	}
	norm, people, err := normaliseLifeEvent(in)
	if err != nil {
		return LifeEvent{}, err
	}

	tx, err := s.db.Begin()
	if err != nil {
		return LifeEvent{}, fmt.Errorf("prm: create life event: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	now := s.nowUnix()
	res, err := tx.Exec(
		`INSERT INTO life_events (user, book, type, title, description, place, year, month, day, at, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.User, b.Book, norm.Type, norm.Title, norm.Description, norm.Place,
		norm.Date.Year, nullInt(norm.Date.Month), nullInt(norm.Date.Day), norm.Date.sortKey(),
		now, now)
	if err != nil {
		return LifeEvent{}, fmt.Errorf("prm: insert life event: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return LifeEvent{}, fmt.Errorf("prm: insert life event id: %w", err)
	}
	if err := insertParticipants(tx, id, people); err != nil {
		return LifeEvent{}, err
	}
	if err := tx.Commit(); err != nil {
		return LifeEvent{}, fmt.Errorf("prm: create life event: %w", err)
	}
	return s.GetLifeEvent(b.User, id)
}

// ListLifeEvents returns the events of an address book, newest first. With a
// contact in the scope it returns the events that contact was at.
//
// Note what it does not do: it does not copy the event per participant. Two
// contacts who were at the same wedding read the same row, with the same id, so
// an edit from either page is an edit of the wedding.
func (s *Store) ListLifeEvents(b BookScope, contact string) ([]LifeEvent, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}
	query := `SELECT ` + lifeEventColumns + ` FROM life_events WHERE user = ? AND book = ?`
	args := []any{b.User, b.Book}
	if contact = strings.TrimSpace(contact); contact != "" {
		// EXISTS rather than a join: a join would repeat the event once per
		// matching participant, and the participants are loaded below anyway.
		query += ` AND EXISTS (SELECT 1 FROM life_event_participants p
		                        WHERE p.event_id = life_events.id AND p.contact = ?)`
		args = append(args, contact)
	}
	query += ` ORDER BY at DESC, id DESC`

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("prm: list life events: %w", err)
	}
	events, err := collectLifeEvents(rows)
	if err != nil {
		return nil, err
	}
	if err := s.attachParticipants(events); err != nil {
		return nil, err
	}
	return events, nil
}

// GetLifeEvent reads one event of an owner, participants included.
func (s *Store) GetLifeEvent(user string, id int64) (LifeEvent, error) {
	if strings.TrimSpace(user) == "" {
		return LifeEvent{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	row := s.db.QueryRow(`SELECT `+lifeEventColumns+` FROM life_events WHERE id = ? AND user = ?`, id, user)
	e, err := scanLifeEvent(row)
	if errors.Is(err, sql.ErrNoRows) {
		return LifeEvent{}, ErrNotFound
	}
	if err != nil {
		return LifeEvent{}, err
	}
	list := []LifeEvent{e}
	if err := s.attachParticipants(list); err != nil {
		return LifeEvent{}, err
	}
	return list[0], nil
}

// UpdateLifeEvent replaces the writable fields of an event and its full list of
// participants.
//
// The list is replaced rather than merged: "who was there" is one fact, and a
// PATCH-like merge gives a client no way to say that somebody was not there
// after all. The rows are rewritten, so participant ids are not stable across
// an update; nothing points at them.
func (s *Store) UpdateLifeEvent(user string, id int64, in LifeEventInput) (LifeEvent, error) {
	if strings.TrimSpace(user) == "" {
		return LifeEvent{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	norm, people, err := normaliseLifeEvent(in)
	if err != nil {
		return LifeEvent{}, err
	}
	if _, err := s.GetLifeEvent(user, id); err != nil {
		return LifeEvent{}, err
	}

	tx, err := s.db.Begin()
	if err != nil {
		return LifeEvent{}, fmt.Errorf("prm: update life event: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(
		`UPDATE life_events SET type = ?, title = ?, description = ?, place = ?,
		                        year = ?, month = ?, day = ?, at = ?, updated_at = ?
		  WHERE id = ? AND user = ?`,
		norm.Type, norm.Title, norm.Description, norm.Place,
		norm.Date.Year, nullInt(norm.Date.Month), nullInt(norm.Date.Day), norm.Date.sortKey(),
		s.nowUnix(), id, user); err != nil {
		return LifeEvent{}, fmt.Errorf("prm: update life event: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM life_event_participants WHERE event_id = ?`, id); err != nil {
		return LifeEvent{}, fmt.Errorf("prm: replace participants: %w", err)
	}
	if err := insertParticipants(tx, id, people); err != nil {
		return LifeEvent{}, err
	}
	if err := tx.Commit(); err != nil {
		return LifeEvent{}, fmt.Errorf("prm: update life event: %w", err)
	}
	return s.GetLifeEvent(user, id)
}

// DeleteLifeEvent removes an event and reports who it was removed from.
//
// The count is returned because of what the deletion means: an event is shared,
// so deleting the wedding from one guest's page deletes the wedding. The caller
// cannot warn about that after the fact, which is why the participants are read
// before the row goes and handed back with the result.
func (s *Store) DeleteLifeEvent(user string, id int64) ([]LifeEventParticipant, error) {
	if strings.TrimSpace(user) == "" {
		return nil, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	e, err := s.GetLifeEvent(user, id)
	if err != nil {
		return nil, err
	}
	// The participants go with it through ON DELETE CASCADE, which the runtime
	// enables; the explicit delete below keeps that from being load-bearing.
	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("prm: delete life event: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM life_event_participants WHERE event_id = ?`, id); err != nil {
		return nil, fmt.Errorf("prm: delete participants: %w", err)
	}
	res, err := tx.Exec(`DELETE FROM life_events WHERE id = ? AND user = ?`, id, user)
	if err != nil {
		return nil, fmt.Errorf("prm: delete life event: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("prm: delete life event: %w", err)
	}
	if n == 0 {
		return nil, ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("prm: delete life event: %w", err)
	}
	return e.Participants, nil
}

// normaliseLifeEvent validates the input and splits it into the event and its
// participants.
func normaliseLifeEvent(in LifeEventInput) (LifeEventInput, []ParticipantInput, error) {
	out := in
	t, err := validateLifeEventType(in.Type)
	if err != nil {
		return LifeEventInput{}, nil, err
	}
	out.Type = t.Slug
	out.Title = strings.TrimSpace(in.Title)
	out.Description = strings.TrimSpace(in.Description)
	out.Place = strings.TrimSpace(in.Place)

	date, err := validateEventDate(in.Date)
	if err != nil {
		return LifeEventInput{}, nil, err
	}
	out.Date = date

	people, err := normaliseParticipants(in.Participants)
	if err != nil {
		return LifeEventInput{}, nil, err
	}
	out.Participants = people
	return out, people, nil
}

// normaliseParticipants validates the list of people at an event.
//
// There is no cap on how many: a wedding has as many guests as it has, and the
// request body is already size limited, so an upper bound here would be a
// number invented to refuse a real party.
func normaliseParticipants(in []ParticipantInput) ([]ParticipantInput, error) {
	if len(in) == 0 {
		return nil, fmt.Errorf("%w: a life event needs at least one participant", ErrInvalid)
	}
	seen := make(map[string]bool, len(in))
	out := make([]ParticipantInput, 0, len(in))
	for _, p := range in {
		contact := strings.TrimSpace(p.Contact)
		name := strings.TrimSpace(p.Name)
		switch {
		case contact == "" && name == "":
			return nil, fmt.Errorf("%w: a participant needs a contact or a name", ErrInvalid)
		case contact != "" && name != "":
			return nil, fmt.Errorf("%w: give either a contact or a name for a participant, not both", ErrInvalid)
		case contact != "" && seen[contact]:
			return nil, fmt.Errorf("%w: %q is listed at this event twice", ErrInvalid, contact)
		}
		if contact != "" {
			seen[contact] = true
		}
		out = append(out, ParticipantInput{Contact: contact, Name: name, Role: strings.TrimSpace(p.Role)})
	}
	return out, nil
}

// insertParticipants writes the list of a freshly written event.
func insertParticipants(tx *sql.Tx, eventID int64, people []ParticipantInput) error {
	for _, p := range people {
		var contact any
		if p.Contact != "" {
			contact = p.Contact
		}
		if _, err := tx.Exec(
			`INSERT INTO life_event_participants (event_id, contact, name, role) VALUES (?, ?, ?, ?)`,
			eventID, contact, p.Name, p.Role); err != nil {
			return fmt.Errorf("prm: insert participant: %w", err)
		}
	}
	return nil
}

// attachParticipants fills the participants of a page of events with one query
// for the whole page, rather than one per event: a timeline of fifty events is
// one round trip, not fifty-one.
func (s *Store) attachParticipants(events []LifeEvent) error {
	if len(events) == 0 {
		return nil
	}
	ids := make([]any, 0, len(events))
	into := make(map[int64]*LifeEvent, len(events))
	for i := range events {
		events[i].Participants = []LifeEventParticipant{}
		ids = append(ids, events[i].ID)
		into[events[i].ID] = &events[i]
	}
	rows, err := s.db.Query(
		`SELECT event_id, contact, name, role FROM life_event_participants
		  WHERE event_id IN (`+placeholders(len(ids))+`)
		  ORDER BY id`, ids...)
	if err != nil {
		return fmt.Errorf("prm: list participants: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var eventID int64
		var contact sql.NullString
		var p LifeEventParticipant
		if err := rows.Scan(&eventID, &contact, &p.Name, &p.Role); err != nil {
			return fmt.Errorf("prm: scan participant: %w", err)
		}
		p.Contact = contact.String
		if e, ok := into[eventID]; ok {
			e.Participants = append(e.Participants, p)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("prm: list participants: %w", err)
	}
	return nil
}

// placeholders builds "?, ?, ?" for an IN clause of n values.
func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}

func collectLifeEvents(rows *sql.Rows) ([]LifeEvent, error) {
	defer func() { _ = rows.Close() }()
	list := make([]LifeEvent, 0, 16)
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
	if err := sc.Scan(&e.ID, &e.Book, &e.Type, &e.Title, &e.Description, &e.Place,
		&e.Date.Year, &month, &day, &e.CreatedAt, &e.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return LifeEvent{}, err
		}
		return LifeEvent{}, fmt.Errorf("prm: scan life event: %w", err)
	}
	e.Date.Month = intPtr(month)
	e.Date.Day = intPtr(day)
	e.Participants = []LifeEventParticipant{}
	return e, nil
}
