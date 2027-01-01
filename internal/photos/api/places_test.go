package api

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/photos/geo"
	"github.com/gnacho/ocapps/internal/photos/store"
)

// recordingNamer stands in for the geocoder and records what is queued.
type recordingNamer struct {
	mu     sync.Mutex
	points []geo.Point
}

func (n *recordingNamer) Enqueue(points []geo.Point, decimals int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if decimals != placeDecimals {
		panic("places queued with the wrong rounding")
	}
	n.points = append(n.points, points...)
}

// TestPlacesNamesFromCacheOnly: GET /api/places answers with the cached names
// and hands the unnamed places to the background namer instead of geocoding
// them inside the request (issue #209).
func TestPlacesNamesFromCacheOnly(t *testing.T) {
	s, st, _ := newTestServer(t)
	namer := &recordingNamer{}
	s.geo = namer
	h := s.Handler()
	ctx := context.Background()

	coords := [][2]float64{{40.4168, -3.7038}, {40.4170, -3.7040}, {41.3874, 2.1686}}
	paths := []string{"/dav/Fotos/m1.jpg", "/dav/Fotos/m2.jpg", "/dav/Fotos/b.jpg"}
	for i, c := range coords {
		id := newAsset(t, st, paths[i], "image")
		la, lo := c[0], c[1]
		if err := st.SaveExif(ctx, id, store.ExifResult{Lat: &la, Lon: &lo}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SaveGeocode(ctx, 40.42, -3.70, "Madrid"); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	rr := do(t, h, http.MethodGet, PublicPrefix+"/api/places", bearer)
	if rr.Code != http.StatusOK {
		t.Fatalf("places = %d %s", rr.Code, rr.Body.String())
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("places took %s", d)
	}
	var out struct {
		Places []store.Place `json:"places"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Places) != 2 {
		t.Fatalf("places = %+v, want 2", out.Places)
	}
	// most photos first: Madrid (2) then Barcelona (1)
	if out.Places[0].Name != "Madrid" || out.Places[0].Count != 2 || out.Places[0].CoverID == 0 {
		t.Fatalf("cached place = %+v", out.Places[0])
	}
	if out.Places[1].Name != "" {
		t.Fatalf("uncached place got a name inside the request: %+v", out.Places[1])
	}

	namer.mu.Lock()
	queued := append([]geo.Point(nil), namer.points...)
	namer.mu.Unlock()
	if len(queued) != 1 || queued[0].Lat != 41.39 || queued[0].Lon != 2.17 {
		t.Fatalf("queued = %+v, want only the unnamed place 41.39,2.17", queued)
	}
}
