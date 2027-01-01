package photos

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/gnacho/ocapps/internal/common/config"
	"github.com/gnacho/ocapps/internal/common/live"
	"github.com/gnacho/ocapps/internal/common/webdav"
	"github.com/gnacho/ocapps/internal/photos/exif"
	"github.com/gnacho/ocapps/internal/photos/index"
	"github.com/gnacho/ocapps/internal/photos/store"
)

// scheduler is the multi-owner scan scheduler (H8 §7). It replaces the global
// single-tenant scanLoop:
//   - Every authenticated request (Touch in the registry) marks activity: if
//     the owner is not being scanned and its last scan is older than ScanEvery
//     (or it was never scanned) its scan is enqueued - the index grows with
//     activity.
//   - A ScanEvery ticker enqueues the scans of the users seeded by config
//     (OCAPPS_PHOTOS_USERS) and of the active durable Basic sessions.
//   - The queue dedupes by owner and has a global semaphore of 2 concurrent
//     scans, each scan has a 2h timeout (as before).
type scheduler struct {
	reg   *registry
	st    *store.Store
	log   *slog.Logger
	exifW *exif.Worker
	// defaultRoot is the scan root of the deployment
	// (OCAPPS_PHOTOS_SCAN_ROOT). It is only the fallback: an owner who
	// configured their own root in owner_settings overrides it (issue #37),
	// because where somebody keeps their photos is a property of their library
	// and not of the server they happen to use.
	defaultRoot string
	every       time.Duration
	tmo         time.Duration // timeout per scan (2h)
	sweep       time.Duration // purge period of Bearer sessions >24h
	maxPar      chan struct{} // global semaphore of concurrent scans
	hub         *live.Hub     // optional: change notification to connected clients

	mu       sync.Mutex
	queued   map[string]bool
	scanning map[string]bool
	lastScan map[string]time.Time
	queue    chan string

	// scans tracks the scan goroutines, so the module can wait for them
	// before closing the store on shutdown (#229).
	scans sync.WaitGroup

	// scanHook, when set, runs at the start of every scanOne (tests only).
	scanHook func(ctx context.Context, owner string)
}

func newScheduler(reg *registry, st *store.Store, exifW *exif.Worker, root string, every time.Duration, log *slog.Logger) *scheduler {
	return &scheduler{
		reg: reg, st: st, exifW: exifW, log: log,
		defaultRoot: root, every: every,
		tmo:      2 * time.Hour,
		sweep:    time.Hour,
		maxPar:   make(chan struct{}, 2),
		queued:   map[string]bool{},
		scanning: map[string]bool{},
		lastScan: map[string]time.Time{},
		queue:    make(chan string, 64),
	}
}

// setHub connects the scheduler with the notification channel: a scan that
// changes the index notifies the owner so that the open tabs reload without
// waiting for their next poll. Without a hub (tests) it simply does not notify.
func (s *scheduler) setHub(h *live.Hub) { s.hub = h }

// liveCount is the size of the owner's index right now. It exists to give the
// retirement warning a sense of scale: "11472 retired" reads very differently
// depending on whether 14 or 14000 rows are left. Counting is one query and
// only happens when rows were actually retired, which is rare.
//
// A count that fails reports -1 rather than an error: a log line must not
// become a failure path for the scan that produced it.
func (s *scheduler) liveCount(ctx context.Context, owner string) int64 {
	st, err := s.st.Stats(ctx, owner)
	if err != nil {
		return -1
	}
	n, _ := st["assets"].(int64)
	return n
}

// publishIndexChange notifies the owner that its photo index has changed.
func (s *scheduler) publishIndexChange(owner string) {
	if s.hub == nil {
		return
	}
	s.hub.Publish(owner, live.Event{Topic: photosTopic})
}

// maybeScan is the activity hook (Touch of the registry): it enqueues the scan
// of the owner if there is none running or queued and one is due by age (or it
// is the first one).
func (s *scheduler) maybeScan(owner string) {
	s.mu.Lock()
	due := !s.scanning[owner] && (s.lastScan[owner].IsZero() || time.Since(s.lastScan[owner]) > s.every)
	s.mu.Unlock()
	if due {
		s.enqueue(owner)
	}
}

// requestScan enqueues an explicit rescan (POST /api/admin/rescan) of the owner
// of the request only.
func (s *scheduler) requestScan(owner string) { s.enqueue(owner) }

// enqueue puts the owner into the queue with dedupe (if it is already queued or
// being scanned, no-op, if the queue is full it is dropped with a log entry -
// it will be retried on the next activity or tick).
func (s *scheduler) enqueue(owner string) {
	if owner == "" {
		return
	}
	s.mu.Lock()
	if s.queued[owner] || s.scanning[owner] {
		s.mu.Unlock()
		return
	}
	s.queued[owner] = true
	s.mu.Unlock()
	select {
	case s.queue <- owner:
	default:
		s.mu.Lock()
		delete(s.queued, owner)
		s.mu.Unlock()
		s.log.Warn("scan queue full: dropped", "owner", owner)
	}
}

