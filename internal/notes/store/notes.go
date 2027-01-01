package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gnacho/ocapps/internal/common/webdav"
)

type Note struct {
	ID        int64  `json:"id"`
	Etag      string `json:"etag"`
	Readonly  bool   `json:"readonly"`
	Modified  int64  `json:"modified"`
	Title     string `json:"title"`
	Category  string `json:"category"`
	Content   string `json:"content"`
	Favorite  bool   `json:"favorite"`
	DeletedAt int64  `json:"deletedAt,omitempty"`
}

type Settings map[string]string

func (s *Store) Close() error {
	return s.db.Close()
}

// noteSession is the per-request WebDAV context of one user: the DAV client,
// the personal-space URL and the resolved notes-folder configuration.
type noteSession struct {
	dav    *webdav.Client
	space  string // personal space webDavUrl (no trailing slash)
	root   string // notesPath from settings ("" = the space root)
	suffix string // fileSuffix from settings
}

// noteSession resolves the WebDAV context of a user from the registry and the
// per-user settings.
func (s *Store) noteSession(ctx context.Context, user string) (*noteSession, error) {
	dav := s.provider.DavFor(ctx, user)
	if dav == nil {
		return nil, errors.New("no active WebDAV session for this user")
	}
	space, err := s.provider.PersonalSpace(ctx, user)
	if err != nil {
		return nil, err
	}
	settings, err := s.getSettings(user)
	if err != nil {
		return nil, err
	}
	return &noteSession{
		dav:    dav,
		space:  strings.TrimRight(space, "/"),
		root:   strings.Trim(settings["notesPath"], "/"),
		suffix: settings["fileSuffix"],
	}, nil
}

// href builds the full URL of a notes-root-relative path (escaped per segment).
func (ns *noteSession) href(rel string) string {
	rel = strings.Trim(rel, "/")
	combined := ns.root
	if rel != "" {
		if combined == "" {
			combined = rel
		} else {
			combined = combined + "/" + rel
		}
	}
	return ns.dav.SpaceFileURL(ns.space, combined)
}

// relPath strips the notes-root prefix from an absolute WebDAV href returned by
// PROPFIND, returning the path relative to the notes folder (the notes_index
// key), percent-decoded.
func (ns *noteSession) relPath(href string) string {
	rootPath := ""
	if u, err := url.Parse(ns.href("")); err == nil {
		rootPath = u.Path
	}
	h := href
	if u, err := url.Parse(href); err == nil && u.Path != "" {
		h = u.Path
	}
	prefix := strings.TrimRight(rootPath, "/") + "/"
	h = strings.TrimPrefix(h, prefix)
	return strings.Trim(h, "/")
}

// stat reads the live etag (unquoted) and modified timestamp of a note file by
// listing its parent (the client's Propfind excludes the resource itself even
// at depth 0, so a parent depth-1 listing is the way to read a single file's
// metadata).
func (ns *noteSession) stat(ctx context.Context, rel string) (string, int64) {
	dir := ""
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		dir = rel[:i]
	}
	entries, err := ns.dav.Propfind(ctx, ns.href(dir), 1)
	if err != nil {
		return "", 0
	}
	for _, e := range entries {
		if ns.relPath(e.Href) == rel {
			return strings.Trim(e.ETag, "\""), e.LastModified.Unix()
		}
	}
	return "", 0
}

// NotesRoot returns the full URL of the user's notes folder (personal space +
// notesPath), used by the API to address the user's attachments.
func (s *Store) NotesRoot(ctx context.Context, user string) (string, error) {
	ns, err := s.noteSession(ctx, user)
	if err != nil {
		return "", err
	}
	return ns.href(""), nil
}

// notePath builds the WebDAV path (relative to the notes root) for a note:
// category segments then title+suffix.
func notePath(category, title, suffix string) string {
	var segs []string
	if category != "" {
		for _, seg := range strings.Split(category, "/") {
			seg = strings.TrimSpace(seg)
			if seg != "" {
				segs = append(segs, seg)
			}
		}
	}
	segs = append(segs, title+suffix)
	return strings.Join(segs, "/")
}

// noteTitleAndCategory splits a WebDAV path into its title (last segment minus
// the suffix) and category (parent segments, "" at the root).
func noteTitleAndCategory(p, suffix string) (title, category string) {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		category = p[:i]
		title = p[i+1:]
	} else {
		title = p
	}
	title = strings.TrimSuffix(title, suffix)
	return title, category
}

// trailingCounter matches the " (N)" suffix Nextcloud Notes appends to a note
// title when another note already uses it.
var trailingCounter = regexp.MustCompile(`\s\((\d+)\)$`)

