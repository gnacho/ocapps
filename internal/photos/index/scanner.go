// Package index - incremental WebDAV scanner over OpenCloud.
package index

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/gnacho/ocapps/internal/common/webdav"
	"github.com/gnacho/ocapps/internal/photos/store"
	"github.com/gnacho/ocapps/internal/xmp"
)

type Scanner struct {
	dav   *webdav.Client // client OF ONE USER (owner session, H8)
	opts  webdav.Options // media classification by extension (SPEC §2.1)
	store *store.Store
	log   *slog.Logger

	// OnIndexChange, if not nil, is called when a scan that has changed the
	// index finishes (additions, removals or applied XMP metadata). The module
	// uses it to notify connected clients, nil = do not notify.
	OnIndexChange func(owner string)
}

// NewScanner creates the scanner for ONE owner: dav is the client of its
// session (web Bearer or app-token Basic, H8). The module builds one Scanner
// per scan with the session of the owner to scan.
func NewScanner(c *webdav.Client, opts webdav.Options, st *store.Store, log *slog.Logger) *Scanner {
	return &Scanner{dav: c, opts: opts, store: st, log: log}
}

// resolveHref turns a folder reference into an absolute server href for
// Propfind. The reference is either the configured scan root (a path inside the
// space: "Fotos", "/", "/Fotos/" or a nested one) or an absolute href returned
// by a previous listing of this space, which is used as is.
//
// "/" and "" mean the ROOT OF THE SPACE (issue #145: a space whose photos are
// spread over several top folders has no single root folder, and resolving "/"
// as the server root walked the wrong tree).
func resolveHref(webdavURL, folderRef string) (string, error) {
	base := ""
	if u, err := url.Parse(webdavURL); err == nil {
		base = strings.TrimRight(u.Path, "/")
	}
	ref := strings.TrimSpace(folderRef)
	if ref == "" || ref == "/" {
		return base + "/", nil
	}
	// absolute href of this space (returned by a listing): used as is
	if ref == base || strings.HasPrefix(ref, base+"/") {
		return ref, nil
	}
	for _, seg := range strings.Split(strings.Trim(ref, "/"), "/") {
		if seg == "" {
			continue
		}
		if seg == ".." {
			return "", fmt.Errorf("path traversal rejected: %q", folderRef)
		}
		base += "/" + url.PathEscape(seg)
	}
	return base + "/", nil
}

// scanPrefix is the prefix of the paths a scan covers (root included): it
// bounds the soft-delete so that it cannot delete assets outside the folder
// walked (issue #36). With an empty root it covers the whole space.
func scanPrefix(webdavURL, root string) string {
	u, err := url.Parse(webdavURL)
	if err != nil {
		return ""
	}
	base := strings.TrimRight(u.Path, "/")
	root = strings.Trim(root, "/")
	if root == "" {
		return base + "/"
	}
	return base + "/" + root + "/"
}

// minFailGuard is the minimum number of PROPFINDs for the sanity guard (>50%
// failed) to kick in: with fewer isolated failures the scan completes as
// before.
const minFailGuard = 10

// Space is the drive a scan walks (issue #145): the id after "$" in
// /dav/spaces/<storage>$<space>, its display name, its driveType and the
// webDavUrl of its root.
type Space struct {
	ID        string
	Name      string
	Type      string
	WebDAVURL string
}

// ScanSpace walks the space OF ONE OWNER from root (for example "Fotos", "" =
// the whole space). Incremental by etag: upsert only of what changed,
// soft-delete (scoped to the prefix of the space) of what disappeared.
// 70k photos is roughly a few thousand PROPFINDs: several minutes for the
// first scan, seconds for the incremental ones (same number of requests, but
// upserts roughly 0).
//
// Index protections (H8):
//   - If any PROPFIND returns webdav.ErrUnauthorized the scan ABORTS
//     propagating the error WITHOUT running SoftDeleteExcept: with an expired
//     token the scan would "complete" with 0 seen and delete the whole index.
//   - Sanity guard: if more than 50% of the PROPFINDs fail (and there were at
//     least 10), it aborts as well with no soft-delete.
func (s *Scanner) ScanSpace(ctx context.Context, owner string, space Space, root string) error {
	return s.ScanTree(ctx, owner, space, []string{root}, nil)
}

