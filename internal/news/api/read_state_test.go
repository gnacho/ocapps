package api

import (
	"fmt"
	"testing"

	"github.com/gnacho/ocapps/internal/news/store"
)

// seedAndRead subscribes a feed, marks the `read` newest items as read and
// returns the ids it left read and unread.
func seedAndRead(t *testing.T, e *testEnv, read int) (readIDs, unreadIDs []int64) {
	t.Helper()
	code, body := e.do(t, "POST", "/feeds", e.user, e.pass,
		map[string]string{"url": "https://feed.example/rss"})
	if code != 200 {
		t.Fatalf("create feed: %d %s", code, body)
	}

	_, body = e.do(t, "GET", "/items?type=3&getRead=true&batchSize=-1", e.user, e.pass, nil)
	var all struct{ Items []store.Item }
	decode(t, body, &all)
	if len(all.Items) <= read {
		t.Fatalf("the fake feed gave %d items, not enough to read %d", len(all.Items), read)
	}

	for i, it := range all.Items {
		if i < read {
			if code, body := e.do(t, "POST", fmt.Sprintf("/items/%d/read", it.ID), e.user, e.pass, nil); code != 204 {
				t.Fatalf("mark read: %d %s", code, body)
			}
			readIDs = append(readIDs, it.ID)
			continue
		}
		unreadIDs = append(unreadIDs, it.ID)
	}
	return readIDs, unreadIDs
}

// itemIDs lists the ids returned by a listing, in order.
func itemIDs(t *testing.T, body []byte) []int64 {
	t.Helper()
	var r struct{ Items []store.Item }
	decode(t, body, &r)
	ids := make([]int64, 0, len(r.Items))
	for _, it := range r.Items {
		ids = append(ids, it.ID)
	}
	return ids
}

// #161: `getRead` is a boolean - unread only, or both - so there was no way to
// ask for the read articles. On a live account whose feeds publish all day the
// unread items fill the whole first page, which makes "both" indistinguishable
// from "unread only" and leaves the archive unreachable.
func TestReadStateSelectsEachOfTheThreeStates(t *testing.T) {
	e := newTestEnv(t, &fakeFetcher{})
	readIDs, unreadIDs := seedAndRead(t, e, 3)

	t.Run("read returns the read ones and nothing else", func(t *testing.T) {
		code, body := e.do(t, "GET", "/items?type=3&readState=read&batchSize=-1", e.user, e.pass, nil)
		if code != 200 {
			t.Fatalf("HTTP %d: %s", code, body)
		}
		got := itemIDs(t, body)
		if len(got) != len(readIDs) {
			t.Fatalf("%d items, want the %d read ones: %v", len(got), len(readIDs), got)
		}
		for _, id := range got {
			if !contains(readIDs, id) {
				t.Errorf("item %d is unread and came back in the read listing", id)
			}
		}
	})

	t.Run("unread returns the unread ones and nothing else", func(t *testing.T) {
		_, body := e.do(t, "GET", "/items?type=3&readState=unread&batchSize=-1", e.user, e.pass, nil)
		got := itemIDs(t, body)
		if len(got) != len(unreadIDs) {
			t.Fatalf("%d items, want the %d unread ones", len(got), len(unreadIDs))
		}
		for _, id := range got {
			if contains(readIDs, id) {
				t.Errorf("item %d is read and came back in the unread listing", id)
			}
		}
	})

	t.Run("all returns both, which is what getRead=true always did", func(t *testing.T) {
		_, body := e.do(t, "GET", "/items?type=3&readState=all&batchSize=-1", e.user, e.pass, nil)
		if got, want := len(itemIDs(t, body)), len(readIDs)+len(unreadIDs); got != want {
			t.Errorf("%d items, want %d", got, want)
		}
	})

	// The whole point: the three are not interchangeable. Before this change
	// two of them returned the same rows whenever the newest page had no read
	// items in it.
	t.Run("the three listings are genuinely different", func(t *testing.T) {
		_, readBody := e.do(t, "GET", "/items?type=3&readState=read&batchSize=-1", e.user, e.pass, nil)
		_, unreadBody := e.do(t, "GET", "/items?type=3&readState=unread&batchSize=-1", e.user, e.pass, nil)
		r, u := len(itemIDs(t, readBody)), len(itemIDs(t, unreadBody))
		if r == 0 || u == 0 {
			t.Fatalf("read=%d unread=%d: one of them is empty, the case proves nothing", r, u)
		}
		if r == u {
			t.Errorf("read and unread return the same number of items (%d)", r)
		}
	})
}

