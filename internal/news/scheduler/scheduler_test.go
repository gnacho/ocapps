package scheduler

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/common/cred"
	"github.com/gnacho/ocapps/internal/common/netguard"
	"github.com/gnacho/ocapps/internal/news/auth"
	"github.com/gnacho/ocapps/internal/news/favicon"
	"github.com/gnacho/ocapps/internal/news/feed"
	"github.com/gnacho/ocapps/internal/news/refresher"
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

const rssBody = `<?xml version="1.0"?><rss version="2.0"><channel>
<title>Feed Test</title><link>https://x.example</link><description>d</description>ITEMSPLACEHOLDER
</channel></rss>`

func itemXML(guid string) string {
	return `<item><title>` + guid + `</title><link>https://x.example/` + guid +
		`</link><guid isPermaLink="false">` + guid + `</guid><description>body ` + guid + `</description></item>`
}

// feedServer serves an RSS whose items grow when the add button is pressed.
func feedServer(t *testing.T) (*httptest.Server, *int32, *int32) {
	t.Helper()
	var hits, extra int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		items := itemXML("base-1") + itemXML("base-2")
		for i := int32(0); i < atomic.LoadInt32(&extra); i++ {
			items += itemXML("extra-" + string(rune('a'+i)))
		}
		_, _ = w.Write([]byte(strings.Replace(rssBody, "ITEMSPLACEHOLDER", items, 1)))
	}))
	t.Cleanup(ts.Close)
	return ts, &hits, &extra
}

// TestSchedulerPicksUpNewItems: feed subscribed with 2 items, the scheduler
// (100ms tick) discovers a 3rd one added to the feed without restarting the backend.
func TestSchedulerPicksUpNewItems(t *testing.T) {
	ts, hits, extra := feedServer(t)
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	hash, _ := auth.HashPassword("x")
	uid, _ := st.CreateUser("u", hash, "u", "user")

	// subscription with an initial fetch through the store API (2 items)
	f, items, _, err := feed.NewHTTPFetcherAllowLocal(5*time.Second).Fetch(context.Background(), ts.URL, "", "", feed.Validators{})
	if err != nil {
		t.Fatal(err)
	}
	created, err := st.CreateFeed(uid, ts.URL, nil, f.Title, f.Link, "", items)
	if err != nil {
		t.Fatal(err)
	}
	// CreateFeed schedules at +600s (already fetched on subscription): force
	// expiry so that the scheduler cycle picks it up NOW.
	_ = st.SetNextUpdate(created.ID, time.Now().Unix()-1)

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	creds := testCipher(t)
	refresh := refresher.New(st, feed.NewHTTPFetcherAllowLocal(5*time.Second), creds, log, 200*time.Millisecond, time.Hour, nil)
	fc, _ := favicon.NewCache(filepath.Join(dir, "fav"), log)
	s := New(st, refresh, fc, log, 100*time.Millisecond, 2, 0, nil, "")

	ctx, cancel := context.WithCancel(context.Background())
	var done = make(chan struct{})
	go func() { _ = s.Run(ctx); close(done) }()
	defer func() {
		cancel()
		<-done
	}()

	// the scheduler refreshes in the first cycle, we wait for >=2 hits
	waitFor(t, 5*time.Second, func() bool { return atomic.LoadInt32(hits) >= 2 })

	// a new item shows up in the source feed
	atomic.AddInt32(extra, 1)

	waitFor(t, 8*time.Second, func() bool {
		newest, _ := st.NewestItemID(uid)
		return newest >= 3
	})
	n, _ := st.CountItems(store.ItemFilter{UserID: uid, Type: 3, BatchSize: -1})
	if n != 3 {
		t.Fatalf("items after discovery: %d (expected 3)", n)
	}
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition not reached in " + timeout.String())
}

// TestSchedulerFetchesFaviconWithoutNewItems: an imported or quiet feed (its
// refreshes insert nothing) still gets its favicon cached, so the icon does
// not stay 404 until the feed publishes something (#184).
func TestSchedulerFetchesFaviconWithoutNewItems(t *testing.T) {
	var favHits int32
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/favicon.ico" {
			atomic.AddInt32(&favHits, 1)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("\x89PNG\r\n\x1a\nfake"))
			return
		}
		body := strings.Replace(rssBody, "https://x.example", ts.URL, -1)
		body = strings.Replace(body, "ITEMSPLACEHOLDER", itemXML("base-1")+itemXML("base-2"), 1)
		body = strings.Replace(body, "https://x.example/", ts.URL+"/", -1)
		_, _ = w.Write([]byte(body))
	}))
	defer ts.Close()

	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	hash, _ := auth.HashPassword("x")
	uid, _ := st.CreateUser("u", hash, "u", "user")

	// The feed already has its items in the database (import / initial fetch).
	f, items, _, err := feed.NewHTTPFetcherAllowLocal(5*time.Second).Fetch(context.Background(), ts.URL, "", "", feed.Validators{})
	if err != nil {
		t.Fatal(err)
	}
	created, err := st.CreateFeed(uid, ts.URL, nil, f.Title, f.Link, "", items)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.SetNextUpdate(created.ID, time.Now().Unix()-1)

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	creds := testCipher(t)
	refresh := refresher.New(st, feed.NewHTTPFetcherAllowLocal(5*time.Second), creds, log, 200*time.Millisecond, time.Hour, nil)
	fc, _ := favicon.NewCache(filepath.Join(dir, "fav"), log, netguard.ClientAllowLocal(5*time.Second))
	s := New(st, refresh, fc, log, 100*time.Millisecond, 2, 0, nil, "")

	ctx, cancel := context.WithCancel(context.Background())
	var done = make(chan struct{})
	go func() { _ = s.Run(ctx); close(done) }()
	defer func() {
		cancel()
		<-done
	}()

	waitFor(t, 5*time.Second, func() bool { return fc.Has(favicon.Hash(ts.URL)) })
	if atomic.LoadInt32(&favHits) == 0 {
		t.Fatal("favicon endpoint was never requested")
	}
}
