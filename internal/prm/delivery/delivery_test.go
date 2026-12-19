package delivery

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/common/i18n"
	commonstore "github.com/gnacho/ocapps/internal/common/store"
	"github.com/gnacho/ocapps/internal/prm/store"
)

const (
	alice = "alice"
	bob   = "bob"
	book  = "/dav/spaces/s/addressbook/"
	uid   = "urn:uuid:11111111-2222-3333-4444-555555555555"
)

type message struct{ topic, title, body string }

// fakeNtfy stands in for the ntfy server. It records what was published and can
// be told to fail, which is the interesting half: a failed delivery must leave
// the reminder due.
type fakeNtfy struct {
	mu   sync.Mutex
	sent []message
	err  error
}

func (f *fakeNtfy) Notify(_ context.Context, topic, title, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, message{topic, title, body})
	return nil
}

func (f *fakeNtfy) messages() []message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]message(nil), f.sent...)
}

// clock is a settable clock shared by the store and the engine, so "now" means
// the same thing on both sides of the tick.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func newStore(t *testing.T, c *clock) *store.Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "prm.db")
	db, err := commonstore.Open(path)
	if err != nil {
		t.Fatalf("commonstore.Open: %v", err)
	}
	st, err := store.Open(db, path)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	st.SetClock(c.now)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func scopeOf(user string) store.Scope {
	return store.Scope{User: user, Book: book, Contact: uid}
}

// addReminder creates a yearly reminder on the given civil date, which is what
// a birthday is.
func addReminder(t *testing.T, st *store.Store, user, label string, month, day int) store.Reminder {
	t.Helper()
	r, err := st.CreateReminder(scopeOf(user), store.ReminderInput{
		Label: label, Frequency: "yearly", RecurEvery: 1, Month: month, Day: day,
	})
	if err != nil {
		t.Fatalf("CreateReminder: %v", err)
	}
	if r.NextAt == nil {
		t.Fatalf("the new reminder has no next_at, nothing can be due")
	}
	return r
}

func setTopic(t *testing.T, st *store.Store, user, topic string) {
	t.Helper()
	if _, err := st.SetSettings(user, store.Settings{NtfyTopic: topic}); err != nil {
		t.Fatalf("SetSettings: %v", err)
	}
}

func reminderRow(t *testing.T, st *store.Store, id int64) (nextAt, lastFired *int64) {
	t.Helper()
	if err := st.DB().QueryRow(`SELECT next_at, last_fired_at FROM reminders WHERE id = ?`, id).
		Scan(&nextAt, &lastFired); err != nil {
		t.Fatalf("read reminder %d: %v", id, err)
	}
	return nextAt, lastFired
}

// newEngine builds an engine delivering at 09:00 UTC, so the tests do not
// depend on the zone the suite happens to run in.
func newEngine(st Reader, n Notifier) *Engine {
	return New(st, n, 9, time.Minute, time.UTC, quietLog())
}

// TestTickDeliversOnceAndAdvances is the whole feature in one case: a reminder
// due today goes out, is not sent again on the next tick, and has moved on to
// next year.
func TestTickDeliversOnceAndAdvances(t *testing.T) {
	c := &clock{t: time.Date(2026, time.March, 15, 10, 0, 0, 0, time.UTC)}
	st := newStore(t, c)
	setTopic(t, st, alice, "alice-topic")
	r := addReminder(t, st, alice, "Ring Ada", 3, 15)

	ntfy := &fakeNtfy{}
	e := newEngine(st, ntfy)

	sent, err := e.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if sent != 1 {
		t.Fatalf("sent = %d, want 1", sent)
	}
	msgs := ntfy.messages()
	if msgs[0].topic != "alice-topic" || msgs[0].title != "Ring Ada" {
		t.Fatalf("published %+v", msgs[0])
	}
	if msgs[0].body != "Due today, 15 March 2026" {
		t.Fatalf("body = %q", msgs[0].body)
	}

	next, fired := reminderRow(t, st, r.ID)
	if fired == nil || *fired != c.t.Unix() {
		t.Fatalf("last_fired_at = %v, want %d", fired, c.t.Unix())
	}
	if next == nil {
		t.Fatal("next_at is NULL, a yearly reminder must have a next occurrence")
	}
	if got := time.Unix(*next, 0).UTC(); got != time.Date(2027, time.March, 15, 0, 0, 0, 0, time.UTC) {
		t.Fatalf("next occurrence = %s, want 2027-03-15", got)
	}

	// Same day, another tick: nothing goes out twice.
	c.t = c.t.Add(time.Hour)
	sent, err = e.Tick(context.Background())
	if err != nil || sent != 0 {
		t.Fatalf("second tick: sent = %d, err = %v, want 0 and nil", sent, err)
	}
	if n := len(ntfy.messages()); n != 1 {
		t.Fatalf("%d messages published in total, want 1", n)
	}
}

