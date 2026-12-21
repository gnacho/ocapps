// Package attachments stores note attachments in the user's own OpenCloud
// space through the per-user WebDAV session, keyed by note id. The Nextcloud
// Notes API v1.4 has no listing endpoint: clients discover attachments from the
// note content, so this package only exposes save, open and delete-by-note.
//
// An attachment lives in a `.attachments.<id>` collection that is a sibling of
// the note file inside its category folder (the same placement the store's
// folder walk already skips via the `.attachments.` prefix), so the returned
// path stays category-independent and note deletion removes its attachments.
package attachments

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/gnacho/ocapps/internal/common/webdav"
)

const maxAttachmentBytes = 32 << 20 // 32 MiB

// MaxAttachmentBytes is the per-attachment size cap, exported for the API
// layer's request-body limit (file cap plus a small multipart overhead).
const MaxAttachmentBytes = maxAttachmentBytes

var (
	// ErrTooLarge is returned by Save when the attachment exceeds the cap.
	ErrTooLarge = errors.New("attachment too large")
	// ErrInvalidPath is returned when a name or API path is not acceptable.
	ErrInvalidPath = errors.New("invalid attachment path")
)

// Store persists attachments into the user's WebDAV space. It holds no disk
// root: every operation receives the resolved WebDAV client and notes root.
type Store struct {
	log *slog.Logger
}

// New builds an attachment store. It only needs a logger: the WebDAV session
// and notes root are passed per call.
func New(log *slog.Logger) (*Store, error) {
	if log == nil {
		log = slog.Default()
	}
	return &Store{log: log}, nil
}

// folderRel is the notes-root-relative path of a note's attachments folder.
func folderRel(category string, noteID int64) string {
	return path.Join(category, fmt.Sprintf(".attachments.%d", noteID))
}

// href builds the full URL of one attachment file.
func href(dav *webdav.Client, notesRoot, category string, noteID int64, name string) string {
	return dav.SpaceFileURL(notesRoot, path.Join(folderRel(category, noteID), name))
}

// Save sanitizes filename, de-duplicates it, writes it to WebDAV and returns
// the category-independent API path .attachments.<noteID>/<storedName>.
func (s *Store) Save(ctx context.Context, dav *webdav.Client, notesRoot, category string, noteID int64, filename string, r io.Reader) (string, error) {
	base := filepath.Base(filename)
	if base == "" || base == "." || base == ".." {
		return "", ErrInvalidPath
	}

	// Read up to the cap + 1 before writing anything, so a too-large upload
	// leaves no partial file behind.
	body, err := io.ReadAll(io.LimitReader(r, maxAttachmentBytes+1))
	if err != nil {
		return "", err
	}
	if len(body) > maxAttachmentBytes {
		return "", ErrTooLarge
	}

	folder := dav.SpaceFileURL(notesRoot, folderRel(category, noteID))
	if err := dav.Mkcol(ctx, folder); err != nil {
		return "", err
	}

	existing, err := dav.Propfind(ctx, folder, 1)
	if err != nil {
		return "", err
	}
	storedName := dedupName(existing, base)

	if err := dav.Put(ctx, dav.SpaceFileURL(notesRoot, path.Join(folderRel(category, noteID), storedName)), "", body); err != nil {
		return "", err
	}

	return fmt.Sprintf(".attachments.%d/%s", noteID, storedName), nil
}

// dedupName returns base, or " (n)" inserted before the extension, until a
// free slot is found among the already-present names. It mirrors Nextcloud 6.1+
// (names are kept, not randomised).
func dedupName(existing []webdav.Entry, base string) string {
	names := make(map[string]bool, len(existing))
	for _, e := range existing {
		if e.IsDir {
			continue
		}
		if name := entryBase(e.Href); name != "" {
			names[name] = true
		}
	}

	name, ext := base, ""
	if i := strings.LastIndexByte(base, '.'); i > 0 {
		name, ext = base[:i], base[i:]
	} else if i := strings.LastIndexByte(base, '.'); i == 0 {
		// Leading dot: the whole thing is the extension (hidden file).
		name, ext = "", base
	}
	if name == "" {
		name = "file"
	}
	candidate := base
	for n := 1; names[candidate]; n++ {
		candidate = fmt.Sprintf("%s (%d)%s", name, n, ext)
	}
	return candidate
}

// entryBase returns the percent-decoded last segment of a WebDAV href.
func entryBase(href string) string {
	base := href
	if i := strings.LastIndexByte(base, '/'); i >= 0 {
		base = base[i+1:]
	}
	if d, err := url.PathUnescape(base); err == nil {
		base = d
	}
	return base
}

// Open validates apiPath against the exact form .attachments.<noteID>/<base>
// (single element, no "/", no "..") and streams the attachment. It returns the
// file size (from PROPFIND) and a content type detected from the first bytes.
func (s *Store) Open(ctx context.Context, dav *webdav.Client, notesRoot, category string, noteID int64, apiPath string) (io.ReadCloser, int64, string, error) {
	prefix := fmt.Sprintf(".attachments.%d/", noteID)
	rest, ok := strings.CutPrefix(apiPath, prefix)
	if !ok {
		return nil, 0, "", ErrInvalidPath
	}
	base := filepath.Base(rest)
	if base == "" || base == "." || base == ".." || base != rest || strings.Contains(rest, "/") {
		return nil, 0, "", ErrInvalidPath
	}

	folder := dav.SpaceFileURL(notesRoot, folderRel(category, noteID))
	entries, err := dav.Propfind(ctx, folder, 1)
	if err != nil {
		return nil, 0, "", err
	}
	var size int64
	found := false
	for _, e := range entries {
		if !e.IsDir && entryBase(e.Href) == base {
			size = e.Size
			found = true
			break
		}
	}
	if !found {
		return nil, 0, "", os.ErrNotExist
	}

	body, _, err := dav.Download(ctx, href(dav, notesRoot, category, noteID, base))
	if err != nil {
		return nil, 0, "", err
	}

	head := make([]byte, 512)
	n, err := io.ReadFull(body, head)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		_ = body.Close()
		return nil, 0, "", err
	}
	head = head[:n]

	ct := "application/octet-stream"
	if n > 0 {
		ct = http.DetectContentType(head)
	}

	return &reader{prefix: head, rc: body}, size, ct, nil
}

// reader replays the prefix bytes we consumed for content-type detection and
// then streams the rest of the attachment. It stays correct for zero-byte
// files.
type reader struct {
	prefix []byte
	rc     io.ReadCloser
}

func (r *reader) Read(p []byte) (int, error) {
	if len(r.prefix) > 0 {
		n := copy(p, r.prefix)
		r.prefix = r.prefix[n:]
		return n, nil
	}
	return r.rc.Read(p)
}

func (r *reader) Close() error {
	return r.rc.Close()
}

// DeleteNote removes the .attachments.<noteID> folder, returning nil if it does
// not exist.
func (s *Store) DeleteNote(ctx context.Context, dav *webdav.Client, notesRoot, category string, noteID int64) error {
	return dav.Delete(ctx, dav.SpaceFileURL(notesRoot, folderRel(category, noteID)))
}
