package notes

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"strings"

	"github.com/gnacho/ocapps/internal/common/auth"
	"github.com/gnacho/ocapps/internal/common/config"
	"github.com/gnacho/ocapps/internal/notes/store"
)

// MigrationSummary reports the migration outcome of one real user: the
// resolved identity and the per-note results of their legacy-notes migration.
type MigrationSummary struct {
	UserID   string
	Username string
	Results  []store.MigrationResult
}

// credentialFromAuthHeader extracts Basic or Bearer from a raw Authorization
// header value (the same two-branch parse the common middleware and the notes
// API server already perform, adapted to take the raw string instead of an
// *http.Request).
func credentialFromAuthHeader(h string) (auth.Credential, bool) {
	switch {
	case strings.HasPrefix(h, "Basic "):
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(h, "Basic "))
		if err != nil {
			return auth.Credential{}, false
		}
		user, pass, ok := strings.Cut(string(raw), ":")
		if !ok || user == "" {
			return auth.Credential{}, false
		}
		return auth.Credential{Username: user, Password: pass}, true
	case strings.HasPrefix(h, "Bearer "):
		tok := strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
		if tok == "" {
			return auth.Credential{}, false
		}
		return auth.Credential{Bearer: tok}, true
	}
	return auth.Credential{}, false
}

// Migrate resolves each supplied credential through the shared Graph validator
// (never skipping validation), registers its session via Touch and drives the
// store's per-user legacy-notes migration. A rejected credential is a hard
// error, not a skip: the tool must never write to a user id it has not actually
// authenticated.
func (m *notesModule) Migrate(ctx context.Context, rawAuth []string, dryRun bool) ([]MigrationSummary, error) {
	if !m.enabled || m.st == nil || m.reg == nil || m.validator == nil {
		return nil, fmt.Errorf("notes: module not initialized")
	}

	summaries := make([]MigrationSummary, 0, len(rawAuth))
	for _, raw := range rawAuth {
		cred, ok := credentialFromAuthHeader(raw)
		if !ok {
			return nil, fmt.Errorf("notes: invalid migration credential (Authorization header)")
		}
		u, ok := m.validator.Validate(ctx, cred)
		if !ok {
			return nil, fmt.Errorf("notes: migration credential rejected by Graph")
		}
		m.reg.Touch(ctx, u, cred)
		results, err := m.st.MigrateLegacyNotes(ctx, u.ID, dryRun)
		if err != nil {
			return nil, fmt.Errorf("notes: migrate %s: %w", u.ID, err)
		}
		summaries = append(summaries, MigrationSummary{UserID: u.ID, Username: u.Username, Results: results})
	}
	return summaries, nil
}

// RunMigration wires the notes module once, runs the migration for the
// operator-supplied credentials (cfg.Notes.MigrateAuth / MigrateDryRun) and
// closes the module. It is the entrypoint main.go uses for the one-off
// migration mode.
func RunMigration(ctx context.Context, cfg *config.Config, log *slog.Logger, validator *auth.GraphValidator) ([]MigrationSummary, error) {
	m, err := New(cfg, log, validator)
	if err != nil {
		return nil, err
	}
	nm, ok := m.(*notesModule)
	if !ok {
		return nil, fmt.Errorf("notes: unexpected module type %T", m)
	}
	defer func() { _ = nm.Close() }()
	return nm.Migrate(ctx, cfg.Notes.MigrateAuth, cfg.Notes.MigrateDryRun)
}