// relToSpace returns the path of an href relative to a space root ("" for the
// root itself), unescaped and without surrounding slashes. It is the form the
// ignore list uses ("Fotos/Tapiz"), so an href can be compared against it
// directly.
func relToSpace(href, basePath string) string {
	p, err := url.PathUnescape(href)
	if err != nil {
		p = href
	}
	base := strings.TrimRight(basePath, "/")
	if p == base || p == base+"/" {
		return ""
	}
	p = strings.TrimPrefix(p, base+"/")
	return strings.Trim(p, "/")
}

// underAny reports whether p is one of the folders in set or lives inside one
// of them. Checking the incremental prefixes of p is O(depth) map lookups
// instead of comparing against every ignored folder on every directory.
func underAny(p string, set map[string]bool) bool {
	if len(set) == 0 || p == "" {
		return false
	}
	for i := 0; ; {
		if set[p[:i]] {
			return true
		}
		j := strings.IndexByte(p[i:], '/')
		if j < 0 {
			break
		}
		i += j + 1
	}
	return set[p]
}

// ScanTree walks the space OF ONE OWNER from every root (for example "Fotos"
// and "Familia", "" = the whole space) skipping the ignored folders (#187).
// It is ScanSpace generalised: one root and no ignored folders is exactly what
// ScanSpace does.
//
// The roots share the seen set and the soft-delete prefixes cover all of them,
// which is what makes a list of roots one library: a photo that moved from one
// root to another is not retired in between, and a row under any of them that
// is not seen is retired (that is how an ignored folder disappears from the
// gallery, and it comes back if the folder is removed from the ignore list).
func (s *Scanner) ScanTree(ctx context.Context, owner string, space Space, roots []string, ignored []string) error {
	start := time.Now()
	webdavURL := space.WebDAVURL
	basePath := ""
	if u, err := url.Parse(webdavURL); err == nil {
		basePath = strings.TrimRight(u.Path, "/")
	}
	ignoredSet := make(map[string]bool, len(ignored))
	for _, g := range ignored {
		if g = strings.Trim(g, "/"); g != "" {
			ignoredSet[g] = true
		}
	}
	normalisedRoots := make([]string, 0, len(roots))
	rootSeen := map[string]bool{}
	for _, r := range roots {
		r = strings.Trim(r, "/")
		if rootSeen[r] {
			continue
		}
		rootSeen[r] = true
		if underAny(r, ignoredSet) {
			s.log.Info("scan root ignored", "owner", owner, "space", space.Name, "root", r)
			continue
		}
		normalisedRoots = append(normalisedRoots, r)
	}
	if len(normalisedRoots) == 0 {
		return nil
	}

	queue := make([]string, 0, len(normalisedRoots))
	var scanned, changed, attempts, failures, xmpApplied int
	// Time spent in the two costs of a scan (issue #71): the DAV listings and
	// the index writes. Without this, a scan that takes hours can only be
	// guessed at.
	var tPropfind, tUpsert time.Duration

	// A space without a configured root folder (for example "Fotos" on a
	// project space): that root is skipped instead of walking nothing and
	// soft-deleting the prefix of a folder that does not exist. Only the radix
	// of the space is walked when the root is empty. When no root is reachable
	// the space is left untouched, exactly as one root used to be.
	for _, root := range normalisedRoots {
		if root == "" {
			queue = append(queue, root)
			continue
		}
		href, err := resolveHref(webdavURL, root)
		if err != nil {
			return err
		}
		if _, err := s.dav.Propfind(ctx, href, 0); err != nil {
			if errors.Is(err, webdav.ErrUnauthorized) {
				return err
			}
			// A timeout is not a missing folder: it must not be reported as a
			// skipped space with an intact index, which would hide a scan that
			// never happened.
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.log.Info("space skipped: root folder not reachable", "owner", owner, "space", space.Name, "root", root, "err", err)
			continue
		}
		queue = append(queue, root)
	}
	if len(queue) == 0 {
		return nil
	}

	seen := map[string]bool{} // paths, as the index stores them
	var unread []string       // folders that could not be listed

	for len(queue) > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		cur := queue[0]
		queue = queue[1:]

		href, err := resolveHref(webdavURL, cur)
		if err != nil {
			s.log.Warn("invalid folder, skipped", "owner", owner, "path", cur, "err", err)
			continue
		}
		attempts++
		pfStart := time.Now()
		entries, err := s.dav.Propfind(ctx, href, 1)
		tPropfind += time.Since(pfStart)
		if err != nil {
			if errors.Is(err, webdav.ErrUnauthorized) {
				// expired credential: abort NOW and leave the index untouched
				return fmt.Errorf("scan of %q aborted (no soft-delete): %w", owner, err)
			}
			if ctx.Err() != nil {
				// deadline of the space: abort instead of counting a failure per
				// queued folder (the soft-delete is skipped, the index is kept)
				return fmt.Errorf("scan of %q aborted (no soft-delete): %w", owner, ctx.Err())
			}
			failures++
			unread = append(unread, scanPrefix(webdavURL, relToSpace(cur, basePath)))
			s.log.Warn("propfind failed, skipped", "owner", owner, "path", cur, "err", err)
			continue
		}
		// The .xmp sidecars come in the same listing as the photos, so
		// knowing which ones exist costs no extra request. They are
		// downloaded separately, and only when their etag changed since the
		// last scan.
		sidecars := make(map[string]webdav.Entry)
		for _, e := range entries {
			if e.IsDir {
				// An ignored folder is not enqueued: its files are never seen,
				// so the soft-delete at the end retires their rows (or keeps
				// them out on a first scan).
				if underAny(relToSpace(e.Href, basePath), ignoredSet) {
					continue
				}
				queue = append(queue, e.Href) // absolute href, resolveHref uses it as is
				continue
			}
			if strings.HasSuffix(strings.ToLower(e.Href), ".xmp") {
				p, _ := url.PathUnescape(e.Href)
				sidecars[p[:len(p)-4]] = e
			}
		}
		for _, e := range entries {
			if e.IsDir {
				continue
			}
			if !s.opts.IsMedia(e.Href) {
				continue
			}
			scanned++
			if scanned%1000 == 0 {
				s.log.Info("scan progress", "owner", owner, "space", space.Name,
					"assets", scanned, "folders", attempts,
					"elapsed", time.Since(start).Round(time.Second),
					"propfind", tPropfind.Round(time.Second), "upsert", tUpsert.Round(time.Second))
			}
			mt := "image"
			if s.opts.IsVideo(e.Href) {
				mt = "video"
			}
			mtime := e.LastModified
			if mtime.IsZero() {
				mtime = time.Now()
			}
			p, _ := url.PathUnescape(e.Href)
			seen[p] = true
			upStart := time.Now()
			id, ch, err := s.store.UpsertInSpace(ctx, owner, p, e.ETag, path.Base(p), mt, mtime, e.Size,
				store.Space{ID: space.ID, Name: space.Name, Type: space.Type})
			tUpsert += time.Since(upStart)
			if err != nil {
				if ctx.Err() != nil {
					// cancelled (shutdown or deadline of the space): every
					// write left in the listing would fail the same way (#229)
					return fmt.Errorf("scan of %q aborted (no soft-delete): %w", owner, ctx.Err())
				}
				s.log.Error("upsert", "owner", owner, "path", p, "err", err)
				continue
			}
			if ch {
				changed++
			}
			if sc, ok := sidecars[p]; ok && s.applyXMP(ctx, owner, id, sc) {
				xmpApplied++
			}
		}
	}

	if attempts >= minFailGuard && failures > attempts/2 {
		return fmt.Errorf("scan of %q aborted (no soft-delete): %d/%d PROPFINDs failed",
			owner, failures, attempts)
	}

	prefixes := make([]string, 0, len(normalisedRoots))
	for _, root := range normalisedRoots {
		prefixes = append(prefixes, scanPrefix(webdavURL, root))
	}
	removed, err := s.store.SoftDeleteExceptPrefixes(ctx, owner, prefixes, seen, unread...)
	if err != nil {
		return err
	}
	s.log.Info("scan completed",
		"owner", owner, "space", space.Name, "roots", normalisedRoots, "scanned", scanned, "changed", changed, "removed", removed,
		"xmp", xmpApplied, "propfind", tPropfind.Round(time.Millisecond), "upsert", tUpsert.Round(time.Millisecond),
		"duration", time.Since(start).Round(time.Second))
	if changed > 0 || removed > 0 || xmpApplied > 0 {
		if s.OnIndexChange != nil {
			s.OnIndexChange(owner)
		}
	}
	return nil
}

