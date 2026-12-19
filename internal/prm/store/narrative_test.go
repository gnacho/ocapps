package store

import (
	"errors"
	"testing"
)

// TestLifeEventPartialDateValidation pins the rule the whole partial date
// exists for: SQLite normalises impossible dates silently, so the parts must be
// checked in Go. 30 February 2019 would otherwise be stored and then sort as 2
// March in the timeline, the same record disagreeing with itself.
func TestLifeEventPartialDateValidation(t *testing.T) {
	s := openTestStore(t)

	// 29 February 2020 is a real date, and the validator is what knows it.
	leap, err := s.CreateLifeEvent(scopeA(), LifeEventInput{
		Kind: "met", Title: "met", Year: 2020, Month: intp(2), Day: intp(29),
	})
	if err != nil {
		t.Fatalf("29 February 2020 was refused: %v", err)
	}
	if leap.Month == nil || *leap.Month != 2 || leap.Day == nil || *leap.Day != 29 {
		t.Fatalf("leap day not stored: %+v", leap)
	}

	// The dates SQLite would normalise, and the shapes the schema cannot
	// express, are refused on create.
	cases := []struct {
		name string
		in   LifeEventInput
	}{
		{"30 February", LifeEventInput{Kind: "met", Title: "x", Year: 2019, Month: intp(2), Day: intp(30)}},
		{"31 April", LifeEventInput{Kind: "met", Title: "x", Year: 2019, Month: intp(4), Day: intp(31)}},
		{"29 February in a common year", LifeEventInput{Kind: "met", Title: "x", Year: 2019, Month: intp(2), Day: intp(29)}},
		{"day without a month", LifeEventInput{Kind: "met", Title: "x", Year: 2019, Day: intp(15)}},
		{"year zero", LifeEventInput{Kind: "met", Title: "x", Year: 0}},
		{"month 13", LifeEventInput{Kind: "met", Title: "x", Year: 2019, Month: intp(13)}},
		{"empty title", LifeEventInput{Kind: "met", Title: "  ", Year: 2019}},
		{"unknown kind", LifeEventInput{Kind: "teleportation", Title: "x", Year: 2019}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := s.CreateLifeEvent(scopeA(), c.in); !errors.Is(err, ErrInvalid) {
				t.Fatalf("accepted %s: %v", c.name, err)
			}
		})
	}

	// The same validation runs on update, not only on create.
	for _, c := range []struct {
		name string
		in   LifeEventInput
	}{
		{"30 February", LifeEventInput{Kind: "met", Title: "met", Year: 2019, Month: intp(2), Day: intp(30)}},
		{"31 April", LifeEventInput{Kind: "met", Title: "met", Year: 2019, Month: intp(4), Day: intp(31)}},
	} {
		if _, err := s.UpdateLifeEvent(userA, leap.ID, c.in); !errors.Is(err, ErrInvalid) {
			t.Fatalf("update accepted %s: %v", c.name, err)
		}
	}

	// A year on its own is a legitimate point in history, not a date with
	// missing digits.
	yearOnly, err := s.CreateLifeEvent(scopeA(), LifeEventInput{Kind: "moved", Title: "moved", Year: 2019})
	if err != nil {
		t.Fatalf("year-only event refused: %v", err)
	}
	if yearOnly.Month != nil || yearOnly.Day != nil {
		t.Fatalf("year-only event has a month or day: %+v", yearOnly)
	}
}

// TestLifeEventKindCatalogueIsValidatedAndServed keeps the catalogue the only
// source of kinds. `other` is a real answer at the end of the list, not a
// fallback for a kind the client forgot to send.
func TestLifeEventKindCatalogueIsValidatedAndServed(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.CreateLifeEvent(scopeA(), LifeEventInput{Title: "x", Year: 2019}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing kind accepted: %v", err)
	}

	// Lower case and surrounding whitespace are normalised, so a client echoing
	// the user's typing stores a clean slug.
	e, err := s.CreateLifeEvent(scopeA(), LifeEventInput{Kind: " Moved ", Title: "moved", Year: 2019})
	if err != nil {
		t.Fatalf("CreateLifeEvent: %v", err)
	}
	if e.Kind != "moved" {
		t.Fatalf("kind = %q, want moved", e.Kind)
	}

	catalogue := LifeEventKindCatalogue()
	if len(catalogue) < 2 {
		t.Fatalf("the catalogue is empty: %+v", catalogue)
	}
	if last := catalogue[len(catalogue)-1]; last.Slug != "other" {
		t.Fatalf("the catalogue ends with %q, want other last", last.Slug)
	}
	for _, k := range catalogue[:len(catalogue)-1] {
		if k.Slug == "other" {
			t.Fatalf("other appears before the end: %+v", catalogue)
		}
	}
	if _, ok := LookupLifeEventKind("other"); !ok {
		t.Fatal("other does not resolve")
	}
}