// noteExists reports whether a file (not a folder) already exists at the
// notes-root-relative path rel.
func (s *Store) noteExists(ctx context.Context, ns *noteSession, rel string) (bool, error) {
	dir := ""
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		dir = rel[:i]
	}
	entries, err := ns.dav.Propfind(ctx, ns.href(dir), 1)
	if err != nil {
		if errors.Is(err, webdav.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	for _, e := range entries {
		if !e.IsDir && ns.relPath(e.Href) == rel {
			return true, nil
		}
	}
	return false, nil
}

// uniqueNoteRel returns a notes-root-relative path for a note in category that
// does not collide with an existing note file, plus the title it resolves to.
// A taken name gets " (2)", " (3)"... appended to the title, like Nextcloud
// Notes does, so creating or renaming a note never overwrites another note
// that happens to share its title.
//
// self is the path the note already has when renaming ("" when creating): its
// own file is not a collision, so renaming a note to the title it currently
// resolves to keeps that path instead of jumping to the next free suffix.
func (s *Store) uniqueNoteRel(ctx context.Context, ns *noteSession, category, title, self string) (rel, resolved string, err error) {
	base := title
	next := 2
	if m := trailingCounter.FindStringSubmatch(title); m != nil {
		if n, perr := strconv.Atoi(m[1]); perr == nil {
			base = title[:len(title)-len(m[0])]
			next = n + 1
		}
	}
	candidate := title
	for {
		rel = notePath(category, candidate, ns.suffix)
		taken, err := s.noteExists(ctx, ns, rel)
		if err != nil {
			return "", "", err
		}
		if !taken || rel == self {
			return rel, candidate, nil
		}
		candidate = fmt.Sprintf("%s (%d)", base, next)
		next++
	}
}

// ensureDir Mkcols the notes root (when configured) and each category segment
// in order. Mkcol is idempotent.
func (s *Store) ensureDir(ctx context.Context, ns *noteSession, category string) error {
	if ns.root != "" {
		if err := ns.dav.Mkcol(ctx, ns.href("")); err != nil {
			return err
		}
	}
	if category == "" {
		return nil
	}
	var cur string
	for _, seg := range strings.Split(category, "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		if err := ns.dav.Mkcol(ctx, ns.href(cur)); err != nil {
			return err
		}
	}
	return nil
}

