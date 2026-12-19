package store

import (
	"database/sql"
	"errors"
	"strings"

	"github.com/gnacho/ocapps/internal/news/sanitize"
)

// ftsQuery translates the raw user query into an FTS5 MATCH expression. The
// raw text cannot be passed through: FTS5 treats ", *, AND, OR, NOT, NEAR,
// parentheses and a leading - as syntax, which would error or skew results.
// It splits on whitespace, quotes each token as a phrase (internal double
// quotes are doubled), and appends * to the last token so that a prefix typed
// by the user still matches. It returns "" when the query has no usable token.
func ftsQuery(q string) string {
	fields := strings.Fields(q)
	if len(fields) == 0 {
		return ""
	}
	out := make([]string, 0, len(fields))
	for i, f := range fields {
		f = strings.ReplaceAll(f, `"`, `""`)
		if i == len(fields)-1 {
			out = append(out, `"`+f+`"*`)
		} else {
			out = append(out, `"`+f+`"`)
		}
	}
	return strings.Join(out, " ")
}

// ftsReady reports whether the FTS index has rows. An empty index on a
// non-empty items table means the backfill has not run yet (or is still
// running), so SearchItems must fall back to the LIKE path to avoid returning
// zero results during the backfill.
func (s *Store) ftsReady() (bool, error) {
	var one int
	err := s.db.QueryRow(`SELECT 1 FROM items_fts LIMIT 1`).Scan(&one)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return false, err
}

// indexItemFTS writes the FTS row of an item (rowid = items.id) inside the
// caller's transaction. The body is indexed as plain text (HTML stripped and
// entities decoded), so FTS does not tokenize the markup. INSERT OR REPLACE
// makes it idempotent, which also matters for the backfill: a feed refresh
// that runs while the backfill is still filling the index cannot duplicate a
// row.
func indexItemFTS(tx *sql.Tx, id int64, title, body, url string) error {
	_, err := tx.Exec(
		`INSERT OR REPLACE INTO items_fts(rowid, title, body_text, url) VALUES (?, ?, ?, ?)`,
		id, title, sanitize.Text(body), url)
	return err
}

// BackfillFTS indexes every existing item into the FTS table. It is meant to
// run once at module startup to cover the items that predate the FTS table
// (their body needs Go to be stripped of HTML, so the migration leaves the
// table empty). It is idempotent: when the index already has rows it is a
// no-op. It processes the items in chunks so each transaction is short and the
// single connection (MaxOpenConns=1) is released between chunks. onProgress,
// if non-nil, is called after each chunk with the cumulative number of indexed
// items (for progress logging). It returns the number of indexed items.
func (s *Store) BackfillFTS(onProgress func(indexed int64)) (int64, error) {
	ready, err := s.ftsReady()
	if err != nil {
		return 0, err
	}
	if ready {
		return 0, nil // already filled (or a previous run started): nothing to do
	}

	const chunk = 500
	var lastID int64
	var indexed int64
	for {
		rows, err := s.db.Query(
			`SELECT id, title, body, url FROM items WHERE id > ? ORDER BY id LIMIT ?`,
			lastID, chunk)
		if err != nil {
			return 0, err
		}
		type rec struct {
			id    int64
			title string
			body  string
			url   string
		}
		var recs []rec
		for rows.Next() {
			var r rec
			if err := rows.Scan(&r.id, &r.title, &r.body, &r.url); err != nil {
				_ = rows.Close()
				return 0, err
			}
			recs = append(recs, r)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return 0, err
		}
		_ = rows.Close()
		if len(recs) == 0 {
			break
		}
		tx, err := s.db.Begin()
		if err != nil {
			return 0, err
		}
		for _, r := range recs {
			if err := indexItemFTS(tx, r.id, r.title, r.body, r.url); err != nil {
				_ = tx.Rollback()
				return 0, err
			}
		}
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		lastID = recs[len(recs)-1].id
		indexed += int64(len(recs))
		if onProgress != nil {
			onProgress(indexed)
		}
	}
	return indexed, nil
}
