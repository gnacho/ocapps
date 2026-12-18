package store

import (
	"fmt"
	"strings"
	"time"
)

// Note is a free text note attached to a contact. `Emotion` is the optional
// mood tag Monica attaches to a note ("happy", "worried"); it is a free string
// so the UI can offer its own vocabulary without a migration.
type Note struct {
	ID        int64  `json:"id"`
	Book      string `json:"book"`
	Contact   string `json:"contact"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Emotion   string `json:"emotion,omitempty"`
	Pinned    bool   `json:"pinned"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// ImportantDate is a birthday, an anniversary or any custom date worth
// remembering. Year is nil when it is unknown, which is common for a birthday
// learnt without the year: no age is inferred in that case.
type ImportantDate struct {
	ID        int64  `json:"id"`
	Book      string `json:"book"`
	Contact   string `json:"contact"`
	Label     string `json:"label"`
	Kind      string `json:"kind"`
	Year      *int   `json:"year"`
	Month     int    `json:"month"`
	Day       int    `json:"day"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// Reminder fires on a civil date, once or on a recurrence. NextAt is the
// precomputed next occurrence (unix seconds, midnight UTC of that day) and is
// nil when a one-off reminder has already fired.
type Reminder struct {
	ID          int64  `json:"id"`
	Book        string `json:"book"`
	Contact     string `json:"contact"`
	Label       string `json:"label"`
	Frequency   string `json:"frequency"`
	RecurEvery  int    `json:"recur_every"`
	Year        *int   `json:"year"`
	Month       int    `json:"month"`
	Day         int    `json:"day"`
	NextAt      *int64 `json:"next_at"`
	LastFiredAt *int64 `json:"last_fired_at"`
	DateID      *int64 `json:"date_id"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
}

// Activity is a logged encounter. It is what feeds "last contacted" and the
// "you have not talked to this person in a long while" view.
type Activity struct {
	ID          int64  `json:"id"`
	Book        string `json:"book"`
	Contact     string `json:"contact"`
	Kind        string `json:"kind"`
	Summary     string `json:"summary"`
	Description string `json:"description,omitempty"`
	HappenedAt  int64  `json:"happened_at"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
}

// Task is a per-contact to-do. CompletedAt nil means open.
type Task struct {
	ID          int64  `json:"id"`
	Book        string `json:"book"`
	Contact     string `json:"contact"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	DueAt       *int64 `json:"due_at"`
	CompletedAt *int64 `json:"completed_at"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
}

// Valid values of the enumerated columns. They are mirrored by CHECK
// constraints in the schema: validating here turns a constraint violation into
// a 400 with a readable message instead of a 500.
var (
	dateKinds     = map[string]bool{"birthday": true, "anniversary": true, "deceased": true, "custom": true}
	activityKinds = map[string]bool{"call": true, "meeting": true, "message": true, "email": true, "letter": true, "other": true}
	frequencies   = map[string]bool{"once": true, "daily": true, "weekly": true, "monthly": true, "yearly": true}
)

// normaliseDateKind validates the kind of an important date, defaulting to
// "custom" when it is omitted.
func normaliseDateKind(kind string) (string, error) {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "" {
		return "custom", nil
	}
	if !dateKinds[k] {
		return "", fmt.Errorf("%w: unknown date kind %q", ErrInvalid, kind)
	}
	return k, nil
}

// normaliseActivityKind validates the kind of an activity, defaulting to
// "other".
func normaliseActivityKind(kind string) (string, error) {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "" {
		return "other", nil
	}
	if !activityKinds[k] {
		return "", fmt.Errorf("%w: unknown activity kind %q", ErrInvalid, kind)
	}
	return k, nil
}

// normaliseFrequency validates a reminder frequency, defaulting to "once".
func normaliseFrequency(freq string) (string, error) {
	f := strings.ToLower(strings.TrimSpace(freq))
	if f == "" {
		return "once", nil
	}
	if !frequencies[f] {
		return "", fmt.Errorf("%w: unknown frequency %q", ErrInvalid, freq)
	}
	return f, nil
}

// validateCivilDate rejects a day that does not exist in its month. With a
// known year it is checked against that year (so 29 February 2023 is refused),
// without a year it is checked against a leap year, because "29 February, year
// unknown" is a legitimate birthday.
func validateCivilDate(year *int, month, day int) error {
	if month < 1 || month > 12 {
		return fmt.Errorf("%w: month %d out of range", ErrInvalid, month)
	}
	if day < 1 || day > 31 {
		return fmt.Errorf("%w: day %d out of range", ErrInvalid, day)
	}
	y := 2024 // a leap year, used when the real one is unknown
	if year != nil {
		if *year < 1 || *year > 9999 {
			return fmt.Errorf("%w: year %d out of range", ErrInvalid, *year)
		}
		y = *year
	}
	if day > daysInMonth(y, time.Month(month)) {
		return fmt.Errorf("%w: %04d-%02d has no day %d", ErrInvalid, y, month, day)
	}
	return nil
}

// daysInMonth returns the length of a month, leap years included.
func daysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}
