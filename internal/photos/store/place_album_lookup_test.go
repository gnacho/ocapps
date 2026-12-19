package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

// TestAlbumsOfAsset covers the reverse lookup the details panel needs: which
// albums contain a photo, answered in one query instead of one listing per album.
func TestAlbumsOfAsset(t *testing.T) {
	st, err := Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	owner, other := "user-a", "user-b"
	now := time.Now()

	id1, _, err := st.UpsertByETag(ctx, owner, "/dav/spaces/x/A.jpg", "e1", "A.jpg", "image", now, 100)
	if err != nil {
		t.Fatal(err)
	}
	id2, _, err := st.UpsertByETag(ctx, owner, "/dav/spaces/x/B.jpg", "e2", "B.jpg", "image", now, 100)
	if err != nil {
		t.Fatal(err)
	}
	foreign, _, err := st.UpsertByETag(ctx, other, "/dav/spaces/y/C.jpg", "e3", "C.jpg", "image", now, 100)
	if err != nil {
		t.Fatal(err)
	}

	// Album names out of order on purpose: the result must come back sorted.
	zeta, err := st.CreateAlbum(ctx, owner, "Zeta")
	if err != nil {
		t.Fatal(err)
	}
	alpha, err := st.CreateAlbum(ctx, owner, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateAlbum(ctx, owner, "Empty"); err != nil {
		t.Fatal(err)
	}
	if err := st.AddToAlbum(ctx, owner, zeta, []int64{id1, id2}); err != nil {
		t.Fatal(err)
	}
	if err := st.AddToAlbum(ctx, owner, alpha, []int64{id1}); err != nil {
		t.Fatal(err)
	}

	got, err := st.AlbumsOfAsset(ctx, owner, id1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("id1 should be in 2 albums, got %d: %+v", len(got), got)
	}
	// NOCASE sort: "alpha" before "Zeta", and the album it is not in is absent.
	if got[0].Name != "alpha" || got[1].Name != "Zeta" {
		t.Fatalf("not sorted case-insensitively: %q, %q", got[0].Name, got[1].Name)
	}
	if got[0].ID != alpha || got[1].ID != zeta {
		t.Fatalf("ids do not match the albums: %+v", got)
	}
	if got[0].CreatedAt == 0 {
		t.Fatal("createdAt not populated")
	}

	if one, err := st.AlbumsOfAsset(ctx, owner, id2); err != nil || len(one) != 1 || one[0].ID != zeta {
		t.Fatalf("id2 should only be in Zeta: %+v %v", one, err)
	}

	// Removing the membership is reflected, the album itself stays.
	if err := st.RemoveFromAlbum(ctx, owner, alpha, id1); err != nil {
		t.Fatal(err)
	}
	if after, err := st.AlbumsOfAsset(ctx, owner, id1); err != nil || len(after) != 1 {
		t.Fatalf("after removal id1 should be in 1 album: %+v %v", after, err)
	}

	// IDOR: a foreign asset and one that does not exist are the same answer.
	if _, err := st.AlbumsOfAsset(ctx, owner, foreign); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("foreign asset should be ErrNoRows, got %v", err)
	}
	if _, err := st.AlbumsOfAsset(ctx, owner, 999999); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing asset should be ErrNoRows, got %v", err)
	}
	// The owner of the foreign asset sees it with no albums, not an error.
	if none, err := st.AlbumsOfAsset(ctx, other, foreign); err != nil || len(none) != 0 {
		t.Fatalf("foreign owner should get an empty list: %+v %v", none, err)
	}
}

// TestAssetsByPlace covers the gallery of a place, which the client used to
// resolve by downloading the library and filtering by coordinates.
func TestAssetsByPlace(t *testing.T) {
	st, err := Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	owner, other := "user-a", "user-b"
	now := time.Now()

	mk := func(own, name, etag string, taken time.Time, lat, lon *float64) int64 {
		id, _, err := st.UpsertByETag(ctx, own, "/dav/spaces/x/"+name, etag, name, "image", taken, 100)
		if err != nil {
			t.Fatal(err)
		}
		if lat != nil {
			if err := st.SaveExif(ctx, id, ExifResult{Lat: lat, Lon: lon}); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}

	// Two photos ~20 m apart: same cluster at 2 decimals.
	lat1, lon1 := 40.4168, -3.7038
	lat2, lon2 := 40.4170, -3.7040
	// Far away: its own cluster.
	latFar, lonFar := 41.3874, 2.1686

	newest := mk(owner, "A.jpg", "e1", now, &lat1, &lon1)
	oldest := mk(owner, "B.jpg", "e2", now.Add(-time.Hour), &lat2, &lon2)
	mk(owner, "C.jpg", "e3", now, &latFar, &lonFar)
	mk(owner, "D.jpg", "e4", now, nil, nil) // no GPS at all
	mk(other, "E.jpg", "e5", now, &lat1, &lon1)

	// The cluster key is the rounded coordinate, as /api/places reports it.
	got, err := st.AssetsByPlace(ctx, owner, 40.42, -3.70, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("expected the 2 photos of the cluster, got %d: %+v", len(got), got)
	}
	// Newest first, same order as the rest of the galleries.
	if got[0].ID != newest || got[1].ID != oldest {
		t.Fatalf("not ordered by taken_at desc: %d, %d", got[0].ID, got[1].ID)
	}

	// The count must agree with what the place card shows.
	places, err := st.PlaceClusters(ctx, owner, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range places {
		assets, err := st.AssetsByPlace(ctx, owner, p.Lat, p.Lon, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(assets) != p.Count {
			t.Fatalf("place %v,%v says %d photos but the gallery returns %d", p.Lat, p.Lon, p.Count, len(assets))
		}
	}

	// A place with nothing in it is an empty list, not an error.
	if none, err := st.AssetsByPlace(ctx, owner, 0, 0, 2); err != nil || len(none) != 0 {
		t.Fatalf("empty place: %+v %v", none, err)
	}
	// Another owner's photo at the same spot is not visible.
	if mine, err := st.AssetsByPlace(ctx, other, 40.42, -3.70, 2); err != nil || len(mine) != 1 {
		t.Fatalf("owner scoping broken: %+v %v", mine, err)
	}

	// Deleted photos drop out of the gallery.
	if _, err := st.db.ExecContext(ctx, `UPDATE assets SET deleted_at=? WHERE id=?`, now.Unix(), newest); err != nil {
		t.Fatal(err)
	}
	if after, err := st.AssetsByPlace(ctx, owner, 40.42, -3.70, 2); err != nil || len(after) != 1 || after[0].ID != oldest {
		t.Fatalf("deleted photo still listed: %+v %v", after, err)
	}
}
