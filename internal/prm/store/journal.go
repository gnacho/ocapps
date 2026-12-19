package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// JournalEntry is a dated note about a day, scoped to a whole address book
// rather than to one contact. It is not another note in disguise: what makes it
// a journal is its mentions, the contacts the entry names, which surface on
// each of their timelines.
type JournalEntry struct {
	ID        int64    `json:"id"`
	Book      string   `json:"book"`
	Year      int      `json:"year"`
	Month     int      `json:"month"`
	Day       int      `json:"day"`
	Title     string   `json:"title"`
	Body      string   `json:"body,omitempty"`
	Mentions  []string `json:"mentions,omitempty"`
	CreatedAt int64    `json:"created_at"`
	UpdatedAt int64    `json:"updated_at"`
}

// JournalEntryInput is the writable part of a journal entry. Mentions are the
// contact UIDs the entry is about; the whole entry is what a mention points at,
// so the two travel as one.
type JournalEntryInput struct {
	Year     int      `json:"year"`
	Month    int      `json:"month"`
	Day      int      `json:"day"`
	Title    string   `json:"title"`
	Body     string   `json:"body"`
	Mentions []string `json:"mentions"`
}

const journalEntryColumns = `id, book, year, month, day, title, body, created_at, updated_at`

// normaliseJournalEntry validates the input and collapses the mentions into the
// unique, trimmed list that gets stored. A blank mention is dropped rather than
// refused: it is a form artefact, not a fact.
func normaliseJournalEntry(in JournalEntryInput) (JournalEntryInput, error) {
	out := in
	out.Title = strings.TrimSpace(in.Title)
	if out.Title == "" && strings.TrimSpace(in.Body) == "" {
		return JournalEntryInput{}, fmt.Errorf("%w: a journal entry needs a title or a body", ErrInvalid)
	}
	year := in.Year
	if err := validateCivilDate(&year, in.Month, in.Day); err != nil {
		return JournalEntryInput{}, err
	}
	seen := map[string]bool{}
	mentions := make([]string, 0, len(in.Mentions))
	for _, m := range in.Mentions {
		m = strings.TrimSpace(m)
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		mentions = append(mentions, m)
	}
	out.Mentions = mentions
	return out, nil
}