// TestTickWaitsForTheDeliveryHour: next_at is midnight UTC, and delivering on it
// means a phone buzzing in the middle of the night.
func TestTickWaitsForTheDeliveryHour(t *testing.T) {
	c := &clock{t: time.Date(2026, time.March, 15, 7, 0, 0, 0, time.UTC)}
	st := newStore(t, c)
	setTopic(t, st, alice, "alice-topic")
	addReminder(t, st, alice, "Ring Ada", 3, 15)

	ntfy := &fakeNtfy{}
	e := newEngine(st, ntfy)

	if sent, err := e.Tick(context.Background()); err != nil || sent != 0 {
		t.Fatalf("at 07:00 sent = %d, err = %v, want 0 and nil", sent, err)
	}

	c.t = time.Date(2026, time.March, 15, 9, 30, 0, 0, time.UTC)
	if sent, err := e.Tick(context.Background()); err != nil || sent != 1 {
		t.Fatalf("at 09:30 sent = %d, err = %v, want 1 and nil", sent, err)
	}
}

// TestTickSkipsAUserWithoutATopic: no topic means no delivery, and the reminder
// stays due so it starts working the moment one is set.
func TestTickSkipsAUserWithoutATopic(t *testing.T) {
	c := &clock{t: time.Date(2026, time.March, 15, 10, 0, 0, 0, time.UTC)}
	st := newStore(t, c)
	r := addReminder(t, st, alice, "Ring Ada", 3, 15)

	ntfy := &fakeNtfy{}
	e := newEngine(st, ntfy)

	if sent, err := e.Tick(context.Background()); err != nil || sent != 0 {
		t.Fatalf("without a topic sent = %d, err = %v", sent, err)
	}
	if _, fired := reminderRow(t, st, r.ID); fired != nil {
		t.Fatalf("last_fired_at = %v: nothing was delivered", fired)
	}

	setTopic(t, st, alice, "alice-topic")
	if sent, err := e.Tick(context.Background()); err != nil || sent != 1 {
		t.Fatalf("after setting a topic sent = %d, err = %v, want 1", sent, err)
	}
}

// TestTickAdvancesAStaleOccurrenceWithoutSending guards the burst: a user who
// enables delivery in March must not receive every reminder since January, and
// an occurrence nobody received must not be recorded as delivered.
func TestTickAdvancesAStaleOccurrenceWithoutSending(t *testing.T) {
	// The reminder has to be created *before* its day, or CreateReminder
	// precomputes next_at as next year's occurrence and nothing is late at all.
	// An earlier version of this test did exactly that and passed for the wrong
	// reason; mutation testing is what found it.
	c := &clock{t: time.Date(2026, time.March, 1, 10, 0, 0, 0, time.UTC)}
	st := newStore(t, c)
	setTopic(t, st, alice, "alice-topic")
	r := addReminder(t, st, alice, "Ring Ada", 3, 10)
	if got := time.Unix(*r.NextAt, 0).UTC(); got != time.Date(2026, time.March, 10, 0, 0, 0, 0, time.UTC) {
		t.Fatalf("setup: next_at = %s, want 2026-03-10, so nothing below is actually late", got)
	}
	c.t = time.Date(2026, time.March, 15, 10, 0, 0, 0, time.UTC) // five days late

	ntfy := &fakeNtfy{}
	e := newEngine(st, ntfy)

	sent, err := e.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if sent != 0 || len(ntfy.messages()) != 0 {
		t.Fatalf("sent = %d and %d messages: a five day old occurrence is noise", sent, len(ntfy.messages()))
	}

	next, fired := reminderRow(t, st, r.ID)
	if fired != nil {
		t.Fatalf("last_fired_at = %v: writing it would claim a delivery that never happened", fired)
	}
	if next == nil {
		t.Fatal("next_at is NULL: the stale occurrence has to move on, or it comes back every tick")
	}
	if got := time.Unix(*next, 0).UTC(); got != time.Date(2027, time.March, 10, 0, 0, 0, 0, time.UTC) {
		t.Fatalf("next occurrence = %s, want 2027-03-10", got)
	}
}

