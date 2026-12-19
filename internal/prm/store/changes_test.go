package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	commonstore "github.com/gnacho/ocapps/internal/common/store"
)

// seqOf finds the entry of one row in a page, or fails.
func seqOf(t *testing.T, page ChangePage, kind string, id int64) Change {
	t.Helper()
	for _, c := range page.Changes {
		if c.Kind == kind && c.ID == id {
			return c
		}
	}
	t.Fatalf("no %s/%d entry in %+v", kind, id, page.Changes)
	return Change{}
}

func changesFrom(t *testing.T, s *Store, since int64) ChangePage {
	t.Helper()
	page, err := s.Changes(bookA(), since, 0)
	if err != nil {
		t.Fatalf("Changes(since=%d): %v", since, err)
	}
	return page
}

// TestChangeLogCoalescesEditsOfTheSameRow is the property that bounds the log
// by the amount of state instead of the amount of activity: twenty edits of a
// note are one entry, carrying the latest sequence number.
func TestChangeLogCoalescesEditsOfTheSameRow(t *testing.T) {
	s := openTestStore(t)

	n, err := s.CreateNote(scopeA(), NoteInput{Body: "first"})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	created := changesFrom(t, s, 0)
	if len(created.Changes) != 1 {
		t.Fatalf("after create: %d entries, want 1", len(created.Changes))
	}
	first := seqOf(t, created, KindNote, n.ID)
	if first.Op != OpUpsert {
		t.Fatalf("op = %q, want upsert", first.Op)
	}

	for i := range 5 {
		if _, err := s.UpdateNote(userA, n.ID, NoteInput{Body: "edit", Title: "t"}); err != nil {
			t.Fatalf("UpdateNote %d: %v", i, err)
		}
	}

	after := changesFrom(t, s, 0)
	if len(after.Changes) != 1 {
		t.Fatalf("after five edits: %d entries, want 1 coalesced", len(after.Changes))
	}
	last := seqOf(t, after, KindNote, n.ID)
	if last.Seq <= first.Seq {
		t.Fatalf("seq did not advance: %d -> %d", first.Seq, last.Seq)
	}

	// A client already at the first cursor is told once that the row moved.
	tail := changesFrom(t, s, first.Seq)
	if len(tail.Changes) != 1 || tail.Changes[0].Seq != last.Seq {
		t.Fatalf("tail from %d = %+v, want only the latest entry", first.Seq, tail.Changes)
	}
	// And a client at the latest cursor is told nothing.
	if caught := changesFrom(t, s, last.Seq); len(caught.Changes) != 0 || caught.More {
		t.Fatalf("caught up read returned %+v", caught)
	}
}

// TestChangeLogCarriesTheCurrentRow: the log stores no payload, so what the
// client receives has to be the row as it is now, not as it was when it
// changed.
func TestChangeLogCarriesTheCurrentRow(t *testing.T) {
	s := openTestStore(t)

	n, err := s.CreateNote(scopeA(), NoteInput{Title: "before", Body: "x"})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if _, err := s.UpdateNote(userA, n.ID, NoteInput{Title: "after", Body: "x"}); err != nil {
		t.Fatalf("UpdateNote: %v", err)
	}

	entry := seqOf(t, changesFrom(t, s, 0), KindNote, n.ID)
	note, ok := entry.Item.(Note)
	if !ok {
		t.Fatalf("item is %T, want Note", entry.Item)
	}
	if note.Title != "after" {
		t.Fatalf("title = %q, want the current one", note.Title)
	}
}

// TestChangeLogRecordsDeletes: a deletion has to reach a client that is
// offline at the time, which is the one thing a cursor over updated_at could
// never do.
func TestChangeLogRecordsDeletes(t *testing.T) {
	s := openTestStore(t)

	n, err := s.CreateNote(scopeA(), NoteInput{Body: "doomed"})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if err := s.DeleteNote(userA, n.ID); err != nil {
		t.Fatalf("DeleteNote: %v", err)
	}

	entry := seqOf(t, changesFrom(t, s, 0), KindNote, n.ID)
	if entry.Op != OpDelete {
		t.Fatalf("op = %q, want delete", entry.Op)
	}
	if entry.Item != nil {
		t.Fatalf("a delete carried an item: %+v", entry.Item)
	}
}