// TestLifeEventYearOnlySortsAtStartOfYear checks the timeline instant derived
// from a partial date: an event known only as 2019 sorts at the very start of
// that year, alongside the other sources, before an event known to June 2019
// and after a note written later.
func TestLifeEventYearOnlySortsAtStartOfYear(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.CreateLifeEvent(scopeA(), LifeEventInput{Kind: "moved", Title: "year only", Year: 2019}); err != nil {
		t.Fatalf("year-only event: %v", err)
	}
	if _, err := s.CreateLifeEvent(scopeA(), LifeEventInput{Kind: "met", Title: "june", Year: 2019, Month: intp(6)}); err != nil {
		t.Fatalf("june event: %v", err)
	}
	// A note is a different source; it was written "now" (2026) and must come
	// first.
	if _, err := s.CreateNote(scopeA(), NoteInput{Body: "recent"}); err != nil {
		t.Fatalf("note: %v", err)
	}

	page, err := s.Timeline(scopeA(), nil, 0)
	if err != nil {
		t.Fatalf("Timeline: %v", err)
	}
	if len(page.Entries) != 3 {
		t.Fatalf("got %d entries, want 3", len(page.Entries))
	}
	if page.Entries[0].Kind != TimelineNote {
		t.Fatalf("first entry = %+v, want the note", page.Entries[0])
	}
	if page.Entries[1].Kind != TimelineLifeEvent || page.Entries[1].Title != "june" {
		t.Fatalf("second entry = %+v, want the June event", page.Entries[1])
	}
	if page.Entries[2].Kind != TimelineLifeEvent || page.Entries[2].Title != "year only" {
		t.Fatalf("third entry = %+v, want the year-only event", page.Entries[2])
	}
}

// TestJournalEntryCRUDAndMentions covers the journal's own rules: an entry
// needs a day, a title or a body, and its mentions are replaced wholesale on
// update and deduplicated on write.
func TestJournalEntryCRUDAndMentions(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.CreateJournalEntry(bookA(), JournalEntryInput{Year: 2020, Month: 1, Day: 1}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty entry accepted: %v", err)
	}
	if _, err := s.CreateJournalEntry(bookA(), JournalEntryInput{Title: "x", Year: 2019, Month: 2, Day: 30}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("30 February accepted: %v", err)
	}
	// A journal entry is a day, so a partial date is not enough.
	if _, err := s.CreateJournalEntry(bookA(), JournalEntryInput{Title: "x", Year: 2019}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("year-only journal entry accepted: %v", err)
	}

	created, err := s.CreateJournalEntry(bookA(), JournalEntryInput{
		Year: 2020, Month: 1, Day: 2, Title: "lunch", Body: "with Ana",
		Mentions: []string{uid, uidB, "  ", uid},
	})
	if err != nil {
		t.Fatalf("CreateJournalEntry: %v", err)
	}
	if len(created.Mentions) != 2 {
		t.Fatalf("mentions = %v, want the 2 deduplicated ones", created.Mentions)
	}

	updated, err := s.UpdateJournalEntry(userA, created.ID, JournalEntryInput{
		Year: 2020, Month: 1, Day: 2, Title: "lunch", Body: "with Luis", Mentions: []string{uidB},
	})
	if err != nil {
		t.Fatalf("UpdateJournalEntry: %v", err)
	}
	if len(updated.Mentions) != 1 || updated.Mentions[0] != uidB {
		t.Fatalf("mentions = %v, want only %s", updated.Mentions, uidB)
	}

	// Another owner cannot reach it.
	if _, err := s.GetJournalEntry(userB, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner get: %v", err)
	}

	if err := s.DeleteJournalEntry(userA, created.ID); err != nil {
		t.Fatalf("DeleteJournalEntry: %v", err)
	}
	if _, err := s.GetJournalEntry(userA, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted entry still readable: %v", err)
	}
}

