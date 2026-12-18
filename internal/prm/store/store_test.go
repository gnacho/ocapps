package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	commonstore "github.com/gnacho/ocapps/internal/common/store"
)

const (
	userA = "graph-id-alice"
	userB = "graph-id-bob"
	book  = "/remote.php/dav/addressbooks/users/alice/contacts/"
	uid   = "urn:uuid:11111111-2222-3333-4444-555555555555"
)

// fixedNow is the clock the tests pin, so that "next occurrence" assertions do
// not depend on the day the suite runs.
var fixedNow = time.Date(2026, time.March, 15, 10, 30, 0, 0, time.UTC)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "prm.db")
	db, err := commonstore.Open(path)
	if err != nil {
		t.Fatalf("commonstore.Open: %v", err)
	}
	s, err := Open(db, path)
	if err != nil {
		_ = db.Close()
		t.Fatalf("Open: %v", err)
	}
	s.SetClock(func() time.Time { return fixedNow })
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func scopeA() Scope { return Scope{User: userA, Book: book, Contact: uid} }

func bookA() BookScope { return BookScope{User: userA, Book: book} }

func TestOpenIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "prm.db")
	for i := range 2 {
		db, err := commonstore.Open(path)
		if err != nil {
			t.Fatalf("round %d: commonstore.Open: %v", i, err)
		}
		s, err := Open(db, path)
		if err != nil {
			t.Fatalf("round %d: Open: %v", i, err)
		}
		if _, err := s.CreateNote(scopeA(), NoteInput{Body: "hello"}); err != nil {
			t.Fatalf("round %d: CreateNote: %v", i, err)
		}
		if err := s.Close(); err != nil {
			t.Fatalf("round %d: Close: %v", i, err)
		}
	}
}

func TestScopeValidation(t *testing.T) {
	s := openTestStore(t)
	cases := map[string]Scope{
		"no user":    {Book: book, Contact: uid},
		"no book":    {User: userA, Contact: uid},
		"no contact": {User: userA, Book: book},
		"blank book": {User: userA, Book: "   ", Contact: uid},
	}
	for name, sc := range cases {
		if _, err := s.CreateNote(sc, NoteInput{Body: "x"}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v, want ErrInvalid", name, err)
		}
	}
	if _, err := s.Summary(BookScope{User: userA}); !errors.Is(err, ErrInvalid) {
		t.Errorf("summary without book: got %v, want ErrInvalid", err)
	}
}

