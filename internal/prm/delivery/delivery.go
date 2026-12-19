// Package delivery sends reminders that are due.
//
// This is the part of the prm module that happens with nobody looking, and the
// reason #96 argued for a backend module at all: a browser tab cannot deliver a
// birthday reminder on a day the tab is closed.
package delivery

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/gnacho/ocapps/internal/common/i18n"
	"github.com/gnacho/ocapps/internal/prm/store"
)

// Reader is the slice of the prm store the engine needs. An interface rather
// than the concrete store so the tests can drive a fake clock and assert what
// was written without an ntfy server or a real schedule.
type Reader interface {
	Now() time.Time
	DueReminders(until time.Time, limit int) ([]store.DueReminder, error)
	MarkReminderFired(d store.DueReminder, firedAt time.Time) (*int64, error)
	AdvanceReminder(d store.DueReminder, now time.Time) (*int64, error)
	NotifyTarget(user string) (topic, language string, err error)
}

// Notifier publishes one message. Satisfied by common/notify.Notifier.
type Notifier interface {
	Notify(ctx context.Context, topic, title, message string) error
}

const (
	// batchSize caps how many reminders one tick may deliver. A server that was
	// off for a month must not publish thousands of notifications at once; what
	// is left over stays due and is picked up by the next tick.
	batchSize = 50

	// maxLateness is how late an occurrence may be and still be worth sending.
	//
	// Without it, a user who configures a topic in March receives every
	// reminder that came due since January in one burst, because nothing ever
	// advanced them. Past that window the occurrence is advanced without being
	// sent: a reminder three weeks late is noise, and a notification nobody
	// received must not be recorded as delivered.
	maxLateness = 24 * time.Hour
)

// Engine delivers due reminders on a ticker.
type Engine struct {
	st    Reader
	ntfy  Notifier
	hour  int           // local hour a due reminder is delivered at
	every time.Duration // how often due reminders are looked for
	loc   *time.Location
	log   *slog.Logger
}

// New builds the engine. loc is the zone the delivery hour is read in; nil
// means the server's local zone.
func New(st Reader, ntfy Notifier, hour int, every time.Duration, loc *time.Location, log *slog.Logger) *Engine {
	if log == nil {
		log = slog.Default()
	}
	if loc == nil {
		loc = time.Local
	}
	if hour < 0 || hour > 23 {
		hour = 9
	}
	if every <= 0 {
		every = 15 * time.Minute
	}
	return &Engine{st: st, ntfy: ntfy, hour: hour, every: every, loc: loc, log: log}
}

// Run ticks until the context is cancelled. It does not deliver on start: a
// restart loop would otherwise be a way to re-send the same reminder, and
// waiting one interval costs nothing when the resolution is a day.
func (e *Engine) Run(ctx context.Context) error {
	t := time.NewTicker(e.every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if sent, err := e.Tick(ctx); err != nil {
				e.log.Warn("prm: reminder tick failed", "err", err, "sent", sent)
			}
		}
	}
}

