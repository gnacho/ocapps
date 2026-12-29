package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrInvalidScanRoot is returned by NormaliseScanRoot for a value that cannot
// be a folder inside a space. Callers map it to 400.
var ErrInvalidScanRoot = errors.New("invalid scan root")

// WholeSpaceScanRoot is the scan root that walks a space from its radix. It
// has to be asked for explicitly, by this exact value: an empty string means
// "not configured" and falls back to the deployment default. The distinction
// is not cosmetic - an empty variable silently meaning "walk everything" is
// what broke indexing for a week in issue #36.
const WholeSpaceScanRoot = "/"

// OwnerSettings is what a user can configure about their own library, plus the
// scan state they need in order to tell whether the setting is working.
type OwnerSettings struct {
	// ScanRoot as stored: "" means not configured, so the caller decides the
	// default. It is deliberately not resolved here, because the API has to
	// report both values - a user who sees only the effective root cannot tell
	// whether they chose it or inherited it.
	ScanRoot string `json:"scanRoot"`
	// ScanRoots is the multi-root list (#187). Empty means the owner has not
	// chosen a list, so ScanRoot (or the deployment default) still applies.
	ScanRoots []string `json:"scanRoots"`
	// IgnoredFolders are folders under a root that the scan never walks,
	// relative to the space ("Fotos/Tapiz"). Their assets are soft-deleted by
	// the scan and come back if the folder is removed from the list.
	IgnoredFolders []string `json:"ignoredFolders"`
	// LastScanAt is nil until a scan completes for this owner. A failed scan
	// does not write it on purpose: an old timestamp is a true statement about
	// when the index was last known to be fresh.
	LastScanAt *int64 `json:"lastScanAt"`
}

// NormaliseScanRoots cleans a list of folders with the same rules as a single
// root. An empty string inside the list is rejected: a list that mixes
// "Photos" with "" has no sensible meaning (is it "use the default" or "the
// whole space"?). Empty list means "not configured" and comes back as nil.
// Duplicates are dropped and the order is kept.
func NormaliseScanRoots(vs []string) ([]string, error) {
	if len(vs) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(vs))
	seen := map[string]bool{}
	for _, v := range vs {
		if strings.TrimSpace(v) == "" {
			return nil, fmt.Errorf("%w: empty folder in the folder list", ErrInvalidScanRoot)
		}
		clean, err := NormaliseScanRoot(v)
		if err != nil {
			return nil, err
		}
		if seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out, nil
}

// NormaliseIgnoredFolders cleans the ignore list. The whole space cannot be
// ignored: an owner who wants nothing scanned clears the root list instead,
// and accepting "/" here would turn the gallery empty in a way that looks like
// a bug.
func NormaliseIgnoredFolders(vs []string) ([]string, error) {
	if len(vs) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(vs))
	seen := map[string]bool{}
	for _, v := range vs {
		if strings.TrimSpace(v) == "" {
			return nil, fmt.Errorf("%w: empty folder in the ignore list", ErrInvalidScanRoot)
		}
		clean, err := NormaliseScanRoot(v)
		if err != nil {
			return nil, err
		}
		if clean == WholeSpaceScanRoot {
			return nil, fmt.Errorf("%w: the whole space cannot be ignored", ErrInvalidScanRoot)
		}
		if seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out, nil
}

// FolderUnderAnyRoot reports whether folder is strictly inside one of the
// roots, which is what an ignored folder has to be. A folder equal to a root
// is rejected: ignoring a root is expressed by removing it from the list,
// where the settings screen can show it honestly.
func FolderUnderAnyRoot(folder string, roots []string) bool {
	for _, r := range roots {
		if r == "" || r == WholeSpaceScanRoot {
			return folder != r
		}
		if folder == r {
			continue
		}
		if strings.HasPrefix(folder, r+"/") {
			return true
		}
	}
	return false
}

// NormaliseScanRoot cleans a user-supplied folder and rejects what cannot be
// one. It returns "" for an unset root and WholeSpaceScanRoot for the explicit
// whole-space value; everything else comes back without surrounding slashes,
// which is the form the scanner joins onto a space URL.
//
// It refuses "." and ".." segments rather than cleaning them away: a path that
// climbs out of the space is a mistake worth reporting, and silently turning
// "Fotos/../../etc" into something plausible is how a validator becomes a
// false sense of safety.
func NormaliseScanRoot(v string) (string, error) {
	t := strings.TrimSpace(v)
	if t == "" {
		return "", nil
	}
	if strings.Trim(t, "/") == "" {
		// "/", "//", "   /   ": all of them are the whole space, and asking for
		// it explicitly is allowed.
		return WholeSpaceScanRoot, nil
	}
	t = strings.Trim(t, "/")
	for _, seg := range strings.Split(t, "/") {
		switch strings.TrimSpace(seg) {
		case "":
			return "", fmt.Errorf("%w: %q has an empty path segment", ErrInvalidScanRoot, v)
		case ".", "..":
			return "", fmt.Errorf("%w: %q must not contain %q", ErrInvalidScanRoot, v, seg)
		}
	}
	if strings.ContainsAny(t, "\\\x00") {
		return "", fmt.Errorf("%w: %q contains a character that cannot appear in a folder name", ErrInvalidScanRoot, v)
	}
	return t, nil
}

