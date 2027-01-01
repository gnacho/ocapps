package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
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

// ErrConflict means the note changed since the version the caller started from.
var ErrConflict = errors.New("note changed since it was read")

type Settings map[string]string

// root is the notes folder without slashes at the ends ("" = the space root).
func (st Settings) root() string { return strings.Trim(st["notesPath"], "/") }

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
		root:   settings.root(),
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
func (s *Store) uniqueNoteRel(ctx context.Context, ns *noteSession, category, title, suffix, self string) (rel, resolved string, err error) {
	title = strings.ReplaceAll(title, "/", "-") // it is a file name, not a path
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
		rel = notePath(category, candidate, suffix)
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
// returns the note files (see isNoteFile), skipping .attachments.<id> folders.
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
		} else if isNoteFile(rel, ns.suffix) {
			files = append(files, it)
		}
	}
	return files, nil
}

// isNoteFile reports whether a file is a note. The extensions are the ones
// Nextcloud Notes accepts, plus the configured suffix. Anything else (images of
// an imported Markdown export, PDFs) stays in the space but is not a note.
func isNoteFile(rel, suffix string) bool {
	switch strings.ToLower(path.Ext(rel)) {
	case ".md", ".markdown", ".txt", ".org", ".note":
		return true
	}
	return strings.HasSuffix(rel, suffix)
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
func (s *Store) indexForPath(ns *noteSession, user, rel string) (id, favorite, deletedAt int64, err error) {
	var root sql.NullString
	err = s.db.QueryRow(
		`SELECT id, favorite, deleted_at, root FROM notes_index
		 WHERE user=? AND path=? AND (root=? OR root IS NULL) ORDER BY root IS NULL LIMIT 1`,
		user, rel, ns.root,
	).Scan(&id, &favorite, &deletedAt, &root)
	if err == sql.ErrNoRows {
		res, err := s.db.Exec(
			`INSERT INTO notes_index (user, root, path, favorite) VALUES (?,?,?,0)`,
			user, ns.root, rel,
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
	// A live note seen in this folder belongs to it. For one in the trash the
	// folder stays unknown, seeing a file with its name proves nothing.
	if !root.Valid && deletedAt == 0 {
		if _, err := s.db.Exec(`UPDATE notes_index SET root=? WHERE id=?`, ns.root, id); err != nil {
			return 0, 0, 0, err
		}
	}
	return id, favorite, deletedAt, nil
}

// forgetPath drops the index row left by a file that no longer exists, so the
// note about to take its path does not inherit its id, its favourite flag or
// its place in the trash.
func (s *Store) forgetPath(ns *noteSession, user, rel string) error {
	_, err := s.db.Exec(
		`DELETE FROM notes_index WHERE user=? AND path=? AND (root=? OR root IS NULL)`, user, rel, ns.root,
	)
	return err
}

// noteFromEntry builds a Note from a PROPFIND entry: it lazily indexes the path
// and reads the content live. It returns ok=false (with a nil note) for a
// trashed note, which the listing excludes.
func (s *Store) noteFromEntry(ctx context.Context, ns *noteSession, user string, e webdav.Entry) (*Note, bool, error) {
	rel := ns.relPath(e.Href)
	id, favInt, deletedAt, err := s.indexForPath(ns, user, rel)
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
	rel, title, err := s.createFile(ctx, ns, user, category, title, content)
	if err != nil {
		return nil, err
	}
	etag, modified := ns.stat(ctx, rel)
	id, _, _, err := s.indexForPath(ns, user, rel)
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

// createFile writes a new note file under the first free name. The name can be
// taken between the check and the write, then it looks for the next one. The
// lock covers the servers that ignore If-None-Match (OpenCloud up to 9.3).
func (s *Store) createFile(ctx context.Context, ns *noteSession, user, category, title, content string) (rel, resolved string, err error) {
	mu, _ := s.creating.LoadOrStore(user, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	for range 10 {
		rel, resolved, err = s.uniqueNoteRel(ctx, ns, category, title, ns.suffix, "")
		if err != nil {
			return "", "", err
		}
		if err = s.forgetPath(ns, user, rel); err != nil {
			return "", "", err
		}
		err = ns.dav.PutNew(ctx, ns.href(rel), "text/markdown", []byte(content))
		if !errors.Is(err, webdav.ErrPrecondition) {
			break
		}
	}
	return rel, resolved, err
}

func (s *Store) GetNote(ctx context.Context, user string, id int64) (*Note, error) {
	ns, err := s.noteSession(ctx, user)
	if err != nil {
		return nil, err
	}
	n, _, err := s.getNote(ctx, ns, user, id)
	return n, err
}

// getNote also returns the real path of the note, which the title and category
// cannot rebuild when the file does not end in the configured suffix.
func (s *Store) getNote(ctx context.Context, ns *noteSession, user string, id int64) (*Note, string, error) {
	var rel string
	var favInt int64
	err := s.db.QueryRow(
		`SELECT path, favorite FROM notes_index WHERE id=? AND user=? AND deleted_at=0 AND (root=? OR root IS NULL)`,
		id, user, ns.root,
	).Scan(&rel, &favInt)
	if err != nil {
		return nil, "", err
	}
	// Older versions indexed every file, so an image can still have an id.
	if !isNoteFile(rel, ns.suffix) {
		return nil, "", sql.ErrNoRows
	}
	data, found, err := ns.dav.GetSmall(ctx, ns.href(rel))
	if err != nil {
		return nil, "", err
	}
	if !found {
		return nil, "", sql.ErrNoRows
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
	}, rel, nil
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
	return s.UpdateNoteIfMatch(ctx, user, id, "", title, content, category, favorite)
}

// UpdateNoteIfMatch updates a note only if it still has the given etag, and
// returns ErrConflict otherwise. An empty etag skips the check.
func (s *Store) UpdateNoteIfMatch(ctx context.Context, user string, id int64, etag string, title, content, category *string, favorite *bool) (*Note, error) {
	ns, err := s.noteSession(ctx, user)
	if err != nil {
		return nil, err
	}
	existing, oldRel, err := s.getNote(ctx, ns, user, id)
	if err != nil {
		return nil, err
	}
	if etag != "" && etag != existing.Etag {
		return nil, ErrConflict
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

	newRel := oldRel
	if newTitle != existing.Title || newCategory != existing.Category {
		if err := s.ensureDir(ctx, ns, newCategory); err != nil {
			return nil, err
		}
		// A file with another extension keeps it.
		name, suffix := newTitle, ns.suffix
		if !strings.HasSuffix(oldRel, suffix) {
			suffix = path.Ext(oldRel)
			name = strings.TrimSuffix(name, suffix)
		}
		newRel, _, err = s.uniqueNoteRel(ctx, ns, newCategory, name, suffix, oldRel)
		if err != nil {
			return nil, err
		}
		newTitle, _ = noteTitleAndCategory(newRel, ns.suffix)
	}
	// The content goes first: if the note changed in the meantime nothing else
	// has been touched yet.
	if content != nil {
		if etag != "" {
			err = ns.dav.PutIfMatch(ctx, ns.href(oldRel), "text/markdown", []byte(newContent), etag)
		} else {
			err = ns.dav.Put(ctx, ns.href(oldRel), "text/markdown", []byte(newContent))
		}
		if errors.Is(err, webdav.ErrPrecondition) {
			return nil, ErrConflict
		}
		if err != nil {
			return nil, err
		}
	}
	if newRel != oldRel {
		if err := s.moveNote(ctx, ns, user, id, oldRel, newRel); err != nil {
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

// moveNote moves a note file, its attachments folder and its index row.
func (s *Store) moveNote(ctx context.Context, ns *noteSession, user string, id int64, from, to string) error {
	oldAtt, newAtt := attachmentsRel(from, id), attachmentsRel(to, id)
	if oldAtt != newAtt {
		if err := s.moveAttachments(ctx, ns, oldAtt, newAtt); err != nil {
			return err
		}
	}
	if err := ns.dav.Move(ctx, ns.href(from), ns.href(to)); err != nil {
		if oldAtt != newAtt {
			if back := s.moveAttachments(ctx, ns, newAtt, oldAtt); back != nil {
				slog.Warn("notes: attachments left in the new category", "note", id, "err", back)
			}
		}
		return err
	}
	if err := s.forgetPath(ns, user, to); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE notes_index SET path=?, root=? WHERE id=? AND user=?`, to, ns.root, id, user)
	return err
}

// moveAttachments moves an attachments folder, if there is one. When the
// destination already has files it adds to them without replacing any.
func (s *Store) moveAttachments(ctx context.Context, ns *noteSession, from, to string) error {
	err := ns.dav.Move(ctx, ns.href(from), ns.href(to))
	if errors.Is(err, webdav.ErrNotFound) {
		return nil
	}
	if !errors.Is(err, webdav.ErrPrecondition) {
		return err
	}
	files, err := ns.dav.Propfind(ctx, ns.href(from), 1)
	if err != nil {
		return err
	}
	for _, f := range files {
		rel := ns.relPath(f.Href)
		if f.IsDir || rel == from {
			continue
		}
		err := ns.dav.Move(ctx, ns.href(rel), ns.href(to+"/"+path.Base(rel)))
		if err != nil && !errors.Is(err, webdav.ErrPrecondition) {
			return err
		}
	}
	return nil
}

// DeleteNote moves a note to the trash. The file and its attachments stay until
// the note is restored or purged, so a mistaken delete can be undone.
func (s *Store) DeleteNote(ctx context.Context, user string, id int64) error {
	settings, err := s.getSettings(user)
	if err != nil {
		return err
	}
	root := settings.root()
	res, err := s.db.Exec(
		`UPDATE notes_index SET deleted_at=?, root=? WHERE id=? AND user=? AND deleted_at=0 AND (root=? OR root IS NULL)`,
		time.Now().Unix(), root, id, user, root,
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
		`SELECT id, path, favorite, deleted_at FROM notes_index WHERE user=? AND deleted_at>0 AND (root=? OR root IS NULL) ORDER BY deleted_at DESC`,
		user, ns.root,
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
	settings, err := s.getSettings(user)
	if err != nil {
		return err
	}
	root := settings.root()
	res, err := s.db.Exec(
		`UPDATE notes_index SET deleted_at=0, root=? WHERE id=? AND user=? AND deleted_at>0 AND (root=? OR root IS NULL)`,
		root, id, user, root,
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
		`SELECT path FROM notes_index WHERE id=? AND user=? AND deleted_at>0 AND (root=? OR root IS NULL)`, id, user, ns.root,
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

// purge skips the notes trashed in another folder and those whose folder is not
// known: the file with that name in the current folder may be a different note.
func (s *Store) purge(ctx context.Context, user string, before int64) ([]int64, error) {
	ns, err := s.noteSession(ctx, user)
	if err != nil {
		return nil, err
	}
	query := `SELECT id, path FROM notes_index WHERE user=? AND deleted_at>0 AND root=?`
	args := []interface{}{user, ns.root}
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
