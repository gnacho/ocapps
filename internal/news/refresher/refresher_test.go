package refresher

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/common/cred"
	"github.com/gnacho/ocapps/internal/news/auth"
	"github.com/gnacho/ocapps/internal/news/feed"
	"github.com/gnacho/ocapps/internal/news/store"
)

// testCipher: cipher with an ephemeral feedsecret in a temp dir (common/cred,
// it replaces the old cred.Load of ocnews).
func testCipher(t *testing.T) *cred.Cipher {
	t.Helper()
	key, err := cred.LoadOrCreateSecret(filepath.Join(t.TempDir(), "feedsecret"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := cred.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

type fakeFetcher struct {
	items  int
	fail   bool
	fetchN int
}

func (f *fakeFetcher) Fetch(_ context.Context, _, _, _ string, _ feed.Validators) (*store.Feed, []store.NewItem, feed.Validators, error) {
	f.fetchN++
	if f.fail {
		return nil, nil, feed.Validators{}, errFake
	}
	fd := &store.Feed{Title: "T", Link: "https://s.example"}
	items := make([]store.NewItem, 0, f.items)
	for i := 0; i < f.items; i++ {
		guid := strings.Repeat(string(rune('a'+i)), 3) + string(rune(f.fetchN+'0'))
		items = append(items, store.NewItem{GUID: guid, GUIDHash: guid, Title: "n" + guid})
	}
	return fd, items, feed.Validators{}, nil
}

func (f *fakeFetcher) Discover(_ context.Context, _ string) ([]feed.DiscoveredFeed, error) {
	return nil, nil
}

type errFetch struct{}

func (errFetch) Error() string { return "fake fetch error" }

var errFake error = errFetch{}

func newEnv(t *testing.T) (*store.Store, int64, *fakeFetcher, *Refresher) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	hash, err := auth.HashPassword("x")
	if err != nil {
		t.Fatal(err)
	}
	uid, err := st.CreateUser("u", hash, "u", "user")
	if err != nil {
		t.Fatal(err)
	}
	ff := &fakeFetcher{items: 3}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	creds := testCipher(t)
	r := New(st, ff, creds, log, time.Minute, 10*time.Minute, nil)
	// No jitter: the scheduled gap is then exactly what the backoff rules say.
	r.jitterFn = func(d time.Duration, _ float64) time.Duration { return d }
	return st, uid, ff, r
}

func gapUntil(nextUpdate int64) time.Duration {
	return time.Until(time.Unix(nextUpdate, 0))
}

// assertGap checks the scheduled gap. The upper bound is the exact value and
// the lower one allows for the time elapsed between scheduling and measuring,
// so the assertion never depends on how fast the machine is.
func assertGap(t *testing.T, nextUpdate int64, want time.Duration) {
	t.Helper()
	if g := gapUntil(nextUpdate); g > want || g < want-5*time.Second {
		t.Fatalf("gap = %v, want %v (up to 5s of measurement latency)", g, want)
	}
}

func TestRefreshNewItemsResetsStreak(t *testing.T) {
	st, uid, _, r := newEnv(t)
	f, err := st.CreateFeed(uid, "https://a.example/f", nil, "T", "https://a.example", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	res := r.Refresh(context.Background(), f)
	if res.Err != nil || res.Inserted == 0 {
		t.Fatalf("res: %+v", res)
	}
	got, err := st.GetFeed(uid, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.NoNewStreak != 0 {
		t.Errorf("streak must reset: %d", got.NoNewStreak)
	}
	// with novelty -> base interval (1m, jitter disabled in tests)
	assertGap(t, got.NextUpdateTime, time.Minute)
}

func TestRefreshNoNewItemsDoubles(t *testing.T) {
	st, uid, ff, r := newEnv(t)
	f, err := st.CreateFeed(uid, "https://b.example/f", nil, "T", "https://b.example", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Refresh(context.Background(), f) // brings items, schedules base
	ff.items = 0                       // next fetch without novelty

	got, _ := st.GetFeed(uid, f.ID)
	res := r.Refresh(context.Background(), got)
	if res.Inserted != 0 {
		t.Fatalf("expected 0 new: %+v", res)
	}
	after, _ := st.GetFeed(uid, f.ID)
	if after.NoNewStreak != 1 {
		t.Errorf("streak must be 1: %d", after.NoNewStreak)
	}
	// without novelty (streak 1) -> 2m
	assertGap(t, after.NextUpdateTime, 2*time.Minute)
}

func TestRefreshErrorBackoff(t *testing.T) {
	st, uid, ff, r := newEnv(t)
	f, err := st.CreateFeed(uid, "https://c.example/f", nil, "T", "https://c.example", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	ff.fail = true
	res := r.Refresh(context.Background(), f)
	if res.Err == nil {
		t.Fatal("expected an error")
	}
	got, _ := st.GetFeed(uid, f.ID)
	if got.UpdateErrorCount != 1 || got.LastUpdateError == nil {
		t.Fatalf("error not recorded: %+v", got)
	}
	// 1st error -> 2m (interval 1m << 1)
	assertGap(t, got.NextUpdateTime, 2*time.Minute)
}

func TestRefreshSanitizesBody(t *testing.T) {
	st, uid, _, _ := newEnv(t)
	dirty := &dirtyFetcher{}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	creds := testCipher(t)
	r2 := New(st, dirty, creds, log, time.Minute, time.Minute, nil)
	f, err := st.CreateFeed(uid, "https://d.example/f", nil, "T", "https://d.example", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	r2.Refresh(context.Background(), f)
	items, err := st.ListItems(store.ItemFilter{UserID: uid, Type: 3, BatchSize: -1})
	if err != nil || len(items) == 0 {
		t.Fatalf("items: %v %d", err, len(items))
	}
	body := items[0].Body
	if strings.Contains(body, "<script") || strings.Contains(body, "onerror") {
		t.Errorf("unsanitized body: %s", body)
	}
	if !strings.Contains(body, "hola") {
		t.Errorf("readable content lost: %s", body)
	}
}

type dirtyFetcher struct{}

func (d *dirtyFetcher) Fetch(_ context.Context, _, _, _ string, _ feed.Validators) (*store.Feed, []store.NewItem, feed.Validators, error) {
	fd := &store.Feed{Title: "T", Link: "https://s.example"}
	items := []store.NewItem{{
		GUID: "g1", GUIDHash: "g1", Title: "t",
		Body: `<p>hola</p><script>alert(1)</script><img src="https://x/i.png" onerror="evil()">`,
	}}
	return fd, items, feed.Validators{}, nil
}

func (d *dirtyFetcher) Discover(_ context.Context, _ string) ([]feed.DiscoveredFeed, error) {
	return nil, nil
}

// newHTTPEnv: store + user + refresher with a REAL fetcher (loopback allowed)
// so the conditional GET behaviour can be exercised against an httptest server.
func newHTTPEnv(t *testing.T) (*store.Store, int64, *Refresher) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	hash, err := auth.HashPassword("x")
	if err != nil {
		t.Fatal(err)
	}
	uid, err := st.CreateUser("u", hash, "u", "user")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	creds := testCipher(t)
	r := New(st, feed.NewHTTPFetcherAllowLocal(5*time.Second), creds, log, time.Minute, 10*time.Minute, nil)
	r.jitterFn = func(d time.Duration, _ float64) time.Duration { return d }
	return st, uid, r
}

// condGetRSS: minimal RSS with a single stable item.
const condGetRSS = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel>
<title>Cond Get</title><link>https://cond.example</link><description>d</description>
<item><guid isPermaLink="false">g1</guid><title>Item 1</title><link>https://cond.example/1</link><description>body</description></item>
</channel></rss>`

// TestRefreshNotModified: a 304 is a success without novelty. It must not be
// recorded as an error, must advance the no-new streak (so the adaptive backoff
// keeps working) and must keep the existing items.
func TestRefreshNotModified(t *testing.T) {
	var reqs int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if atomic.AddInt32(&reqs, 1) > 1 {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		w.Header().Set("ETag", `"v1"`)
		_, _ = io.WriteString(w, condGetRSS)
	}))
	defer srv.Close()

	st, uid, r := newHTTPEnv(t)
	f, err := st.CreateFeed(uid, srv.URL, nil, "T", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res := r.Refresh(context.Background(), f); res.Err != nil || res.Inserted == 0 {
		t.Fatalf("first refresh: %+v", res)
	}
	got, _ := st.GetFeed(uid, f.ID)
	res := r.Refresh(context.Background(), got)
	if res.Err != nil || res.Inserted != 0 {
		t.Fatalf("a 304 must be a success without novelty: %+v", res)
	}
	after, _ := st.GetFeed(uid, f.ID)
	if after.UpdateErrorCount != 0 || after.LastUpdateError != nil {
		t.Fatalf("a 304 must not be recorded as an error: %+v", after)
	}
	if after.NoNewStreak != 1 {
		t.Fatalf("a 304 must advance the no-new streak: got %d, want 1", after.NoNewStreak)
	}
	if n, _ := st.CountItems(store.ItemFilter{UserID: uid, Type: 3, GetRead: true}); n != 1 {
		t.Fatalf("a 304 must keep the existing items: got %d, want 1", n)
	}
}

// TestRefreshSendsConditionalHeaders: the second request carries the validators
// of the first response (If-None-Match + If-Modified-Since).
func TestRefreshSendsConditionalHeaders(t *testing.T) {
	const etag = `"abc123"`
	const lastMod = "Mon, 02 Jan 2006 15:04:05 GMT"
	var reqs int32
	var mu sync.Mutex
	var gotINM, gotIMS string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&reqs, 1) == 2 {
			mu.Lock()
			gotINM = r.Header.Get("If-None-Match")
			gotIMS = r.Header.Get("If-Modified-Since")
			mu.Unlock()
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		w.Header().Set("ETag", etag)
		w.Header().Set("Last-Modified", lastMod)
		_, _ = io.WriteString(w, condGetRSS)
	}))
	defer srv.Close()

	st, uid, r := newHTTPEnv(t)
	f, _ := st.CreateFeed(uid, srv.URL, nil, "T", "", "", nil)
	r.Refresh(context.Background(), f)
	got, _ := st.GetFeed(uid, f.ID)
	if got.HTTPETag != etag || got.HTTPLastModified != lastMod {
		t.Fatalf("validators not stored after the first fetch: %+v", got)
	}
	r.Refresh(context.Background(), got)
	mu.Lock()
	inm, ims := gotINM, gotIMS
	mu.Unlock()
	if inm != etag {
		t.Fatalf("If-None-Match = %q, want %q", inm, etag)
	}
	if ims != lastMod {
		t.Fatalf("If-Modified-Since = %q, want %q", ims, lastMod)
	}
}

// TestRefreshClearsStaleValidators: when a 200 stops carrying the validators,
// the stored ones are cleared (they are not sent again on the next request).
func TestRefreshClearsStaleValidators(t *testing.T) {
	var reqs int32
	var mu sync.Mutex
	var secondINM string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&reqs, 1)
		w.Header().Set("Content-Type", "application/rss+xml")
		if n == 1 {
			w.Header().Set("ETag", `"old"`)
			w.Header().Set("Last-Modified", "Mon, 02 Jan 2006 15:04:05 GMT")
		}
		if n == 2 {
			mu.Lock()
			secondINM = r.Header.Get("If-None-Match")
			mu.Unlock()
		}
		_, _ = io.WriteString(w, condGetRSS)
	}))
	defer srv.Close()

	st, uid, r := newHTTPEnv(t)
	f, _ := st.CreateFeed(uid, srv.URL, nil, "T", "", "", nil)
	r.Refresh(context.Background(), f)
	got, _ := st.GetFeed(uid, f.ID)
	if got.HTTPETag == "" || got.HTTPLastModified == "" {
		t.Fatalf("validators not stored on the first fetch: %+v", got)
	}
	r.Refresh(context.Background(), got) // second: the server stops sending validators
	after, _ := st.GetFeed(uid, f.ID)
	if after.HTTPETag != "" || after.HTTPLastModified != "" {
		t.Fatalf("validators must be cleared when the server stops sending them: %+v", after)
	}
	// the second request did carry the old validators (they were cleared only AFTER that response)
	mu.Lock()
	inm := secondINM
	mu.Unlock()
	if inm != `"old"` {
		t.Fatalf("second request If-None-Match = %q, want the previously stored one", inm)
	}
}
