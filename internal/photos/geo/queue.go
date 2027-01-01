package geo

import (
	"time"
)

// Point is a place to name, in the rounded coordinates of a place cluster.
type Point struct {
	Lat, Lon float64
}

// maxQueued bounds the background queue. A library has a few hundred places,
// the cap only guards against a runaway caller.
const maxQueued = 5000

// failurePause is how long the queue stays closed after the provider fails
// (offline, 429, 5xx). Without it every map open would keep the worker asking
// an endpoint that is refusing us.
var failurePause = time.Minute

type queued struct {
	p        Point
	decimals int
}

// Enqueue names the given places in the background, one at a time and within
// the 1 req/s limit of Name. It never blocks: GET /api/places answers with the
// names already cached and the rest show up on later calls (issue #209).
// Places already queued or being named are skipped, so concurrent requests for
// the same library do not duplicate work against the provider.
func (g *Geocoder) Enqueue(points []Point, decimals int) {
	g.qmu.Lock()
	defer g.qmu.Unlock()
	if g.ctx.Err() != nil || time.Now().Before(g.pauseUntil) {
		return
	}
	for _, p := range points {
		if len(g.queue) >= maxQueued {
			break
		}
		k := Point{roundKey(p.Lat, decimals), roundKey(p.Lon, decimals)}
		if g.pending[k] {
			continue
		}
		g.pending[k] = true
		g.queue = append(g.queue, queued{p: k, decimals: decimals})
	}
	if !g.draining && len(g.queue) > 0 {
		g.draining = true
		g.wg.Add(1)
		go g.drain()
	}
}

// drain works through the queue until it is empty, the geocoder is closed or
// the provider fails. Only one drain runs at a time.
func (g *Geocoder) drain() {
	defer g.wg.Done()
	for {
		g.qmu.Lock()
		if len(g.queue) == 0 || g.ctx.Err() != nil {
			g.dropQueueLocked()
			g.draining = false
			g.qmu.Unlock()
			return
		}
		job := g.queue[0]
		g.queue = g.queue[1:]
		g.qmu.Unlock()

		_, err := g.Name(g.ctx, job.p.Lat, job.p.Lon, job.decimals)

		g.qmu.Lock()
		delete(g.pending, job.p)
		if err != nil && g.ctx.Err() == nil {
			g.log.Warn("reverse geocoding failed, pausing the place queue",
				"err", err, "pause", failurePause, "dropped", len(g.queue))
			g.pauseUntil = time.Now().Add(failurePause)
			g.dropQueueLocked()
		}
		g.qmu.Unlock()
	}
}

func (g *Geocoder) dropQueueLocked() {
	for _, j := range g.queue {
		delete(g.pending, j.p)
	}
	g.queue = nil
}

// Close stops the background queue and waits for the running request, if any.
func (g *Geocoder) Close() {
	// cancel under qmu so no Enqueue can start a drain (wg.Add) after Wait
	g.qmu.Lock()
	g.cancel()
	g.qmu.Unlock()
	g.wg.Wait()
}