// Clients written against the News spec do not know `readState` and must be
// unaffected by it existing.
func TestGetReadKeepsWorkingWhenReadStateIsAbsent(t *testing.T) {
	e := newTestEnv(t, &fakeFetcher{})
	readIDs, unreadIDs := seedAndRead(t, e, 2)

	_, body := e.do(t, "GET", "/items?type=3&getRead=false&batchSize=-1", e.user, e.pass, nil)
	if got, want := len(itemIDs(t, body)), len(unreadIDs); got != want {
		t.Errorf("getRead=false returned %d items, want the %d unread ones", got, want)
	}

	_, body = e.do(t, "GET", "/items?type=3&getRead=true&batchSize=-1", e.user, e.pass, nil)
	if got, want := len(itemIDs(t, body)), len(readIDs)+len(unreadIDs); got != want {
		t.Errorf("getRead=true returned %d items, want all %d", got, want)
	}

	// readState wins when both are sent: it is the more specific of the two,
	// and a client that sends readState=read meant it.
	_, body = e.do(t, "GET", "/items?type=3&getRead=false&readState=read&batchSize=-1", e.user, e.pass, nil)
	if got, want := len(itemIDs(t, body)), len(readIDs); got != want {
		t.Errorf("getRead=false&readState=read returned %d items, want the %d read ones", got, want)
	}
}

// A misspelt value is rejected instead of quietly becoming a default: a filter
// that silently returns a superset is how you end up believing it works.
func TestInvalidReadStateIsRejectedAndSaysSo(t *testing.T) {
	e := newTestEnv(t, &fakeFetcher{})
	seedAndRead(t, e, 1)

	for _, path := range []string{
		"/items?type=3&readState=READ",
		"/items?type=3&readState=unreadd",
		"/items?type=3&readState=true",
		"/items/search?query=feed&readState=nope",
	} {
		code, body := e.do(t, "GET", path, e.user, e.pass, nil)
		if code != 422 {
			t.Errorf("%s: HTTP %d, want 422", path, code)
			continue
		}
		if got := errorCode(t, body); got != "invalid_read_state" {
			t.Errorf("%s: code %q, want invalid_read_state", path, got)
		}
	}

	// And the code it used to answer for everything still belongs to the type.
	code, body := e.do(t, "GET", "/items?type=9", e.user, e.pass, nil)
	if code != 422 {
		t.Fatalf("bad type: HTTP %d, want 422", code)
	}
	if got := errorCode(t, body); got != "invalid_type" {
		t.Errorf("bad type now answers %q instead of invalid_type", got)
	}
}

// /items/updated reports state changes, so it includes read items by
// definition and readState has no business narrowing it.
func TestUpdatedIgnoresReadState(t *testing.T) {
	e := newTestEnv(t, &fakeFetcher{})
	readIDs, unreadIDs := seedAndRead(t, e, 2)

	_, body := e.do(t, "GET", "/items/updated?type=3&lastModified=1&readState=unread", e.user, e.pass, nil)
	if got, want := len(itemIDs(t, body)), len(readIDs)+len(unreadIDs); got != want {
		t.Errorf("updated returned %d items, want all %d: narrowing it would hide the"+
			" read marks, which is the one thing it exists to report", got, want)
	}
}

func contains(ids []int64, id int64) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}

// #163: the extension sends max(ids) as the cursor when the order is oldest
// first and min(ids) when it is newest first, then appends what comes back
// without deduplicating. With the cursor comparing the same way round for
// both, "load more" re-appended the rows already on screen.
func TestPagingThroughHTTPVisitsEachItemOnce(t *testing.T) {
	e := newTestEnv(t, &fakeFetcher{})
	if code, body := e.do(t, "POST", "/feeds", e.user, e.pass,
		map[string]string{"url": "https://feed.example/rss"}); code != 200 {
		t.Fatalf("create feed: %d %s", code, body)
	}

	for _, oldestFirst := range []string{"false", "true"} {
		t.Run("oldestFirst="+oldestFirst, func(t *testing.T) {
			seen := map[int64]int{}
			var cursor int64
			for page := 0; page < 20; page++ {
				path := fmt.Sprintf("/items?type=3&readState=all&batchSize=3&oldestFirst=%s", oldestFirst)
				if cursor > 0 {
					path += fmt.Sprintf("&offset=%d", cursor)
				}
				code, body := e.do(t, "GET", path, e.user, e.pass, nil)
				if code != 200 {
					t.Fatalf("HTTP %d: %s", code, body)
				}
				ids := itemIDs(t, body)
				if len(ids) == 0 {
					break
				}
				for _, id := range ids {
					seen[id]++
					if seen[id] > 1 {
						t.Fatalf("item %d came back twice: page %d repeats what the client already has", id, page+1)
					}
				}
				cursor = ids[len(ids)-1]
			}
			_, body := e.do(t, "GET", "/items?type=3&readState=all&batchSize=-1", e.user, e.pass, nil)
			if want := len(itemIDs(t, body)); len(seen) != want {
				t.Errorf("the walk saw %d items, the feed has %d", len(seen), want)
			}
		})
	}
}
