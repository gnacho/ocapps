// Package store: domain store of notes on top of the shared *sql.DB and the
// per-user WebDAV session registry (SPEC §5.3). Opening the SQLite file and the
// pragmas live in internal/common/store. The migration/adoption runner
// (pre-migration backup plus owner backfill) and the settings/index operations
// remain here; note content and category live as real files in WebDAV.
package store

import (
	"context"
	"database/sql"
	"fmt"
	"sync"

	"github.com/gnacho/ocapps/internal/common/webdav"
)

// SessionProvider connects the store with the in-memory session registry of
// the module. It is defined here (not in package notes) so the store does not
// import the notes package and there is no import cycle.
type SessionProvider interface {
	DavFor(ctx context.Context, owner string) *webdav.Client
	PersonalSpace(ctx context.Context, owner string) (string, error)
}

// Store holds the SQLite handle (settings + notes_index) and the per-user
// WebDAV session provider.
type Store struct {
	db       *sql.DB
	provider SessionProvider

	creating sync.Map // user -> *sync.Mutex, see createFile
}

// Open migrates the database (with a verified pre-migration backup and owner
// backfill, SPEC §5.3) and returns the domain store on top of the *sql.DB
// opened by common/store.Open. provider supplies the per-user WebDAV session.
// dbPath is the path of the notes.db file, only used to name the
// notes.db.<ts>.bak backup. The *sql.DB is NOT closed on error: its lifecycle
// belongs to the caller.
func Open(db *sql.DB, dbPath, owner string, provider SessionProvider) (*Store, error) {
	if err := migrate(db, dbPath, owner); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return &Store{db: db, provider: provider}, nil
}