// applyXMP projects the XMP sidecar of an asset onto the index, if it changed
// since the last scan. It is applied conservatively so as not to destroy local
// metadata with a foreign sidecar: the favourite flag is only touched when the
// package carries xmp:Rating, and the tags are only replaced when it carries at
// least one. It returns true if anything changed in the index.
func (s *Scanner) applyXMP(ctx context.Context, owner string, id int64, sidecar webdav.Entry) bool {
	prev, err := s.store.SidecarETag(ctx, owner, id)
	if err != nil {
		s.log.Warn("xmp: could not read the applied etag", "owner", owner, "id", id, "err", err)
		return false
	}
	if prev != "" && prev == sidecar.ETag {
		return false
	}
	data, found, err := s.dav.GetSmall(ctx, sidecar.Href)
	if err != nil {
		s.log.Warn("xmp: could not read the sidecar", "owner", owner, "href", sidecar.Href, "err", err)
		return false
	}
	if !found {
		return false
	}
	meta := xmp.Extract(data)
	a, err := s.store.AssetByID(ctx, owner, id)
	if err != nil {
		s.log.Warn("xmp: could not read the asset", "owner", owner, "id", id, "err", err)
		return false
	}
	applied := false
	if meta.HasRating && a.IsFavorite != meta.Favorite {
		if err := s.store.SetFavorite(ctx, owner, id, meta.Favorite); err != nil {
			s.log.Warn("xmp: could not apply the favourite flag", "owner", owner, "id", id, "err", err)
			return applied
		}
		applied = true
	}
	if len(meta.Tags) > 0 {
		cur, err := s.store.AssetTags(ctx, owner, id)
		if err != nil {
			s.log.Warn("xmp: could not read the tags", "owner", owner, "id", id, "err", err)
			return applied
		}
		if !sameTags(cur, meta.Tags) {
			if err := s.store.SetTags(ctx, owner, id, meta.Tags); err != nil {
				s.log.Warn("xmp: could not apply the tags", "owner", owner, "id", id, "err", err)
				return applied
			}
			applied = true
		}
	}
	if err := s.store.SetSidecarETag(ctx, owner, id, sidecar.ETag); err != nil {
		s.log.Warn("xmp: could not store the sidecar etag", "owner", owner, "id", id, "err", err)
	}
	return applied
}

// sameTags compares two sets of tags regardless of order (the index returns
// them sorted and the sidecar brings them in its writing order).
func sameTags(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := make(map[string]bool, len(a))
	for _, t := range a {
		seen[t] = true
	}
	for _, t := range b {
		if !seen[t] {
			return false
		}
	}
	return true
}
