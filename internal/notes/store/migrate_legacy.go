package store

import (
	"context"
)

// LegacyNote is a row from the pre-WebDAV `notes` table, which the Phase-1
// migrations leave physically present (never dropped) next to the notes_index
// the store actually reads from.
type LegacyNote struct {
	ID        int64
	Title     string
	Content   string
	Category  string
	Favorite  bool
	DeletedAt int64
}

// LegacyNotes reads the untouched legacy `notes` table for one user in id
// order. No deleted_at filter: a trashed legacy row must migrate too, so its
// trash state survives the move. The table always exists, so a user with no
// legacy rows simply yields an empty slice.
func (s *Store) LegacyNotes(user string) ([]LegacyNote, error) {
	rows, err := s.db.Query(
		`SELECT id, title, content, category, favorite, deleted_at FROM notes WHERE user=? ORDER BY id`,
		user,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	notes := make([]LegacyNote, 0)
	for rows.Next() {
		var n LegacyNote
		var favInt int64
		if err := rows.Scan(&n.ID, &n.Title, &n.Content, &n.Category, &favInt, &n.DeletedAt); err != nil {
			return nil, err
		}
		n.Favorite = favInt == 1
		notes = append(notes, n)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return notes, nil
}

// MigrationResult reports the planned (dry run) or performed (apply) migration
// of one legacy note into its WebDAV file and notes_index entry.
type MigrationResult struct {
	ID        int64
	Title     string
	Category  string
	Path      string
	Bytes     int
	Favorite  bool
	DeletedAt int64
	Applied   bool
}

// MigrateLegacyNotes migrates one user's legacy `notes` rows into real WebDAV
// files and notes_index entries under their original ids, reusing the same
// session and path logic CreateNote already uses. The caller must have resolved
// the user through the registry (Touch) first, exactly like every other
// per-request store method. With dryRun true it performs zero WebDAV writes and
// zero notes_index writes, only reporting the planned results. The legacy
// `notes` table itself is never mutated.
func (s *Store) MigrateLegacyNotes(ctx context.Context, user string, dryRun bool) ([]MigrationResult, error) {
	notes, err := s.LegacyNotes(user)
	if err != nil {
		return nil, err
	}
	if len(notes) == 0 {
		return []MigrationResult{}, nil
	}

	ns, err := s.noteSession(ctx, user)
	if err != nil {
		return nil, err
	}

	results := make([]MigrationResult, 0, len(notes))
	for _, n := range notes {
		rel := notePath(n.Category, n.Title, ns.suffix)
		res := MigrationResult{
			ID:        n.ID,
			Title:     n.Title,
			Category:  n.Category,
			Path:      rel,
			Bytes:     len(n.Content),
			Favorite:  n.Favorite,
			DeletedAt: n.DeletedAt,
		}

		if !dryRun {
			if err := s.ensureDir(ctx, ns, n.Category); err != nil {
				return nil, err
			}
			if err := ns.dav.Put(ctx, ns.href(rel), "text/markdown", []byte(n.Content)); err != nil {
				return nil, err
			}
			favInt := int64(0)
			if n.Favorite {
				favInt = 1
			}
			// INSERT OR REPLACE preserves the legacy id (indexForPath would
			// AUTOINCREMENT a fresh one) and, thanks to UNIQUE(user, root, path), is
			// safe to re-run without duplicating the entry.
			if _, err := s.db.Exec(
				`INSERT OR REPLACE INTO notes_index (id, user, root, path, favorite, deleted_at) VALUES (?,?,?,?,?,?)`,
				n.ID, user, ns.root, rel, favInt, n.DeletedAt,
			); err != nil {
				return nil, err
			}
			res.Applied = true
		}

		results = append(results, res)
	}
	return results, nil
}
