package geo

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/photos/store"
)

func newQueueGeocoder(t *testing.T, h http.HandlerFunc) (*Geocoder, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	g := New(st, slog.Default())
	g.baseURL = srv.URL
	g.minInterval = 5 * time.Millisecond
	t.Cleanup(func() {
		g.Close()
		srv.Close()
		_ = st.Close()
	})
	return g, st
}

// waitIdle waits until the background drain has finished.
func waitIdle(t *testing.T, g *Geocoder) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		g.qmu.Lock()
		busy := g.draining
		g.qmu.Unlock()
		if !busy {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("queue did not drain")
}

// TestEnqueueDedupesConcurrentRequests: several /api/places calls at once for
// the same library must ask the provider once per place, not once per call.
func TestEnqueueDedupesConcurrentRequests(t *testing.T) {
	var calls atomic.Int64
	g, st := newQueueGeocoder(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		time.Sleep(10 * time.Millisecond)
		_, _ = fmt.Fprint(w, `{"name":"Lugar"}`)
	})
	points := []Point{{40.42, -3.70}, {41.39, 2.17}, {37.39, -5.99}, {43.26, -2.93}}

	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			g.Enqueue(points, 2)
		}()
	}
	wg.Wait()
	if d := time.Since(start); d > 50*time.Millisecond {
		t.Fatalf("Enqueue blocked the caller for %s", d)
	}
	waitIdle(t, g)

	if got := calls.Load(); got != int64(len(points)) {
		t.Fatalf("provider calls = %d, want %d", got, len(points))
	}
	for _, p := range points {
		if name, ok, _ := st.GetGeocode(context.Background(), p.Lat, p.Lon); !ok || name != "Lugar" {
			t.Fatalf("%v not cached: %q %v", p, name, ok)
		}
	}

	// Already named: a new call finds them in the cache and asks nothing.
	g.Enqueue(points, 2)
	waitIdle(t, g)
	if got := calls.Load(); got != int64(len(points)) {
		t.Fatalf("cached places were asked again: %d calls", got)
	}
}

// TestEnqueuePausesAfterFailure: a failing provider drops the queue and the
// next calls do not hammer it until the pause is over.
func TestEnqueuePausesAfterFailure(t *testing.T) {
	var calls atomic.Int64
	g, _ := newQueueGeocoder(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		http.Error(w, "slow down", http.StatusTooManyRequests)
	})
	points := []Point{{40.42, -3.70}, {41.39, 2.17}, {37.39, -5.99}}

	g.Enqueue(points, 2)
	waitIdle(t, g)
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls after a failure = %d, want 1 (queue dropped)", got)
	}
	g.Enqueue(points, 2)
	waitIdle(t, g)
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls during the pause = %d, want 1", got)
	}
	g.qmu.Lock()
	if len(g.pending) != 0 || len(g.queue) != 0 {
		t.Fatalf("state left behind: pending=%d queue=%d", len(g.pending), len(g.queue))
	}
	// pause over: the places are retried
	g.pauseUntil = time.Time{}
	g.qmu.Unlock()
	g.Enqueue(points, 2)
	waitIdle(t, g)
	if got := calls.Load(); got != 2 {
		t.Fatalf("calls after the pause = %d, want 2", got)
	}
}

// TestCloseStopsQueue: Close cancels the request in flight and later Enqueue
// calls are ignored.
func TestCloseStopsQueue(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int64
	g, _ := newQueueGeocoder(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	g.Enqueue([]Point{{40.42, -3.70}, {41.39, 2.17}}, 2)

	done := make(chan struct{})
	go func() {
		g.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return while a request was in flight")
	}
	g.Enqueue([]Point{{37.39, -5.99}}, 2)
	g.qmu.Lock()
	n := len(g.queue)
	g.qmu.Unlock()
	if n != 0 {
		t.Fatalf("Enqueue after Close queued %d places", n)
	}
	if calls.Load() > 1 {
		t.Fatalf("the second place was requested after Close: %d calls", calls.Load())
	}
}