// Tick delivers everything that is due right now and returns how many
// notifications were published.
//
// Order is send, then mark. A crash between the two re-sends the reminder on
// the next tick; the other order loses it silently. For this payload a
// duplicate is noise and a loss is the feature not working, so the duplicate is
// the failure worth having.
func (e *Engine) Tick(ctx context.Context) (int, error) {
	now := e.st.Now()
	// A day ahead rather than `now`: next_at is midnight UTC, and east of
	// UTC+0 the local delivery hour of a given day can fall before it. The
	// precise filter is deliveryTime below; this is only the query bound.
	due, err := e.st.DueReminders(now.Add(24*time.Hour), batchSize)
	if err != nil {
		return 0, err
	}

	sent := 0
	var firstErr error
	for _, d := range due {
		at := e.deliveryTime(d.NextAt)
		if now.Before(at) {
			continue // its day has started somewhere, but not its hour here
		}
		if now.Sub(at) > maxLateness {
			if _, err := e.st.AdvanceReminder(d, now); err != nil && firstErr == nil {
				firstErr = err
			}
			e.log.Info("prm: reminder too late to deliver, advanced without sending",
				"id", d.ID, "due_at", at.Format(time.RFC3339), "late", now.Sub(at).Round(time.Minute).String())
			continue
		}

		topic, language, err := e.st.NotifyTarget(d.User)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if topic == "" {
			// Delivery not configured for this user. Left due on purpose: it
			// starts working the moment they set a topic, and maxLateness is
			// what stops that from arriving as a burst.
			continue
		}

		// There is no request here and so no Accept-Language: the language is
		// whatever the user stored when they configured delivery, and "auto"
		// resolves to English (issue #138).
		//
		// Swapping these two arguments is an equivalent mutant today, because
		// the only storable values are auto|es|en and Negotiate reads all
		// three the same way in either slot. It is still written this way
		// round: the stored value is a preference and not a header, and the
		// day something like "es-ES" reaches this line, the header slot would
		// silently accept it while the preference slot refuses it.
		title, message := Payload(d, at, i18n.Negotiate(language, ""))
		if err := e.ntfy.Notify(ctx, topic, title, message); err != nil {
			// Left due as well: the next tick is the retry, so there is no
			// queue to keep and nothing to lose on a restart.
			e.log.Warn("prm: delivering a reminder failed", "id", d.ID, "err", err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		sent++
		if _, err := e.st.MarkReminderFired(d, now); err != nil {
			// The notification is already out. Failing to record it means it
			// goes out again next tick, which is the documented duplicate.
			e.log.Warn("prm: recording a delivered reminder failed", "id", d.ID, "err", err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return sent, firstErr
}

// deliveryTime is when an occurrence should reach the user: the configured hour
// of the day it falls on, read in the engine's zone.
//
// next_at is midnight UTC of that civil day, so the day is taken in UTC and the
// hour is applied in the local zone. Doing the whole thing in UTC would deliver
// at 01:00 in Madrid in winter and 02:00 in summer.
func (e *Engine) deliveryTime(nextAt int64) time.Time {
	day := time.Unix(nextAt, 0).UTC()
	return time.Date(day.Year(), day.Month(), day.Day(), e.hour, 0, 0, 0, e.loc)
}

// Payload is the notification text.
//
// It can only be built from what the module stores. prm keeps a contact's vCard
// UID and no part of its identity, because CardDAV is the source of truth for
// that, and the module holds no credential able to read a vCard on a user's
// behalf, so there is no honest way to put "Ada Lovelace" in here. The label is
// whatever the user typed, which is why the client should make it a sentence
// rather than a category.
func Payload(d store.DueReminder, at time.Time, lang i18n.Lang) (title, message string) {
	label := strings.TrimSpace(d.Label)
	if label == "" {
		label = fallbackLabel[lang]
		if label == "" {
			label = fallbackLabel[i18n.EN]
		}
	}
	body := dueToday[lang]
	if body == "" {
		body = dueToday[i18n.EN]
	}
	return label, fmt.Sprintf(body, i18n.Date(lang, at))
}

// The whole user-facing vocabulary of this module, which is two sentences.
//
// Deliberately not a package of its own: news keeps a catalog because it has
// dozens of API error messages, and prm has these. If prm ever translates its
// API errors too, this is what moves into prm/i18n - resolving *which*
// language already lives in common/i18n, which is the part that must not be
// decided twice.
//
// The date is interpolated through i18n.Date rather than time.Format because Go
// renders month names in English only, so a translated sentence around a
// time.Format date reads "Vence hoy, 19 December 2026".
var (
	dueToday = map[i18n.Lang]string{
		i18n.EN: "Due today, %s",
		i18n.ES: "Vence hoy, %s",
	}
	// Used when the reminder has no label. Rare: the API requires one, so this
	// covers a row written before that validation existed.
	fallbackLabel = map[i18n.Lang]string{
		i18n.EN: "Reminder",
		i18n.ES: "Recordatorio",
	}
)
