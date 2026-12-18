package store

import (
	"fmt"
	"time"
)

// NextOccurrence computes when a reminder fires next, as unix seconds at
// midnight UTC of that day.
//
// Semantics: the result is the first occurrence falling on a day greater than
// or equal to the day of `after`, so a reminder due today still shows up today
// instead of silently jumping to the next cycle. A one-off reminder whose date
// already passed returns nil, which is how "fired and done" is represented.
//
// The arithmetic is closed-form rather than a loop over cycles: a daily
// reminder anchored on a birthday in 1980 must not cost sixteen thousand
// iterations every time the list of upcoming reminders is read.
//
// Day clamping: a day that does not exist in the target month (31 in a 30 day
// month, 29 February in a common year) fires on the last day of that month.
// Skipping the occurrence entirely would silently drop a yearly reminder on
// three years out of four.
func NextOccurrence(freq string, every int, year *int, month, day int, after time.Time) (*int64, error) {
	if err := validateCivilDate(year, month, day); err != nil {
		return nil, err
	}
	if every < 1 {
		return nil, fmt.Errorf("%w: recur_every must be >= 1 (got %d)", ErrInvalid, every)
	}
	f, err := normaliseFrequency(freq)
	if err != nil {
		return nil, err
	}

	afterDay := truncateDay(after)

	// Anchor: the civil date the recurrence is counted from. Without a known
	// year the anchor is placed in the year of `after`, so a birthday with no
	// year still produces a sensible next occurrence.
	anchorYear := afterDay.Year()
	if year != nil {
		anchorYear = *year
	}
	anchor := civilDay(anchorYear, month, day)

	switch f {
	case "once":
		if year == nil {
			return nil, fmt.Errorf("%w: a one-off reminder needs a year", ErrInvalid)
		}
		if anchor.Before(afterDay) {
			return nil, nil
		}
		return unixPtr(anchor), nil

	case "daily":
		return unixPtr(advanceDays(anchor, afterDay, every)), nil

	case "weekly":
		return unixPtr(advanceDays(anchor, afterDay, every*7)), nil

	case "monthly":
		months := (afterDay.Year()-anchor.Year())*12 + int(afterDay.Month()) - int(anchor.Month())
		return unixPtr(advanceCycles(anchorYear, month, day, afterDay, every, months, addMonths)), nil

	default: // yearly
		years := afterDay.Year() - anchor.Year()
		return unixPtr(advanceCycles(anchorYear, month, day, afterDay, every, years, addYears)), nil
	}
}

// advanceDays returns the first day of the anchor's day-step series that is
// not before `afterDay`.
func advanceDays(anchor, afterDay time.Time, stepDays int) time.Time {
	gap := int(afterDay.Sub(anchor).Hours() / 24)
	n := 0
	if gap > 0 {
		n = (gap + stepDays - 1) / stepDays
	}
	return anchor.AddDate(0, 0, n*stepDays)
}

// advanceCycles returns the first occurrence of a monthly or yearly series
// that is not before `afterDay`. `elapsed` is how many months or years lie
// between the anchor and `afterDay`, and `add` applies one step of that unit.
//
// The estimate can land one cycle short (or long) because of day clamping, so
// it is corrected with a bounded walk instead of trusting the division.
func advanceCycles(anchorYear, month, day int, afterDay time.Time, every, elapsed int, add func(year, month, day, steps int) time.Time) time.Time {
	n := 0
	if elapsed > 0 {
		n = elapsed / every
	}
	candidate := add(anchorYear, month, day, n*every)
	for candidate.Before(afterDay) {
		n++
		candidate = add(anchorYear, month, day, n*every)
	}
	for n > 0 {
		prev := add(anchorYear, month, day, (n-1)*every)
		if prev.Before(afterDay) {
			break
		}
		n--
		candidate = prev
	}
	return candidate
}

// addMonths moves the civil date forward by `steps` months, clamping the day to
// the length of the destination month.
func addMonths(year, month, day, steps int) time.Time {
	total := (year*12 + month - 1) + steps
	y := total / 12
	m := time.Month(total%12 + 1)
	return civilDay(y, int(m), clampDay(y, m, day))
}

// addYears moves the civil date forward by `steps` years, clamping 29 February
// to the 28th in a common year.
func addYears(year, month, day, steps int) time.Time {
	y := year + steps
	m := time.Month(month)
	return civilDay(y, month, clampDay(y, m, day))
}

func clampDay(year int, month time.Month, day int) int {
	if last := daysInMonth(year, month); day > last {
		return last
	}
	return day
}

// civilDay builds midnight UTC of a civil date.
func civilDay(year, month, day int) time.Time {
	return time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
}

// truncateDay drops the time of day, keeping UTC.
func truncateDay(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}

func unixPtr(t time.Time) *int64 {
	v := t.Unix()
	return &v
}
