package store

import (
	"errors"
	"strconv"
	"testing"
	"time"
)

func TestRemindersLifecycle(t *testing.T) {
	s := openTestStore(t)

	yearly, err := s.CreateReminder(scopeA(), ReminderInput{
		Label: "birthday", Frequency: "yearly", Year: iptr(1980), Month: 6, Day: 10,
	})
	if err != nil {
		t.Fatalf("CreateReminder: %v", err)
	}
	if yearly.RecurEvery != 1 {
		t.Errorf("recur_every = %d, want the default 1", yearly.RecurEvery)
	}
	wantNext := day(2026, time.June, 10)
	if yearly.NextAt == nil || *yearly.NextAt != wantNext {
		t.Errorf("next_at = %v, want %d", yearly.NextAt, wantNext)
	}

	// A one-off reminder whose date has passed is stored with no next
	// occurrence: it is history, not a pending alert.
	past, err := s.CreateReminder(scopeA(), ReminderInput{
		Label: "send the parcel", Frequency: "once", Year: iptr(2020), Month: 1, Day: 1,
	})
	if err != nil {
		t.Fatalf("CreateReminder past: %v", err)
	}
	if past.NextAt != nil {
		t.Errorf("past one-off next_at = %v, want nil", *past.NextAt)
	}

	// Reminders with a pending occurrence come first.
	list, err := s.ListReminders(scopeA())
	if err != nil {
		t.Fatalf("ListReminders: %v", err)
	}
	if len(list) != 2 || list[0].ID != yearly.ID {
		t.Fatalf("pending reminder should come first, got %+v", list)
	}

	if _, err := s.CreateReminder(scopeA(), ReminderInput{Frequency: "hourly", Month: 1, Day: 1}); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown frequency: got %v, want ErrInvalid", err)
	}
	missing := int64(9999)
	if _, err := s.CreateReminder(scopeA(), ReminderInput{
		Frequency: "yearly", Month: 1, Day: 1, DateID: &missing,
	}); !errors.Is(err, ErrNotFound) {
		t.Errorf("anchor to a date that does not exist: got %v, want ErrNotFound", err)
	}

	updated, err := s.UpdateReminder(userA, yearly.ID, ReminderInput{
		Label: "birthday call", Frequency: "yearly", RecurEvery: 1, Year: iptr(1980), Month: 7, Day: 1,
	})
	if err != nil {
		t.Fatalf("UpdateReminder: %v", err)
	}
	if updated.Label != "birthday call" || updated.Month != 7 {
		t.Errorf("update not applied: %+v", updated)
	}
	if _, err := s.UpdateReminder(userB, yearly.ID, ReminderInput{Frequency: "yearly", Month: 7, Day: 1}); !errors.Is(err, ErrNotFound) {
		t.Errorf("cross-owner update: got %v, want ErrNotFound", err)
	}

	if err := s.DeleteReminder(userA, past.ID); err != nil {
		t.Fatalf("DeleteReminder: %v", err)
	}
}

// TestDismissRecurringReminderAdvancesPastToday: a reminder dismissed on its
// own due date must not reappear as due the same day.
func TestDismissRecurringReminderAdvancesPastToday(t *testing.T) {
	s := openTestStore(t)
	r, err := s.CreateReminder(scopeA(), ReminderInput{
		Label: "water the plants", Frequency: "daily", RecurEvery: 1,
		Year: iptr(2026), Month: 3, Day: 15,
	})
	if err != nil {
		t.Fatalf("CreateReminder: %v", err)
	}
	if r.NextAt == nil || *r.NextAt != day(2026, time.March, 15) {
		t.Fatalf("next_at = %v, want today", r.NextAt)
	}
	done, err := s.DismissReminder(userA, r.ID)
	if err != nil {
		t.Fatalf("DismissReminder: %v", err)
	}
	if done.LastFiredAt == nil || *done.LastFiredAt != fixedNow.Unix() {
		t.Errorf("last_fired_at = %v, want %d", done.LastFiredAt, fixedNow.Unix())
	}
	if done.NextAt == nil || *done.NextAt != day(2026, time.March, 16) {
		t.Fatalf("next_at after dismissing = %v, want tomorrow", done.NextAt)
	}
}