// TestMovingAContactLeavesTheBookItLeft: moving a contact between address
// books is a delete for the client of the old book and an upsert for the
// client of the new one. Without the first half the row would stay in the old
// book's copy for ever.
func TestMovingAContactLeavesTheBookItLeft(t *testing.T) {
	s := openTestStore(t)
	const otherBook = "/remote.php/dav/addressbooks/users/alice/work/"

	n, err := s.CreateNote(scopeA(), NoteInput{Body: "travels"})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	moved, err := s.MoveContact(userA,
		Scope{User: userA, Book: book, Contact: uid},
		Scope{User: userA, Book: otherBook, Contact: uid})
	if err != nil {
		t.Fatalf("MoveContact: %v", err)
	}
	if moved == 0 {
		t.Fatal("MoveContact moved nothing")
	}

	left := seqOf(t, changesFrom(t, s, 0), KindNote, n.ID)
	if left.Op != OpDelete {
		t.Fatalf("old book op = %q, want delete", left.Op)
	}

	arrived, err := s.Changes(BookScope{User: userA, Book: otherBook}, 0, 0)
	if err != nil {
		t.Fatalf("Changes(new book): %v", err)
	}
	got := seqOf(t, arrived, KindNote, n.ID)
	if got.Op != OpUpsert {
		t.Fatalf("new book op = %q, want upsert", got.Op)
	}
	if note, ok := got.Item.(Note); !ok || note.Book != otherBook {
		t.Fatalf("item = %+v, want the row in the new book", got.Item)
	}
}

// TestChangeLogIsScopedToItsOwner: the log is read with the same scoping as
// everything else, so another owner's edits are not even visible as metadata.
func TestChangeLogIsScopedToItsOwner(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.CreateNote(scopeA(), NoteInput{Body: "alice"}); err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	page, err := s.Changes(BookScope{User: userB, Book: book}, 0, 0)
	if err != nil {
		t.Fatalf("Changes(bob): %v", err)
	}
	if len(page.Changes) != 0 {
		t.Fatalf("bob sees %d of alice's entries", len(page.Changes))
	}
}

