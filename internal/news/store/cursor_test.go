package store

import "testing"

// seedItems creates a feed with n items and returns their ids, oldest first.
func seedItems(t *testing.T, st *Store, uid int64, n int) []int64 {
	t.Helper()
	items := make([]NewItem, 0, n)
	for i := 0; i < n; i++ {
		items = append(items, NewItem{GUID: string(rune('a' + i)), GUIDHash: string(rune('A' + i))})
	}
	if _, err := st.CreateFeed(uid, "https://r.example/f", nil, "t", "https://r.example", "", items); err != nil {
		t.Fatal(err)
	}
	all, err := st.ListItems(ItemFilter{UserID: uid, Type: 3, GetRead: true, BatchSize: -1, OldestFirst: true})
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, 0, len(all))
	for _, it := range all {
		ids = append(ids, it.ID)
	}
	if len(ids) != n {
		t.Fatalf("seeded %d items, got %d", n, len(ids))
	}
	return ids
}

// pageIDs lists the ids of one page.
func pageIDs(t *testing.T, st *Store, f ItemFilter) []int64 {
	t.Helper()
	got, err := st.ListItems(f)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	ids := make([]int64, 0, len(got))
	for _, it := range got {
		ids = append(ids, it.ID)
	}
	return ids
}

// #163: the cursor was `i.id <= ?` whichever way the ORDER BY pointed, so
// paging was broken in both directions and in two different ways.
func TestCursorWalksThePagesOnce(t *testing.T) {
	st, uid := newTestStore(t)
	ids := seedItems(t, st, uid, 6) // oldest..newest

	t.Run("newest first does not repeat the item the cursor names", func(t *testing.T) {
		base := ItemFilter{UserID: uid, Type: 3, GetRead: true, BatchSize: 2}
		p1 := pageIDs(t, st, base)
		if want := []int64{ids[5], ids[4]}; !equal(p1, want) {
			t.Fatalf("page1 = %v, want %v", p1, want)
		}
		next := base
		next.OffsetID = p1[len(p1)-1]
		p2 := pageIDs(t, st, next)
		if want := []int64{ids[3], ids[2]}; !equal(p2, want) {
			t.Errorf("page2 = %v, want %v: the cursor item is the one the caller already has", p2, want)
		}
	})

	t.Run("oldest first advances instead of returning page one", func(t *testing.T) {
		base := ItemFilter{UserID: uid, Type: 3, GetRead: true, BatchSize: 2, OldestFirst: true}
		p1 := pageIDs(t, st, base)
		if want := []int64{ids[0], ids[1]}; !equal(p1, want) {
			t.Fatalf("page1 = %v, want %v", p1, want)
		}
		next := base
		next.OffsetID = p1[len(p1)-1]
		p2 := pageIDs(t, st, next)
		if want := []int64{ids[2], ids[3]}; !equal(p2, want) {
			t.Errorf("page2 = %v, want %v", p2, want)
		}
	})

	// The property that matters more than any single page: walking to the end
	// visits every item exactly once, whichever way round.
	for _, oldestFirst := range []bool{false, true} {
		t.Run(label("a full walk covers every item once", oldestFirst), func(t *testing.T) {
			f := ItemFilter{UserID: uid, Type: 3, GetRead: true, BatchSize: 2, OldestFirst: oldestFirst}
			seen := map[int64]int{}
			var cursor int64
			for page := 0; page < 10; page++ {
				f.OffsetID = cursor
				got := pageIDs(t, st, f)
				if len(got) == 0 {
					break
				}
				for _, id := range got {
					seen[id]++
				}
				cursor = got[len(got)-1]
			}
			if len(seen) != len(ids) {
				t.Errorf("the walk saw %d distinct items, want %d", len(seen), len(ids))
			}
			for id, n := range seen {
				if n != 1 {
					t.Errorf("item %d came back %d times", id, n)
				}
			}
		})
	}
}

func label(s string, oldestFirst bool) string {
	if oldestFirst {
		return s + ", oldest first"
	}
	return s + ", newest first"
}

func equal(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
