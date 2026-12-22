package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// itemsCols: item columns + full_content of the feed (in the exact order
// scanItem expects).
const itemsCols = "i.id, i.guid, i.guid_hash, i.url, i.title, i.author, i.pub_date, i.body, " +
	"i.enclosure_mime, i.enclosure_link, i.media_thumbnail, i.media_description, " +
	"i.feed_id, i.unread, i.starred, i.last_modified, i.fingerprint, i.filtered, " +
	"COALESCE(x.full_content, 0)"

// readStateWhere is the read/unread predicate, shared by the listing and by
// the count that mirrors it so the two cannot drift apart. Empty means "no
// predicate": both states are wanted.
func readStateWhere(f ItemFilter) string {
	switch {
	case f.OnlyRead:
		return "i.unread = 0"
	case !f.GetRead:
		return "i.unread = 1"
	default:
		return ""
	}
}

// buildItemQuery builds the WHERE according to the filter (type 0=feed, 1=folder,
// 2=starred, 3=all) + getRead/offset/updatedSince, and the ORDER/LIMIT.
func buildItemQuery(f ItemFilter, countOnly bool) (string, []any, error) {
	var where []string
	var args []any
	where = append(where, "i.user_id = ?")
	args = append(args, f.UserID)

	switch f.Type {
	case 0: // feed
		where = append(where, "i.feed_id = ?")
		args = append(args, f.ID)
	case 1: // folder (includes subfolders, one level, #41)
		where = append(where, "i.feed_id IN (SELECT id FROM feeds WHERE user_id = ? AND (folder_id = ? OR folder_id IN (SELECT id FROM folders WHERE parent_id = ?)))")
		args = append(args, f.UserID, f.ID, f.ID)
	case 2: // starred
		where = append(where, "i.starred = 1")
	case 3: // all
	default:
		return "", nil, fmt.Errorf("invalid type: %d", f.Type)
	}

	if p := readStateWhere(f); p != "" {
		where = append(where, p)
	}
	if f.OffsetID > 0 {
		// The cursor has to point the same way the ORDER BY does, and it has
		// to exclude the item it names: it is the last one the caller already
		// holds (#163). It used to be `<=` for both directions, which made
		// newest-first repeat one article on every page and oldest-first
		// return page one for as long as anybody kept asking:
		//
		//	oldestFirst=false: page1=[6 5] cursor=5 page2=[5 4]
		//	oldestFirst=true:  page1=[1 2] cursor=2 page2=[1 2]
		if f.OldestFirst {
			where = append(where, "i.id > ?")
		} else {
			where = append(where, "i.id < ?")
		}
		args = append(args, f.OffsetID)
	}
	if f.UpdatedSince > 0 {
		where = append(where, "i.last_modified >= ?")
		args = append(args, f.UpdatedSince)
	}
	if !f.IncludeFiltered {
		where = append(where, "i.filtered = 0")
	}

	sel := "SELECT " + itemsCols + " FROM items i LEFT JOIN feeds x ON x.id = i.feed_id"
	if countOnly {
		sel = "SELECT COUNT(*) FROM items i"
	}
	q := sel + " WHERE " + strings.Join(where, " AND ")

	if !countOnly {
		if f.OldestFirst {
			q += " ORDER BY i.id ASC"
		} else {
			q += " ORDER BY i.id DESC"
		}
		if f.BatchSize >= 0 {
			q += fmt.Sprintf(" LIMIT %d", f.BatchSize)
		}
	}
	return q, args, nil
}

func scanItem(row interface{ Scan(...any) error }) (*Item, error) {
	it := &Item{}
	var unread, starred, full, filtered int
	err := row.Scan(&it.ID, &it.GUID, &it.GUIDHash, &it.URL, &it.Title, &it.Author, &it.PubDate,
		&it.Body, &it.EnclosureMime, &it.EnclosureLink, &it.MediaThumbnail, &it.MediaDescription,
		&it.FeedID, &unread, &starred, &it.LastModified, &it.Fingerprint, &filtered, &full)
	if err != nil {
		return nil, err
	}
	it.Unread = unread != 0
	it.Starred = starred != 0
	it.Filtered = filtered != 0
	it.FeedFullContent = full != 0
	return it, nil
}

