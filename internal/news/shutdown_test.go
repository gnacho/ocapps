package news

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/common/config"
	"github.com/gnacho/ocapps/internal/news/store"
)

// #231: the FTS backfill ran on a goroutine nobody cancelled nor waited for,
// so a stop in the middle of a long backfill let cmd/ocapps close the store
// under it. Run must cancel it, wait for it and only then return, so that the
// Close that follows finds no writer left.
func TestRunWaitsForTheFTSBackfillBeforeClose(t *testing.T) {
	started := make(chan struct{})
	storeErr := make(chan error, 1)
	orig := backfillFTS
	t.Cleanup(func() { backfillFTS = orig })
	// A slow backfill that is still finishing a chunk a little after the
	// cancellation, like a commit that was already on its way on SIGTERM.
	backfillFTS = func(ctx context.Context, st *store.Store, _ func(int64)) (int64, error) {
		close(started)
		select {
		case <-ctx.Done():
		case <-time.After(300 * time.Millisecond):
		}
		time.Sleep(100 * time.Millisecond)
		storeErr <- st.Ping(context.Background())
		return 0, ctx.Err()
	}

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	cfg := &config.Config{
		Common: config.Common{NewsDataDir: t.TempDir(), AuthMode: "local", NewsEnabled: true},
		News: config.NewsConfig{
			FetchTimeout: 5 * time.Second, FeedInterval: time.Minute, MaxGap: 10 * time.Minute,
			RetentionDays: 90, NtfyURL: "https://ntfy.sh", AuthUser: "admin", AuthPass: "pass1234",
		},
	}
	m, err := New(cfg, logger, nil)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.Run(ctx) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the backfill did not start")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancelling ctx")
	}
	// What cmd/ocapps does right after the Run of every module returned.
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	select {
	case err := <-storeErr:
		if err != nil {
			t.Fatalf("store access of the in-flight backfill: %v (the store was closed under it)", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the backfill never finished")
	}
	if strings.Contains(logs.String(), "level=ERROR") {
		t.Fatalf("the shutdown logged ERROR:\n%s", logs.String())
	}
}
