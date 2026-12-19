package api

// The two lookups the web client could not ask for and resolved in the browser
// instead: the gallery of a place and the albums of a photo.

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/photos/store"
)

func TestPlaceAssets(t *testing.T) {
	s, st, _ := newTestServer(t)
	h := s.Handler()
	ctx := context.Background()

	lat, lon := 40.4168, -3.7038
	near, nearLon := 40.4170, -3.7040
	far, farLon := 41.3874, 2.1686

	id1 := newAsset(t, st, "/dav/Fotos/madrid-1.jpg", "image")
	id2 := newAsset(t, st, "/dav/Fotos/madrid-2.jpg", "image")
	id3 := newAsset(t, st, "/dav/Fotos/barcelona.jpg", "image")
	newAsset(t, st, "/dav/Fotos/nogps.jpg", "image")
	for id, c := range map[int64][2]float64{
		id1: {lat, lon},
		id2: {near, nearLon},
		id3: {far, farLon},
	} {
		la, lo := c[0], c[1]
		if err := st.SaveExif(ctx, id, store.ExifResult{Lat: &la, Lon: &lo}); err != nil {
			t.Fatal(err)
		}
	}

	rr := do(t, h, http.MethodGet, PublicPrefix+"/api/places/assets?lat=40.42&lon=-3.70", bearer)
	if rr.Code != http.StatusOK {
		t.Fatalf("place assets = %d, want 200: %s", rr.Code, rr.Body.String())
	}
	got := assetIDs(t, rr.Body.Bytes())
	if len(got) != 2 {
		t.Fatalf("expected the 2 photos of the cluster, got %d: %v", len(got), got)
	}
	for _, id := range got {
		if id == id3 {
			t.Fatal("a photo from another place leaked into the gallery")
		}
	}

	// The gallery of a place agrees with the count on its card: that mismatch is
	// what the client-side filter used to produce.
	rr = do(t, h, http.MethodGet, PublicPrefix+"/api/places", bearer)
	if rr.Code != http.StatusOK {
		t.Fatalf("places = %d", rr.Code)
	}
	var pl struct {
		Places []struct {
			Lat   float64 `json:"lat"`
			Lon   float64 `json:"lon"`
			Count int     `json:"count"`
		} `json:"places"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &pl); err != nil {
		t.Fatal(err)
	}
	if len(pl.Places) != 2 {
		t.Fatalf("expected 2 clusters, got %d", len(pl.Places))
	}
	for _, p := range pl.Places {
		q := PublicPrefix + "/api/places/assets?lat=" + strconv.FormatFloat(p.Lat, 'f', -1, 64) +
			"&lon=" + strconv.FormatFloat(p.Lon, 'f', -1, 64)
		rr := do(t, h, http.MethodGet, q, bearer)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s = %d", q, rr.Code)
		}
		if n := len(assetIDs(t, rr.Body.Bytes())); n != p.Count {
			t.Fatalf("place %v,%v reports %d photos, gallery returns %d", p.Lat, p.Lon, p.Count, n)
		}
	}

	// A place with no photos is an empty list, not an error.
	rr = do(t, h, http.MethodGet, PublicPrefix+"/api/places/assets?lat=0&lon=0", bearer)
	if rr.Code != http.StatusOK || len(assetIDs(t, rr.Body.Bytes())) != 0 {
		t.Fatalf("empty place = %d: %s", rr.Code, rr.Body.String())
	}

	for _, bad := range []string{
		"",
		"?lat=40.42",
		"?lon=-3.70",
		"?lat=abc&lon=-3.70",
		"?lat=40.42&lon=",
		"?lat=91&lon=0",
		"?lat=-91&lon=0",
		"?lat=0&lon=181",
		"?lat=0&lon=-181",
	} {
		rr := do(t, h, http.MethodGet, PublicPrefix+"/api/places/assets"+bad, bearer)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("%q = %d, want 400", bad, rr.Code)
		}
	}
}

func TestAssetAlbums(t *testing.T) {
	s, st, _ := newTestServer(t)
	h := s.Handler()
	ctx := context.Background()

	id := newAsset(t, st, "/dav/Fotos/a.jpg", "image")
	other := newAsset(t, st, "/dav/Fotos/b.jpg", "image")

	trip, err := st.CreateAlbum(ctx, "legacy-owner", "Trip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateAlbum(ctx, "legacy-owner", "Untouched"); err != nil {
		t.Fatal(err)
	}
	if err := st.AddToAlbum(ctx, "legacy-owner", trip, []int64{id}); err != nil {
		t.Fatal(err)
	}

	rr := do(t, h, http.MethodGet, PublicPrefix+"/api/assets/"+strconv.FormatInt(id, 10)+"/albums", bearer)
	if rr.Code != http.StatusOK {
		t.Fatalf("asset albums = %d: %s", rr.Code, rr.Body.String())
	}
	var body struct {
		Albums []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"albums"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Albums) != 1 || body.Albums[0].ID != trip || body.Albums[0].Name != "Trip" {
		t.Fatalf("unexpected albums: %+v", body.Albums)
	}

	// A photo in no album answers an empty list, and the key is present so the
	// client does not have to guard against null.
	rr = do(t, h, http.MethodGet, PublicPrefix+"/api/assets/"+strconv.FormatInt(other, 10)+"/albums", bearer)
	if rr.Code != http.StatusOK {
		t.Fatalf("asset with no albums = %d", rr.Code)
	}
	if rr.Body.String() == "" || !json.Valid(rr.Body.Bytes()) {
		t.Fatalf("not valid JSON: %q", rr.Body.String())
	}
	body.Albums = nil
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Albums == nil || len(body.Albums) != 0 {
		t.Fatalf("expected an empty array, got %+v", body.Albums)
	}

	// IDOR: a foreign asset and one that does not exist both answer 404.
	foreign, _, err := st.UpsertByETag(ctx, "someone-else", "/dav/x/c.jpg", "e-c", "c.jpg", "image", time.Now(), 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []int64{foreign, 999999} {
		rr := do(t, h, http.MethodGet, PublicPrefix+"/api/assets/"+strconv.FormatInt(target, 10)+"/albums", bearer)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("asset %d = %d, want 404", target, rr.Code)
		}
	}
}
