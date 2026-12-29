package api

import (
	"fmt"
	"strings"
	"testing"
)

type sharesResp struct {
	Shares []struct {
		Token     string `json:"token"`
		ItemID    int64  `json:"itemId"`
		URL       string `json:"url"`
		Title     string `json:"title"`
		FeedTitle string `json:"feedTitle"`
		CreatedAt int64  `json:"createdAt"`
	} `json:"shares"`
}

// TestSharesInventory covers GET /shares (#185, ported from ocnews#141): sharing
// created a public URL with no way to enumerate which ones existed afterwards.
// The 0.2.8 reader extension calls this route on opening any article.
func TestSharesInventory(t *testing.T) {
	e := newTestEnv(t, &fakeFetcher{})

	// Empty list must be [] and not null: the reader iterates it without checks.
	code, body := e.do(t, "GET", "/shares", e.user, e.pass, nil)
	if code != 200 {
		t.Fatalf("list without shares: %d %s", code, body)
	}
	if !strings.Contains(string(body), `"shares":[]`) {
		t.Errorf("empty list should serialize as [], got: %s", body)
	}

	_, body = e.do(t, "POST", "/feeds", e.user, e.pass, map[string]string{"url": "https://sh.example/f"})
	var feedResp struct {
		Feeds []struct {
			ID    int64
			Title string
		}
	}
	decode(t, body, &feedResp)
	if len(feedResp.Feeds) != 1 {
		t.Fatalf("feed not created: %s", body)
	}
	feedTitle := feedResp.Feeds[0].Title

	_, body = e.do(t, "GET", "/items?type=0&id="+fmt.Sprint(feedResp.Feeds[0].ID), e.user, e.pass, nil)
	var items struct {
		Items []struct {
			ID    int64
			Title string
		}
	}
	decode(t, body, &items)
	if len(items.Items) < 2 {
		t.Fatalf("need 2 items to test the order, have %d: %s", len(items.Items), body)
	}
	// Sorted by id ascending so the order assertion is deterministic regardless
	// of the created_at tie: two shares in the same second order by item_id
	// DESC and otherwise by created_at DESC. Both paths give the same result.
	lo, hi := items.Items[0], items.Items[1]
	if lo.ID > hi.ID {
		lo, hi = hi, lo
	}

	for _, it := range []int64{lo.ID, hi.ID} {
		if code, b := e.do(t, "POST", fmt.Sprintf("/items/%d/share", it), e.user, e.pass, nil); code != 200 {
			t.Fatalf("share %d: %d %s", it, code, b)
		}
	}

	code, body = e.do(t, "GET", "/shares", e.user, e.pass, nil)
	if code != 200 {
		t.Fatalf("list: %d %s", code, body)
	}
	var got sharesResp
	decode(t, body, &got)
	if len(got.Shares) != 2 {
		t.Fatalf("expected 2 shares, have %d: %s", len(got.Shares), body)
	}
	if got.Shares[0].ItemID != hi.ID {
		t.Errorf("order: expected item %d first, have %d", hi.ID, got.Shares[0].ItemID)
	}

	// Each row must answer "what have I published?" on its own: a bare token
	// does not.
	for _, sh := range got.Shares {
		if sh.Token == "" {
			t.Errorf("item %d without token", sh.ItemID)
		}
		if want := Base + "/share/" + sh.Token; sh.URL != want {
			t.Errorf("URL of %d: expected %q, have %q", sh.ItemID, want, sh.URL)
		}
		if sh.Title == "" {
			t.Errorf("item %d without article title", sh.ItemID)
		}
		if sh.FeedTitle != feedTitle {
			t.Errorf("item %d: feed title %q, expected %q", sh.ItemID, sh.FeedTitle, feedTitle)
		}
		if sh.CreatedAt <= 0 {
			t.Errorf("item %d without creation date", sh.ItemID)
		}
	}

	// Isolation: these are public URLs, so seeing someone else's inventory
	// would leak what another user has published.
	code, body = e.do(t, "GET", "/shares", "other", "other1234", nil)
	if code != 200 {
		t.Fatalf("list as other user: %d %s", code, body)
	}
	var otro sharesResp
	decode(t, body, &otro)
	if len(otro.Shares) != 0 {
		t.Errorf("other user should see no shares, sees %d: %s", len(otro.Shares), body)
	}

	// Revoking is reflected in the inventory.
	if code, b := e.do(t, "DELETE", fmt.Sprintf("/items/%d/share", hi.ID), e.user, e.pass, nil); code != 204 {
		t.Fatalf("revoke: %d %s", code, b)
	}
	_, body = e.do(t, "GET", "/shares", e.user, e.pass, nil)
	var tras sharesResp
	decode(t, body, &tras)
	if len(tras.Shares) != 1 || tras.Shares[0].ItemID != lo.ID {
		t.Fatalf("after revoke expected only item %d: %s", lo.ID, body)
	}
}