// OwnerSettings reads the settings of one owner. A missing row is not an
// error: it is an owner who has never configured anything, reported as the
// zero value, so callers do not have to special-case the first visit.
func (s *Store) OwnerSettings(ctx context.Context, owner string) (OwnerSettings, error) {
	var out OwnerSettings
	var rootsJSON, ignoredJSON string
	err := s.db.QueryRowContext(ctx,
		`SELECT scan_root, scan_roots, ignored_folders, last_scan_at FROM owner_settings WHERE owner = ?`, owner,
	).Scan(&out.ScanRoot, &rootsJSON, &ignoredJSON, &out.LastScanAt)
	if errors.Is(err, sql.ErrNoRows) {
		return OwnerSettings{}, nil
	}
	if err != nil {
		return OwnerSettings{}, fmt.Errorf("read owner settings: %w", err)
	}
	if err := decodeFolderList(rootsJSON, &out.ScanRoots); err != nil {
		return OwnerSettings{}, fmt.Errorf("read scan roots: %w", err)
	}
	if err := decodeFolderList(ignoredJSON, &out.IgnoredFolders); err != nil {
		return OwnerSettings{}, fmt.Errorf("read ignored folders: %w", err)
	}
	return out, nil
}

// decodeFolderList parses a stored JSON array of paths; ” is an empty list.
func decodeFolderList(raw string, out *[]string) error {
	if strings.TrimSpace(raw) == "" {
		*out = nil
		return nil
	}
	var list []string
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return err
	}
	if len(list) == 0 {
		*out = nil
		return nil
	}
	*out = list
	return nil
}