// ListItems applies the filter and returns the items.
func (s *Store) ListItems(f ItemFilter) ([]Item, error) {
	q, args, err := buildItemQuery(f, false)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Item{}
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *it)
	}
	return out, rows.Err()
}

// CountItems counts the items that match the filter (ignores pagination).
func (s *Store) CountItems(f ItemFilter) (int64, error) {
	f.BatchSize = -1
	q, args, err := buildItemQuery(f, true)
	if err != nil {
		return 0, err
	}
	var n int64
	if err := s.db.QueryRow(q, args...).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// searchFilter builds the WHERE clauses (and args) of SearchItems scoping
// (user, type/id, getRead, includeFiltered) without the search predicate, so
// the LIKE and the FTS paths share the exact same ItemFilter semantics.
func searchFilter(f ItemFilter) ([]string, []any, error) {
	var where []string
	var args []any
	where = append(where, "i.user_id = ?")
	args = append(args, f.UserID)

	switch f.Type {
	case 0: // feed
		where = append(where, "i.feed_id = ?")
		args = append(args, f.ID)
	case 1: // folder (includes subfolders, one level, #41)
		where = append(where, "i.feed_id IN (SELECT id FROM feeds WHERE user_id = ? AND (folder_id = ? OR folder_id IN (SELECT id FROM folders WHERE parent_id = ?)))")
		args = append(args, f.UserID, f.ID, f.ID)
	case 2: // starred
		where = append(where, "i.starred = 1")
	case 3: // all
	default:
		return nil, nil, fmt.Errorf("invalid type: %d", f.Type)
	}
	if p := readStateWhere(f); p != "" {
		where = append(where, p)
	}
	if !f.IncludeFiltered {
		where = append(where, "i.filtered = 0")
	}
	return where, args, nil
}

// SearchItems searches the user articles whose title, body or URL matches the
// query, reusing the same ItemFilter scoping (type/id) and excluding the
// filtered ones by default. It prefers the FTS5 index; while the index is
// still empty (backfill pending) it falls back to the old LIKE scan so the
// search does not return zero results. A query that becomes empty after
// cleanup returns no results (the old LIKE '%' would have matched everything).
//
// Note the semantics change: LIKE matched substrings anywhere ("obierno" found
// "gobierno"), while FTS5 matches word prefixes ("obierno" no longer finds
// "gobierno"); in exchange case and accent folding now work for Spanish.
func (s *Store) SearchItems(f ItemFilter, query string, limit int) ([]Item, error) {
	match := ftsQuery(query)
	if match == "" {
		return nil, nil
	}
	where, args, err := searchFilter(f)
	if err != nil {
		return nil, err
	}

	ready, err := s.ftsReady()
	if err != nil {
		return nil, err
	}
	from := " FROM items i LEFT JOIN feeds x ON x.id = i.feed_id"
	if ready {
		from = " FROM items i JOIN items_fts ON items_fts.rowid = i.id LEFT JOIN feeds x ON x.id = i.feed_id"
		where = append(where, "items_fts MATCH ?")
		args = append(args, match)
	} else {
		like := "%" + strings.ToLower(query) + "%"
		where = append(where,
			"(LOWER(i.title) LIKE ? OR LOWER(i.body) LIKE ? OR LOWER(i.url) LIKE ?)")
		args = append(args, like, like, like)
	}

	q := "SELECT " + itemsCols + from + " WHERE " + strings.Join(where, " AND ")
	if f.OldestFirst {
		q += " ORDER BY i.id ASC"
	} else {
		q += " ORDER BY i.id DESC"
	}
	if limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", limit)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Item{}
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *it)
	}
	return out, rows.Err()
}

