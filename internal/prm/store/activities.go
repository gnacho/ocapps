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

	// Participants is everybody else who was there. The contact the activity
	// is filed under is always one, added by the schema rather than by the
	// caller, so sending it here or leaving it out comes to the same thing.
	//
	// On update this replaces the guest list rather than adding to it, which
	// is how a mistaken name gets removed. The owner cannot be dropped that
	// way: removing somebody from their own activity is deleting it.
	Participants []string `json:"participants"`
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

	tx, err := s.db.Begin()
	if err != nil {
		return Activity{}, fmt.Errorf("prm: insert activity: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.Exec(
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
	// The owner is filed by the trigger in 007, so only the others are written
	// here; sending the owner among them is harmless either way.
	if err := insertActivityParticipants(tx, id, otherParticipants(in.Participants, sc.Contact)); err != nil {
		return Activity{}, err
	}
	if err := tx.Commit(); err != nil {
		return Activity{}, fmt.Errorf("prm: insert activity: %w", err)
	}
	return s.GetActivity(sc.User, id)
}

// otherParticipants cleans a guest list: trimmed, deduplicated, without blanks
// and without the owner, who is in the table by schema and whose place there
// does not depend on the caller naming them.
func otherParticipants(list []string, owner string) []string {
	out := make([]string, 0, len(list))
	seen := map[string]struct{}{strings.TrimSpace(owner): {}}
	for _, c := range list {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if _, dup := seen[c]; dup {
			continue
		}
		seen[c] = struct{}{}
		out = append(out, c)
	}
	return out
}

// insertActivityParticipants writes the guest list of an activity that has just been
// written.
func insertActivityParticipants(tx *sql.Tx, activityID int64, contacts []string) error {
	for _, c := range contacts {
		if _, err := tx.Exec(
			`INSERT OR IGNORE INTO activity_participants (activity_id, contact) VALUES (?, ?)`,
			activityID, c); err != nil {
			return fmt.Errorf("prm: insert activity participant: %w", err)
		}
	}
	return nil
}

// participantsOf reads the guest list of one activity, the owner included.
func (s *Store) participantsOf(activityID int64) ([]string, error) {
	rows, err := s.db.Query(
		`SELECT contact FROM activity_participants WHERE activity_id = ? ORDER BY contact`, activityID)
	if err != nil {
		return nil, fmt.Errorf("prm: read activity participants: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]string, 0, 2)
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, fmt.Errorf("prm: read activity participants: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("prm: read activity participants: %w", err)
	}
	return out, nil
}

// attachActivityParticipants fills the guest lists of a page of activities with one
// query for the whole page, rather than one per row.
func (s *Store) attachActivityParticipants(list []Activity) error {
	if len(list) == 0 {
		return nil
	}
	ids := make([]any, 0, len(list))
	into := make(map[int64]*Activity, len(list))
	for i := range list {
		list[i].Participants = []string{}
		ids = append(ids, list[i].ID)
		into[list[i].ID] = &list[i]
	}
	rows, err := s.db.Query(
		`SELECT activity_id, contact FROM activity_participants
		  WHERE activity_id IN (`+placeholders(len(ids))+`) ORDER BY contact`, ids...)
	if err != nil {
		return fmt.Errorf("prm: read activity participants: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var id int64
		var contact string
		if err := rows.Scan(&id, &contact); err != nil {
			return fmt.Errorf("prm: read activity participants: %w", err)
		}
		if a, ok := into[id]; ok {
			a.Participants = append(a.Participants, contact)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("prm: read activity participants: %w", err)
	}
	return nil
}

// ListActivities returns the logged encounters of a contact, newest first.
func (s *Store) ListActivities(sc Scope) ([]Activity, error) {
	if err := sc.Validate(); err != nil {
		return nil, err
	}
	// Membership, not ownership: an activity filed under somebody else still
	// belongs in this contact's history if they were there. Before 007 the two
	// were the same thing, and the lunch a friend was at was invisible on their
	// own timeline.
	rows, err := s.db.Query(
		`SELECT `+activityColumns+` FROM activities
		  WHERE user = ? AND book = ?
		    AND EXISTS (SELECT 1 FROM activity_participants p
		                 WHERE p.activity_id = activities.id AND p.contact = ?)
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
	if err := s.attachActivityParticipants(list); err != nil {
		return nil, err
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
	if err != nil {
		return Activity{}, err
	}
	if a.Participants, err = s.participantsOf(a.ID); err != nil {
		return Activity{}, err
	}
	return a, nil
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

	tx, err := s.db.Begin()
	if err != nil {
		return Activity{}, fmt.Errorf("prm: update activity: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(
		`UPDATE activities SET kind = ?, summary = ?, description = ?, happened_at = ?, updated_at = ?
		  WHERE id = ? AND user = ?`,
		kind, in.Summary, in.Description, happened, s.nowUnix(), id, user); err != nil {
		return Activity{}, fmt.Errorf("prm: update activity: %w", err)
	}
	// Replace the guest list, keeping the owner: an update that named nobody
	// would otherwise be read as "it was just me", which is how a lunch loses
	// the two people who were at it.
	if _, err := tx.Exec(
		`DELETE FROM activity_participants WHERE activity_id = ? AND contact <> ?`,
		id, current.Contact); err != nil {
		return Activity{}, fmt.Errorf("prm: replace activity participants: %w", err)
	}
	if err := insertActivityParticipants(tx, id, otherParticipants(in.Participants, current.Contact)); err != nil {
		return Activity{}, err
	}
	if err := tx.Commit(); err != nil {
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