// TestJournalMentionAppearsOnMentionedContactTimeline is the reason the journal
// exists: an entry surfaces on the timeline of every contact it mentions, and
// on nobody else's, without being filed twice.
func TestJournalMentionAppearsOnMentionedContactTimeline(t *testing.T) {
	s := openTestStore(t)

	entry, err := s.CreateJournalEntry(bookA(), JournalEntryInput{
		Year: 2020, Month: 5, Day: 6, Title: "lunch with Ana and Luis", Mentions: []string{uid, uidB},
	})
	if err != nil {
		t.Fatalf("CreateJournalEntry: %v", err)
	}

	// A contact that is not mentioned must not see the entry.
	unmentioned, err := s.Timeline(Scope{User: userA, Book: book, Contact: uidC}, nil, 0)
	if err != nil {
		t.Fatalf("Timeline(unmentioned): %v", err)
	}
	for _, e := range unmentioned.Entries {
		if e.Kind == TimelineJournal {
			t.Fatalf("unmentioned contact sees the journal entry: %+v", e)
		}
	}

	// Both mentioned contacts do, with the entry's title.
	for _, mentionedUID := range []string{uid, uidB} {
		page, err := s.Timeline(Scope{User: userA, Book: book, Contact: mentionedUID}, nil, 0)
		if err != nil {
			t.Fatalf("Timeline(%s): %v", mentionedUID, err)
		}
		found := false
		for _, e := range page.Entries {
			if e.Kind == TimelineJournal && e.ID == entry.ID {
				found = true
				if e.Title != "lunch with Ana and Luis" {
					t.Fatalf("journal title = %q", e.Title)
				}
			}
		}
		if !found {
			t.Fatalf("mentioned contact %s does not see the journal entry", mentionedUID)
		}
	}
}

// TestNarrativeIsCoveredByOrphansAndMove is the test phase 2 taught us to
// write: a table hanging off a contact has to be reached by the orphan scan,
// the purge and the move, and the journal mentions need the same treatment
// through their companion statements even though they carry no scope of their
// own. Dropping life_events from prmTables, or leaving the mentions out of the
// scan, the purge or the move, must fail this test.
func TestNarrativeIsCoveredByOrphansAndMove(t *testing.T) {
	s := openTestStore(t)

	// A life event on uid, and a journal entry that mentions uidB.
	if _, err := s.CreateLifeEvent(scopeA(), LifeEventInput{Kind: "moved", Title: "moved to Madrid", Year: 2019}); err != nil {
		t.Fatalf("CreateLifeEvent: %v", err)
	}
	if _, err := s.CreateJournalEntry(bookA(), JournalEntryInput{
		Year: 2020, Month: 3, Day: 4, Title: "lunch", Mentions: []string{uidB},
	}); err != nil {
		t.Fatalf("CreateJournalEntry: %v", err)
	}

	// The scan sees the event owner and the mentioned contact.
	contacts, err := s.Contacts(bookA())
	if err != nil {
		t.Fatalf("Contacts: %v", err)
	}
	seen := map[string]bool{}
	for _, c := range contacts {
		seen[c] = true
	}
	if !seen[uid] || !seen[uidB] {
		t.Fatalf("Contacts = %v, want both the event owner and the mentioned contact", contacts)
	}

	// The counters see both kinds of state.
	owner, err := s.countsOf(bookA(), uid)
	if err != nil {
		t.Fatalf("countsOf owner: %v", err)
	}
	if owner.LifeEvents != 1 {
		t.Fatalf("owner life_events = %d, want 1", owner.LifeEvents)
	}
	mentioned, err := s.countsOf(bookA(), uidB)
	if err != nil {
		t.Fatalf("countsOf mentioned: %v", err)
	}
	if mentioned.Mentions != 1 {
		t.Fatalf("mentioned mentions = %d, want 1", mentioned.Mentions)
	}

	// Moving the event owner to a new UID in the same book carries the event.
	moved := Scope{User: userA, Book: book, Contact: uidC}
	if _, err := s.MoveContact(userA, scopeA(), moved); err != nil {
		t.Fatalf("MoveContact owner: %v", err)
	}
	if got, err := s.countsOf(bookA(), uidC); err != nil || got.LifeEvents != 1 {
		t.Fatalf("moved owner life_events = %d (err %v), want 1", got.LifeEvents, err)
	}
	if got, err := s.countsOf(bookA(), uid); err != nil || got.LifeEvents != 0 {
		t.Fatalf("old owner kept life_events = %d (err %v), want 0", got.LifeEvents, err)
	}

	// Moving the mentioned contact repoints the mention within the book.
	if _, err := s.MoveContact(userA, Scope{User: userA, Book: book, Contact: uidB}, moved); err != nil {
		t.Fatalf("MoveContact mentioned: %v", err)
	}
	if got, err := s.countsOf(bookA(), uidC); err != nil || got.Mentions != 1 {
		t.Fatalf("moved contact mentions = %d (err %v), want 1", got.Mentions, err)
	}
	if got, err := s.countsOf(bookA(), uidB); err != nil || got.Mentions != 0 {
		t.Fatalf("old mentioned contact kept mentions = %d (err %v), want 0", got.Mentions, err)
	}

	// Purging the moved contact removes both the life event and the mention.
	n, err := s.PurgeContacts(bookA(), []string{uidC})
	if err != nil {
		t.Fatalf("PurgeContacts: %v", err)
	}
	if n != 2 {
		t.Fatalf("purged %d rows, want 2 (one life event + one mention)", n)
	}
}

