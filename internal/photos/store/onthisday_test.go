package store

import (
	"context"
	"testing"
	"time"
)

// SQLite can only break a timestamp down in UTC, so "on this day" used to
// compare a UTC calendar day against the caller's local one: in the first hours
// of the day east of UTC (and the last ones west of it) the two disagree and the
// feature answered with the wrong day, or with nothing at all.
//
// Fixed zones are used instead of named ones so the test does not depend on the
// tzdata of the machine, and every instant is explicit so it does not depend on
// the clock either.
func TestOnThisDayUsesTheCallersTimezone(t *testing.T) {
	ahead := time.FixedZone("UTC+13", 13*3600)   // Pacific/Auckland in summer
	behind := time.FixedZone("UTC-11", -11*3600) // Pacific/Niue

	// East of UTC the two dates disagree just after local midnight, west of it
	// just before it, so each zone is probed at its own awkward hour.
	cases := []struct {
		name string
		loc  *time.Location
		hour int
	}{
		{"ahead of UTC", ahead, 0},
		{"behind UTC", behind, 23},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, err := Open(t.TempDir() + "/test.db")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = st.Close() }()
			ctx := context.Background()
			owner := "user-a"

			// Local midnight-ish, when the UTC date is still (or already) another day.
			now := time.Date(2026, 6, 15, tc.hour, 30, 0, 0, tc.loc)
			if now.UTC().Day() == now.Day() {
				t.Fatalf("the fixture must straddle midnight in UTC: local=%s utc=%s", now, now.UTC())
			}

			// Same local day two years ago, same awkward hour.
			wanted := time.Date(2024, 6, 15, tc.hour, 10, 0, 0, tc.loc)
			// The local day before, which must not match with a range of 0.
			other := time.Date(2024, 6, 13, 12, 0, 0, 0, tc.loc)

			for i, d := range []time.Time{wanted, other} {
				_, _, err := st.UpsertByETag(ctx, owner,
					"/dav/spaces/x/IMG_"+string(rune('A'+i))+".jpg",
					"e"+string(rune('0'+i)), "IMG.jpg", "image", d, 1000)
				if err != nil {
					t.Fatalf("upsert %d: %v", i, err)
				}
			}

			got, err := st.OnThisDay(ctx, owner, now, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 {
				t.Fatalf("same local day, previous year: got %d assets, want 1", len(got))
			}
			if day := time.Unix(got[0].TakenAt, 0).In(tc.loc).Day(); day != 15 {
				t.Fatalf("returned a photo of local day %d, want 15", day)
			}

			// A wider range picks up the neighbour as well.
			wide, err := st.OnThisDay(ctx, owner, now, 3)
			if err != nil {
				t.Fatal(err)
			}
			if len(wide) != 2 {
				t.Fatalf("+-3 days: got %d assets, want 2", len(wide))
			}
		})
	}
}

// A photo of the current local year is not a memory, even when its UTC
// timestamp falls in the previous one (or the other way round).
func TestOnThisDayExcludesTheCurrentLocalYear(t *testing.T) {
	loc := time.FixedZone("UTC+13", 13*3600)
	st, err := Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	owner := "user-a"

	// 2026-01-01 00:10 local is 2025-12-31 11:10 UTC: a UTC year behind.
	today := time.Date(2026, 1, 1, 0, 10, 0, 0, loc)
	if today.UTC().Year() == today.Year() {
		t.Fatalf("the fixture must straddle new year in UTC: local=%s utc=%s", today, today.UTC())
	}
	if _, _, err := st.UpsertByETag(ctx, owner, "/dav/spaces/x/IMG_A.jpg", "e0", "IMG.jpg", "image", today, 1000); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 1, 1, 9, 0, 0, 0, loc)
	got, err := st.OnThisDay(ctx, owner, now, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("a photo from today was offered as a memory: got %d assets, want 0", len(got))
	}
}

// OnThisMonth had the same bug at the month boundary.
func TestOnThisMonthUsesTheCallersTimezone(t *testing.T) {
	loc := time.FixedZone("UTC+13", 13*3600)
	st, err := Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	owner := "user-a"

	// 2024-07-01 00:10 local is 2024-06-30 11:10 UTC: July locally, June in UTC.
	first := time.Date(2024, 7, 1, 0, 10, 0, 0, loc)
	if first.UTC().Month() == first.Month() {
		t.Fatalf("the fixture must straddle the month in UTC: local=%s utc=%s", first, first.UTC())
	}
	// And one that is June locally but July in UTC, which must stay out.
	june := time.Date(2024, 6, 30, 23, 0, 0, 0, loc)

	for i, d := range []time.Time{first, june} {
		if _, _, err := st.UpsertByETag(ctx, owner,
			"/dav/spaces/x/IMG_"+string(rune('A'+i))+".jpg",
			"e"+string(rune('0'+i)), "IMG.jpg", "image", d, 1000); err != nil {
			t.Fatalf("upsert %d: %v", i, err)
		}
	}

	now := time.Date(2026, 7, 20, 12, 0, 0, 0, loc)
	got, err := st.OnThisMonth(ctx, owner, now, 60)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("same local month, previous year: got %d assets, want 1", len(got))
	}
	if m := time.Unix(got[0].TakenAt, 0).In(loc).Month(); m != time.July {
		t.Fatalf("returned a photo of local month %s, want July", m)
	}

	// The limit still caps the result after filtering.
	capped, err := st.OnThisMonth(ctx, owner, now, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(capped) != 0 {
		t.Fatalf("limit 0: got %d assets, want 0", len(capped))
	}
}
