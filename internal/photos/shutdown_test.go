package photos

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/common/auth"
	"github.com/gnacho/ocapps/internal/common/config"
	"github.com/gnacho/ocapps/internal/photos/store"
)

// #229: on shutdown the store was closed as soon as the scheduler loop saw the
// cancellation, while the scan goroutines were still writing: a burst of
// "upsert: sql: database is closed". Run must cancel, wait for the scans to
// return and only then close the store.
func TestRunWaitsForTheScansBeforeClosingTheStore(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	m, err := New(testConfig(config.Common{OpenCloudURL: "http://127.0.0.1:1", PhotosDataDir: t.TempDir()},
		config.PhotosConfig{ScanEvery: time.Hour}), logger, nil)
	if err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	writeErr := make(chan error, 1)
	// A fake scanner that is still writing a little after the cancellation,
	// like an upsert that was already on its way when systemd sent SIGTERM.
	m.sched.scanHook = func(ctx context.Context, owner string) {
		close(started)
		<-ctx.Done()
		time.Sleep(100 * time.Millisecond)
		_, _, err := m.st.UpsertInSpace(context.Background(), owner, "/dav/spaces/x/Fotos/late.jpg", "e1",
			"late.jpg", "image", time.Now(), 1, store.Space{ID: "x", Name: "x", Type: "personal"})
		writeErr <- err
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.Run(ctx) }()
	m.sched.requestScan("user-1")
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the scan did not start")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancelling ctx")
	}

	// The scan finished BEFORE Run returned, and its write found the store open.
	select {
	case err := <-writeErr:
		if err != nil {
			t.Fatalf("write of the in-flight scan: %v (the store was closed under it)", err)
		}
	default:
		t.Fatal("Run returned while a scan was still running")
	}
	if strings.Contains(logs.String(), "level=ERROR") {
		t.Fatalf("the shutdown logged ERROR:\n%s", logs.String())
	}
}

// #229: a scan cut by the shutdown is not an error. The scheduler tells it apart
// from a real failure (a timeout of one space, a broken listing) by the state of
// the parent context, and logs it below ERROR.
func TestScanCancelledByShutdownIsNotAnError(t *testing.T) {
	srv := fakeOpenCloud(t, propfindOnePhoto)
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	m, err := New(testConfig(config.Common{OpenCloudURL: srv.URL, PhotosDataDir: t.TempDir()},
		config.PhotosConfig{ScanEvery: time.Hour}), logger, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.reg.Touch(context.Background(), &auth.User{ID: "user-1"}, auth.Credential{Bearer: "tok"})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.sched.scanOne(ctx, "user-1")

	if strings.Contains(logs.String(), "level=ERROR") {
		t.Fatalf("a scan cut by the shutdown logged ERROR:\n%s", logs.String())
	}
	m.sched.mu.Lock()
	_, counted := m.sched.lastScan["user-1"]
	m.sched.mu.Unlock()
	if counted {
		t.Fatal("a scan cut by the shutdown counted as lastScan")
	}
}