// run is the scheduler loop: scheduled ticker (seeded users plus active Basic
// sessions) and purge of Bearer sessions older than 24h. It returns when ctx is
// cancelled.
func (s *scheduler) run(ctx context.Context) {
	// Second line of defence of I1 (invalid config in a Module built by
	// hand): it degrades to the default with a log entry, it does not panic
	// in NewTicker(<=0).
	every := s.every
	if every <= 0 {
		s.log.Error("OCAPPS_PHOTOS_SCAN_EVERY <= 0 (invalid config), using the default",
			"got", every, "default", config.DefaultScanEvery)
		every = config.DefaultScanEvery
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	sweeper := time.NewTicker(s.sweep)
	defer sweeper.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			for _, owner := range s.reg.activeBasicOwners() {
				s.enqueue(owner)
			}
		case <-sweeper.C:
			if n := s.reg.purge(time.Now()); n > 0 {
				s.log.Info("Bearer sessions purged for inactivity (>24h)", "n", n)
			}
		case owner := <-s.queue:
			s.mu.Lock()
			delete(s.queued, owner)
			s.mu.Unlock()
			// Add happens here, in the only goroutine that can start scans,
			// before run returns: wait() never races with a late Add.
			s.scans.Add(1)
			go func() {
				defer s.scans.Done()
				select {
				case s.maxPar <- struct{}{}: // global semaphore: 2 concurrent scans
				case <-ctx.Done():
					return
				}
				defer func() { <-s.maxPar }()
				s.scanOne(ctx, owner)
			}()
		}
	}
}

