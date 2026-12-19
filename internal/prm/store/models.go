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

// Gift is an idea, something given to a contact, or something received from
// them.
//
// Amount is in integer minor units and is nil when the value is unknown, which
// is the normal case for a gift received. Currency is empty exactly when
// Amount is nil: a price with no currency says nothing, and a currency with no
// price is not a price.
//
// The direction lives in Status rather than in a column of its own. `idea` and
// `given` are for the contact, `received` came from them. An idea for a gift
// somebody else will give you does not exist, so a separate direction would
// have a forbidden combination from the start.
type Gift struct {
	ID        int64  `json:"id"`
	Book      string `json:"book"`
	Contact   string `json:"contact"`
	Name      string `json:"name"`
	Occasion  string `json:"occasion,omitempty"`
	Status    string `json:"status"`
	Amount    *int64 `json:"amount"`
	Currency  string `json:"currency,omitempty"`
	Note      string `json:"note,omitempty"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// Debt is money owed in one direction or the other.
//
// Amount is in integer minor units and is always present and positive: a debt
// of nothing is not a debt, and a negative amount is the other direction,
// which Direction already expresses. Amounts are never converted or added
// across currencies anywhere in this module.
//
// Direction is its own field, unlike a gift's: who owes whom does not change
// when the debt is settled.
type Debt struct {
	ID        int64  `json:"id"`
	Book      string `json:"book"`
	Contact   string `json:"contact"`
	Direction string `json:"direction"`
	Amount    int64  `json:"amount"`
	Currency  string `json:"currency"`
	Reason    string `json:"reason,omitempty"`
	Status    string `json:"status"`
	SettledAt *int64 `json:"settled_at"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// Pet belongs to a contact. Species is a slug from the served catalogue and
// Breed is the free text that keeps the catalogue short.
//
// Born and Died are civil dates with an optional year, held as parts and never
// as an instant: a pet born in 2019 was not born at a timestamp, and sending
// that through a timezone is what moves a birthday by a day.
type Pet struct {
	ID        int64      `json:"id"`
	Book      string     `json:"book"`
	Contact   string     `json:"contact"`
	Name      string     `json:"name"`
	Species   string     `json:"species"`
	Breed     string     `json:"breed,omitempty"`
	Born      *CivilDate `json:"born"`
	Died      *CivilDate `json:"died"`
	Note      string     `json:"note,omitempty"`
	CreatedAt int64      `json:"created_at"`
	UpdatedAt int64      `json:"updated_at"`
}

// CivilDate is a calendar date with an optional year, which is what a birthday
// is: parts, not an instant. Year is nil when it is unknown, common for an
// adopted animal, and no age is inferred in that case.
type CivilDate struct {
	Year  *int `json:"year"`
	Month int  `json:"month"`
	Day   int  `json:"day"`
}

// Valid values of the enumerated columns. They are mirrored by CHECK
// constraints in the schema: validating here turns a constraint violation into
// a 400 with a readable message instead of a 500.
var (
	dateKinds      = map[string]bool{"birthday": true, "anniversary": true, "deceased": true, "custom": true}
	activityKinds  = map[string]bool{"call": true, "meeting": true, "message": true, "email": true, "letter": true, "other": true}
	frequencies    = map[string]bool{"once": true, "daily": true, "weekly": true, "monthly": true, "yearly": true}
	giftStatuses   = map[string]bool{"idea": true, "given": true, "received": true}
	debtDirections = map[string]bool{"they_owe": true, "i_owe": true}
	debtStatuses   = map[string]bool{"outstanding": true, "settled": true}
)

// normaliseGiftStatus validates the status of a gift, defaulting to "idea":
// a gift recorded with no status is something being considered, which is what
// the list is mostly for.
func normaliseGiftStatus(status string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(status))
	if s == "" {
		return "idea", nil
	}
	if !giftStatuses[s] {
		return "", fmt.Errorf("%w: unknown gift status %q", ErrInvalid, status)
	}
	return s, nil
}

// normaliseDebtDirection validates who owes whom. There is no default: a debt
// whose direction was not stated is not a fact worth storing.
func normaliseDebtDirection(direction string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(direction))
	if !debtDirections[d] {
		return "", fmt.Errorf("%w: unknown debt direction %q", ErrInvalid, direction)
	}
	return d, nil
}

// normaliseDebtStatus validates the status of a debt, defaulting to
// "outstanding": a debt is recorded because it is open.
func normaliseDebtStatus(status string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(status))
	if s == "" {
		return "outstanding", nil
	}
	if !debtStatuses[s] {
		return "", fmt.Errorf("%w: unknown debt status %q", ErrInvalid, status)
	}
	return s, nil
}

// normaliseCurrency validates an ISO 4217 code and upper-cases it.
//
// Only the shape is checked, not membership of the official list: this module
// never converts between currencies, so an unrecognised code costs nothing
// beyond its own display, while refusing one would reject a local or historic
// currency a user has a real debt in.
func normaliseCurrency(code string) (string, error) {
	c := strings.ToUpper(strings.TrimSpace(code))
	if len(c) != 3 {
		return "", fmt.Errorf("%w: currency %q is not a three letter code", ErrInvalid, code)
	}
	for _, r := range c {
		if r < 'A' || r > 'Z' {
			return "", fmt.Errorf("%w: currency %q is not a three letter code", ErrInvalid, code)
		}
	}
	return c, nil
}

// validateCivil checks an optional civil date, returning it normalised.
func validateCivil(d *CivilDate) (*CivilDate, error) {
	if d == nil {
		return nil, nil
	}
	if err := validateCivilDate(d.Year, d.Month, d.Day); err != nil {
		return nil, err
	}
	return &CivilDate{Year: d.Year, Month: d.Month, Day: d.Day}, nil
}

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

// validatePartialDate rejects a partial civil date whose year, month or day is
// out of range, or whose day does not exist in its month. A life event's year
// is always known, so unlike validateCivilDate there is no leap year stand-in:
// the real year decides whether 29 February is legal.
//
// It is the sibling that the partial date needs: validateCivilDate demands a
// month and a day, while a life event known only as "2019" is a legitimate
// point in history. Both refuse the dates SQLite would otherwise normalise
// silently, which is why the check lives in Go rather than in a CHECK
// constraint.
func validatePartialDate(year int, month, day *int) error {
	if year < 1 || year > 9999 {
		return fmt.Errorf("%w: year %d out of range", ErrInvalid, year)
	}
	if month == nil {
		if day != nil {
			return fmt.Errorf("%w: a day needs a month", ErrInvalid)
		}
		return nil
	}
	m := *month
	if m < 1 || m > 12 {
		return fmt.Errorf("%w: month %d out of range", ErrInvalid, m)
	}
	if day == nil {
		return nil
	}
	d := *day
	if d < 1 || d > 31 {
		return fmt.Errorf("%w: day %d out of range", ErrInvalid, d)
	}
	if d > daysInMonth(year, time.Month(m)) {
		return fmt.Errorf("%w: %04d-%02d has no day %d", ErrInvalid, year, m, d)
	}
	return nil
}

// daysInMonth returns the length of a month, leap years included.
func daysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}
