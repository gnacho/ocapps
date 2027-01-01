package index

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gnacho/ocapps/internal/common/webdav"
	"github.com/gnacho/ocapps/internal/photos/store"
)

// #229: stopping the service in the middle of a scan cancels its context, and
// every upsert left in the listing used to fail with its own ERROR line (116
// of them on the test instance). A cancelled scan is not an incident: it has
// to stop at the first failed write, report the cancellation and leave the
// index untouched, without a single ERROR.
func TestScanCancelledMidListingStopsQuietly(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	const folder = "/dav/spaces/x/Fotos/"
	entries := []string{folder + "a.jpg", folder + "a.jpg.xmp"}
	for i := range 20 {
		entries = append(entries, fmt.Sprintf("%sp%02d.jpg", folder, i))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "PROPFIND":
			if r.URL.Path != folder {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/xml")
			_, _ = fmt.Fprint(w, multistatus(folder, entries...))
		case "GET":
			// The sidecar of the first photo is read between two upserts:
			// the shutdown arrives right there, like a systemctl stop in
			// the middle of a listing.
			cancel()
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	sc := NewScanner(webdav.NewBearer(srv.URL, "tok"), webdav.DefaultOptions(), st, logger)

	err = sc.ScanSpace(ctx, "alice", Space{ID: "x", Name: "x", WebDAVURL: srv.URL + "/dav/spaces/x"}, "Fotos")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("scan err = %v, want context.Canceled", err)
	}
	if strings.Contains(logs.String(), "level=ERROR") {
		t.Fatalf("a cancelled scan logged ERROR:\n%s", logs.String())
	}
}
