package store

import (
	"errors"
	"testing"
	"time"
)

func day(y int, m time.Month, d int) int64 {
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix()
}

func iptr(v int) *int { return &v }

func TestNextOccurrence(t *testing.T) {
	// A reference "today" in the middle of a month, so that both directions
	// (earlier and later in the month) are exercised.
	now := time.Date(2026, time.March, 15, 23, 59, 0, 0, time.UTC)

	cases := []struct {
		name  string
		freq  string
		every int
		year  *int
		month int
		day   int
		after time.Time
		want  *int64 // nil means "no further occurrence"
	}{
		{
			name: "one-off in the future",
			freq: "once", every: 1, year: iptr(2026), month: 12, day: 24, after: now,
			want: ptr(day(2026, time.December, 24)),
		},
		{
			name: "one-off already past",
			freq: "once", every: 1, year: iptr(2020), month: 1, day: 1, after: now,
			want: nil,
		},
		{
			name: "one-off today still fires today",
			freq: "once", every: 1, year: iptr(2026), month: 3, day: 15, after: now,
			want: ptr(day(2026, time.March, 15)),
		},
		{
			name: "yearly birthday later this year",
			freq: "yearly", every: 1, year: iptr(1980), month: 6, day: 10, after: now,
			want: ptr(day(2026, time.June, 10)),
		},
		{
			name: "yearly birthday already past this year rolls over",
			freq: "yearly", every: 1, year: iptr(1980), month: 1, day: 10, after: now,
			want: ptr(day(2027, time.January, 10)),
		},
		{
			name: "yearly birthday today",
			freq: "yearly", every: 1, year: iptr(1980), month: 3, day: 15, after: now,
			want: ptr(day(2026, time.March, 15)),
		},
		{
			name: "yearly with unknown year anchors on this year",
			freq: "yearly", every: 1, year: nil, month: 6, day: 10, after: now,
			want: ptr(day(2026, time.June, 10)),
		},
		{
			// Anchored in 2020, so the series is 2020, 2022, 2024, 2026...
			// The 2026 occurrence (10 January) is already behind "today",
			// which is 15 March, so the answer must be the 2028 one.
			name: "every two years keeps the parity of the anchor",
			freq: "yearly", every: 2, year: iptr(2020), month: 1, day: 10, after: now,
			want: ptr(day(2028, time.January, 10)),
		},
		{
			name: "29 February falls back to the 28th in a common year",
			freq: "yearly", every: 1, year: iptr(2000), month: 2, day: 29,
			after: time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC),
			want:  ptr(day(2026, time.February, 28)),
		},
		{
			name: "29 February stays on the 29th in a leap year",
			freq: "yearly", every: 1, year: iptr(2000), month: 2, day: 29,
			after: time.Date(2028, time.February, 1, 0, 0, 0, 0, time.UTC),
			want:  ptr(day(2028, time.February, 29)),
		},
		{
			name: "monthly on the 31st clamps to the end of a short month",
			freq: "monthly", every: 1, year: iptr(2026), month: 1, day: 31,
			after: time.Date(2026, time.April, 5, 0, 0, 0, 0, time.UTC),
			want:  ptr(day(2026, time.April, 30)),
		},
		{
			name: "monthly later this month",
			freq: "monthly", every: 1, year: iptr(2026), month: 1, day: 20, after: now,
			want: ptr(day(2026, time.March, 20)),
		},
		{
			name: "monthly already past this month",
			freq: "monthly", every: 1, year: iptr(2026), month: 1, day: 5, after: now,
			want: ptr(day(2026, time.April, 5)),
		},
		{
			name: "every three months from the anchor",
			freq: "monthly", every: 3, year: iptr(2026), month: 1, day: 5, after: now,
			want: ptr(day(2026, time.April, 5)),
		},
		{
			name: "weekly lands on the same weekday as the anchor",
			freq: "weekly", every: 1, year: iptr(2026), month: 3, day: 2, after: now,
			want: ptr(day(2026, time.March, 16)),
		},
		{
			name: "every two weeks keeps the parity of the anchor",
			freq: "weekly", every: 2, year: iptr(2026), month: 3, day: 2, after: now,
			want: ptr(day(2026, time.March, 16)),
		},
		{
			name: "daily from an old anchor does not loop over every day",
			freq: "daily", every: 1, year: iptr(1980), month: 1, day: 1, after: now,
			want: ptr(day(2026, time.March, 15)),
		},
		{
			name: "every ten days keeps the parity of the anchor",
			freq: "daily", every: 10, year: iptr(2026), month: 3, day: 1, after: now,
			want: ptr(day(2026, time.March, 21)),
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := NextOccurrence(c.freq, c.every, c.year, c.month, c.day, c.after)
			if err != nil {
				t.Fatalf("NextOccurrence: %v", err)
			}
			switch {
			case c.want == nil && got != nil:
				t.Fatalf("got %s, want no occurrence", time.Unix(*got, 0).UTC().Format(time.DateOnly))
			case c.want != nil && got == nil:
				t.Fatalf("got no occurrence, want %s", time.Unix(*c.want, 0).UTC().Format(time.DateOnly))
			case c.want != nil && *got != *c.want:
				t.Fatalf("got %s, want %s",
					time.Unix(*got, 0).UTC().Format(time.DateOnly),
					time.Unix(*c.want, 0).UTC().Format(time.DateOnly))
			}
		})
	}
}

