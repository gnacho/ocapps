package store

import (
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
	n1, err := st.BackfillFTS(nil)
	if err != nil || n1 != 2 {
		t.Fatalf("first backfill: n=%d err=%v", n1, err)
	}
	// the second run is a no-op (the index is no longer empty)
	n2, err := st.BackfillFTS(nil)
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
