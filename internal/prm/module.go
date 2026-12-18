// Package prm: personal relationship management module of the unified ocapps
// service. It stores the state the opencloud-contacts app cannot keep in a
// vCard (notes, important dates, reminders, logged activities, tasks) and
// attaches it to a CardDAV contact by (address book, vCard UID).
//
// The module owns no contact: identity stays in CardDAV, so the address book
// keeps working as a plain address book with the module disabled or
// unreachable, and any other CardDAV client keeps interoperating.
package prm

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"time"

	"github.com/gnacho/ocapps/internal/common/auth"
	"github.com/gnacho/ocapps/internal/common/config"
	oclog "github.com/gnacho/ocapps/internal/common/log"
	commonmodule "github.com/gnacho/ocapps/internal/common/module"
	commonstore "github.com/gnacho/ocapps/internal/common/store"
	"github.com/gnacho/ocapps/internal/prm/api"
	"github.com/gnacho/ocapps/internal/prm/store"
)

var _ commonmodule.Module = (*prmModule)(nil)

// prmModule implements common/module.Module.
type prmModule struct {
	enabled bool
	log     *slog.Logger
	db      *sql.DB
	server  *api.Server
}

// New builds the prm module. An error here must degrade the namespace to 503
// (failure policy D3), never take the process down: the wiring in
// cmd/ocapps is in charge of registering the replacement handler.
func New(cfg *config.Config, logger *slog.Logger, validator *auth.GraphValidator) (commonmodule.Module, error) {
	if logger == nil {
		logger = slog.Default()
	}
	m := &prmModule{enabled: cfg.PRMEnabled, log: oclog.Module(logger, "prm")}
	if !m.enabled {
		return m, nil
	}

	dbPath := filepath.Join(cfg.PRMDataDir, "prm.db")
	db, err := commonstore.Open(dbPath)
	if err != nil {
		return nil, fmt.Errorf("prm: open sqlite: %w", err)
	}

	st, err := store.Open(db, dbPath)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("prm: %w", err)
	}

	m.db = db
	m.server = api.NewServer(api.Base, st, validator, m.log)
	return m, nil
}

func (m *prmModule) Name() string { return "prm" }

func (m *prmModule) Enabled() bool { return m.enabled }

// Register mounts the module namespace on the shared mux. The OPTIONS
// preflight is answered by the CORS middleware of the server chain itself.
func (m *prmModule) Register(mux *http.ServeMux) {
	if !m.enabled || m.server == nil {
		return
	}
	mux.Handle(api.Base, m.server.Router())
}

// Run has no background tasks yet: reminder delivery is a later phase. It
// blocks until cancellation.
func (m *prmModule) Run(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

// Healthy pings the module database.
func (m *prmModule) Healthy() error {
	if !m.enabled {
		return nil
	}
	if m.db == nil {
		return fmt.Errorf("prm: module not initialized")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := m.db.PingContext(ctx); err != nil {
		return fmt.Errorf("prm: sqlite ping: %w", err)
	}
	return nil
}

// Close closes the module database for an orderly shutdown.
func (m *prmModule) Close() error {
	if m.db != nil {
		return m.db.Close()
	}
	return nil
}