// TestDismissOneOffReminderClosesIt: a one-off reminder has nothing after it.
func TestDismissOneOffReminderClosesIt(t *testing.T) {
	s := openTestStore(t)
	r, err := s.CreateReminder(scopeA(), ReminderInput{
		Label: "book the restaurant", Frequency: "once", Year: iptr(2026), Month: 4, Day: 1,
	})
	if err != nil {
		t.Fatalf("CreateReminder: %v", err)
	}
	done, err := s.DismissReminder(userA, r.ID)
	if err != nil {
		t.Fatalf("DismissReminder: %v", err)
	}
	if done.NextAt != nil {
		t.Errorf("next_at = %v, want nil", *done.NextAt)
	}
	if _, err := s.DismissReminder(userB, r.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("cross-owner dismiss: got %v, want ErrNotFound", err)
	}
}

func TestUpcomingReminders(t *testing.T) {
	s := openTestStore(t)
	soon, err := s.CreateReminder(scopeA(), ReminderInput{
		Label: "soon", Frequency: "once", Year: iptr(2026), Month: 3, Day: 20,
	})
	if err != nil {
		t.Fatalf("CreateReminder soon: %v", err)
	}
	if _, err := s.CreateReminder(scopeA(), ReminderInput{
		Label: "far away", Frequency: "once", Year: iptr(2026), Month: 12, Day: 31,
	}); err != nil {
		t.Fatalf("CreateReminder far: %v", err)
	}

	from := day(2026, time.March, 15)
	window, err := s.UpcomingReminders(bookA(), from, from+30*24*3600, 0)
	if err != nil {
		t.Fatalf("UpcomingReminders: %v", err)
	}
	if len(window) != 1 || window[0].ID != soon.ID {
		t.Fatalf("window = %+v, want only the reminder due in five days", window)
	}

	// Another owner with the same address book path sees nothing.
	other, err := s.UpcomingReminders(BookScope{User: userB, Book: book}, from, from+365*24*3600, 0)
	if err != nil {
		t.Fatalf("UpcomingReminders other: %v", err)
	}
	if len(other) != 0 {
		t.Errorf("other owner sees %d reminders, want 0", len(other))
	}

	if _, err := s.UpcomingReminders(BookScope{Book: book}, from, from+1, 0); !errors.Is(err, ErrInvalid) {
		t.Errorf("no owner: got %v, want ErrInvalid", err)
	}
}

func TestTimelineMergesSourcesAndPaginates(t *testing.T) {
	s := openTestStore(t)
	base := fixedNow.Unix()

	// Three sources, interleaved in time on purpose.
	for i := range 3 {
		if _, err := s.CreateActivity(scopeA(), ActivityInput{
			Kind: "call", Summary: "call", HappenedAt: base - int64(i)*3600,
		}); err != nil {
			t.Fatalf("CreateActivity %d: %v", i, err)
		}
	}
	if _, err := s.CreateNote(scopeA(), NoteInput{Title: "note", Body: "written"}); err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	task, err := s.CreateTask(scopeA(), TaskInput{Title: "buy a present"})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	// An open task is not history yet, so it must not be in the timeline.
	page, err := s.Timeline(scopeA(), nil, 0)
	if err != nil {
		t.Fatalf("Timeline: %v", err)
	}
	if len(page.Entries) != 4 {
		t.Fatalf("got %d entries, want 4 (3 activities + 1 note)", len(page.Entries))
	}
	if _, err := s.UpdateTask(userA, task.ID, TaskInput{Title: "buy a present", Completed: true}); err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}

	page, err = s.Timeline(scopeA(), nil, 0)
	if err != nil {
		t.Fatalf("Timeline: %v", err)
	}
	if len(page.Entries) != 5 {
		t.Fatalf("got %d entries, want 5", len(page.Entries))
	}
	if page.Next != nil {
		t.Errorf("full history should not return a cursor, got %+v", page.Next)
	}
	var sawCompleted bool
	for _, e := range page.Entries {
		if e.Kind == TimelineTaskCompleted {
			sawCompleted = true
		}
	}
	if !sawCompleted {
		t.Error("the completed task is missing from the timeline")
	}
	// Newest first.
	for i := 1; i < len(page.Entries); i++ {
		if page.Entries[i-1].At < page.Entries[i].At {
			t.Fatalf("timeline is not sorted newest first: %+v", page.Entries)
		}
	}

	// Keyset pagination must walk the whole history without repeating or
	// skipping an entry, even though three sources share timestamps.
	seen := map[string]bool{}
	var cursor *TimelineCursor
	for pages := 0; ; pages++ {
		if pages > 10 {
			t.Fatal("pagination does not terminate")
		}
		p, err := s.Timeline(scopeA(), cursor, 2)
		if err != nil {
			t.Fatalf("Timeline page %d: %v", pages, err)
		}
		for _, e := range p.Entries {
			key := e.Kind + ":" + strconv.FormatInt(e.ID, 10)
			if seen[key] {
				t.Fatalf("entry %s repeated across pages", key)
			}
			seen[key] = true
		}
		if p.Next == nil {
			break
		}
		cursor = p.Next
	}
	if len(seen) != 5 {
		t.Errorf("pagination saw %d entries, want 5", len(seen))
	}

	// The limit is capped so that one request cannot pull a whole history.
	capped, err := s.Timeline(scopeA(), nil, 100000)
	if err != nil {
		t.Fatalf("Timeline capped: %v", err)
	}
	if len(capped.Entries) != 5 {
		t.Errorf("capped page has %d entries, want 5", len(capped.Entries))
	}

	// Another owner sees an empty history for the same contact.
	otherPage, err := s.Timeline(Scope{User: userB, Book: book, Contact: uid}, nil, 0)
	if err != nil {
		t.Fatalf("Timeline other: %v", err)
	}
	if len(otherPage.Entries) != 0 {
		t.Errorf("other owner sees %d entries, want 0", len(otherPage.Entries))
	}
}

