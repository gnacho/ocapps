package prm

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/common/config"
	commonmodule "github.com/gnacho/ocapps/internal/common/module"
	"github.com/gnacho/ocapps/internal/prm/api"
)

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// closeModule releases the module database. Close is not part of the Module
// interface, the wiring in cmd/ocapps reaches it through io.Closer.
func closeModule(t *testing.T, m commonmodule.Module) {
	t.Helper()
	c, ok := m.(io.Closer)
	if !ok {
		t.Fatal("the module does not implement io.Closer")
	}
	if err := c.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}

// TestDisabledModuleMountsNothing is the default of the module: with the flag
// off the namespace must not exist, so an address book deployment that never
// asked for this keeps behaving exactly as before.
func TestDisabledModuleMountsNothing(t *testing.T) {
	cfg := &config.Config{Common: config.Common{PRMEnabled: false, PRMDataDir: t.TempDir()}}
	m, err := New(cfg, quietLogger(), nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if m.Enabled() {
		t.Error("the module must start disabled")
	}
	if m.Name() != "prm" {
		t.Errorf("name = %q, want prm", m.Name())
	}
	if err := m.Healthy(); err != nil {
		t.Errorf("a disabled module is healthy by definition: %v", err)
	}

	mux := http.NewServeMux()
	m.Register(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, api.Base+"notes", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404 on a mux with nothing mounted", rec.Code)
	}
	closeModule(t, m)
}

func TestEnabledModuleServesItsNamespace(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{Common: config.Common{PRMEnabled: true, PRMDataDir: dir}}
	m, err := New(cfg, quietLogger(), nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { closeModule(t, m) })
	if !m.Enabled() {
		t.Fatal("the module should be enabled")
	}
	if err := m.Healthy(); err != nil {
		t.Errorf("Healthy: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "prm.db")); err != nil {
		t.Errorf("the database was not created: %v", err)
	}

	// With no validator every request is rejected, which is the safe answer:
	// the namespace exists but hands out nothing without authentication.
	mux := http.NewServeMux()
	m.Register(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, api.Base+"notes", nil))
	if rec.Code == http.StatusNotFound {
		t.Error("the namespace is not mounted")
	}
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 with no validator", rec.Code)
	}
}

// TestRunStopsOnCancel: the supervisor cancels the context on shutdown and
// expects every module to return instead of hanging.
func TestRunStopsOnCancel(t *testing.T) {
	m, err := New(&config.Config{Common: config.Common{PRMDataDir: t.TempDir()}}, quietLogger(), nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.Run(ctx) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run returned %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after the context was cancelled")
	}
}

func TestNewFailsOnAnUnusableDataDir(t *testing.T) {
	// A path whose parent is a regular file cannot host the database.
	file := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := New(&config.Config{Common: config.Common{PRMEnabled: true, PRMDataDir: file}}, quietLogger(), nil); err == nil {
		t.Fatal("New succeeded with an unusable data directory")
	}
}

// TestEnabledModuleSaysWhatDeliveryWillDo: reminder delivery is a background
// loop driven by three environment variables, so a module that starts silently
// gives an operator no way to tell whether it is on. The values are asserted,
// not just the message, because a line that prints the wrong hour is worse than
// no line at all.
func TestEnabledModuleSaysWhatDeliveryWillDo(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	cfg := &config.Config{
		Common: config.Common{PRMEnabled: true, PRMDataDir: t.TempDir()},
		PRM:    config.PRMConfig{NtfyURL: "https://ntfy.example.com", ReminderHour: 7, CheckEvery: 20 * time.Minute},
	}
	if _, err := New(cfg, log, nil); err != nil {
		t.Fatalf("New: %v", err)
	}

	out := buf.String()
	for _, want := range []string{
		"prm module ready",
		"reminder_hour=7",
		"check_every=20m0s",
		"ntfy=https://ntfy.example.com",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the startup line does not carry %q\n%s", want, out)
		}
	}
	// A per-user topic is the one value in this module that behaves like a
	// secret, so it must not end up in the journal.
	if strings.Contains(out, "topic") {
		t.Errorf("the startup line mentions a topic\n%s", out)
	}
}
