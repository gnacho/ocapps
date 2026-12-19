package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// JournalInput is the writable part of a journal entry.
//
// Mentions are UIDs only, unlike the participants of a life event: a mention
// exists so the entry reaches somebody's timeline, and a name with no contact
// sheet has no timeline to reach. That name goes in the body, where it was
// going to be written anyway.
type JournalInput struct {
	Date     DayDate  `json:"date"`
	Title    string   `json:"title"`
	Body     string   `json:"body"`
	Mood     string   `json:"mood"`
	Mentions []string `json:"mentions"`
}

// JournalFilter narrows a listing. Every field is optional, and an empty filter
// reads the most recent entries of the book.
type JournalFilter struct {
	Contact string // only the entries that mention this UID
	Year    int    // 0 for any
	Month   int    // 0 for any; ignored without a year, since "every March" is not a period
	Query   string // substring of the title or the body
	Limit   int
	Offset  int
}

// JournalPeriod is one year of the journal and how many entries it holds. It is
// what the view lists down its side, and it is why a listing does not need to
// report a total: the periods say where the entries are before any of them is
// read.
type JournalPeriod struct {
	Year    int `json:"year"`
	Entries int `json:"entries"`
}

const journalColumns = `id, book, year, month, day, title, body, mood, created_at, updated_at`

// CreateJournalEntry stores an entry and its mentions in one transaction.
func (s *Store) CreateJournalEntry(b BookScope, in JournalInput) (JournalEntry, error) {
	if err := b.Validate(); err != nil {
		return JournalEntry{}, err
	}
	norm, mentions, err := normaliseJournal(in)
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
		`INSERT INTO journal_entries (user, book, year, month, day, at, title, body, mood, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.User, b.Book, norm.Date.Year, norm.Date.Month, norm.Date.Day, norm.Date.sortKey(),
		norm.Title, norm.Body, nullString(norm.Mood), now, now)
	if err != nil {
		return JournalEntry{}, fmt.Errorf("prm: insert journal entry: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return JournalEntry{}, fmt.Errorf("prm: insert journal entry id: %w", err)
	}
	if err := insertMentions(tx, id, mentions); err != nil {
		return JournalEntry{}, err
	}
	if err := tx.Commit(); err != nil {
		return JournalEntry{}, fmt.Errorf("prm: create journal entry: %w", err)
	}
	return s.GetJournalEntry(b.User, id)
}

// ListJournalEntries returns the entries matching a filter, newest day first.
//
// Entries written about the same day are ordered by id, so two entries about a
// Tuesday read in the order they were written rather than in whichever order
// SQLite feels like.
func (s *Store) ListJournalEntries(b BookScope, f JournalFilter) ([]JournalEntry, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}
	query := `SELECT ` + journalColumns + ` FROM journal_entries WHERE user = ? AND book = ?`
	args := []any{b.User, b.Book}

	if contact := strings.TrimSpace(f.Contact); contact != "" {
		query += ` AND EXISTS (SELECT 1 FROM journal_entry_contacts m
		                        WHERE m.entry_id = journal_entries.id AND m.contact = ?)`
		args = append(args, contact)
	}
	if f.Year > 0 {
		query += ` AND year = ?`
		args = append(args, f.Year)
		// A month on its own is not a period. "Every March since 2019" is a
		// question, but it is not the one this view asks, and answering it by
		// accident when the year is missing is worse than ignoring it.
		if f.Month > 0 {
			query += ` AND month = ?`
			args = append(args, f.Month)
		}
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		// A plain LIKE, with no FTS table. A journal is a few hundred rows of
		// one user, not a news feed: a second index to keep in sync would cost
		// more than the scan it saves. If that stops being true, the FTS5 work
		// of the news module is the thing to copy.
		pattern := "%" + escapeLike(q) + "%"
		query += ` AND (title LIKE ? ESCAPE '\' OR body LIKE ? ESCAPE '\')`
		args = append(args, pattern, pattern)
	}

	limit, offset := f.Limit, f.Offset
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	if offset < 0 {
		offset = 0
	}
	query += ` ORDER BY at DESC, id ASC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)

	rows, err := s.db.Query(query, args...)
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

// JournalPeriods returns the years that hold entries, newest first, with how
// many each one holds.
func (s *Store) JournalPeriods(b BookScope) ([]JournalPeriod, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(
		`SELECT year, COUNT(*) FROM journal_entries
		  WHERE user = ? AND book = ? GROUP BY year ORDER BY year DESC`, b.User, b.Book)
	if err != nil {
		return nil, fmt.Errorf("prm: journal periods: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]JournalPeriod, 0, 8)
	for rows.Next() {
		var p JournalPeriod
		if err := rows.Scan(&p.Year, &p.Entries); err != nil {
			return nil, fmt.Errorf("prm: journal periods: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("prm: journal periods: %w", err)
	}
	return out, nil
}

// GetJournalEntry reads one entry of an owner, mentions included.
func (s *Store) GetJournalEntry(user string, id int64) (JournalEntry, error) {
	if strings.TrimSpace(user) == "" {
		return JournalEntry{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	row := s.db.QueryRow(`SELECT `+journalColumns+` FROM journal_entries WHERE id = ? AND user = ?`, id, user)
	e, err := scanJournalEntry(row)
	if errors.Is(err, sql.ErrNoRows) {
		return JournalEntry{}, ErrNotFound
	}
	if err != nil {
		return JournalEntry{}, err
	}
	list := []JournalEntry{e}
	if err := s.attachMentions(list); err != nil {
		return JournalEntry{}, err
	}
	return list[0], nil
}

// UpdateJournalEntry replaces the writable fields of an entry and its mentions.
func (s *Store) UpdateJournalEntry(user string, id int64, in JournalInput) (JournalEntry, error) {
	if strings.TrimSpace(user) == "" {
		return JournalEntry{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	norm, mentions, err := normaliseJournal(in)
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
		`UPDATE journal_entries SET year = ?, month = ?, day = ?, at = ?,
		                            title = ?, body = ?, mood = ?, updated_at = ?
		  WHERE id = ? AND user = ?`,
		norm.Date.Year, norm.Date.Month, norm.Date.Day, norm.Date.sortKey(),
		norm.Title, norm.Body, nullString(norm.Mood), s.nowUnix(), id, user); err != nil {
		return JournalEntry{}, fmt.Errorf("prm: update journal entry: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM journal_entry_contacts WHERE entry_id = ?`, id); err != nil {
		return JournalEntry{}, fmt.Errorf("prm: replace mentions: %w", err)
	}
	if err := insertMentions(tx, id, mentions); err != nil {
		return JournalEntry{}, err
	}
	if err := tx.Commit(); err != nil {
		return JournalEntry{}, fmt.Errorf("prm: update journal entry: %w", err)
	}
	return s.GetJournalEntry(user, id)
}

