package store

import (
	"context"
	"fmt"
	"math/rand"
	"testing"
	"time"
)

// Shape of the library reported in issue #209: 64k assets, 11,360 with GPS,
// 470 places at 2 decimals.
const (
	benchAssets   = 64000
	benchGeo      = 11360
	benchClusters = 470
)

// seedPlacesLibrary fills st with a synthetic library of the size above. The
// photos with GPS are spread over benchClusters places with a skewed
// distribution (a few places hold most photos, like a real library).
func seedPlacesLibrary(tb testing.TB, st *Store, owner string) {
	tb.Helper()
	ctx := context.Background()
	rng := rand.New(rand.NewSource(209))
	centres := make([][2]float64, benchClusters)
	for i := range centres {
		// cluster centres 0.05 degrees apart so no two share a rounded key
		centres[i] = [2]float64{36 + float64(i/40)*0.05, -9 + float64(i%40)*0.05}
	}
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		tb.Fatal(err)
	}
	ins, err := tx.PrepareContext(ctx, `INSERT INTO assets (owner, path, etag, filename, media_type, taken_at, lat, lon, exif_done)
		VALUES (?,?,?,?, 'image', ?, ?, ?, 1)`)
	if err != nil {
		tb.Fatal(err)
	}
	base := time.Date(2010, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	for i := 0; i < benchAssets; i++ {
		var lat, lon any
		if i < benchGeo {
			// the first benchClusters photos guarantee every place exists, the
			// rest go to the low indexes more often
			c := i
			if i >= benchClusters {
				c = int(float64(benchClusters) * rng.Float64() * rng.Float64())
			}
			lat = centres[c][0] + (rng.Float64()-0.5)*0.004
			lon = centres[c][1] + (rng.Float64()-0.5)*0.004
		}
		name := fmt.Sprintf("IMG_%06d.jpg", i)
		if _, err := ins.ExecContext(ctx, owner, "/dav/spaces/x/"+name, fmt.Sprint(i), name,
			base+int64(rng.Intn(15*365*86400)), lat, lon); err != nil {
			tb.Fatal(err)
		}
	}
	_ = ins.Close()
	if err := tx.Commit(); err != nil {
		tb.Fatal(err)
	}
}

func openPlacesBench(tb testing.TB) *Store {
	tb.Helper()
	st, err := Open(tb.TempDir() + "/bench.db")
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = st.Close() })
	seedPlacesLibrary(tb, st, "owner")
	return st
}

// BenchmarkPlaceClusters measures the cluster step of GET /api/places.
func BenchmarkPlaceClusters(b *testing.B) {
	st := openPlacesBench(b)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		places, err := st.PlaceClusters(ctx, "owner", 2)
		if err != nil {
			b.Fatal(err)
		}
		if len(places) != benchClusters {
			b.Fatalf("places = %d, want %d", len(places), benchClusters)
		}
	}
}

// BenchmarkGetGeocodeLoop measures one cached-name lookup per place, the way
// the handler did it before #209.
func BenchmarkGetGeocodeLoop(b *testing.B) {
	st := openPlacesBench(b)
	ctx := context.Background()
	places, err := st.PlaceClusters(ctx, "owner", 2)
	if err != nil {
		b.Fatal(err)
	}
	for i, p := range places {
		if i%2 == 0 {
			_ = st.SaveGeocode(ctx, p.Lat, p.Lon, "x")
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, p := range places {
			if _, _, err := st.GetGeocode(ctx, p.Lat, p.Lon); err != nil {
				b.Fatal(err)
			}
		}
	}
}