// CreateJournalEntry stores a journal entry and its mentions in one
// transaction. The mentions are the feature: an entry without them is just a
// private log line, which is allowed, but the whole reason the journal exists
// is that writing "lunch with Ana and Luis" once shows up in two histories.
func (s *Store) CreateJournalEntry(b BookScope, in JournalEntryInput) (JournalEntry, error) {
	if err := b.Validate(); err != nil {
		return JournalEntry{}, err
	}
	norm, err := normaliseJournalEntry(in)
	if err != nil {
		return JournalEntry{}, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return JournalEntry{}, fmt.Errorf("prm: create journal entry: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	now := s.nowUnix()
	res, err := tx.Exec(
		`INSERT INTO journal_entries (user, book, year, month, day, title, body, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.User, b.Book, norm.Year, norm.Month, norm.Day, norm.Title, norm.Body, now, now)
	if err != nil {
		return JournalEntry{}, fmt.Errorf("prm: insert journal entry: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return JournalEntry{}, fmt.Errorf("prm: insert journal entry id: %w", err)
	}
	for _, m := range norm.Mentions {
		if _, err := tx.Exec(`INSERT INTO journal_mentions (entry_id, contact) VALUES (?, ?)`, id, m); err != nil {
			return JournalEntry{}, fmt.Errorf("prm: insert journal mention: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return JournalEntry{}, fmt.Errorf("prm: create journal entry: %w", err)
	}
	return s.GetJournalEntry(b.User, id)
}

// ListJournalEntries returns the entries of an address book, newest day first,
// each with the contacts it mentions.
func (s *Store) ListJournalEntries(b BookScope) ([]JournalEntry, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(
		`SELECT `+journalEntryColumns+` FROM journal_entries
		  WHERE user = ? AND book = ?
		  ORDER BY year DESC, month DESC, day DESC, id DESC`,
		b.User, b.Book)
	if err != nil {
		return nil, fmt.Errorf("prm: list journal entries: %w", err)
	}
	entries, err := collectJournalEntries(rows)
	if err != nil {
		return nil, err
	}
	if err := s.attachMentions(entries); err != nil {
		return nil, err
	}
	return entries, nil
}

// GetJournalEntry reads one journal entry of an owner, with its mentions.
func (s *Store) GetJournalEntry(user string, id int64) (JournalEntry, error) {
	if strings.TrimSpace(user) == "" {
		return JournalEntry{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	row := s.db.QueryRow(`SELECT `+journalEntryColumns+` FROM journal_entries WHERE id = ? AND user = ?`, id, user)
	e, err := scanJournalEntry(row)
	if errors.Is(err, sql.ErrNoRows) {
		return JournalEntry{}, ErrNotFound
	}
	if err != nil {
		return JournalEntry{}, err
	}
	mentions, err := s.listMentions(id)
	if err != nil {
		return JournalEntry{}, err
	}
	e.Mentions = mentions
	return e, nil
}

// UpdateJournalEntry replaces the writable fields of an entry and its mentions.
func (s *Store) UpdateJournalEntry(user string, id int64, in JournalEntryInput) (JournalEntry, error) {
	if strings.TrimSpace(user) == "" {
		return JournalEntry{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	norm, err := normaliseJournalEntry(in)
	if err != nil {
		return JournalEntry{}, err
	}
	if _, err := s.GetJournalEntry(user, id); err != nil {
		return JournalEntry{}, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return JournalEntry{}, fmt.Errorf("prm: update journal entry: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(
		`UPDATE journal_entries SET year = ?, month = ?, day = ?, title = ?, body = ?, updated_at = ?
		  WHERE id = ? AND user = ?`,
		norm.Year, norm.Month, norm.Day, norm.Title, norm.Body, s.nowUnix(), id, user); err != nil {
		return JournalEntry{}, fmt.Errorf("prm: update journal entry: %w", err)
	}
	// Mentions are replaced wholesale rather than diffed: the client edits the
	// list as a whole and sends it back, and a diff would be three operations
	// (delete, insert, insert) where one delete plus one insert per mention
	// says the same thing with no edge cases about ordering.
	if _, err := tx.Exec(`DELETE FROM journal_mentions WHERE entry_id = ?`, id); err != nil {
		return JournalEntry{}, fmt.Errorf("prm: clear journal mentions: %w", err)
	}
	for _, m := range norm.Mentions {
		if _, err := tx.Exec(`INSERT INTO journal_mentions (entry_id, contact) VALUES (?, ?)`, id, m); err != nil {
			return JournalEntry{}, fmt.Errorf("prm: insert journal mention: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return JournalEntry{}, fmt.Errorf("prm: update journal entry: %w", err)
	}
	return s.GetJournalEntry(user, id)
}

// DeleteJournalEntry removes a journal entry of an owner. Its mentions go with
// it through the ON DELETE CASCADE of the schema.
func (s *Store) DeleteJournalEntry(user string, id int64) error {
	return s.deleteByID("journal_entries", user, id)
}

func collectJournalEntries(rows *sql.Rows) ([]JournalEntry, error) {
	defer func() { _ = rows.Close() }()
	list := make([]JournalEntry, 0, 8)
	for rows.Next() {
		e, err := scanJournalEntry(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("prm: read journal entries: %w", err)
	}
	return list, nil
}

// attachMentions loads the mentions of several entries in one query and fills
// them into the slice in place, so listing a journal does not cost one query
// per entry.
func (s *Store) attachMentions(entries []JournalEntry) error {
	if len(entries) == 0 {
		return nil
	}
	ids := make([]any, 0, len(entries))
	byID := make(map[int64]int, len(entries))
	for i, e := range entries {
		ids = append(ids, e.ID)
		byID[e.ID] = i
	}
	placeholders := strings.TrimRight(strings.Repeat("?,", len(ids)), ",")
	rows, err := s.db.Query(
		`SELECT entry_id, contact FROM journal_mentions WHERE entry_id IN (`+placeholders+`) ORDER BY entry_id, contact`,
		ids...)
	if err != nil {
		return fmt.Errorf("prm: read journal mentions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var entryID int64
		var contact string
		if err := rows.Scan(&entryID, &contact); err != nil {
			return fmt.Errorf("prm: scan journal mention: %w", err)
		}
		if i, ok := byID[entryID]; ok {
			entries[i].Mentions = append(entries[i].Mentions, contact)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("prm: read journal mentions: %w", err)
	}
	return nil
}

func (s *Store) listMentions(entryID int64) ([]string, error) {
	rows, err := s.db.Query(`SELECT contact FROM journal_mentions WHERE entry_id = ? ORDER BY contact`, entryID)
	if err != nil {
		return nil, fmt.Errorf("prm: list journal mentions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]string, 0, 4)
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, fmt.Errorf("prm: scan journal mention: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("prm: list journal mentions: %w", err)
	}
	return out, nil
}

func scanJournalEntry(sc scanner) (JournalEntry, error) {
	var e JournalEntry
	if err := sc.Scan(&e.ID, &e.Book, &e.Year, &e.Month, &e.Day, &e.Title, &e.Body, &e.CreatedAt, &e.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return JournalEntry{}, err
		}
		return JournalEntry{}, fmt.Errorf("prm: scan journal entry: %w", err)
	}
	return e, nil
}