// DeleteJournalEntry removes an entry of an owner. Its mentions go with it:
// unlike a life event, nobody else's record is affected, because the entry was
// never theirs.
func (s *Store) DeleteJournalEntry(user string, id int64) error {
	return s.deleteByID("journal_entries", user, id)
}

// normaliseJournal validates the input and splits it into the entry and its
// mentions.
func normaliseJournal(in JournalInput) (JournalInput, []string, error) {
	out := in
	date, err := validateDayDate(in.Date)
	if err != nil {
		return JournalInput{}, nil, err
	}
	out.Date = date
	out.Title = strings.TrimSpace(in.Title)
	out.Body = strings.TrimSpace(in.Body)
	if out.Title == "" && out.Body == "" {
		return JournalInput{}, nil, fmt.Errorf("%w: a journal entry needs a title or something written in it", ErrInvalid)
	}
	mood, err := normaliseMood(in.Mood)
	if err != nil {
		return JournalInput{}, nil, err
	}
	out.Mood = mood

	seen := make(map[string]bool, len(in.Mentions))
	mentions := make([]string, 0, len(in.Mentions))
	for _, uid := range in.Mentions {
		uid = strings.TrimSpace(uid)
		if uid == "" || seen[uid] {
			// A repeated or blank mention is dropped rather than refused: it
			// is an interface slip, not a statement, and the entry behind it
			// is somebody's writing.
			continue
		}
		seen[uid] = true
		mentions = append(mentions, uid)
	}
	out.Mentions = mentions
	return out, mentions, nil
}

// insertMentions writes the mentions of a freshly written entry.
func insertMentions(tx *sql.Tx, entryID int64, mentions []string) error {
	for _, uid := range mentions {
		if _, err := tx.Exec(
			`INSERT INTO journal_entry_contacts (entry_id, contact) VALUES (?, ?)`,
			entryID, uid); err != nil {
			return fmt.Errorf("prm: insert mention: %w", err)
		}
	}
	return nil
}

// attachMentions fills the mentions of a page of entries with one query for the
// whole page.
func (s *Store) attachMentions(entries []JournalEntry) error {
	if len(entries) == 0 {
		return nil
	}
	ids := make([]any, 0, len(entries))
	into := make(map[int64]*JournalEntry, len(entries))
	for i := range entries {
		entries[i].Mentions = []string{}
		ids = append(ids, entries[i].ID)
		into[entries[i].ID] = &entries[i]
	}
	rows, err := s.db.Query(
		`SELECT entry_id, contact FROM journal_entry_contacts
		  WHERE entry_id IN (`+placeholders(len(ids))+`)
		  ORDER BY contact`, ids...)
	if err != nil {
		return fmt.Errorf("prm: list mentions: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var entryID int64
		var contact string
		if err := rows.Scan(&entryID, &contact); err != nil {
			return fmt.Errorf("prm: scan mention: %w", err)
		}
		if e, ok := into[entryID]; ok {
			e.Mentions = append(e.Mentions, contact)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("prm: list mentions: %w", err)
	}
	return nil
}

// escapeLike neutralises the wildcards of a LIKE pattern, so that a search for
// "100%" finds the text and not every row.
func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// nullString stores an empty optional string as NULL. The mood column is
// nullable because "no mood recorded" is not one of the five.
func nullString(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func collectJournalEntries(rows *sql.Rows) ([]JournalEntry, error) {
	defer func() { _ = rows.Close() }()
	list := make([]JournalEntry, 0, 16)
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

func scanJournalEntry(sc scanner) (JournalEntry, error) {
	var e JournalEntry
	var mood sql.NullString
	if err := sc.Scan(&e.ID, &e.Book, &e.Date.Year, &e.Date.Month, &e.Date.Day,
		&e.Title, &e.Body, &mood, &e.CreatedAt, &e.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return JournalEntry{}, err
		}
		return JournalEntry{}, fmt.Errorf("prm: scan journal entry: %w", err)
	}
	e.Mood = mood.String
	e.Mentions = []string{}
	return e, nil
}