// TestChangeLogCoversEveryKind: every entity the client knows has to appear in
// the log. A kind whose triggers were forgotten would sync once and then never
// again, which is the failure this table exists to prevent.
func TestChangeLogCoversEveryKind(t *testing.T) {
	s := openTestStore(t)

	// Relationships need a second contact, and a life event needs somebody at
	// it, so the fixtures are not all one-liners.
	year := 1980
	if _, err := s.CreateNote(scopeA(), NoteInput{Body: "note"}); err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if _, err := s.CreateDate(scopeA(), DateInput{Label: "birthday", Kind: "birthday", Year: &year, Month: 6, Day: 10}); err != nil {
		t.Fatalf("CreateDate: %v", err)
	}
	if _, err := s.CreateReminder(scopeA(), ReminderInput{Label: "call", Frequency: "once", Year: iptr(2026), Month: 4, Day: 1}); err != nil {
		t.Fatalf("CreateReminder: %v", err)
	}
	if _, err := s.CreateActivity(scopeA(), ActivityInput{Kind: "call", Summary: "called"}); err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}
	if _, err := s.CreateTask(scopeA(), TaskInput{Title: "send the book"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, err := s.CreateRelationship(scopeA(), RelationshipInput{Other: uidB, Type: "sibling"}); err != nil {
		t.Fatalf("CreateRelationship: %v", err)
	}
	if _, err := s.CreateGift(scopeA(), GiftInput{Name: "a book", Status: "idea"}); err != nil {
		t.Fatalf("CreateGift: %v", err)
	}
	if _, err := s.CreateDebt(scopeA(), DebtInput{Direction: "they_owe", Amount: 5000, Currency: "EUR"}); err != nil {
		t.Fatalf("CreateDebt: %v", err)
	}
	if _, err := s.CreatePet(scopeA(), PetInput{Name: "Lola", Species: "cat"}); err != nil {
		t.Fatalf("CreatePet: %v", err)
	}
	if _, err := s.CreateLifeEvent(bookA(), wedding()); err != nil {
		t.Fatalf("CreateLifeEvent: %v", err)
	}
	if _, err := s.CreateJournalEntry(bookA(), entry()); err != nil {
		t.Fatalf("CreateJournalEntry: %v", err)
	}

	page := changesFrom(t, s, 0)
	seen := make(map[string]bool, len(page.Changes))
	for _, c := range page.Changes {
		if c.Op != OpUpsert {
			t.Fatalf("%s/%d is a %s, want upsert", c.Kind, c.ID, c.Op)
		}
		if c.Item == nil {
			t.Fatalf("%s/%d came without an item", c.Kind, c.ID)
		}
		seen[c.Kind] = true
	}
	for _, kind := range []string{
		KindNote, KindDate, KindReminder, KindActivity, KindTask,
		KindRelationship, KindGift, KindDebt, KindPet,
		KindLifeEvent, KindJournalEntry,
	} {
		if !seen[kind] {
			t.Errorf("kind %q never reached the change log", kind)
		}
	}
}

// TestEditingAParticipantChangesTheEvent: participants and mentions are part
// of the parent's JSON, so touching one has to move the parent's cursor or the
// client keeps a copy with the wrong guest list.
func TestEditingAParticipantChangesTheEvent(t *testing.T) {
	s := openTestStore(t)

	ev, err := s.CreateLifeEvent(bookA(), wedding())
	if err != nil {
		t.Fatalf("CreateLifeEvent: %v", err)
	}
	before := seqOf(t, changesFrom(t, s, 0), KindLifeEvent, ev.ID)

	in := wedding()
	in.Participants = append(in.Participants, ParticipantInput{Name: "Chandler", Role: "guest"})
	if _, err := s.UpdateLifeEvent(userA, ev.ID, in); err != nil {
		t.Fatalf("UpdateLifeEvent: %v", err)
	}

	after := seqOf(t, changesFrom(t, s, 0), KindLifeEvent, ev.ID)
	if after.Seq <= before.Seq {
		t.Fatalf("seq did not move after editing the guest list: %d -> %d", before.Seq, after.Seq)
	}
	event, ok := after.Item.(LifeEvent)
	if !ok {
		t.Fatalf("item is %T, want LifeEvent", after.Item)
	}
	if len(event.Participants) != len(in.Participants) {
		t.Fatalf("participants = %d, want %d", len(event.Participants), len(in.Participants))
	}
}

// TestDeletingAnEventWithParticipantsDoesNotFail guards the cascade: the child
// trigger reads the scope from a parent row that the delete has already
// removed, and it has to insert nothing rather than fail the statement.
func TestDeletingAnEventWithParticipantsDoesNotFail(t *testing.T) {
	s := openTestStore(t)

	ev, err := s.CreateLifeEvent(bookA(), wedding())
	if err != nil {
		t.Fatalf("CreateLifeEvent: %v", err)
	}
	if _, err := s.DeleteLifeEvent(userA, ev.ID); err != nil {
		t.Fatalf("DeleteLifeEvent: %v", err)
	}
	if got := seqOf(t, changesFrom(t, s, 0), KindLifeEvent, ev.ID); got.Op != OpDelete {
		t.Fatalf("op = %q, want delete", got.Op)
	}
}

// TestChangeLogPaginates: a client with a small page size has to be able to
// walk the whole log, and `more` has to say when there is another page.
func TestChangeLogPaginates(t *testing.T) {
	s := openTestStore(t)

	const total = 5
	for i := range total {
		if _, err := s.CreateNote(scopeA(), NoteInput{Body: "note", Title: string(rune('a' + i))}); err != nil {
			t.Fatalf("CreateNote %d: %v", i, err)
		}
	}

	var walked int
	cursor := int64(0)
	for range total + 2 { // bounded, so a broken cursor fails instead of hanging
		page, err := s.Changes(bookA(), cursor, 2)
		if err != nil {
			t.Fatalf("Changes(%d): %v", cursor, err)
		}
		walked += len(page.Changes)
		if page.Next <= cursor && len(page.Changes) > 0 {
			t.Fatalf("cursor did not advance past %d", cursor)
		}
		cursor = page.Next
		if !page.More {
			break
		}
	}
	if walked != total {
		t.Fatalf("walked %d entries, want %d", walked, total)
	}
}

// TestChangeLimitIsClamped: the limit is a hint from a client, so an absurd
// one is capped rather than honoured or refused.
func TestChangeLimitIsClamped(t *testing.T) {
	s := openTestStore(t)
	if _, err := s.CreateNote(scopeA(), NoteInput{Body: "note"}); err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	for _, limit := range []int{-1, 0, MaxChangeLimit * 10} {
		page, err := s.Changes(bookA(), -5, limit)
		if err != nil {
			t.Fatalf("Changes(limit=%d): %v", limit, err)
		}
		if len(page.Changes) != 1 {
			t.Fatalf("limit %d returned %d entries, want 1", limit, len(page.Changes))
		}
	}
}

// TestChangeCursorAdvancesPastEntriesThatResolveToNothing: an entry pointing at
// a row that is not there (a kind from a newer build, a row removed without
// its trigger) must not pin the cursor, or the client asks for the same page
// for ever.
func TestChangeCursorAdvancesPastEntriesThatResolveToNothing(t *testing.T) {
	s := openTestStore(t)

	_, err := s.DB().Exec(
		`INSERT INTO changes (user, book, kind, id, op, seq, at) VALUES
		 (?, ?, 'note', 9999, 'upsert', 900, 0),
		 (?, ?, 'telepathy', 1, 'upsert', 901, 0)`,
		userA, book, userA, book)
	if err != nil {
		t.Fatalf("seed unresolvable entries: %v", err)
	}

	page := changesFrom(t, s, 0)
	if len(page.Changes) != 0 {
		t.Fatalf("unresolvable entries were served: %+v", page.Changes)
	}
	if page.Next != 901 {
		t.Fatalf("next = %d, want 901", page.Next)
	}
}

// TestLatestChangeIsWhereANewClientStarts: a client that does not want the
// history asks for the newest cursor and syncs from there.
func TestLatestChangeIsWhereANewClientStarts(t *testing.T) {
	s := openTestStore(t)

	empty, err := s.LatestChange(bookA())
	if err != nil {
		t.Fatalf("LatestChange: %v", err)
	}
	if empty != 0 {
		t.Fatalf("empty book latest = %d, want 0", empty)
	}

	n, err := s.CreateNote(scopeA(), NoteInput{Body: "note"})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	latest, err := s.LatestChange(bookA())
	if err != nil {
		t.Fatalf("LatestChange: %v", err)
	}
	if want := seqOf(t, changesFrom(t, s, 0), KindNote, n.ID).Seq; latest != want {
		t.Fatalf("latest = %d, want %d", latest, want)
	}
	if page := changesFrom(t, s, latest); len(page.Changes) != 0 {
		t.Fatalf("starting at the latest cursor replayed %d entries", len(page.Changes))
	}
}

// TestUpgradingADatabaseWithRowsBackfillsTheLog is the path every already
// deployed server takes. The suite otherwise always starts from an empty file,
// where a missing backfill would look exactly like a working one, while a real
// server would hand its first client an empty book and call it synced.
func TestUpgradingADatabaseWithRowsBackfillsTheLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prm.db")
	db, err := commonstore.Open(path)
	if err != nil {
		t.Fatalf("commonstore.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	// The schema as it was before this migration: everything up to 005, with
	// user_version left where that leaves it, so Open has exactly 006 pending.
	for _, name := range []string{
		"migrations/001_initial.sql",
		"migrations/002_relationships.sql",
		"migrations/003_belongings.sql",
		"migrations/004_narrative.sql",
		"migrations/005_settings.sql",
	} {
		sqlText, readErr := migrationsFS.ReadFile(name)
		if readErr != nil {
			t.Fatalf("read %s: %v", name, readErr)
		}
		if _, err := db.Exec(string(sqlText)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	if _, err := db.Exec(`PRAGMA user_version = 5`); err != nil {
		t.Fatalf("set user_version: %v", err)
	}

	// Two rows written by the old build, which knows nothing about the log.
	seed := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	seed(`INSERT INTO notes (user, book, contact, title, body, emotion, pinned, created_at, updated_at)
	      VALUES (?, ?, ?, 'old', 'written before the upgrade', '', 0, 10, 10)`, userA, book, uid)
	seed(`INSERT INTO tasks (user, book, contact, title, description, due_at, completed_at, created_at, updated_at)
	      VALUES (?, ?, ?, 'older', '', NULL, NULL, 5, 5)`, userA, book, uid)

	s, err := Open(db, path)
	if err != nil {
		t.Fatalf("Open (migrating to 006): %v", err)
	}
	s.SetClock(func() time.Time { return fixedNow })

	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	if version < 6 {
		t.Fatalf("user_version = %d, want at least 6", version)
	}

	page := changesFrom(t, s, 0)
	if len(page.Changes) != 2 {
		t.Fatalf("backfilled %d entries, want 2: %+v", len(page.Changes), page.Changes)
	}
	// Oldest row first, so the backfilled order is the chronological one.
	if page.Changes[0].Kind != KindTask || page.Changes[1].Kind != KindNote {
		t.Fatalf("order = %s, %s; want task then note", page.Changes[0].Kind, page.Changes[1].Kind)
	}
	for _, c := range page.Changes {
		if c.Op != OpUpsert || c.Item == nil {
			t.Fatalf("%s/%d = %s with item %v, want an upsert with its row", c.Kind, c.ID, c.Op, c.Item)
		}
	}

	// And the counter continues from the backfill rather than colliding with it.
	fresh, err := s.CreateNote(Scope{User: userA, Book: book, Contact: uid}, NoteInput{Body: "after the upgrade"})
	if err != nil {
		t.Fatalf("CreateNote after upgrade: %v", err)
	}
	after := changesFrom(t, s, page.Next)
	if len(after.Changes) != 1 || after.Changes[0].ID != fresh.ID {
		t.Fatalf("after the upgrade the log returned %+v, want only the new note", after.Changes)
	}
	if err := requireNoDuplicateSeq(db); err != nil {
		t.Fatal(err)
	}
}

// requireNoDuplicateSeq checks the one invariant a cursor depends on: two
// entries of the same book never share a sequence number, or a page boundary
// would drop one of them.
func requireNoDuplicateSeq(db *sql.DB) error {
	var dupes int
	err := db.QueryRow(`SELECT count(*) FROM (
	    SELECT user, book, seq FROM changes GROUP BY user, book, seq HAVING count(*) > 1
	)`).Scan(&dupes)
	if err != nil {
		return fmt.Errorf("count duplicate sequences: %w", err)
	}
	if dupes > 0 {
		return fmt.Errorf("%d sequence numbers are shared by more than one entry", dupes)
	}
	return nil
}

// TestChangeLogRefusesAnIncompleteScope: an empty book would read another
// book's log or none at all, and both are worse than an error.
func TestChangeLogRefusesAnIncompleteScope(t *testing.T) {
	s := openTestStore(t)
	cases := map[string]BookScope{
		"no user": {Book: book},
		"no book": {User: userA},
	}
	for name, bs := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := s.Changes(bs, 0, 0); err == nil {
				t.Fatal("Changes accepted an incomplete scope")
			}
			if _, err := s.LatestChange(bs); err == nil {
				t.Fatal("LatestChange accepted an incomplete scope")
			}
		})
	}
}
