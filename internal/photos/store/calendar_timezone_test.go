package store

// The calendar buckets photos by the year and month a person would say they
// were taken in, which is the one their clock showed, not the one UTC was on.

import (
	"context"
	"testing"
	"time"
)

func TestCalendarGroupsInTheGivenZone(t *testing.T) {
	madrid, err := time.LoadLocation("Europe/Madrid")
	if err != nil {
		t.Skipf("no tzdata for Europe/Madrid: %v", err)
	}

	st, err := Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	owner := "user-a"

	// 00:30 on 1 January in Madrid is 23:30 on 31 December in UTC: grouping in
	// UTC files this one under the previous December.
	newYear := time.Date(2025, 1, 1, 0, 30, 0, 0, madrid)
	// 00:30 on 1 August, inside daylight saving (+02:00), which is why a fixed
	// offset applied inside the query would not do: in August the shift is two
	// hours and in January only one.
	summer := time.Date(2025, 8, 1, 0, 30, 0, 0, madrid)
	// A midday photo that no zone can move out of its month, as a control.
	plain := time.Date(2025, 5, 15, 12, 0, 0, 0, madrid)

	for i, ts := range []time.Time{newYear, summer, plain} {
		name := string(rune('a'+i)) + ".jpg"
		if _, _, err := st.UpsertByETag(ctx, owner, "/dav/spaces/x/Fotos/"+name, "e"+name, name, "image", ts, 100); err != nil {
			t.Fatal(err)
		}
	}

	months := func(loc *time.Location) map[[2]int]int64 {
		t.Helper()
		years, err := st.Calendar(ctx, owner, loc)
		if err != nil {
			t.Fatal(err)
		}
		out := map[[2]int]int64{}
		for _, y := range years {
			var sum int64
			for _, m := range y.Months {
				out[[2]int{y.Year, m.Month}] = m.Count
				sum += m.Count
			}
			// The year total has to agree with its own months, or the scrubber
			// shows a year that does not add up.
			if sum != y.Count {
				t.Fatalf("year %d counts %d but its months add up to %d", y.Year, y.Count, sum)
			}
		}
		return out
	}

	got := months(madrid)
	for _, want := range [][2]int{{2025, 1}, {2025, 8}, {2025, 5}} {
		if got[want] != 1 {
			t.Errorf("in Madrid, %d-%02d has %d photos, want 1 (whole calendar: %v)", want[0], want[1], got[want], got)
		}
	}
	if got[[2]int{2024, 12}] != 0 {
		t.Errorf("in Madrid, December 2024 has %d photos: the new year one leaked into the previous year", got[[2]int{2024, 12}])
	}
	if got[[2]int{2025, 7}] != 0 {
		t.Errorf("in Madrid, July 2025 has %d photos: the summer one leaked out of August", got[[2]int{2025, 7}])
	}

	// Asked for UTC the answer moves, which is what proves the zone is read and
	// not ignored.
	utc := months(time.UTC)
	if utc[[2]int{2024, 12}] != 1 || utc[[2]int{2025, 7}] != 1 {
		t.Errorf("in UTC the two border photos should fall in 2024-12 and 2025-07, got %v", utc)
	}
}