// TestTickRefusesAnOccurrenceAlreadyRecordedAsDelivered covers the guard in the
// query, `last_fired_at < next_at`.
//
// It is deliberately set up with SQL, because no code path reaches this state
// today: firing always advances next_at past the occurrence it delivered, so
// last_fired_at ends up below the new one. What the guard protects against is a
// row where the advance did not happen - a manual edit, a restore, or a future
// path that rewrites next_at backwards, such as realigning a reminder onto a
// changed anchor date. Without it, such a row delivers on every single tick.
func TestTickRefusesAnOccurrenceAlreadyRecordedAsDelivered(t *testing.T) {
	c := &clock{t: time.Date(2026, time.March, 15, 10, 0, 0, 0, time.UTC)}
	st := newStore(t, c)
	setTopic(t, st, alice, "alice-topic")
	r := addReminder(t, st, alice, "Ring Ada", 3, 15)

	if _, err := st.DB().Exec(`UPDATE reminders SET last_fired_at = next_at WHERE id = ?`, r.ID); err != nil {
		t.Fatalf("seed last_fired_at: %v", err)
	}

	ntfy := &fakeNtfy{}
	if sent, err := newEngine(st, ntfy).Tick(context.Background()); err != nil || sent != 0 {
		t.Fatalf("sent = %d, err = %v: this occurrence is already recorded as delivered", sent, err)
	}
	if n := len(ntfy.messages()); n != 0 {
		t.Fatalf("%d messages published", n)
	}
}

// TestTickRetriesAfterAFailedDelivery: the next tick is the retry, which is why
// there is no queue to persist.
func TestTickRetriesAfterAFailedDelivery(t *testing.T) {
	c := &clock{t: time.Date(2026, time.March, 15, 10, 0, 0, 0, time.UTC)}
	st := newStore(t, c)
	setTopic(t, st, alice, "alice-topic")
	r := addReminder(t, st, alice, "Ring Ada", 3, 15)

	ntfy := &fakeNtfy{err: errors.New("ntfy: HTTP 503")}
	e := newEngine(st, ntfy)

	sent, err := e.Tick(context.Background())
	if sent != 0 {
		t.Fatalf("sent = %d despite the failure", sent)
	}
	if err == nil {
		t.Fatal("Tick reported no error after a failed delivery")
	}
	if next, fired := reminderRow(t, st, r.ID); fired != nil || next == nil || *next != *r.NextAt {
		t.Fatalf("a failed delivery moved the reminder: next_at = %v, last_fired_at = %v", next, fired)
	}

	ntfy.err = nil
	c.t = c.t.Add(time.Minute)
	if sent, err := e.Tick(context.Background()); err != nil || sent != 1 {
		t.Fatalf("retry: sent = %d, err = %v, want 1 and nil", sent, err)
	}
}

// TestTickDeliversToEachUsersOwnTopic is the point of keeping the topic per
// user: one shared topic would put somebody's contact list on another phone.
func TestTickDeliversToEachUsersOwnTopic(t *testing.T) {
	c := &clock{t: time.Date(2026, time.March, 15, 10, 0, 0, 0, time.UTC)}
	st := newStore(t, c)
	setTopic(t, st, alice, "alice-topic")
	setTopic(t, st, bob, "bob-topic")
	addReminder(t, st, alice, "Ring Ada", 3, 15)
	addReminder(t, st, bob, "Ring Grace", 3, 15)

	ntfy := &fakeNtfy{}
	e := newEngine(st, ntfy)

	if sent, err := e.Tick(context.Background()); err != nil || sent != 2 {
		t.Fatalf("sent = %d, err = %v, want 2", sent, err)
	}
	got := map[string]string{}
	for _, m := range ntfy.messages() {
		got[m.topic] = m.title
	}
	if got["alice-topic"] != "Ring Ada" || got["bob-topic"] != "Ring Grace" {
		t.Fatalf("delivered %v", got)
	}
}

// TestTickFinishesAOneOff: a one-off that has happened has no next occurrence,
// which the schema represents as a NULL next_at.
func TestTickFinishesAOneOff(t *testing.T) {
	c := &clock{t: time.Date(2026, time.March, 15, 10, 0, 0, 0, time.UTC)}
	st := newStore(t, c)
	setTopic(t, st, alice, "alice-topic")
	year := 2026
	r, err := st.CreateReminder(scopeOf(alice), store.ReminderInput{
		Label: "Call the notary", Frequency: "once", RecurEvery: 1,
		Year: &year, Month: 3, Day: 15,
	})
	if err != nil {
		t.Fatalf("CreateReminder: %v", err)
	}

	e := newEngine(st, &fakeNtfy{})
	if sent, err := e.Tick(context.Background()); err != nil || sent != 1 {
		t.Fatalf("sent = %d, err = %v, want 1", sent, err)
	}
	if next, fired := reminderRow(t, st, r.ID); next != nil || fired == nil {
		t.Fatalf("after firing a one-off: next_at = %v (want NULL), last_fired_at = %v (want set)", next, fired)
	}
}