// NewestItemID returns MAX(id) of the user (0 if there are no items).
func (s *Store) NewestItemID(userID int64) (int64, error) {
	var n sql.NullInt64
	if err := s.db.QueryRow(`SELECT MAX(id) FROM items WHERE user_id = ?`, userID).Scan(&n); err != nil {
		return 0, err
	}
	return n.Int64, nil
}

// StarredCount counts the starred items of the user.
func (s *Store) StarredCount(userID int64) (int64, error) {
	var n int64
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM items WHERE user_id = ? AND starred = 1`, userID).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// markItems updates a boolean column (unread|starred) for a list of
// user ids, touching last_modified (requirement of /items/updated).
// isStarStamp: for star/unstar, an implicit unread=0 does not apply.
func (s *Store) markItems(userID int64, ids []int64, col string, val bool) error {
	if len(ids) == 0 {
		return nil
	}
	v := 0
	if val {
		v = 1
	}
	if col != "unread" && col != "starred" {
		return fmt.Errorf("invalid column: %s", col)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "UPDATE items SET %s = ?, last_modified = ? WHERE user_id = ? AND id IN (", col)
	args := []any{v, now(), userID}
	for i, id := range ids {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString("?")
		args = append(args, id)
	}
	sb.WriteString(")")
	_, err := s.db.Exec(sb.String(), args...)
	return err
}

// MarkItemsUnreadFlag sets unread=true/false for the given ids.
func (s *Store) MarkItemsUnreadFlag(userID int64, ids []int64, unread bool) error {
	return s.markItems(userID, ids, "unread", unread)
}

// MarkItemsStarFlag sets starred=true/false for the given ids.
func (s *Store) MarkItemsStarFlag(userID int64, ids []int64, starred bool) error {
	return s.markItems(userID, ids, "starred", starred)
}

// ItemExists checks that the item belongs to the user.
func (s *Store) ItemExists(userID, itemID int64) (bool, error) {
	var one int
	err := s.db.QueryRow(`SELECT 1 FROM items WHERE user_id = ? AND id = ?`, userID, itemID).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// MarkAllRead marks as read all the user items with id <= maxID.
// maxID = 0 -> no cap (everything). It returns the affected ones.
func (s *Store) MarkAllRead(userID int64, maxID int64, scope string, scopeID int64) (int64, error) {
	q := `UPDATE items SET unread = 0, last_modified = ? WHERE user_id = ? AND unread = 1`
	args := []any{now(), userID}
	if maxID > 0 {
		q += ` AND id <= ?`
		args = append(args, maxID)
	}
	switch scope {
	case "all":
	case "feed":
		q += ` AND feed_id = ?`
		args = append(args, scopeID)
	case "folder":
		q += ` AND feed_id IN (SELECT id FROM feeds WHERE user_id = ? AND (folder_id = ? OR folder_id IN (SELECT id FROM folders WHERE parent_id = ?)))`
		args = append(args, userID, scopeID, scopeID)
	default:
		return 0, fmt.Errorf("invalid scope: %s", scope)
	}
	res, err := s.db.Exec(q, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PurgeOldItems deletes read non-starred items with last_modified before
// the threshold (global retention), EXCEPT the feeds that have their own override
// (those are handled in PurgeOldItemsByFeed). It returns the deleted ones.
func (s *Store) PurgeOldItems(olderThan int64) (int64, error) {
	res, err := s.db.Exec(
		`DELETE FROM items WHERE unread = 0 AND starred = 0 AND last_modified < ? AND
		 feed_id NOT IN (SELECT id FROM feeds WHERE retention_days > 0)`, olderThan)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PurgeOldItemsByFeed deletes read non-starred items of a given feed with
// last_modified before the threshold (per-feed retention). It returns the deleted ones.
func (s *Store) PurgeOldItemsByFeed(feedID, olderThan int64) (int64, error) {
	res, err := s.db.Exec(
		`DELETE FROM items WHERE feed_id = ? AND unread = 0 AND starred = 0 AND last_modified < ?`,
		feedID, olderThan)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// SetFeedRetentionDays sets the retention override of the feed (0 = use the global one).
func (s *Store) SetFeedRetentionDays(feedID, userID, days int64) error {
	res, err := s.db.Exec(`UPDATE feeds SET retention_days = ? WHERE id = ? AND user_id = ?`,
		days, feedID, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// FeedsWithRetentionOverride returns the ids of feeds with their own retention.
func (s *Store) FeedsWithRetentionOverride() ([]struct {
	ID   int64
	Days int64
}, error) {
	rows, err := s.db.Query(`SELECT id, retention_days FROM feeds WHERE retention_days > 0`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []struct {
		ID   int64
		Days int64
	}{}
	for rows.Next() {
		var r struct {
			ID   int64
			Days int64
		}
		if err := rows.Scan(&r.ID, &r.Days); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetItemFull returns the cached full body ("" if there is none).
func (s *Store) GetItemFull(itemID int64) (string, error) {
	var body string
	err := s.db.QueryRow(`SELECT body FROM item_full WHERE item_id = ?`, itemID).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return body, nil
}

// SaveItemFull stores/updates the extracted full body.
func (s *Store) SaveItemFull(itemID int64, body string) error {
	_, err := s.db.Exec(
		`INSERT INTO item_full (item_id, body, fetched_at) VALUES (?, ?, ?)
		 ON CONFLICT(item_id) DO UPDATE SET body = excluded.body, fetched_at = excluded.fetched_at`,
		itemID, body, now())
	return err
}

// GetItemURL returns the original URL of the item (to extract the full body).
func (s *Store) GetItemURL(userID, itemID int64) (string, error) {
	var u string
	err := s.db.QueryRow(`SELECT url FROM items WHERE user_id = ? AND id = ?`, userID, itemID).Scan(&u)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return u, err
}

// GetItemFeedID returns the feed an item of the user belongs to.
func (s *Store) GetItemFeedID(userID, itemID int64) (int64, error) {
	var fid int64
	err := s.db.QueryRow(`SELECT feed_id FROM items WHERE user_id = ? AND id = ?`, userID, itemID).Scan(&fid)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return fid, err
}

// SetItemURLForTesting rewrites the URL of an item (extraction tests only).
func (s *Store) SetItemURLForTesting(itemID int64, url string) error {
	_, err := s.db.Exec(`UPDATE items SET url = ? WHERE id = ?`, url, itemID)
	return err
}

// ItemClusterKeys returns the cluster_key of the given ids ("" if it has none).
func (s *Store) ItemClusterKeys(userID int64, ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	if len(ids) == 0 {
		return out, nil
	}
	q := `SELECT id, cluster_key FROM items WHERE user_id = ? AND id IN (`
	args := []any{userID}
	for i, id := range ids {
		if i > 0 {
			q += ","
		}
		q += "?"
		args = append(args, id)
	}
	q += `)`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var k string
		if err := rows.Scan(&id, &k); err != nil {
			return nil, err
		}
		out[id] = k
	}
	return out, rows.Err()
}

// Cluster: grouping of the same story across several feeds.
type Cluster struct {
	Size      int64
	PrimaryID int64
}

// Clusters returns, for the given cluster_keys, the cluster size and the
// primary item (the one with the highest id = most recently inserted).
func (s *Store) Clusters(userID int64, keys []string) (map[string]Cluster, error) {
	out := map[string]Cluster{}
	if len(keys) == 0 {
		return out, nil
	}
	q := `SELECT cluster_key, COUNT(*), MAX(id) FROM items
		WHERE user_id = ? AND cluster_key <> '' AND cluster_key IN (`
	args := []any{userID}
	for i, k := range keys {
		if i > 0 {
			q += ","
		}
		q += "?"
		args = append(args, k)
	}
	q += `) GROUP BY cluster_key HAVING COUNT(*) > 1`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var k string
		var size, prim int64
		if err := rows.Scan(&k, &size, &prim); err != nil {
			return nil, err
		}
		out[k] = Cluster{Size: size, PrimaryID: prim}
	}
	return out, rows.Err()
}
