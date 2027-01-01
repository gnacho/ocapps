package store

import (
	"context"
	"testing"
	"time"
)

// TestOnThisDaySkipsLastWeekAroundNewYear: on 1 January the ±3 day window reaches
// 29-31 December of the previous year. A photo from four days ago is not a memory,
// one from the same days a year earlier is (#212).
func TestOnThisDaySkipsLastWeekAroundNewYear(t *testing.T) {
	st, ctx := openStore(t), context.Background()
	owner := "user-a"
	loc := time.FixedZone("CET", 3600)
	add := func(name string, taken time.Time) {
		t.Helper()
		if _, _, err := st.UpsertByETag(ctx, owner, "/dav/spaces/x/Fotos/"+name, "e-"+name, name, "image", taken, 100); err != nil {
			t.Fatal(err)
		}
	}
	add("recent.jpg", time.Date(2026, 12, 30, 12, 0, 0, 0, loc))
	add("last-year.jpg", time.Date(2025, 12, 30, 12, 0, 0, 0, loc))
	add("anniversary.jpg", time.Date(2024, 1, 1, 12, 0, 0, 0, loc))
	add("after-window-last-year.jpg", time.Date(2026, 1, 3, 12, 0, 0, 0, loc))

	now := time.Date(2027, 1, 1, 10, 0, 0, 0, loc)
	list, err := st.OnThisDay(ctx, owner, now, 3)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, a := range list {
		got[a.Filename] = true
	}
	if got["recent.jpg"] {
		t.Error("a photo from 30 Dec 2026 came back as a memory on 1 Jan 2027")
	}
	for _, want := range []string{"last-year.jpg", "anniversary.jpg", "after-window-last-year.jpg"} {
		if !got[want] {
			t.Errorf("%s missing from on this day", want)
		}
	}

	// On 31 December nothing changes: photos from last week share the year.
	dec := time.Date(2026, 12, 31, 10, 0, 0, 0, loc)
	list, err = st.OnThisDay(ctx, owner, dec, 3)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range list {
		if a.Filename == "recent.jpg" {
			t.Error("a photo from the same year came back as a memory")
		}
	}
}