// TestNextOccurrenceNeverGoesBackwards is the invariant the dashboard relies
// on: whatever the frequency, the answer is never a day before today.
func TestNextOccurrenceNeverGoesBackwards(t *testing.T) {
	after := time.Date(2026, time.March, 15, 0, 0, 0, 0, time.UTC)
	for _, freq := range []string{"daily", "weekly", "monthly", "yearly"} {
		for _, every := range []int{1, 2, 7} {
			for d := 1; d <= 31; d++ {
				for m := 1; m <= 12; m++ {
					if d > daysInMonth(2024, time.Month(m)) {
						continue
					}
					// 1992 is a leap year, so 29 February is a valid anchor.
					got, err := NextOccurrence(freq, every, iptr(1992), m, d, after)
					if err != nil {
						t.Fatalf("%s/%d %02d-%02d: %v", freq, every, m, d, err)
					}
					if got == nil {
						t.Fatalf("%s/%d %02d-%02d: recurring reminder with no next occurrence", freq, every, m, d)
					}
					if *got < after.Unix() {
						t.Fatalf("%s/%d %02d-%02d: next occurrence %s is in the past",
							freq, every, m, d, time.Unix(*got, 0).UTC().Format(time.DateOnly))
					}
				}
			}
		}
	}
}

func TestNextOccurrenceRejectsBadInput(t *testing.T) {
	now := time.Date(2026, time.March, 15, 0, 0, 0, 0, time.UTC)
	cases := map[string]func() (*int64, error){
		"month out of range": func() (*int64, error) { return NextOccurrence("yearly", 1, nil, 13, 1, now) },
		"day out of range":   func() (*int64, error) { return NextOccurrence("yearly", 1, nil, 1, 32, now) },
		"zero step":          func() (*int64, error) { return NextOccurrence("daily", 0, nil, 1, 1, now) },
		"negative step":      func() (*int64, error) { return NextOccurrence("daily", -3, nil, 1, 1, now) },
		"unknown frequency":  func() (*int64, error) { return NextOccurrence("hourly", 1, nil, 1, 1, now) },
		"one-off no year":    func() (*int64, error) { return NextOccurrence("once", 1, nil, 1, 1, now) },
		"year out of range":  func() (*int64, error) { return NextOccurrence("yearly", 1, iptr(0), 1, 1, now) },
	}
	for name, fn := range cases {
		if _, err := fn(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v, want ErrInvalid", name, err)
		}
	}
}

func ptr(v int64) *int64 { return &v }