func encodeFolderList(list []string) (string, error) {
	if len(list) == 0 {
		return "", nil
	}
	b, err := json.Marshal(list)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// SetScanRoot stores the scan root of an owner, normalising it first. Storing
// "" clears the setting and returns the owner to the deployment default; the
// row is kept, because it also carries last_scan_at.
func (s *Store) SetScanRoot(ctx context.Context, owner, root string) (string, error) {
	if strings.TrimSpace(owner) == "" {
		return "", errors.New("scan root without an owner")
	}
	clean, err := NormaliseScanRoot(root)
	if err != nil {
		return "", err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO owner_settings (owner, scan_root, scan_roots, updated_at) VALUES (?, ?, '', ?)
		 ON CONFLICT(owner) DO UPDATE SET scan_root = excluded.scan_root, scan_roots = '', updated_at = excluded.updated_at`,
		owner, clean, time.Now().Unix())
	if err != nil {
		return "", fmt.Errorf("write scan root: %w", err)
	}
	return clean, nil
}

// SetScanRoots stores the multi-root list of an owner (#187). An empty list
// clears it and, with it, the legacy single root: the owner asked to go back
// to the deployment default, and keeping a stale scan_root would make the
// settings screen report something the scan is not using.
func (s *Store) SetScanRoots(ctx context.Context, owner string, roots []string) ([]string, error) {
	if strings.TrimSpace(owner) == "" {
		return nil, errors.New("scan roots without an owner")
	}
	clean, err := NormaliseScanRoots(roots)
	if err != nil {
		return nil, err
	}
	raw, err := encodeFolderList(clean)
	if err != nil {
		return nil, err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO owner_settings (owner, scan_root, scan_roots, updated_at) VALUES (?, '', ?, ?)
		 ON CONFLICT(owner) DO UPDATE SET scan_root = '', scan_roots = excluded.scan_roots, updated_at = excluded.updated_at`,
		owner, raw, time.Now().Unix())
	if err != nil {
		return nil, fmt.Errorf("write scan roots: %w", err)
	}
	return clean, nil
}

// SetIgnoredFolders stores the folders the scan must not walk (#187).
func (s *Store) SetIgnoredFolders(ctx context.Context, owner string, ignored []string) ([]string, error) {
	if strings.TrimSpace(owner) == "" {
		return nil, errors.New("ignored folders without an owner")
	}
	clean, err := NormaliseIgnoredFolders(ignored)
	if err != nil {
		return nil, err
	}
	raw, err := encodeFolderList(clean)
	if err != nil {
		return nil, err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO owner_settings (owner, ignored_folders, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(owner) DO UPDATE SET ignored_folders = excluded.ignored_folders, updated_at = excluded.updated_at`,
		owner, raw, time.Now().Unix())
	if err != nil {
		return nil, fmt.Errorf("write ignored folders: %w", err)
	}
	return clean, nil
}

// ScanRootsFor resolves what the scanner must walk for an owner: their own
// list when they configured one, their legacy single root when they have one,
// and the deployment default otherwise; plus the ignored folders. One function
// so that the fallback cannot drift between the scheduler, the scanner and the
// API that reports it.
func (s *Store) ScanRootsFor(ctx context.Context, owner, deploymentDefault string) (roots []string, ignored []string, err error) {
	st, err := s.OwnerSettings(ctx, owner)
	if err != nil {
		return nil, nil, err
	}
	switch {
	case len(st.ScanRoots) > 0:
		roots = st.ScanRoots
	case st.ScanRoot != "":
		roots = []string{st.ScanRoot}
	default:
		roots = []string{deploymentDefault}
	}
	return roots, st.IgnoredFolders, nil
}

// MarkScanned records that a scan completed for this owner. The scheduler
// already keeps that time in memory to decide when the next one is due; this
// is the copy that survives a restart, which is the only one a user can be
// shown.
func (s *Store) MarkScanned(ctx context.Context, owner string, at time.Time) error {
	if strings.TrimSpace(owner) == "" {
		return errors.New("scan mark without an owner")
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO owner_settings (owner, last_scan_at, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(owner) DO UPDATE SET last_scan_at = excluded.last_scan_at, updated_at = excluded.updated_at`,
		owner, at.Unix(), time.Now().Unix())
	if err != nil {
		return fmt.Errorf("mark scan: %w", err)
	}
	return nil
}

// ScanRootFor resolves the root the scanner must use for an owner: their own
// value when they have one, the deployment default otherwise. It is a single
// function so that the fallback cannot drift between the scheduler and the API
// that reports it.
func (s *Store) ScanRootFor(ctx context.Context, owner, deploymentDefault string) (string, error) {
	st, err := s.OwnerSettings(ctx, owner)
	if err != nil {
		return "", err
	}
	if st.ScanRoot != "" {
		return st.ScanRoot, nil
	}
	return deploymentDefault, nil
}

// SoftDeleteOutsideRoot retires the rows of a space that sit outside the
// folder currently being scanned. It is what makes changing the scan root a
// reversible operation instead of a way to accumulate rubbish forever.
//
// The scan of a space only ever soft-deletes inside the prefix it walked, and
// that is correct while the root is fixed. The moment the root moves, every
// asset indexed under the previous one becomes unreachable: never walked
// again, so never marked as gone, so shown in a gallery pointing at files the
// server is no longer tracking. On drive.domatix.cloud that was 11.472 rows
// and 186 MB of thumbnails, and clearing them took hand-written SQL against
// production.
//
// It is scoped to one space on purpose. Operating on everything outside the
// scanned prefixes would also retire the rows of spaces that are deliberately
// not scanned (OCAPPS_PHOTOS_SCAN_SPACES), which nobody asked for.
//
// Soft, not hard: the scan resurrects a row it sees again
// (deleted_at = NULL), so moving the root back restores the library instead of
// re-downloading and re-thumbnailing it.
func (s *Store) SoftDeleteOutsideRoot(ctx context.Context, owner, spacePrefix, rootPrefix string) (int, error) {
	return s.SoftDeleteOutsideRoots(ctx, owner, spacePrefix, []string{rootPrefix})
}

// SoftDeleteOutsideRoots is SoftDeleteOutsideRoot for a list of roots (#187):
// a row of the space is kept when it sits under ANY of them and retired when
// it sits under none. Every root prefix has to descend from the space prefix
// for the same reason as the single-root case: one bad prefix would make the
// whole space "outside" and wipe the gallery.
func (s *Store) SoftDeleteOutsideRoots(ctx context.Context, owner, spacePrefix string, rootPrefixes []string) (int, error) {
	if strings.TrimSpace(spacePrefix) == "" {
		return 0, errors.New("soft-delete outside the root without a space prefix")
	}
	if len(rootPrefixes) == 0 {
		return 0, errors.New("soft-delete outside the root without a root prefix")
	}
	wholeSpace := false
	for _, rootPrefix := range rootPrefixes {
		if rootPrefix == "" || !strings.HasPrefix(rootPrefix, spacePrefix) {
			// A root prefix that does not descend from the space prefix would
			// make every row of the space "outside the root" and wipe the
			// whole space. Refusing is the only safe answer: the caller
			// derived both from the same URL, so this means the caller is wrong.
			return 0, fmt.Errorf("root prefix %q is not inside space prefix %q", rootPrefix, spacePrefix)
		}
		if rootPrefix == spacePrefix {
			// Scanning the whole space: nothing in it can be outside the roots.
			wholeSpace = true
		}
	}
	if wholeSpace {
		return 0, nil
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, path FROM assets WHERE owner = ? AND deleted_at IS NULL`, owner)
	if err != nil {
		return 0, err
	}
	var stale []int64
	for rows.Next() {
		var id int64
		var path string
		if err := rows.Scan(&id, &path); err != nil {
			_ = rows.Close()
			return 0, err
		}
		if !strings.HasPrefix(path, spacePrefix) {
			continue
		}
		inside := false
		for _, rootPrefix := range rootPrefixes {
			if strings.HasPrefix(path, rootPrefix) {
				inside = true
				break
			}
		}
		if !inside {
			stale = append(stale, id)
		}
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	now := time.Now().Unix()
	for _, id := range stale {
		if _, err := s.db.ExecContext(ctx, `UPDATE assets SET deleted_at=? WHERE id=?`, now, id); err != nil {
			return 0, err
		}
	}
	return len(stale), nil
}
