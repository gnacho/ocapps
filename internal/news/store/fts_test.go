package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// TestSearchItemsFTSDiacritics covers the measured defect: SQLite LOWER() is
// ASCII-only, so "CAMIÓN" became "camiÓn" and a lowercase search missed it.
// FTS5 with unicode61 remove_diacritics 2 folds both case and accents.
func TestSearchItemsFTSDiacritics(t *testing.T) {
	st, uid := newTestStore(t)
	_, _ = st.CreateFeed(uid, "https://d.example/f", nil, "d", "", "", []NewItem{
		{GUID: "camion", GUIDHash: "h1", Title: "Camión", URL: "https://d.example/camion"},
		{GUID: "alava", GUIDHash: "h2", Title: "Álava", URL: "https://d.example/alava"},
	})
	res, err := st.SearchItems(ItemFilter{UserID: uid, Type: 3, GetRead: true}, "camion", 10)
	if err != nil || len(res) != 1 || res[0].GUID != "camion" {
		t.Fatalf("search 'camion': err=%v res=%+v", err, res)
	}
	res, err = st.SearchItems(ItemFilter{UserID: uid, Type: 3, GetRead: true}, "ALAVA", 10)
	if err != nil || len(res) != 1 || res[0].GUID != "alava" {
		t.Fatalf("search 'ALAVA': err=%v res=%+v", err, res)
	}
}

// TestSearchItemsFTSIgnoresHTML: the body is indexed as plain text, so the
// markup (tags, attributes, URLs) must not become searchable tokens, while the
// visible text is.
func TestSearchItemsFTSIgnoresHTML(t *testing.T) {
	st, uid := newTestStore(t)
	_, _ = st.CreateFeed(uid, "https://h.example/f", nil, "h", "", "", []NewItem{
		{GUID: "a", GUIDHash: "ha", Title: "Artículo", URL: "https://h.example/1",
			Body: `<p class="x"><a href="http://ejemplo.com/foo">hola</a></p>`},
	})
	res, err := st.SearchItems(ItemFilter{UserID: uid, Type: 3, GetRead: true}, "hola", 10)
	if err != nil || len(res) != 1 || res[0].GUID != "a" {
		t.Fatalf("search 'hola': err=%v res=%+v", err, res)
	}
	for _, q := range []string{"href", "class", "p"} {
		res, err := st.SearchItems(ItemFilter{UserID: uid, Type: 3, GetRead: true}, q, 10)
		if err != nil {
			t.Fatalf("search %q: %v", q, err)
		}
		if len(res) != 0 {
			t.Fatalf("search %q should return nothing, got %+v", q, res)
		}
	}
}

// TestSearchItemsFTSSyntaxSafe: FTS5 syntax characters in the query are
// escaped as phrases, so they never error. An empty query is also safe.
func TestSearchItemsFTSSyntaxSafe(t *testing.T) {
	st, uid := newTestStore(t)
	_, _ = st.CreateFeed(uid, "https://s.example/f", nil, "s", "", "", []NewItem{
		{GUID: "a", GUIDHash: "ha", Title: "camión rojo", URL: "https://s.example/a"},
	})
	for _, q := range []string{`"`, `*`, `-`, `OR`, `NEAR`, `camión AND rojo`, `(camión)`, `rojo NEAR azul`, `say "hi"`} {
		if _, err := st.SearchItems(ItemFilter{UserID: uid, Type: 3, GetRead: true}, q, 10); err != nil {
			t.Fatalf("query %q should not error: %v", q, err)
		}
	}
	// empty query after cleanup: no error, no results
	res, err := st.SearchItems(ItemFilter{UserID: uid, Type: 3, GetRead: true}, "   ", 10)
	if err != nil || len(res) != 0 {
		t.Fatalf("empty query: err=%v res=%+v", err, res)
	}
}

