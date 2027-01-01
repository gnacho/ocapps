package store

import (
	"context"
	"math"
	"testing"
	"time"
)

// TestPlaceClustersCenter: a place is keyed by its rounded coordinates but
// carries the mean position of its photos, which is where a map draws it (#218).
func TestPlaceClustersCenter(t *testing.T) {
	st, err := Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	now := time.Now()
	coords := [][2]float64{{40.4151, -3.7051}, {40.4159, -3.7059}, {40.4155, -3.7055}}
	for i, c := range coords {
		name := string(rune('A'+i)) + ".jpg"
		id, _, err := st.UpsertByETag(ctx, "u", "/dav/spaces/x/"+name, name, name, "image", now, 100)
		if err != nil {
			t.Fatal(err)
		}
		lat, lon := c[0], c[1]
		if err := st.SaveExif(ctx, id, ExifResult{Lat: &lat, Lon: &lon}); err != nil {
			t.Fatal(err)
		}
	}
	places, err := st.PlaceClusters(ctx, "u", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(places) != 1 {
		t.Fatalf("want 1 place, got %+v", places)
	}
	p := places[0]
	if p.Lat != 40.42 || p.Lon != -3.71 {
		t.Errorf("key = %v,%v, want 40.42,-3.71", p.Lat, p.Lon)
	}
	if math.Abs(p.CenterLat-40.4155) > 1e-9 || math.Abs(p.CenterLon+3.7055) > 1e-9 {
		t.Errorf("center = %v,%v, want the mean 40.4155,-3.7055", p.CenterLat, p.CenterLon)
	}
}

// TestNullIslandMigration: rows stored with a (0,0) fix before the EXIF worker
// dropped it lose their position, so they stop being a place in the ocean and
// stop counting as geotagged (#218). A real position on the equator or the
// prime meridian is kept.
func TestNullIslandMigration(t *testing.T) {
	path := t.TempDir() + "/test.db"
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now()
	save := func(name string, lat, lon float64) {
		id, _, err := st.UpsertByETag(ctx, "u", "/dav/spaces/x/"+name, name, name, "image", now, 100)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SaveExif(ctx, id, ExifResult{Lat: &lat, Lon: &lon}); err != nil {
			t.Fatal(err)
		}
	}
	save("null.jpg", 0, 0)
	save("equator.jpg", 0, 32.58)
	save("greenwich.jpg", 51.4779, 0)
	if _, err := st.db.Exec("PRAGMA user_version = 7"); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	places, err := st.PlaceClusters(ctx, "u", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(places) != 2 {
		t.Fatalf("want the 2 real places, got %+v", places)
	}
	for _, p := range places {
		if p.Lat == 0 && p.Lon == 0 {
			t.Fatalf("Null Island survived the migration: %+v", p)
		}
	}
}