// wait blocks until the scan goroutines return or the timeout expires, and
// reports whether they all returned. It is meant for the shutdown, after the
// context given to run has been cancelled.
func (s *scheduler) wait(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() { s.scans.Wait(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// interrupted reports whether the scan of owner stopped because the process is
// shutting down, and if so logs it at DEBUG: a cancelled scan is picked up
// again by the next one, it is not an incident (#229).
func (s *scheduler) interrupted(ctx context.Context, owner string, err error) bool {
	if ctx.Err() == nil {
		return false
	}
	s.log.Debug("scan interrupted by shutdown", "owner", owner, "err", err)
	return true
}

// scanOne runs the scan plus EXIF of one owner with the credential of its
// session. On webdav.ErrUnauthorized: it invalidates the Bearer session and does
// NOT count the scan (it will resume on the next user activity), the index stays
// intact because the scanner aborts before the soft-delete (H8 §4).
func (s *scheduler) scanOne(ctx context.Context, owner string) {
	s.mu.Lock()
	if s.scanning[owner] {
		s.mu.Unlock()
		return
	}
	s.scanning[owner] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.scanning, owner)
		s.mu.Unlock()
	}()
	if s.scanHook != nil {
		s.scanHook(ctx, owner)
	}

	sess := s.reg.get(owner)
	if sess == nil {
		return // session purged between enqueueing and starting
	}
	sctx, cancel := context.WithTimeout(ctx, s.tmo)
	defer cancel()

	spaces, err := s.reg.resolveSpaces(sctx, sess, owner)
	if err != nil {
		switch {
		case errors.Is(err, webdav.ErrUnauthorized):
			s.reg.markExpired(owner)
			s.log.Info("scan postponed: expired token, it will resume on the next activity", "owner", owner)
		case s.interrupted(ctx, owner, err):
		default:
			s.log.Error("scan: spaces not resolvable", "owner", owner, "err", err)
		}
		return
	}

	scanner := index.NewScanner(sess.dav, webdav.DefaultOptions(), s.st, s.log)
	scanner.OnIndexChange = s.publishIndexChange
	// Every space visible to the owner (personal, project spaces and shares,
	// see issue #145) is walked in turn. The soft-delete of each space is
	// scoped to its own prefix, so the spaces do not touch each other's rows.
	// Each space has its OWN timeout (s.tmo): a big personal library cannot eat
	// the budget of the spaces that come after it (measured on
	// drive.domatix.cloud: 11k photos plus their folders took the whole 2h
	// cycle and the second space was never scanned).
	// The root is resolved once per pass, not once per process: the owner may
	// have changed it from the app since the last scan (issue #37), and a scan
	// that keeps using the old value would silently contradict what the
	// settings screen reports. A read failure is not a reason to walk the
	// wrong tree, so the pass is abandoned and retried on the next activity.
	roots, ignored, err := s.st.ScanRootsFor(ctx, owner, s.defaultRoot)
	if err != nil {
		if !s.interrupted(ctx, owner, err) {
			s.log.Error("scan: scan roots not readable", "owner", owner, "err", err)
		}
		return
	}

	deadline := s.tmo
	complete := true
	for _, d := range spaces {
		space := index.Space{ID: d.ID, Name: d.Name, Type: d.DriveType, WebDAVURL: d.WebDAVURL}
		ssctx, cancel := context.WithTimeout(ctx, deadline)
		started := time.Now()
		err := scanner.ScanTree(ssctx, owner, space, roots, ignored)
		cancel()
		if err != nil {
			if errors.Is(err, webdav.ErrUnauthorized) {
				s.reg.markExpired(owner)
				s.log.Info("scan postponed: expired token, it will resume on the next activity", "owner", owner)
				return // does NOT count as lastScan: it is retried on fresh activity
			}
			if s.interrupted(ctx, owner, err) {
				return // does NOT count as lastScan either
			}
			s.log.Error("scan", "owner", owner, "space", d.Name, "err", err, "duration", time.Since(started).Round(time.Second))
			complete = false
			continue
		}
		s.log.Info("space scanned", "owner", owner, "space", d.Name, "duration", time.Since(started).Round(time.Second))
		// Leftovers of a previous root. The scan of a space only soft-deletes
		// inside the prefix it walked, so everything indexed under an earlier
		// root stays alive forever: never walked, never marked as gone, still
		// listed in the gallery. Now that the owner can change the root from
		// the app (issue #37) that would be a rubbish factory - on
		// drive.domatix.cloud the equivalent was 11.472 rows and 186 MB of
		// thumbnails, cleared with hand-written SQL against production.
		//
		// Only after a space finished without error, and scoped to that space,
		// so a partial pass cannot retire rows it simply did not reach.
		rootPrefixes := make([]string, 0, len(roots))
		for _, root := range roots {
			rootPrefixes = append(rootPrefixes, index.ScanPrefix(space.WebDAVURL, root))
		}
		if n, err := s.st.SoftDeleteOutsideRoots(ctx, owner,
			index.ScanPrefix(space.WebDAVURL, ""), rootPrefixes); err != nil {
			if s.interrupted(ctx, owner, err) {
				return
			}
			s.log.Error("scan: leftovers of a previous root not retired", "owner", owner, "space", d.Name, "err", err)
		} else if n > 0 {
			// WARN, not INFO (#157). This is the only trace of a library going
			// dark, and it is caused by a setting rather than by anything the
			// user did to their files. On drive.domatix.cloud it retired
			// 11.472 of 11.486 rows and the line scrolled past unread among
			// the per-space INFO lines; the symptom then looked like a broken
			// client and cost three days. `journalctl -p warning` has to find
			// it.
			s.log.Warn("scan: rows outside the scan root retired",
				"owner", owner, "space", d.Name, "roots", roots,
				"removed", n, "remaining", s.liveCount(ctx, owner),
				"hint", "they come back if the scan root is widened again")
			s.publishIndexChange(owner)
		}
	}
	if ctx.Err() != nil {
		s.interrupted(ctx, owner, ctx.Err())
		return
	}
	// A space the owner lost access to is never walked, so its rows would stay
	// alive forever (issue #70). It is pruned only when every selected space
	// finished: with a partial pass (a timeout, an error) a row that is not in
	// the index yet must not be taken for a lost space.
	if complete {
		visible := map[string]bool{}
		for _, d := range s.reg.VisibleDrives(owner) {
			visible[d.ID] = true
		}
		if n, err := s.st.SoftDeleteLostSpaces(ctx, owner, visible); err != nil {
			s.log.Error("scan: lost spaces not pruned", "owner", owner, "err", err)
		} else if n > 0 {
			s.log.Info("scan: rows of spaces that are no longer visible pruned", "owner", owner, "removed", n)
			s.publishIndexChange(owner)
		}
	}

	// The scan (or its non-auth attempt) counts for the ScanEvery rhythm.
	s.mu.Lock()
	s.lastScan[owner] = time.Now()
	s.mu.Unlock()

	// The in-memory time above decides when the next scan is due and dies with
	// the process. This one is the copy the owner gets to see, so it is only
	// written by a pass that walked every space without failing: a timestamp
	// shown next to "no new photos" has to mean the index was really fresh at
	// that moment, and a partial pass does not prove that. A scan that never
	// completed leaves it NULL, which is a different and equally honest
	// answer.
	if complete {
		if err := s.st.MarkScanned(ctx, owner, time.Now()); err != nil && !s.interrupted(ctx, owner, err) {
			s.log.Error("scan: completion not recorded", "owner", owner, "err", err)
		}
	}

	// The EXIF backlog gets its own budget: the scan above may have used the
	// whole cycle timeout, and the dates of what was just indexed are what the
	// timeline shows.
	exifCtx, exifCancel := context.WithTimeout(ctx, s.tmo)
	defer exifCancel()
	if err := s.exifW.Run(exifCtx, owner, sess.dav); err != nil && errors.Is(err, webdav.ErrUnauthorized) {
		s.reg.markExpired(owner)
		s.log.Info("exif postponed: expired token, it will resume on the next activity", "owner", owner)
		return
	}
	// The EXIF fixes dates and GPS of what was just scanned: a second
	// notification so that the open tab does not keep the mtime date.
	s.publishIndexChange(owner)
}