// TestSearchItemsFTSPurgeRemovesFromIndex: retention deletes in plain SQL, so
// the AFTER DELETE trigger must drop the FTS row and the search no longer find
// the purged item (while the kept one stays).
func TestSearchItemsFTSPurgeRemovesFromIndex(t *testing.T) {
	st, uid := newTestStore(t)
	_, _ = st.CreateFeed(uid, "https://p.example/f", nil, "p", "", "", []NewItem{
		{GUID: "old", GUIDHash: "h1", Title: "camión viejo", URL: "https://p.example/old"},
		{GUID: "keep", GUIDHash: "h2", Title: "artículo nuevo", URL: "https://p.example/keep"},
	})
	var oldID int64
	if err := st.db.QueryRow(`SELECT id FROM items WHERE guid = 'old'`).Scan(&oldID); err != nil {
		t.Fatal(err)
	}
	// make "old" purgeable: read + old last_modified
	if err := st.MarkItemsUnreadFlag(uid, []int64{oldID}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE items SET last_modified = ? WHERE id = ?`, time.Now().Add(-48*time.Hour).Unix(), oldID); err != nil {
		t.Fatal(err)
	}
	n, err := st.PurgeOldItems(time.Now().Add(-24 * time.Hour).Unix())
	if err != nil || n != 1 {
		t.Fatalf("purge: n=%d err=%v", n, err)
	}
	// the FTS row of the purged item is gone
	var c int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM items_fts WHERE rowid = ?`, oldID).Scan(&c); err != nil {
		t.Fatal(err)
	}
	if c != 0 {
		t.Fatalf("FTS row of the purged item is still present")
	}
	// searching its title no longer finds it (the index is still non-empty via "keep")
	res, err := st.SearchItems(ItemFilter{UserID: uid, Type: 3, GetRead: true}, "camion", 10)
	if err != nil || len(res) != 0 {
		t.Fatalf("search 'camion' after purge: err=%v res=%+v", err, res)
	}
	// the kept item still matches
	res, err = st.SearchItems(ItemFilter{UserID: uid, Type: 3, GetRead: true}, "articulo", 10)
	if err != nil || len(res) != 1 || res[0].GUID != "keep" {
		t.Fatalf("search 'articulo': err=%v res=%+v", err, res)
	}
}

// TestSearchItemsFTSFiltering: the ItemFilter scoping keeps applying on top of
// the MATCH (other feed, read, filtered).
func TestSearchItemsFTSFiltering(t *testing.T) {
	st, uid := newTestStore(t)
	f1, _ := st.CreateFeed(uid, "https://f1.example/f", nil, "f1", "", "", []NewItem{
		{GUID: "a", GUIDHash: "ha", Title: "camión en feed 1", URL: "https://f1.example/a"},
	})
	_, _ = st.CreateFeed(uid, "https://f2.example/f", nil, "f2", "", "", []NewItem{
		{GUID: "b", GUIDHash: "hb", Title: "camión en feed 2", URL: "https://f2.example/b"},
	})
	// scoped to f1: only "a"
	res, err := st.SearchItems(ItemFilter{UserID: uid, Type: 0, ID: f1.ID, GetRead: true}, "camion", 10)
	if err != nil || len(res) != 1 || res[0].GUID != "a" {
		t.Fatalf("feed scope: err=%v res=%+v", err, res)
	}
	// read filter: mark "a" read -> GetRead=false must hide it
	var aID int64
	if err := st.db.QueryRow(`SELECT id FROM items WHERE guid = 'a'`).Scan(&aID); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkItemsUnreadFlag(uid, []int64{aID}, false); err != nil {
		t.Fatal(err)
	}
	res, err = st.SearchItems(ItemFilter{UserID: uid, Type: 3, GetRead: false}, "camion", 10)
	if err != nil || len(res) != 1 || res[0].GUID != "b" {
		t.Fatalf("read filter: expected only 'b', err=%v res=%+v", err, res)
	}
	// filtered: set "b" filtered=1 -> IncludeFiltered=false must hide it
	if _, err := st.db.Exec(`UPDATE items SET filtered = 1 WHERE guid = 'b'`); err != nil {
		t.Fatal(err)
	}
	res, err = st.SearchItems(ItemFilter{UserID: uid, Type: 3, GetRead: false}, "camion", 10)
	if err != nil || len(res) != 0 {
		t.Fatalf("filtered: expected none, err=%v res=%+v", err, res)
	}
	// IncludeFiltered=true brings "b" back
	res, err = st.SearchItems(ItemFilter{UserID: uid, Type: 3, GetRead: false, IncludeFiltered: true}, "camion", 10)
	if err != nil || len(res) != 1 || res[0].GUID != "b" {
		t.Fatalf("IncludeFiltered: expected 'b', err=%v res=%+v", err, res)
	}
}

// TestBackfillFTSIdempotent: running the backfill twice must not duplicate
// rows in the index.
func TestBackfillFTSIdempotent(t *testing.T) {
	st, uid := newTestStore(t)
	_, _ = st.CreateFeed(uid, "https://b.example/f", nil, "b", "", "", []NewItem{
		{GUID: "a", GUIDHash: "ha", Title: "camión uno", URL: "https://b.example/a"},
		{GUID: "b", GUIDHash: "hb", Title: "camión dos", URL: "https://b.example/b"},
	})
	// simulate the pre-migration state: items exist but the index is empty
	if _, err := st.db.Exec(`DELETE FROM items_fts`); err != nil {
		t.Fatal(err)
	}
	n1, err := st.BackfillFTS(context.Background(), nil)
	if err != nil || n1 != 2 {
		t.Fatalf("first backfill: n=%d err=%v", n1, err)
	}
	// the second run is a no-op (no item is missing from the index)
	n2, err := st.BackfillFTS(context.Background(), nil)
	if err != nil || n2 != 0 {
		t.Fatalf("second backfill should be a no-op: n=%d err=%v", n2, err)
	}
	// the index matches the items table (no duplicates)
	var ft, it int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM items_fts`).Scan(&ft); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM items`).Scan(&it); err != nil {
		t.Fatal(err)
	}
	if ft != it {
		t.Fatalf("fts rows %d != items %d", ft, it)
	}
}

