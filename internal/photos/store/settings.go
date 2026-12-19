package store

import (
	"context"
	"database/sql"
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
	// LastScanAt is nil until a scan completes for this owner. A failed scan
	// does not write it on purpose: an old timestamp is a true statement about
	// when the index was last known to be fresh.
	LastScanAt *int64 `json:"lastScanAt"`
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
	err := s.db.QueryRowContext(ctx,
		`SELECT scan_root, last_scan_at FROM owner_settings WHERE owner = ?`, owner,
	).Scan(&out.ScanRoot, &out.LastScanAt)
	if errors.Is(err, sql.ErrNoRows) {
		return OwnerSettings{}, nil
	}
	if err != nil {
		return OwnerSettings{}, fmt.Errorf("read owner settings: %w", err)
	}
	return out, nil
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
		`INSERT INTO owner_settings (owner, scan_root, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(owner) DO UPDATE SET scan_root = excluded.scan_root, updated_at = excluded.updated_at`,
		owner, clean, time.Now().Unix())
	if err != nil {
		return "", fmt.Errorf("write scan root: %w", err)
	}
	return clean, nil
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
	if strings.TrimSpace(spacePrefix) == "" {
		return 0, errors.New("soft-delete outside the root without a space prefix")
	}
	if rootPrefix == "" || !strings.HasPrefix(rootPrefix, spacePrefix) {
		// A root prefix that does not descend from the space prefix would make
		// every row of the space "outside the root" and wipe the whole space.
		// Refusing is the only safe answer: the caller derived both from the
		// same URL, so this means the caller is wrong.
		return 0, fmt.Errorf("root prefix %q is not inside space prefix %q", rootPrefix, spacePrefix)
	}
	if rootPrefix == spacePrefix {
		// Scanning the whole space: nothing in it can be outside the root.
		// This is a shortcut and not a safeguard - the loop below reaches the
		// same answer, as mutation testing confirmed - but it keeps the
		// whole-space case from depending on a prefix comparison at all.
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
		if strings.HasPrefix(path, spacePrefix) && !strings.HasPrefix(path, rootPrefix) {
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
