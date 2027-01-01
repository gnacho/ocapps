package api

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/photos/store"
)

// BenchmarkPlacesHandler measures GET /api/places end to end on a library
// shaped like the one in issue #209: 64k assets, 11,360 with GPS, 470 places,
// half of them already named.
func BenchmarkPlacesHandler(b *testing.B) {
	path := b.TempDir() + "/bench.db"
	st, err := store.Open(path) // creates the schema
	if err != nil {
		b.Fatal(err)
	}
	_ = st.Close()
	seedPlacesDB(b, path)
	st, err = store.Open(path)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })

	s := New(st, nil, nil, nil, &fakeProvider{legacy: "legacy-owner"},
		Config{Token: "test-token", Secret: []byte("0123456789abcdef0123456789abcdef")}, slog.Default())
	namer := &recordingNamer{}
	s.geo = namer
	h := s.Handler()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, PublicPrefix+"/api/places", nil)
		req.Header.Set("Authorization", bearer)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			b.Fatalf("places = %d", rr.Code)
		}
	}
	b.StopTimer()
	if len(namer.points) != b.N*235 {
		b.Fatalf("queued %d places over %d calls, want 235 per call", len(namer.points), b.N)
	}
}

// seedPlacesDB writes the synthetic library straight into the database file:
// going through UpsertByETag + SaveExif for 64k rows would dominate the run.
func seedPlacesDB(b *testing.B, path string) {
	b.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		b.Fatal(err)
	}
	ins, err := tx.PrepareContext(ctx, `INSERT INTO assets (owner, path, etag, filename, media_type, taken_at, lat, lon, exif_done)
		VALUES ('legacy-owner', ?, ?, ?, 'image', ?, ?, ?, 1)`)
	if err != nil {
		b.Fatal(err)
	}
	rng := rand.New(rand.NewSource(209))
	const assets, withGPS, places = 64000, 11360, 470
	centre := func(c int) (float64, float64) {
		return 36 + float64(c/40)*0.05, -9 + float64(c%40)*0.05
	}
	base := time.Date(2010, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	for i := 0; i < assets; i++ {
		var lat, lon any
		if i < withGPS {
			c := i
			if i >= places {
				c = int(float64(places) * rng.Float64() * rng.Float64())
			}
			la, lo := centre(c)
			lat, lon = la+(rng.Float64()-0.5)*0.004, lo+(rng.Float64()-0.5)*0.004
		}
		name := fmt.Sprintf("IMG_%06d.jpg", i)
		if _, err := ins.ExecContext(ctx, "/dav/spaces/x/"+name, fmt.Sprint(i), name,
			base+int64(rng.Intn(15*365*86400)), lat, lon); err != nil {
			b.Fatal(err)
		}
	}
	_ = ins.Close()
	for c := 0; c < places; c += 2 {
		la, lo := centre(c)
		if _, err := tx.ExecContext(ctx, `INSERT INTO geocode (lat_key, lon_key, name, ts) VALUES (round(?,2), round(?,2), ?, 0)`,
			la, lo, fmt.Sprintf("Place %d", c)); err != nil {
			b.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
}
