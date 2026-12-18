package store

import (
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	commonstore "github.com/gnacho/ocapps/internal/common/store"
)

// migrationsFS embeds the numbered, immutable schema migrations. PRAGMA
// user_version is the single source of truth for the applied schema state.
//
//go:embed migrations/*.sql
var migrationsFS embed.FS

// migrate applies the pending migrations through the common runner, taking a
// verified pre-migration backup first. Unlike notes there is no owner backfill:
// the module is born multi-tenant, so no row can predate the `user` column.
func migrate(db *sql.DB, dbPath string) error {
	pending, err := pendingMigrations(db)
	if err != nil {
		return err
	}
	if len(pending) == 0 {
		return nil
	}
	if err := backup(db, dbPath); err != nil {
		return err
	}
	if err := commonstore.Migrate(db, migrationsFS, "migrations"); err != nil {
		return fmt.Errorf("prm: migrate: %w", err)
	}
	return nil
}

// pendingMigrations lists the embedded migrations whose version is greater
// than the current user_version, in application order.
func pendingMigrations(db *sql.DB) ([]string, error) {
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return nil, fmt.Errorf("prm: read user_version: %w", err)
	}
	files, err := fs.Glob(migrationsFS, "migrations/*.sql")
	if err != nil {
		return nil, fmt.Errorf("prm: list migrations: %w", err)
	}
	sort.Strings(files)

	var pending []string
	for _, f := range files {
		v, err := migrationVersion(f)
		if err != nil {
			return nil, err
		}
		if v > version {
			pending = append(pending, f)
		}
	}
	return pending, nil
}

// migrationVersion parses the leading integer of a migration file name
// ("migrations/001_initial.sql" -> 1).
func migrationVersion(name string) (int, error) {
	base := strings.TrimSuffix(filepath.Base(name), ".sql")
	i := strings.IndexByte(base, '_')
	if i <= 0 {
		return 0, fmt.Errorf("prm: invalid migration name %q", name)
	}
	return strconv.Atoi(base[:i])
}

// backup writes a consistent snapshot next to the database with VACUUM INTO
// (never a hot copy) and verifies it with quick_check before any migration
// runs. On a brand new database the snapshot is empty, which is harmless.
func backup(db *sql.DB, dbPath string) error {
	name := fmt.Sprintf("prm.db.%s.bak", time.Now().UTC().Format("20060102T150405.000000"))
	path := filepath.Join(filepath.Dir(dbPath), name)
	if _, err := db.Exec(fmt.Sprintf("VACUUM INTO '%s'", strings.ReplaceAll(path, "'", "''"))); err != nil {
		return fmt.Errorf("prm: pre-migration backup: %w", err)
	}
	if err := verifyBackup(path); err != nil {
		return fmt.Errorf("prm: verify pre-migration backup: %w", err)
	}
	slog.Info("pre-migration backup created", "module", "prm", "path", path)
	return nil
}

func verifyBackup(path string) error {
	bdb, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer func() { _ = bdb.Close() }()
	var result string
	if err := bdb.QueryRow(`PRAGMA quick_check`).Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("quick_check returned %q", result)
	}
	return nil
}