// collectNoteFiles walks the WebDAV tree under dir (notes-root-relative) and
// returns the note files (non-collections), skipping .attachments.<id> folders.
// When recursive is false only the immediate children of dir are considered.
func (s *Store) collectNoteFiles(ctx context.Context, ns *noteSession, dir string, recursive bool) ([]webdav.Entry, error) {
	items, err := ns.dav.Propfind(ctx, ns.href(dir), 1)
	if err != nil {
		if errors.Is(err, webdav.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	var files []webdav.Entry
	for _, it := range items {
		rel := ns.relPath(it.Href)
		if it.IsDir {
			// rel == dir is the queried folder's own entry slipping through as
			// a child (belt-and-braces on top of the webdav client's own
			// self-entry filtering, PROPFIND depth 1 always includes the
			// resource itself for collections): without this, recursing into
			// it again recurses forever, one real network round trip per
			// iteration (found live in production during notes Phase 2
			// validation).
			if rel == "" || rel == dir {
				continue
			}
			if isAttachmentsFolder(rel) {
				continue
			}
			if recursive {
				sub, err := s.collectNoteFiles(ctx, ns, rel, true)
				if err != nil {
					return nil, err
				}
				files = append(files, sub...)
			}
		} else {
			files = append(files, it)
		}
	}
	return files, nil
}

func isAttachmentsFolder(p string) bool {
	base := p
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		base = p[i+1:]
	}
	return strings.HasPrefix(base, ".attachments.")
}

// indexForPath returns the (id, favorite, deleted_at) of a WebDAV path for a
// user, lazily indexing the path the first time it is seen (a file that exists
// in the user's own space but was not yet written through this store).
func (s *Store) indexForPath(user, rel string) (id, favorite, deletedAt int64, err error) {
	err = s.db.QueryRow(
		`SELECT id, favorite, deleted_at FROM notes_index WHERE user=? AND path=?`,
		user, rel,
	).Scan(&id, &favorite, &deletedAt)
	if err == sql.ErrNoRows {
		res, err := s.db.Exec(
			`INSERT INTO notes_index (user, path, favorite) VALUES (?,?,0)`,
			user, rel,
		)
		if err != nil {
			return 0, 0, 0, err
		}
		id, _ := res.LastInsertId()
		return id, 0, 0, nil
	}
	if err != nil {
		return 0, 0, 0, err
	}
	return id, favorite, deletedAt, nil
}

// noteFromEntry builds a Note from a PROPFIND entry: it lazily indexes the path
// and reads the content live. It returns ok=false (with a nil note) for a
// trashed note, which the listing excludes.
func (s *Store) noteFromEntry(ctx context.Context, ns *noteSession, user string, e webdav.Entry) (*Note, bool, error) {
	rel := ns.relPath(e.Href)
	id, favInt, deletedAt, err := s.indexForPath(user, rel)
	if err != nil {
		return nil, false, err
	}
	if deletedAt > 0 {
		return nil, false, nil
	}
	data, found, err := ns.dav.GetSmall(ctx, e.Href)
	if errors.Is(err, webdav.ErrTooLarge) {
		// One oversized file must not take the whole listing down.
		slog.Warn("notes: file too large, left out of the listing", "path", rel)
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !found {
		return nil, false, sql.ErrNoRows
	}
	title, category := noteTitleAndCategory(rel, ns.suffix)
	return &Note{
		ID:       id,
		Etag:     strings.Trim(e.ETag, "\""),
		Modified: e.LastModified.Unix(),
		Title:    title,
		Category: category,
		Content:  string(data),
		Favorite: favInt == 1,
	}, true, nil
}

func (s *Store) CreateNote(ctx context.Context, user, title, content, category string) (*Note, error) {
	ns, err := s.noteSession(ctx, user)
	if err != nil {
		return nil, err
	}
	if err := s.ensureDir(ctx, ns, category); err != nil {
		return nil, err
	}
	rel, title, err := s.uniqueNoteRel(ctx, ns, category, title, "")
	if err != nil {
		return nil, err
	}
	if err := ns.dav.Put(ctx, ns.href(rel), "text/markdown", []byte(content)); err != nil {
		return nil, err
	}
	etag, modified := ns.stat(ctx, rel)
	id, _, _, err := s.indexForPath(user, rel)
	if err != nil {
		return nil, err
	}
	return &Note{
		ID:       id,
		Etag:     etag,
		Modified: modified,
		Title:    title,
		Category: category,
		Content:  content,
		Favorite: false,
	}, nil
}

func (s *Store) GetNote(ctx context.Context, user string, id int64) (*Note, error) {
	ns, err := s.noteSession(ctx, user)
	if err != nil {
		return nil, err
	}
	var rel string
	var favInt int64
	err = s.db.QueryRow(
		`SELECT path, favorite FROM notes_index WHERE id=? AND user=? AND deleted_at=0`,
		id, user,
	).Scan(&rel, &favInt)
	if err == sql.ErrNoRows {
		return nil, sql.ErrNoRows
	}
	if err != nil {
		return nil, err
	}
	data, found, err := ns.dav.GetSmall(ctx, ns.href(rel))
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, sql.ErrNoRows
	}
	etag, modified := ns.stat(ctx, rel)
	title, category := noteTitleAndCategory(rel, ns.suffix)
	return &Note{
		ID:       id,
		Etag:     etag,
		Modified: modified,
		Title:    title,
		Category: category,
		Content:  string(data),
		Favorite: favInt == 1,
	}, nil
}

// ListNotes returns a user's notes, newest and favourites first.
func (s *Store) ListNotes(ctx context.Context, user, category string, limit int, pruneBefore int64) ([]Note, error) {
	ns, err := s.noteSession(ctx, user)
	if err != nil {
		return nil, err
	}
	var files []webdav.Entry
	if category != "" {
		files, err = s.collectNoteFiles(ctx, ns, category, false)
	} else {
		files, err = s.collectNoteFiles(ctx, ns, "", true)
	}
	if err != nil {
		return nil, err
	}
	notes := make([]Note, 0, len(files))
	for _, f := range files {
		n, ok, err := s.noteFromEntry(ctx, ns, user, f)
		if err != nil {
			return nil, err
		}
		if ok {
			notes = append(notes, *n)
		}
	}
	sort.SliceStable(notes, func(i, j int) bool {
		if notes[i].Favorite != notes[j].Favorite {
			return notes[i].Favorite
		}
		return notes[i].Modified > notes[j].Modified
	})
	if limit > 0 && len(notes) > limit {
		notes = notes[:limit]
	}
	return notes, nil
}

func (s *Store) UpdateNote(ctx context.Context, user string, id int64, title, content, category *string, favorite *bool) (*Note, error) {
	ns, err := s.noteSession(ctx, user)
	if err != nil {
		return nil, err
	}
	existing, err := s.GetNote(ctx, user, id)
	if err != nil {
		return nil, err
	}
	newTitle := existing.Title
	if title != nil {
		newTitle = *title
	}
	newCategory := existing.Category
	if category != nil {
		newCategory = *category
	}
	newContent := existing.Content
	if content != nil {
		newContent = *content
	}

	oldRel := notePath(existing.Category, existing.Title, ns.suffix)
	newRel := notePath(newCategory, newTitle, ns.suffix)

	if newRel != oldRel {
		if err := s.ensureDir(ctx, ns, newCategory); err != nil {
			return nil, err
		}
		newRel, newTitle, err = s.uniqueNoteRel(ctx, ns, newCategory, newTitle, oldRel)
		if err != nil {
			return nil, err
		}
		if newRel != oldRel {
			if err := ns.dav.Move(ctx, ns.href(oldRel), ns.href(newRel)); err != nil {
				return nil, err
			}
			if _, err := s.db.Exec(`UPDATE notes_index SET path=? WHERE id=? AND user=?`, newRel, id, user); err != nil {
				return nil, err
			}
		}
	}
	if content != nil {
		if err := ns.dav.Put(ctx, ns.href(newRel), "text/markdown", []byte(newContent)); err != nil {
			return nil, err
		}
	}
	favInt := int64(0)
	if existing.Favorite {
		favInt = 1
	}
	if favorite != nil {
		favInt = 0
		if *favorite {
			favInt = 1
		}
		if _, err := s.db.Exec(`UPDATE notes_index SET favorite=? WHERE id=? AND user=?`, favInt, id, user); err != nil {
			return nil, err
		}
	}
	// The answer is built from what was just written instead of reading the
	// note back from WebDAV: a failing re-read after a successful write would
	// answer 500 with the file already changed, leaving the client's ETag stale
	// and every retry of the same save rejected with 412.
	etag, modified := ns.stat(ctx, newRel)
	return &Note{
		ID:       id,
		Etag:     etag,
		Modified: modified,
		Title:    newTitle,
		Category: newCategory,
		Content:  newContent,
		Favorite: favInt == 1,
	}, nil
}

// DeleteNote moves a note to the trash. The file and its attachments stay until
// the note is restored or purged, so a mistaken delete can be undone.
func (s *Store) DeleteNote(ctx context.Context, user string, id int64) error {
	res, err := s.db.Exec(
		`UPDATE notes_index SET deleted_at=? WHERE id=? AND user=? AND deleted_at=0`,
		time.Now().Unix(), id, user,
	)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ListTrash returns the trashed notes of a user, most recently deleted first.
func (s *Store) ListTrash(ctx context.Context, user string) ([]Note, error) {
	ns, err := s.noteSession(ctx, user)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(
		`SELECT id, path, favorite, deleted_at FROM notes_index WHERE user=? AND deleted_at>0 ORDER BY deleted_at DESC`,
		user,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var notes []Note
	for rows.Next() {
		var id, favInt, deletedAt int64
		var rel string
		if err := rows.Scan(&id, &rel, &favInt, &deletedAt); err != nil {
			return nil, err
		}
		data, found, err := ns.dav.GetSmall(ctx, ns.href(rel))
		if errors.Is(err, webdav.ErrTooLarge) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		etag, modified := ns.stat(ctx, rel)
		title, category := noteTitleAndCategory(rel, ns.suffix)
		notes = append(notes, Note{
			ID:        id,
			Etag:      etag,
			Modified:  modified,
			Title:     title,
			Category:  category,
			Content:   string(data),
			Favorite:  favInt == 1,
			DeletedAt: deletedAt,
		})
	}
	return notes, rows.Err()
}

// RestoreNote takes a note out of the trash. It keeps its id, its etag and its
// modified time, so clients see it again on the next pull.
func (s *Store) RestoreNote(ctx context.Context, user string, id int64) error {
	res, err := s.db.Exec(
		`UPDATE notes_index SET deleted_at=0 WHERE id=? AND user=? AND deleted_at>0`, id, user,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// PurgeNote deletes a trashed note for good (its file and its attachments
// folder), then removes its index row. Only notes already in the trash can be
// purged, so a live note is never lost by this path.
func (s *Store) PurgeNote(ctx context.Context, user string, id int64) error {
	ns, err := s.noteSession(ctx, user)
	if err != nil {
		return err
	}
	var rel string
	err = s.db.QueryRow(
		`SELECT path FROM notes_index WHERE id=? AND user=? AND deleted_at>0`, id, user,
	).Scan(&rel)
	if err == sql.ErrNoRows {
		return sql.ErrNoRows
	}
	if err != nil {
		return err
	}
	if err := s.purgeOne(ctx, ns, id, rel); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM notes_index WHERE id=? AND user=?`, id, user); err != nil {
		return err
	}
	return nil
}

// PurgeTrash empties the trash of a user and returns the ids it removed.
func (s *Store) PurgeTrash(ctx context.Context, user string) ([]int64, error) {
	return s.purge(ctx, user, 0)
}

// PurgeExpired removes the trashed notes of a user deleted before the given
// timestamp and returns their ids.
func (s *Store) PurgeExpired(ctx context.Context, user string, before int64) ([]int64, error) {
	return s.purge(ctx, user, before)
}

func (s *Store) purge(ctx context.Context, user string, before int64) ([]int64, error) {
	ns, err := s.noteSession(ctx, user)
	if err != nil {
		return nil, err
	}
	query := `SELECT id, path FROM notes_index WHERE user=? AND deleted_at>0`
	args := []interface{}{user}
	if before > 0 {
		query += ` AND deleted_at<?`
		args = append(args, before)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	type item struct {
		id  int64
		rel string
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.rel); err != nil {
			_ = rows.Close()
			return nil, err
		}
		items = append(items, it)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var ids []int64
	for _, it := range items {
		if err := s.purgeOne(ctx, ns, it.id, it.rel); err != nil {
			return ids, err
		}
		if _, err := s.db.Exec(`DELETE FROM notes_index WHERE id=?`, it.id); err != nil {
			return ids, err
		}
		ids = append(ids, it.id)
	}
	return ids, nil
}

// purgeOne deletes a note file and its .attachments.<id> sibling folder.
func (s *Store) purgeOne(ctx context.Context, ns *noteSession, id int64, rel string) error {
	if err := ns.dav.Delete(ctx, ns.href(rel)); err != nil {
		return err
	}
	if err := ns.dav.Delete(ctx, ns.href(attachmentsRel(rel, id))); err != nil {
		return err
	}
	return nil
}

// attachmentsRel is the notes-root-relative path of a note's attachments folder
// (a sibling of the note file inside its category folder).
func attachmentsRel(noteRel string, id int64) string {
	dir := ""
	if i := strings.LastIndexByte(noteRel, '/'); i >= 0 {
		dir = noteRel[:i+1]
	}
	return dir + fmt.Sprintf(".attachments.%d", id)
}

func (s *Store) SearchNotes(ctx context.Context, user, query string, maxResults int) ([]Note, error) {
	ns, err := s.noteSession(ctx, user)
	if err != nil {
		return nil, err
	}
	files, err := s.collectNoteFiles(ctx, ns, "", true)
	if err != nil {
		return nil, err
	}
	lowerQ := strings.ToLower(query)
	var out []Note
	for _, f := range files {
		n, ok, err := s.noteFromEntry(ctx, ns, user, f)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if strings.Contains(strings.ToLower(n.Title), lowerQ) || strings.Contains(strings.ToLower(n.Content), lowerQ) {
			out = append(out, *n)
			if maxResults > 0 && len(out) >= maxResults {
				break
			}
		}
	}
	return out, nil
}

// getSettings reads the per-user settings, seeding the defaults lazily on first
// read.
func (s *Store) getSettings(user string) (Settings, error) {
	settings := make(Settings)
	rows, err := s.db.Query(`SELECT key, value FROM settings WHERE user=?`, user)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		settings[key] = value
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if len(settings) == 0 {
		defaults := Settings{"notesPath": "Notes", "fileSuffix": ".md"}
		for key, value := range defaults {
			if _, err := s.db.Exec(`INSERT OR REPLACE INTO settings (user, key, value) VALUES (?,?,?)`, user, key, value); err != nil {
				return nil, err
			}
		}
		return defaults, nil
	}
	return settings, nil
}

func (s *Store) GetSettings(ctx context.Context, user string) (Settings, error) {
	return s.getSettings(user)
}

func (s *Store) UpdateSettings(ctx context.Context, user string, newSettings Settings) (Settings, error) {
	current, err := s.getSettings(user)
	if err != nil {
		return nil, err
	}

	for key, value := range newSettings {
		if value == "" {
			switch key {
			case "notesPath":
				value = "Notes"
			case "fileSuffix":
				value = ".md"
			default:
				value = ""
			}
		}
		current[key] = value
		_, err := s.db.Exec(`INSERT OR REPLACE INTO settings (user, key, value) VALUES (?,?,?)`, user, key, value)
		if err != nil {
			return nil, err
		}
	}

	return current, nil
}
