package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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

// BackfillFTS indexes the items that are missing from the FTS table. It runs
// at module startup to cover the items that predate the table (their body
// needs Go to be stripped of HTML, so the migration leaves it empty).
//
// It asks for the items that are NOT in the index rather than walking every id
// from zero, which is what makes it resumable: a restart in the middle of the
// first run used to leave the rest of the library unindexed for good, because
// the index already had rows and the next run took that as "done" while
// SearchItems was already answering from FTS. Measured on a test library: 29 of
// 30 items were left out. Being missing-driven also makes it idempotent with no
// marker to keep, and it costs a join that is trivial next to stripping HTML
// from every body.
//
// It processes the items in chunks so each transaction is short and the single
// connection (MaxOpenConns=1) is released between chunks. onProgress, if
// non-nil, is called after each chunk with the cumulative number of indexed
// items (for progress logging). It returns the number of indexed items.
//
// A cancelled ctx stops it between chunks, or rolls back the chunk in flight,
// and returns ctx.Err() (#231). Every chunk is committed whole or not at all,
// so the next start picks up exactly the items that are still missing.
func (s *Store) BackfillFTS(ctx context.Context, onProgress func(indexed int64)) (int64, error) {
	const chunk = 500
	var indexed int64
	var prevFirstID int64
	for {
		if err := ctx.Err(); err != nil {
			return indexed, err
		}
		rows, err := s.db.QueryContext(ctx,
			`SELECT i.id, i.title, i.body, i.url
			   FROM items i LEFT JOIN items_fts f ON f.rowid = i.id
			  WHERE f.rowid IS NULL
			  ORDER BY i.id LIMIT ?`, chunk)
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
		// If the same chunk comes back twice the writes are not sticking, and
		// asking for the missing rows would loop forever. Fail loudly instead.
		if recs[0].id == prevFirstID {
			return indexed, fmt.Errorf("news: FTS backfill stalled at item %d", recs[0].id)
		}
		prevFirstID = recs[0].id
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return indexed, err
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
		indexed += int64(len(recs))
		if onProgress != nil {
			onProgress(indexed)
		}
	}
	return indexed, nil
}