// TestJournalMentionDiesWithItsEntry asserts what the migration claims. The
// cascade only fires while foreign_keys is on, and a mention left behind would
// be invisible: it carries no scope of its own to show up under.
func TestJournalMentionDiesWithItsEntry(t *testing.T) {
	s := openTestStore(t)
	e, err := s.CreateJournalEntry(bookA(), JournalEntryInput{
		Year: 2026, Month: 3, Day: 1, Title: "lunch", Mentions: []string{uid},
	})
	if err != nil {
		t.Fatal(err)
	}
	var before int
	if err := s.db.QueryRow(`SELECT count(*) FROM journal_mentions WHERE entry_id = ?`, e.ID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if before != 1 {
		t.Fatalf("mentions before the delete = %d, want 1", before)
	}
	if err := s.DeleteJournalEntry(userA, e.ID); err != nil {
		t.Fatal(err)
	}
	var after int
	if err := s.db.QueryRow(`SELECT count(*) FROM journal_mentions WHERE entry_id = ?`, e.ID).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != 0 {
		t.Fatalf("%d mentions survived their entry: the cascade did not fire", after)
	}
}

// TestMoveContactOntoAnAlreadyMentionedContact covers merging one contact into
// another that the same journal entry already mentions. The mention key is
// (entry_id, contact), so a plain UPDATE asks the table to hold the same
// mention twice and fails the entire move with a UNIQUE violation, taking every
// other table of the move down with it. The two mentions are the same person
// now, so they collapse into one.
func TestMoveContactOntoAnAlreadyMentionedContact(t *testing.T) {
	s := openTestStore(t)
	const other = "urn:uuid:bbbbbbbb-0000-0000-0000-000000000002"
	e, err := s.CreateJournalEntry(bookA(), JournalEntryInput{
		Year: 2026, Month: 3, Day: 1, Title: "lunch with both", Mentions: []string{uid, other},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.MoveContact(userA,
		Scope{User: userA, Book: book, Contact: uid},
		Scope{User: userA, Book: book, Contact: other}); err != nil {
		t.Fatalf("moving onto an already mentioned contact: %v", err)
	}
	var stale int
	if err := s.db.QueryRow(
		`SELECT count(*) FROM journal_mentions WHERE entry_id = ? AND contact = ?`, e.ID, uid).Scan(&stale); err != nil {
		t.Fatal(err)
	}
	if stale != 0 {
		t.Errorf("%d mentions still name the contact that was moved away", stale)
	}
	var left int
	if err := s.db.QueryRow(`SELECT count(*) FROM journal_mentions WHERE entry_id = ?`, e.ID).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 1 {
		t.Errorf("mentions left = %d, want the two collapsed into one", left)
	}
	// The entry itself survives: it is scoped to the book, not to a person.
	if _, err := s.GetJournalEntry(userA, e.ID); err != nil {
		t.Errorf("the entry did not survive the move: %v", err)
	}
}

// TestNarrativeCountsInTheSummary covers the counters the list view reads. A
// counter is the kind of thing that breaks quietly: a wrong GROUP BY or a
// mention counted through the wrong scope shows a plausible number instead of
// an error.
func TestNarrativeCountsInTheSummary(t *testing.T) {
	s := openTestStore(t)
	for _, y := range []int{2019, 2021} {
		if _, err := s.CreateLifeEvent(scopeA(), LifeEventInput{
			Kind: EventKindMoved, Title: "moved", Year: y,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.CreateJournalEntry(bookA(), JournalEntryInput{
		Year: 2026, Month: 3, Day: 1, Title: "lunch", Mentions: []string{uid},
	}); err != nil {
		t.Fatal(err)
	}
	// An entry that mentions nobody must not count for anyone.
	if _, err := s.CreateJournalEntry(bookA(), JournalEntryInput{
		Year: 2026, Month: 3, Day: 2, Title: "quiet day",
	}); err != nil {
		t.Fatal(err)
	}

	sum, err := s.Summary(bookA())
	if err != nil {
		t.Fatal(err)
	}
	found, ok := sum.Contacts[uid]
	if !ok {
		t.Fatalf("the contact is missing from the summary: %+v", sum.Contacts)
	}
	if found.LifeEvents != 2 {
		t.Errorf("life events = %d, want 2", found.LifeEvents)
	}
	if found.Mentions != 1 {
		t.Errorf("mentions = %d, want 1", found.Mentions)
	}

	// Another owner sees none of it, which is the point of the user column.
	other, err := s.Summary(BookScope{User: userB, Book: book})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range other.Contacts {
		if c.LifeEvents != 0 || c.Mentions != 0 {
			t.Errorf("another owner sees %d life events and %d mentions", c.LifeEvents, c.Mentions)
		}
	}
}