func TestSummary(t *testing.T) {
	s := openTestStore(t)
	other := Scope{User: userA, Book: book, Contact: "urn:uuid:second-contact"}

	last := fixedNow.Add(-48 * time.Hour).Unix()
	if _, err := s.CreateActivity(scopeA(), ActivityInput{Kind: "call", Summary: "called", HappenedAt: last}); err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}
	if _, err := s.CreateActivity(scopeA(), ActivityInput{Kind: "email", Summary: "wrote", HappenedAt: last - 86400}); err != nil {
		t.Fatalf("CreateActivity older: %v", err)
	}
	if _, err := s.CreateNote(scopeA(), NoteInput{Body: "likes tea"}); err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if _, err := s.CreateTask(scopeA(), TaskInput{Title: "open one"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, err := s.CreateTask(scopeA(), TaskInput{Title: "done one", Completed: true}); err != nil {
		t.Fatalf("CreateTask completed: %v", err)
	}
	if _, err := s.CreateReminder(scopeA(), ReminderInput{
		Label: "far", Frequency: "once", Year: iptr(2026), Month: 12, Day: 1,
	}); err != nil {
		t.Fatalf("CreateReminder far: %v", err)
	}
	if _, err := s.CreateReminder(scopeA(), ReminderInput{
		Label: "near", Frequency: "once", Year: iptr(2026), Month: 4, Day: 1,
	}); err != nil {
		t.Fatalf("CreateReminder near: %v", err)
	}
	if _, err := s.CreateNote(other, NoteInput{Body: "second contact"}); err != nil {
		t.Fatalf("CreateNote other contact: %v", err)
	}

	sum, err := s.Summary(bookA())
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if sum.Book != book {
		t.Errorf("book = %q, want %q", sum.Book, book)
	}
	if len(sum.Contacts) != 2 {
		t.Fatalf("summary has %d contacts, want 2", len(sum.Contacts))
	}
	c := sum.Contacts[uid]
	if c == nil {
		t.Fatal("the contact is missing from the summary")
	}
	if c.LastActivityAt == nil || *c.LastActivityAt != last {
		t.Errorf("last_activity_at = %v, want %d", c.LastActivityAt, last)
	}
	if c.Activities != 2 {
		t.Errorf("activities = %d, want 2", c.Activities)
	}
	if c.Notes != 1 {
		t.Errorf("notes = %d, want 1", c.Notes)
	}
	if c.OpenTasks != 1 {
		t.Errorf("open_tasks = %d, want 1 (the completed one must not count)", c.OpenTasks)
	}
	wantNext := day(2026, time.April, 1)
	if c.NextReminderAt == nil || *c.NextReminderAt != wantNext {
		t.Errorf("next_reminder_at = %v, want the soonest one (%d)", c.NextReminderAt, wantNext)
	}
	// A contact with only a note has no activity and no reminder.
	if second := sum.Contacts[other.Contact]; second == nil {
		t.Error("second contact missing")
	} else if second.LastActivityAt != nil || second.NextReminderAt != nil || second.Notes != 1 {
		t.Errorf("second contact summary = %+v", second)
	}
}

func TestOrphansAndPurge(t *testing.T) {
	s := openTestStore(t)
	gone := Scope{User: userA, Book: book, Contact: "urn:uuid:deleted-elsewhere"}

	if _, err := s.CreateNote(scopeA(), NoteInput{Body: "alive"}); err != nil {
		t.Fatalf("CreateNote alive: %v", err)
	}
	if _, err := s.CreateNote(gone, NoteInput{Body: "orphan"}); err != nil {
		t.Fatalf("CreateNote orphan: %v", err)
	}
	if _, err := s.CreateTask(gone, TaskInput{Title: "orphan task"}); err != nil {
		t.Fatalf("CreateTask orphan: %v", err)
	}

	contacts, err := s.Contacts(bookA())
	if err != nil {
		t.Fatalf("Contacts: %v", err)
	}
	if len(contacts) != 2 {
		t.Fatalf("Contacts = %v, want 2 uids", contacts)
	}

	// An empty list is indistinguishable from a failed CardDAV read, so it
	// must never be answered with "everything is an orphan".
	if _, err := s.Orphans(bookA(), nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty alive list: got %v, want ErrInvalid", err)
	}

	orphans, err := s.Orphans(bookA(), []string{uid})
	if err != nil {
		t.Fatalf("Orphans: %v", err)
	}
	if len(orphans) != 1 || orphans[0].Contact != gone.Contact {
		t.Fatalf("orphans = %+v, want only the deleted contact", orphans)
	}
	if orphans[0].Notes != 1 || orphans[0].Tasks != 1 {
		t.Errorf("orphan counts = %+v", orphans[0])
	}

	removed, err := s.PurgeContacts(bookA(), []string{gone.Contact})
	if err != nil {
		t.Fatalf("PurgeContacts: %v", err)
	}
	if removed != 2 {
		t.Errorf("removed = %d, want 2", removed)
	}
	if n, err := s.PurgeContacts(bookA(), nil); err != nil || n != 0 {
		t.Errorf("purging nothing: got (%d, %v), want (0, nil)", n, err)
	}
	after, err := s.Orphans(bookA(), []string{uid})
	if err != nil {
		t.Fatalf("Orphans after purge: %v", err)
	}
	if len(after) != 0 {
		t.Errorf("orphans after purge = %+v", after)
	}
	// The living contact was not touched.
	alive, err := s.ListNotes(scopeA())
	if err != nil {
		t.Fatalf("ListNotes: %v", err)
	}
	if len(alive) != 1 {
		t.Errorf("the living contact lost its notes: %+v", alive)
	}
}

// TestMoveContactKeepsHistory: moving a contact between address books must
// carry its history, otherwise the move reads as a deletion plus a blank
// contact.
func TestMoveContactKeepsHistory(t *testing.T) {
	s := openTestStore(t)
	if _, err := s.CreateNote(scopeA(), NoteInput{Body: "history"}); err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if _, err := s.CreateActivity(scopeA(), ActivityInput{Kind: "call", Summary: "called"}); err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}

	dest := Scope{Book: "/remote.php/dav/addressbooks/users/alice/work/", Contact: "urn:uuid:new-uid"}
	moved, err := s.MoveContact(userA, Scope{Book: book, Contact: uid}, dest)
	if err != nil {
		t.Fatalf("MoveContact: %v", err)
	}
	if moved != 2 {
		t.Errorf("moved = %d, want 2", moved)
	}
	oldSide, err := s.ListNotes(scopeA())
	if err != nil {
		t.Fatalf("ListNotes old: %v", err)
	}
	if len(oldSide) != 0 {
		t.Errorf("the old location still has %d notes", len(oldSide))
	}
	newSide, err := s.ListNotes(Scope{User: userA, Book: dest.Book, Contact: dest.Contact})
	if err != nil {
		t.Fatalf("ListNotes new: %v", err)
	}
	if len(newSide) != 1 {
		t.Fatalf("the new location has %d notes, want 1", len(newSide))
	}

	if _, err := s.MoveContact("", Scope{Book: book, Contact: uid}, dest); !errors.Is(err, ErrInvalid) {
		t.Errorf("move without owner: got %v, want ErrInvalid", err)
	}
	if _, err := s.MoveContact(userA, Scope{Book: book}, dest); !errors.Is(err, ErrInvalid) {
		t.Errorf("move without source contact: got %v, want ErrInvalid", err)
	}
	if _, err := s.MoveContact(userA, Scope{Book: book, Contact: uid}, Scope{Book: "x"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("move without destination contact: got %v, want ErrInvalid", err)
	}
}