func TestNotesCRUDAndOrder(t *testing.T) {
	s := openTestStore(t)
	plain, err := s.CreateNote(scopeA(), NoteInput{Title: "first", Body: "body", Emotion: "happy"})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if plain.Pinned {
		t.Error("new note should not be pinned")
	}
	pinned, err := s.CreateNote(scopeA(), NoteInput{Title: "second", Pinned: true})
	if err != nil {
		t.Fatalf("CreateNote pinned: %v", err)
	}

	list, err := s.ListNotes(scopeA())
	if err != nil {
		t.Fatalf("ListNotes: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("got %d notes, want 2", len(list))
	}
	if list[0].ID != pinned.ID {
		t.Errorf("pinned note should come first, got id %d", list[0].ID)
	}

	updated, err := s.UpdateNote(userA, plain.ID, NoteInput{Title: "first", Body: "edited", Pinned: true})
	if err != nil {
		t.Fatalf("UpdateNote: %v", err)
	}
	if updated.Body != "edited" || !updated.Pinned {
		t.Errorf("update not applied: %+v", updated)
	}

	if err := s.DeleteNote(userA, plain.ID); err != nil {
		t.Fatalf("DeleteNote: %v", err)
	}
	if _, err := s.GetNote(userA, plain.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted note: got %v, want ErrNotFound", err)
	}
	if err := s.DeleteNote(userA, plain.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete: got %v, want ErrNotFound", err)
	}
}

func TestEmptyNoteIsRefused(t *testing.T) {
	s := openTestStore(t)
	if _, err := s.CreateNote(scopeA(), NoteInput{Title: "  ", Body: "\n"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty note: got %v, want ErrInvalid", err)
	}
	n, err := s.CreateNote(scopeA(), NoteInput{Body: "ok"})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if _, err := s.UpdateNote(userA, n.ID, NoteInput{}); !errors.Is(err, ErrInvalid) {
		t.Errorf("emptying a note: got %v, want ErrInvalid", err)
	}
}

// TestRowsAreIsolatedPerUser is the security property of the module: the state
// of a contact belongs to the owner who recorded it, and a second owner with
// the same address book path and the same vCard UID must see nothing.
func TestRowsAreIsolatedPerUser(t *testing.T) {
	s := openTestStore(t)
	mine, err := s.CreateNote(scopeA(), NoteInput{Body: "private"})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if _, err := s.CreateActivity(scopeA(), ActivityInput{Kind: "call", Summary: "called"}); err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}

	otherScope := Scope{User: userB, Book: book, Contact: uid}
	notes, err := s.ListNotes(otherScope)
	if err != nil {
		t.Fatalf("ListNotes other: %v", err)
	}
	if len(notes) != 0 {
		t.Errorf("other owner sees %d notes, want 0", len(notes))
	}
	if _, err := s.GetNote(userB, mine.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("cross-owner get: got %v, want ErrNotFound", err)
	}
	if _, err := s.UpdateNote(userB, mine.ID, NoteInput{Body: "hijacked"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("cross-owner update: got %v, want ErrNotFound", err)
	}
	if err := s.DeleteNote(userB, mine.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("cross-owner delete: got %v, want ErrNotFound", err)
	}
	sum, err := s.Summary(BookScope{User: userB, Book: book})
	if err != nil {
		t.Fatalf("Summary other: %v", err)
	}
	if len(sum.Contacts) != 0 {
		t.Errorf("other owner summary has %d contacts, want 0", len(sum.Contacts))
	}
	if _, err := s.GetNote("", mine.ID); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty owner: got %v, want ErrInvalid", err)
	}
}

func TestImportantDates(t *testing.T) {
	s := openTestStore(t)
	year := 1980
	d, err := s.CreateDate(scopeA(), DateInput{Label: "birthday", Kind: "birthday", Year: &year, Month: 2, Day: 29})
	if err != nil {
		t.Fatalf("CreateDate: %v", err)
	}
	if d.Year == nil || *d.Year != 1980 {
		t.Errorf("year not stored: %+v", d.Year)
	}

	// An unknown year is a real answer, not a zero.
	noYear, err := s.CreateDate(scopeA(), DateInput{Label: "met", Month: 2, Day: 29})
	if err != nil {
		t.Fatalf("CreateDate without year: %v", err)
	}
	if noYear.Year != nil {
		t.Errorf("year should stay nil, got %v", *noYear.Year)
	}
	if noYear.Kind != "custom" {
		t.Errorf("default kind = %q, want custom", noYear.Kind)
	}

	if _, err := s.CreateDate(scopeA(), DateInput{Month: 13, Day: 1}); !errors.Is(err, ErrInvalid) {
		t.Errorf("month 13: got %v, want ErrInvalid", err)
	}
	if _, err := s.CreateDate(scopeA(), DateInput{Kind: "wedding", Month: 1, Day: 1}); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown kind: got %v, want ErrInvalid", err)
	}
	common := 2023
	if _, err := s.CreateDate(scopeA(), DateInput{Year: &common, Month: 2, Day: 29}); !errors.Is(err, ErrInvalid) {
		t.Errorf("29 February 2023: got %v, want ErrInvalid", err)
	}

	list, err := s.ListDates(scopeA())
	if err != nil {
		t.Fatalf("ListDates: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("got %d dates, want 2", len(list))
	}

	if _, err := s.UpdateDate(userA, d.ID, DateInput{Label: "bday", Kind: "birthday", Year: &year, Month: 3, Day: 1}); err != nil {
		t.Fatalf("UpdateDate: %v", err)
	}
	got, err := s.GetDate(userA, d.ID)
	if err != nil {
		t.Fatalf("GetDate: %v", err)
	}
	if got.Month != 3 || got.Day != 1 {
		t.Errorf("date not moved: %+v", got)
	}
	if err := s.DeleteDate(userA, d.ID); err != nil {
		t.Fatalf("DeleteDate: %v", err)
	}
}

// TestDeletingADateCascadesItsReminders checks the ON DELETE CASCADE of the
// schema: a reminder anchored on a date that no longer exists would fire
// forever with nothing to show.
func TestDeletingADateCascadesItsReminders(t *testing.T) {
	s := openTestStore(t)
	year := 1990
	d, err := s.CreateDate(scopeA(), DateInput{Label: "birthday", Kind: "birthday", Year: &year, Month: 6, Day: 10})
	if err != nil {
		t.Fatalf("CreateDate: %v", err)
	}
	r, err := s.CreateReminder(scopeA(), ReminderInput{
		Label: "wish happy birthday", Frequency: "yearly", Year: &year, Month: 6, Day: 10, DateID: &d.ID,
	})
	if err != nil {
		t.Fatalf("CreateReminder: %v", err)
	}
	if err := s.DeleteDate(userA, d.ID); err != nil {
		t.Fatalf("DeleteDate: %v", err)
	}
	if _, err := s.GetReminder(userA, r.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("anchored reminder survived the cascade: %v", err)
	}
}

// TestMovingADateRealignsItsReminders: editing the date must move the reminder
// with it, otherwise the reminder keeps firing on the old day.
func TestMovingADateRealignsItsReminders(t *testing.T) {
	s := openTestStore(t)
	year := 1990
	d, err := s.CreateDate(scopeA(), DateInput{Label: "birthday", Kind: "birthday", Year: &year, Month: 6, Day: 10})
	if err != nil {
		t.Fatalf("CreateDate: %v", err)
	}
	r, err := s.CreateReminder(scopeA(), ReminderInput{
		Label: "call", Frequency: "yearly", Year: &year, Month: 6, Day: 10, DateID: &d.ID,
	})
	if err != nil {
		t.Fatalf("CreateReminder: %v", err)
	}
	if _, err := s.UpdateDate(userA, d.ID, DateInput{Label: "birthday", Kind: "birthday", Year: &year, Month: 9, Day: 2}); err != nil {
		t.Fatalf("UpdateDate: %v", err)
	}
	got, err := s.GetReminder(userA, r.ID)
	if err != nil {
		t.Fatalf("GetReminder: %v", err)
	}
	if got.Month != 9 || got.Day != 2 {
		t.Fatalf("reminder not realigned: month %d day %d", got.Month, got.Day)
	}
	want := time.Date(2026, time.September, 2, 0, 0, 0, 0, time.UTC).Unix()
	if got.NextAt == nil || *got.NextAt != want {
		t.Errorf("next_at = %v, want %d", got.NextAt, want)
	}
}

func TestActivities(t *testing.T) {
	s := openTestStore(t)
	// No date means "just now", the common case.
	a, err := s.CreateActivity(scopeA(), ActivityInput{Summary: "coffee"})
	if err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}
	if a.HappenedAt != fixedNow.Unix() {
		t.Errorf("happened_at = %d, want %d", a.HappenedAt, fixedNow.Unix())
	}
	if a.Kind != "other" {
		t.Errorf("default kind = %q, want other", a.Kind)
	}
	if _, err := s.CreateActivity(scopeA(), ActivityInput{Summary: " "}); !errors.Is(err, ErrInvalid) {
		t.Errorf("activity without summary: got %v, want ErrInvalid", err)
	}
	if _, err := s.CreateActivity(scopeA(), ActivityInput{Kind: "telepathy", Summary: "x"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown kind: got %v, want ErrInvalid", err)
	}

	older := fixedNow.AddDate(0, -1, 0).Unix()
	if _, err := s.CreateActivity(scopeA(), ActivityInput{Kind: "call", Summary: "last month", HappenedAt: older}); err != nil {
		t.Fatalf("CreateActivity older: %v", err)
	}
	list, err := s.ListActivities(scopeA())
	if err != nil {
		t.Fatalf("ListActivities: %v", err)
	}
	if len(list) != 2 || list[0].ID != a.ID {
		t.Fatalf("newest first expected, got %+v", list)
	}

	// Updating without a date keeps the original one instead of silently
	// moving the encounter to today.
	updated, err := s.UpdateActivity(userA, a.ID, ActivityInput{Kind: "meeting", Summary: "coffee and cake"})
	if err != nil {
		t.Fatalf("UpdateActivity: %v", err)
	}
	if updated.HappenedAt != a.HappenedAt {
		t.Errorf("happened_at moved on update: %d -> %d", a.HappenedAt, updated.HappenedAt)
	}
	if updated.Kind != "meeting" {
		t.Errorf("kind = %q, want meeting", updated.Kind)
	}
	if err := s.DeleteActivity(userA, a.ID); err != nil {
		t.Fatalf("DeleteActivity: %v", err)
	}
	if _, err := s.UpdateActivity(userA, a.ID, ActivityInput{Summary: "gone"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("update of a deleted activity: got %v, want ErrNotFound", err)
	}
}

func TestTasks(t *testing.T) {
	s := openTestStore(t)
	due := fixedNow.AddDate(0, 0, 3).Unix()
	open, err := s.CreateTask(scopeA(), TaskInput{Title: "send the book", DueAt: &due})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if open.CompletedAt != nil {
		t.Error("new task should be open")
	}
	if _, err := s.CreateTask(scopeA(), TaskInput{Title: "  "}); !errors.Is(err, ErrInvalid) {
		t.Errorf("task without title: got %v, want ErrInvalid", err)
	}
	if _, err := s.CreateTask(scopeA(), TaskInput{Title: "already done", Completed: true}); err != nil {
		t.Fatalf("CreateTask completed: %v", err)
	}

	list, err := s.ListTasks(scopeA())
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(list) != 2 || list[0].ID != open.ID {
		t.Fatalf("open tasks should come first, got %+v", list)
	}

	done, err := s.UpdateTask(userA, open.ID, TaskInput{Title: "send the book", Completed: true})
	if err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}
	if done.CompletedAt == nil {
		t.Fatal("task not completed")
	}
	// Completion is idempotent: the timeline must not move.
	again, err := s.UpdateTask(userA, open.ID, TaskInput{Title: "send the book", Completed: true})
	if err != nil {
		t.Fatalf("UpdateTask again: %v", err)
	}
	if *again.CompletedAt != *done.CompletedAt {
		t.Errorf("completion time moved: %d -> %d", *done.CompletedAt, *again.CompletedAt)
	}
	reopened, err := s.UpdateTask(userA, open.ID, TaskInput{Title: "send the book"})
	if err != nil {
		t.Fatalf("UpdateTask reopen: %v", err)
	}
	if reopened.CompletedAt != nil {
		t.Error("task should be open again")
	}

	openList, err := s.OpenTasks(bookA(), 0)
	if err != nil {
		t.Fatalf("OpenTasks: %v", err)
	}
	if len(openList) != 1 || openList[0].ID != open.ID {
		t.Errorf("OpenTasks = %+v", openList)
	}
	if err := s.DeleteTask(userA, open.ID); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}
	if _, err := s.UpdateTask(userA, open.ID, TaskInput{Title: "gone"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("update of a deleted task: got %v, want ErrNotFound", err)
	}
}