// TestPayloadWithoutALabel: prm stores a vCard UID and no name, so a reminder
// with no label cannot be described any better than this. Showing the UID would
// be worse than a generic word.
func TestPayloadWithoutALabel(t *testing.T) {
	at := time.Date(2026, time.March, 15, 9, 0, 0, 0, time.UTC)
	title, body := Payload(store.DueReminder{Label: "  ", Contact: uid}, at, i18n.EN)
	if title != "Reminder" {
		t.Fatalf("title = %q", title)
	}
	if body != "Due today, 15 March 2026" {
		t.Fatalf("body = %q", body)
	}
}

// TestRunStopsWithTheContext: the module contract says Run returns when the
// context is done, and a module that does not stop blocks the shutdown.
func TestRunStopsWithTheContext(t *testing.T) {
	c := &clock{t: time.Date(2026, time.March, 15, 10, 0, 0, 0, time.UTC)}
	e := New(newStore(t, c), &fakeNtfy{}, 9, time.Hour, time.UTC, quietLog())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.Run(ctx) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after the context was cancelled")
	}
}

// TestTickDeliversInTheLanguageOfTheUser is issue #138 end to end: the reminder
// the user wrote in Spanish arrived with an English sentence under it, on an
// instance whose users read the app in Spanish. There is no request behind a
// tick, so the language has to come from what they stored next to the topic.
func TestTickDeliversInTheLanguageOfTheUser(t *testing.T) {
	c := &clock{t: time.Date(2026, time.March, 15, 10, 0, 0, 0, time.UTC)}
	st := newStore(t, c)
	if _, err := st.SetSettings(alice, store.Settings{NtfyTopic: "alice-topic", Language: "es"}); err != nil {
		t.Fatalf("SetSettings: %v", err)
	}
	addReminder(t, st, alice, "Llamar a Ada", 3, 15)

	ntfy := &fakeNtfy{}
	if _, err := newEngine(st, ntfy).Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}

	msgs := ntfy.messages()
	if len(msgs) != 1 {
		t.Fatalf("published %d messages, want 1", len(msgs))
	}
	// The title is what the user typed and is never touched.
	if msgs[0].title != "Llamar a Ada" {
		t.Errorf("title = %q", msgs[0].title)
	}
	// The month name has to be Spanish too: translating the sentence and
	// leaving time.Format to render the date gives "Vence hoy, 15 March 2026".
	if msgs[0].body != "Vence hoy, 15 de marzo de 2026" {
		t.Errorf("body = %q, want the Spanish sentence and the Spanish month", msgs[0].body)
	}
}

// Everybody who has not chosen keeps getting exactly what they got before, so
// this change is not a surprise for an English reader on upgrade.
func TestTickStaysEnglishWithoutAChoice(t *testing.T) {
	c := &clock{t: time.Date(2026, time.March, 15, 10, 0, 0, 0, time.UTC)}
	st := newStore(t, c)
	setTopic(t, st, alice, "alice-topic") // no language at all
	addReminder(t, st, alice, "Ring Ada", 3, 15)

	ntfy := &fakeNtfy{}
	if _, err := newEngine(st, ntfy).Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if got := ntfy.messages()[0].body; got != "Due today, 15 March 2026" {
		t.Errorf("body = %q, want the English sentence", got)
	}
}

// Two users, two languages, one tick: the language travels with the user and
// not with the process.
func TestTickWordsEachUserInTheirOwnLanguage(t *testing.T) {
	c := &clock{t: time.Date(2026, time.March, 15, 10, 0, 0, 0, time.UTC)}
	st := newStore(t, c)
	if _, err := st.SetSettings(alice, store.Settings{NtfyTopic: "alice-topic", Language: "es"}); err != nil {
		t.Fatalf("SetSettings alice: %v", err)
	}
	if _, err := st.SetSettings(bob, store.Settings{NtfyTopic: "bob-topic", Language: "en"}); err != nil {
		t.Fatalf("SetSettings bob: %v", err)
	}
	addReminder(t, st, alice, "Llamar a Ada", 3, 15)
	addReminder(t, st, bob, "Ring Ada", 3, 15)

	ntfy := &fakeNtfy{}
	if _, err := newEngine(st, ntfy).Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}

	byTopic := map[string]string{}
	for _, m := range ntfy.messages() {
		byTopic[m.topic] = m.body
	}
	if byTopic["alice-topic"] != "Vence hoy, 15 de marzo de 2026" {
		t.Errorf("alice got %q", byTopic["alice-topic"])
	}
	if byTopic["bob-topic"] != "Due today, 15 March 2026" {
		t.Errorf("bob got %q", byTopic["bob-topic"])
	}
}
