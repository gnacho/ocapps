package store

import "testing"

// #161: the read predicate is shared by the listing, the count and the search,
// and the three have to agree. They used to be two copies of `if !f.GetRead`,
// which is exactly the shape that drifts the day one of them grows a case.
func TestOnlyReadAgreesAcrossListingCountAndSearch(t *testing.T) {
	st, uid := newTestStore(t)
	items := []NewItem{
		{GUID: "a", GUIDHash: "h1", Title: "alpha"},
		{GUID: "b", GUIDHash: "h2", Title: "alpha"},
		{GUID: "c", GUIDHash: "h3", Title: "alpha"},
		{GUID: "d", GUIDHash: "h4", Title: "alpha"},
	}
	if _, err := st.CreateFeed(uid, "https://r.example/f", nil, "t", "https://r.example", "", items); err != nil {
		t.Fatal(err)
	}
	all, err := st.ListItems(ItemFilter{UserID: uid, Type: 3, GetRead: true, BatchSize: -1})
	if err != nil || len(all) != 4 {
		t.Fatalf("setup: %v %d", err, len(all))
	}
	// Read the first two.
	if err := st.MarkItemsUnreadFlag(uid, []int64{all[0].ID, all[1].ID}, false); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		f    ItemFilter
		want int
	}{
		{"only read", ItemFilter{UserID: uid, Type: 3, OnlyRead: true, BatchSize: -1}, 2},
		{"only unread", ItemFilter{UserID: uid, Type: 3, BatchSize: -1}, 2},
		{"both", ItemFilter{UserID: uid, Type: 3, GetRead: true, BatchSize: -1}, 4},
		// OnlyRead is the more specific of the two and wins, which is what the
		// API relies on when a client sends readState=read with getRead=false.
		{"only read wins over getRead", ItemFilter{UserID: uid, Type: 3, GetRead: false, OnlyRead: true, BatchSize: -1}, 2},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			listed, err := st.ListItems(c.f)
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			if len(listed) != c.want {
				t.Errorf("ListItems returned %d, want %d", len(listed), c.want)
			}
			if c.f.OnlyRead {
				for _, it := range listed {
					if it.Unread {
						t.Errorf("item %d is unread and came back in a read-only listing", it.ID)
					}
				}
			}

			n, err := st.CountItems(c.f)
			if err != nil {
				t.Fatalf("count: %v", err)
			}
			if int(n) != len(listed) {
				t.Errorf("CountItems says %d, the listing has %d: the two predicates disagree", n, len(listed))
			}

			found, err := st.SearchItems(c.f, "alpha", -1)
			if err != nil {
				t.Fatalf("search: %v", err)
			}
			if len(found) != len(listed) {
				t.Errorf("SearchItems returned %d, the listing has %d: the search ignores the read state", len(found), len(listed))
			}
		})
	}
}