// TestBackfillFTSStopsOnCancel (#231): a shutdown in the middle of the
// backfill stops it after the chunk in flight and reports ctx.Err(), and what
// it left out is picked up by the next run.
func TestBackfillFTSStopsOnCancel(t *testing.T) {
	st, uid := newTestStore(t)
	items := make([]NewItem, 0, 600)
	for i := 0; i < 600; i++ {
		items = append(items, NewItem{
			GUID: fmt.Sprintf("g%03d", i), GUIDHash: fmt.Sprintf("h%03d", i),
			Title: fmt.Sprintf("nota %03d", i), URL: fmt.Sprintf("https://c.example/%03d", i),
		})
	}
	if _, err := st.CreateFeed(uid, "https://c.example/f", nil, "c", "", "", items); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`DELETE FROM items_fts`); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n, err := st.BackfillFTS(ctx, func(int64) { cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled backfill: err=%v, want context.Canceled", err)
	}
	if n != 500 {
		t.Fatalf("cancelled backfill indexed %d items, want the first chunk of 500", n)
	}

	n, err = st.BackfillFTS(context.Background(), nil)
	if err != nil || n != 100 {
		t.Fatalf("next run: n=%d err=%v, want the 100 items left", n, err)
	}
}

// TestBackfillFTSResumesAfterInterruption: the backfill of an existing library
// takes a while, so the process can die halfway through it. Treating "the
// index has rows" as "the backfill finished" left the rest of the library
// unindexed for good, while SearchItems was already answering from FTS, so the
// older articles silently stopped being findable. Measured before the fix: 29
// of 30 items left out.
func TestBackfillFTSResumesAfterInterruption(t *testing.T) {
	st, uid := newTestStore(t)
	items := make([]NewItem, 0, 30)
	for i := 0; i < 30; i++ {
		items = append(items, NewItem{
			GUID: fmt.Sprintf("g%02d", i), GUIDHash: fmt.Sprintf("h%02d", i),
			Title: fmt.Sprintf("articulo %02d", i), URL: fmt.Sprintf("https://p.example/%02d", i),
		})
	}
	if _, err := st.CreateFeed(uid, "https://p.example/f", nil, "p", "", "", items); err != nil {
		t.Fatal(err)
	}

	// The state a backfill that died after its first chunk leaves behind: the
	// index holds some rows, and the rest of the items are missing.
	if _, err := st.db.Exec(`DELETE FROM items_fts`); err != nil {
		t.Fatal(err)
	}
	var firstID int64
	if err := st.db.QueryRow(`SELECT min(id) FROM items`).Scan(&firstID); err != nil {
		t.Fatal(err)
	}
	tx, err := st.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := indexItemFTS(tx, firstID, "articulo 00", "", "https://p.example/00"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	indexed, err := st.BackfillFTS(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if indexed != 29 {
		t.Errorf("resumed backfill indexed %d items, want the 29 that were missing", indexed)
	}

	var missing int
	if err := st.db.QueryRow(
		`SELECT count(*) FROM items i LEFT JOIN items_fts f ON f.rowid = i.id WHERE f.rowid IS NULL`,
	).Scan(&missing); err != nil {
		t.Fatal(err)
	}
	if missing != 0 {
		t.Fatalf("%d items left out of the index after resuming the backfill", missing)
	}

	// And the recovered items are actually searchable, which is the point.
	res, err := st.SearchItems(ItemFilter{UserID: uid, Type: 3, GetRead: true}, "articulo", 100)
	if err != nil || len(res) != 30 {
		t.Fatalf("search after resuming: err=%v hits=%d, want 30", err, len(res))
	}
}

// TestFTSIndexIsContentless guards the shape of the index (#118). A plain
// standalone FTS5 table keeps a verbatim copy of everything it indexes, which
// measured 88.3 MB on the production library against 6.9 MB for this shape,
// for the same results. The guard matters because the shape can only be
// changed by a migration that rebuilds the whole index, so an accidental
// revert would silently double the database again.
func TestFTSIndexIsContentless(t *testing.T) {
	st, uid := newTestStore(t)
	var ddl string
	if err := st.db.QueryRow(
		`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'items_fts'`).Scan(&ddl); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"content = ''", "contentless_delete = 1", "detail = none"} {
		if !strings.Contains(ddl, want) {
			t.Errorf("the index DDL is missing %q, so it stores a copy of the text: %s", want, ddl)
		}
	}

	_, _ = st.CreateFeed(uid, "https://c.example/f", nil, "c", "", "", []NewItem{
		{GUID: "a", GUIDHash: "ha", Title: "Camión rojo", URL: "https://c.example/a", Body: "<p>hola</p>"},
	})

	// Searching still works, which is the whole point of giving up the copy.
	res, err := st.SearchItems(ItemFilter{UserID: uid, Type: 3, GetRead: true}, "camion", 10)
	if err != nil || len(res) != 1 {
		t.Fatalf("search on the contentless index: err=%v hits=%d", err, len(res))
	}

	// And the trade-off, asserted rather than assumed: the text is not in the
	// index, so snippet() and highlight() cannot be used and an excerpt has to
	// come from items.body.
	var title sql.NullString
	if err := st.db.QueryRow(`SELECT title FROM items_fts WHERE rowid = ?`, res[0].ID).Scan(&title); err != nil {
		t.Fatalf("reading a column back: %v", err)
	}
	if title.Valid && title.String != "" {
		t.Errorf("the index returned the stored title %q: it is keeping a copy after all", title.String)
	}
}

// TestMigration021RebuildsAnExistingHeavyIndex covers the instance that
// already applied 020 (production did), where 021 has to drop a populated
// index and leave a working empty one for the backfill to refill.
func TestMigration021RebuildsAnExistingHeavyIndex(t *testing.T) {
	st, uid := newTestStore(t)
	_, _ = st.CreateFeed(uid, "https://m.example/f", nil, "m", "", "", []NewItem{
		{GUID: "a", GUIDHash: "ha", Title: "Camión", URL: "https://m.example/a", Body: "<p>hola</p>"},
		{GUID: "b", GUIDHash: "hb", Title: "Álava", URL: "https://m.example/b", Body: "<p>adios</p>"},
	})

	// Put the database back in the state 020 left behind: the heavy shape,
	// populated, with its trigger.
	for _, q := range []string{
		`DROP TRIGGER items_fts_delete`,
		`DROP TABLE items_fts`,
		`CREATE VIRTUAL TABLE items_fts USING fts5(title, body_text, url, tokenize = 'unicode61 remove_diacritics 2')`,
		`CREATE TRIGGER items_fts_delete AFTER DELETE ON items BEGIN DELETE FROM items_fts WHERE rowid = old.id; END`,
		`INSERT INTO items_fts(rowid, title, body_text, url) SELECT id, title, '', url FROM items`,
	} {
		if _, err := st.db.Exec(q); err != nil {
			t.Fatalf("%s -> %v", q, err)
		}
	}
	var before int
	if err := st.db.QueryRow(`SELECT count(*) FROM items_fts`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if before != 2 {
		t.Fatalf("the simulated 020 index has %d rows, want 2", before)
	}

	sqlBytes, err := os.ReadFile("migrations/021_items_fts_contentless.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(string(sqlBytes)); err != nil {
		t.Fatalf("applying 021 over a populated 020 index: %v", err)
	}

	// Empty, cheap shaped, and the trigger is back (dropping the table alone
	// would leave a trigger pointing at nothing).
	var rows int
	if err := st.db.QueryRow(`SELECT count(*) FROM items_fts`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Errorf("after 021 the index has %d rows, want it empty for the backfill", rows)
	}
	var trg int
	if err := st.db.QueryRow(
		`SELECT count(*) FROM sqlite_master WHERE type = 'trigger' AND name = 'items_fts_delete'`).Scan(&trg); err != nil {
		t.Fatal(err)
	}
	if trg != 1 {
		t.Error("021 left the database without the delete trigger")
	}

	// The backfill refills it and search works again.
	n, err := st.BackfillFTS(context.Background(), nil)
	if err != nil || n != 2 {
		t.Fatalf("refill after 021: n=%d err=%v", n, err)
	}
	res, err := st.SearchItems(ItemFilter{UserID: uid, Type: 3, GetRead: true}, "alava", 10)
	if err != nil || len(res) != 1 {
		t.Fatalf("search after the rebuild: err=%v hits=%d", err, len(res))
	}

	// Retention still prunes the index through the recreated trigger.
	if _, err := st.db.Exec(`DELETE FROM items WHERE id = ?`, res[0].ID); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := st.db.QueryRow(`SELECT count(*) FROM items_fts WHERE items_fts MATCH '"alava"*'`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Errorf("the recreated trigger did not prune the index: %d rows still match", left)
	}
}
