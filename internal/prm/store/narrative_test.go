package store

import (
	"errors"
	"testing"
)

// The other two people in this phase's tests. `uid` from store_test.go is the
// contact whose page everything is read from.
const (
	uid2 = "urn:uuid:aaaaaaaa-2222-3333-4444-555555555555"
	uid3 = "urn:uuid:bbbbbbbb-2222-3333-4444-555555555555"
)

// wedding is the event every shared-semantics test starts from: one row, two
// people from the address book and one guest who has no contact sheet.
func wedding() LifeEventInput {
	return LifeEventInput{
		Type:  "married",
		Title: "The wedding",
		Place: "a ballroom in Manhattan",
		Date:  EventDate{Year: 2010, Month: intp(5), Day: intp(15)},
		Participants: []ParticipantInput{
			{Contact: uid},
			{Contact: uid2, Role: "best man"},
			{Name: "Joey", Role: "officiant"},
		},
	}
}

// TestLifeEventIsOneRowSeenFromEveryParticipant is the whole reason phase 4
// does not follow phase 1's shape. Two people who were at the same wedding must
// read the same row, with the same id, or everything below falls apart.
func TestLifeEventIsOneRowSeenFromEveryParticipant(t *testing.T) {
	s := openTestStore(t)

	created, err := s.CreateLifeEvent(bookA(), wedding())
	if err != nil {
		t.Fatalf("CreateLifeEvent: %v", err)
	}

	mine, err := s.ListLifeEvents(bookA(), uid)
	if err != nil {
		t.Fatalf("ListLifeEvents(uid): %v", err)
	}
	theirs, err := s.ListLifeEvents(bookA(), uid2)
	if err != nil {
		t.Fatalf("ListLifeEvents(uid2): %v", err)
	}
	if len(mine) != 1 || len(theirs) != 1 {
		t.Fatalf("got %d and %d events, want one each", len(mine), len(theirs))
	}
	if mine[0].ID != theirs[0].ID || mine[0].ID != created.ID {
		t.Fatalf("ids %d, %d and %d differ: the event was copied, not shared",
			created.ID, mine[0].ID, theirs[0].ID)
	}

	// Both read the full guest list, including the one who is not in the book.
	if len(mine[0].Participants) != 3 {
		t.Fatalf("participants = %d, want 3", len(mine[0].Participants))
	}
	var plain int
	for _, p := range mine[0].Participants {
		if p.Contact == "" && p.Name == "" {
			t.Fatalf("a participant has neither contact nor name: %+v", p)
		}
		if p.Contact == "" {
			plain++
		}
	}
	if plain != 1 {
		t.Fatalf("free text participants = %d, want the one guest with no vCard", plain)
	}

	// The guest with no vCard has no page, so they cannot be used as a filter.
	none, err := s.ListLifeEvents(bookA(), "Joey")
	if err != nil {
		t.Fatalf("ListLifeEvents(name): %v", err)
	}
	if len(none) != 0 {
		t.Fatalf("a free text name matched %d events as if it were a UID", len(none))
	}
}

// TestEditingALifeEventEditsItForEverybody is the payoff of the shared row: a
// date corrected from one page is corrected on the other, with no second write.
func TestEditingALifeEventEditsItForEverybody(t *testing.T) {
	s := openTestStore(t)

	created, err := s.CreateLifeEvent(bookA(), wedding())
	if err != nil {
		t.Fatalf("CreateLifeEvent: %v", err)
	}

	in := wedding()
	in.Date = EventDate{Year: 2010, Month: intp(5), Day: intp(16)}
	if _, err := s.UpdateLifeEvent(userA, created.ID, in); err != nil {
		t.Fatalf("UpdateLifeEvent: %v", err)
	}

	for _, who := range []string{uid, uid2} {
		list, err := s.ListLifeEvents(bookA(), who)
		if err != nil {
			t.Fatalf("ListLifeEvents(%s): %v", who, err)
		}
		if len(list) != 1 {
			t.Fatalf("%s sees %d events, want 1", who, len(list))
		}
		if got := list[0].Date.Day; got == nil || *got != 16 {
			t.Fatalf("%s still reads day %v: the correction did not reach them", who, got)
		}
	}
}

// TestDeletingALifeEventRemovesItFromEverybodyAndSaysSo pins both halves of the
// surprising part of this model. The deletion is total, and the caller is told
// who it touched so it can warn before asking and refresh afterwards.
func TestDeletingALifeEventRemovesItFromEverybodyAndSaysSo(t *testing.T) {
	s := openTestStore(t)

	created, err := s.CreateLifeEvent(bookA(), wedding())
	if err != nil {
		t.Fatalf("CreateLifeEvent: %v", err)
	}

	people, err := s.DeleteLifeEvent(userA, created.ID)
	if err != nil {
		t.Fatalf("DeleteLifeEvent: %v", err)
	}
	if len(people) != 3 {
		t.Fatalf("delete reported %d participants, want the 3 it removed it from", len(people))
	}

	for _, who := range []string{uid, uid2} {
		list, err := s.ListLifeEvents(bookA(), who)
		if err != nil {
			t.Fatalf("ListLifeEvents(%s): %v", who, err)
		}
		if len(list) != 0 {
			t.Fatalf("%s still has %d events after the shared one was deleted", who, len(list))
		}
	}
	// The child rows go too: a participant of an event that no longer exists
	// would be counted by the orphan scan forever.
	var left int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM life_event_participants`).Scan(&left); err != nil {
		t.Fatalf("count participants: %v", err)
	}
	if left != 0 {
		t.Fatalf("%d participant rows survived their event", left)
	}
	if _, err := s.DeleteLifeEvent(userA, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v, want ErrNotFound", err)
	}
}

// TestUpdateReplacesTheGuestListWithoutKillingTheEvent covers the other side of
// "the list is one fact": dropping somebody is an update of the event, not a
// deletion of it.
func TestUpdateReplacesTheGuestListWithoutKillingTheEvent(t *testing.T) {
	s := openTestStore(t)

	created, err := s.CreateLifeEvent(bookA(), wedding())
	if err != nil {
		t.Fatalf("CreateLifeEvent: %v", err)
	}

	in := wedding()
	in.Participants = []ParticipantInput{{Contact: uid}}
	updated, err := s.UpdateLifeEvent(userA, created.ID, in)
	if err != nil {
		t.Fatalf("UpdateLifeEvent: %v", err)
	}
	if len(updated.Participants) != 1 {
		t.Fatalf("participants = %d, want the single one the update listed", len(updated.Participants))
	}

	gone, err := s.ListLifeEvents(bookA(), uid2)
	if err != nil {
		t.Fatalf("ListLifeEvents(uid2): %v", err)
	}
	if len(gone) != 0 {
		t.Fatalf("the dropped guest still reads the event")
	}
	stays, err := s.ListLifeEvents(bookA(), uid)
	if err != nil {
		t.Fatalf("ListLifeEvents(uid): %v", err)
	}
	if len(stays) != 1 {
		t.Fatalf("the event died with the guest list: %d events left", len(stays))
	}
}

// TestLifeEventNeedsSomebodyAtIt refuses the row that would be reachable only
// by its id: an event with no participants is on nobody's timeline.
func TestLifeEventNeedsSomebodyAtIt(t *testing.T) {
	s := openTestStore(t)

	in := wedding()
	in.Participants = nil
	if _, err := s.CreateLifeEvent(bookA(), in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an event with nobody at it was accepted: %v", err)
	}

	created, err := s.CreateLifeEvent(bookA(), wedding())
	if err != nil {
		t.Fatalf("CreateLifeEvent: %v", err)
	}
	empty := wedding()
	empty.Participants = []ParticipantInput{}
	if _, err := s.UpdateLifeEvent(userA, created.ID, empty); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an update emptied the guest list: %v", err)
	}
	// And the event is still intact, not half updated.
	again, err := s.GetLifeEvent(userA, created.ID)
	if err != nil {
		t.Fatalf("GetLifeEvent: %v", err)
	}
	if len(again.Participants) != 3 {
		t.Fatalf("participants = %d after a refused update, want the original 3", len(again.Participants))
	}
}

// TestParticipantIsNamedOneWayOrTheOther pins the compromise relationships
// already make, plus the duplicate the unique index exists for.
func TestParticipantIsNamedOneWayOrTheOther(t *testing.T) {
	s := openTestStore(t)

	cases := map[string][]ParticipantInput{
		"neither a contact nor a name": {{Role: "guest"}},
		"both at once":                 {{Contact: uid, Name: "Ross"}},
		"the same contact twice":       {{Contact: uid}, {Contact: uid, Role: "groom"}},
	}
	for name, people := range cases {
		in := wedding()
		in.Participants = people
		if _, err := s.CreateLifeEvent(bookA(), in); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s was accepted: %v", name, err)
		}
	}

	// Two different people with no vCard are not duplicates, even though
	// neither has a UID to tell them apart by.
	in := wedding()
	in.Participants = []ParticipantInput{{Name: "Joey"}, {Name: "Janice"}}
	if _, err := s.CreateLifeEvent(bookA(), in); err != nil {
		t.Fatalf("two unrelated free text guests were refused: %v", err)
	}
}

// TestLifeEventDateNeedsAYearAndNothingElse is the inversion of the pet rule,
// and the reason there are two date types in this module.
func TestLifeEventDateNeedsAYearAndNothingElse(t *testing.T) {
	s := openTestStore(t)

	withDate := func(d EventDate) LifeEventInput {
		in := wedding()
		in.Date = d
		return in
	}

	// A year on its own: "they moved in 2011", which is most of what anybody
	// remembers about a move.
	moved, err := s.CreateLifeEvent(bookA(), withDate(EventDate{Year: 2011}))
	if err != nil {
		t.Fatalf("a year with no month was refused: %v", err)
	}
	if moved.Date.Month != nil || moved.Date.Day != nil {
		t.Fatalf("month/day invented: %+v", moved.Date)
	}
	// A month with no day, which a pet's birthday cannot have.
	if _, err := s.CreateLifeEvent(bookA(), withDate(EventDate{Year: 2011, Month: intp(3)})); err != nil {
		t.Fatalf("a month with no day was refused: %v", err)
	}

	bad := map[string]EventDate{
		"no year at all":          {Month: intp(3), Day: intp(2)},
		"a day with no month":     {Year: 2011, Day: intp(2)},
		"a month out of range":    {Year: 2011, Month: intp(13), Day: intp(1)},
		"29 February of 2023":     {Year: 2023, Month: intp(2), Day: intp(29)},
		"a year outside the dial": {Year: 12026, Month: intp(1), Day: intp(1)},
	}
	for name, d := range bad {
		if _, err := s.CreateLifeEvent(bookA(), withDate(d)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s was accepted: %v", name, err)
		}
	}
	// 29 February of a leap year is a date, and an event can fall on it.
	if _, err := s.CreateLifeEvent(bookA(), withDate(EventDate{Year: 2024, Month: intp(2), Day: intp(29)})); err != nil {
		t.Fatalf("29 February 2024 was refused: %v", err)
	}
}

// TestLifeEventsAreOrderedByTheirDateNotByWhenTheyWereWritten also pins what
// the derived sort key is for: a partial date sorts at the start of its period,
// so an event known only by its year does not jump above a dated one in it.
func TestLifeEventsAreOrderedByTheirDateNotByWhenTheyWereWritten(t *testing.T) {
	s := openTestStore(t)

	type seed struct {
		title string
		date  EventDate
	}
	// Written in an order that has nothing to do with when they happened,
	// which is how anybody fills in a history.
	for _, sd := range []seed{
		{"moved", EventDate{Year: 2011}},
		{"wedding", EventDate{Year: 2010, Month: intp(5), Day: intp(15)}},
		{"new job", EventDate{Year: 2011, Month: intp(6), Day: intp(1)}},
	} {
		in := wedding()
		in.Title, in.Date = sd.title, sd.date
		in.Participants = []ParticipantInput{{Contact: uid}}
		if _, err := s.CreateLifeEvent(bookA(), in); err != nil {
			t.Fatalf("CreateLifeEvent(%s): %v", sd.title, err)
		}
	}

	list, err := s.ListLifeEvents(bookA(), uid)
	if err != nil {
		t.Fatalf("ListLifeEvents: %v", err)
	}
	got := make([]string, 0, len(list))
	for _, e := range list {
		got = append(got, e.Title)
	}
	want := []string{"new job", "moved", "wedding"}
	for i := range want {
		if i >= len(got) || got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}

// TestUnknownLifeEventTypeIsRefused keeps a client from inventing a vocabulary
// no other client can label.
func TestUnknownLifeEventTypeIsRefused(t *testing.T) {
	s := openTestStore(t)

	in := wedding()
	in.Type = "bar_mitzvah"
	if _, err := s.CreateLifeEvent(bookA(), in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an unknown type was accepted: %v", err)
	}
	in.Type = ""
	if _, err := s.CreateLifeEvent(bookA(), in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an empty type was accepted: %v", err)
	}
	// Mixed case is what a client sends when it echoes a slug from a URL.
	in.Type = "Married"
	created, err := s.CreateLifeEvent(bookA(), in)
	if err != nil {
		t.Fatalf("a mixed case slug was refused: %v", err)
	}
	if created.Type != "married" {
		t.Fatalf("type = %q, want it normalised", created.Type)
	}
}

// TestLifeEventCatalogueIsGroupedInAFixedOrder pins the contract the client
// renders sections from. Alphabetical order of the slugs is a different order,
// and the labels are translated, so the order cannot come from them.
func TestLifeEventCatalogueIsGroupedInAFixedOrder(t *testing.T) {
	cat := LifeEventTypeCatalogue()
	if len(cat) == 0 {
		t.Fatal("the catalogue is empty")
	}

	seen := map[string]bool{}
	var groups []string
	for _, t := range cat {
		if !seen[t.Group] {
			seen[t.Group] = true
			groups = append(groups, t.Group)
		}
	}
	want := []string{
		EventGroupWork, EventGroupHome, EventGroupFamily,
		EventGroupHealth, EventGroupEducation, EventGroupTravel, EventGroupOther,
	}
	if len(groups) != len(want) {
		t.Fatalf("groups = %v, want %v", groups, want)
	}
	for i := range want {
		if groups[i] != want[i] {
			t.Fatalf("groups = %v, want %v", groups, want)
		}
	}
	// A group whose entries are not contiguous means the catalogue was sorted
	// by slug without its group, which scatters the sections in the UI.
	at := map[string]int{}
	for i, g := range groups {
		at[g] = i
	}
	prev := -1
	for _, e := range cat {
		if i := at[e.Group]; i < prev {
			t.Fatalf("group %q reappears after a later one: the sections are interleaved", e.Group)
		} else {
			prev = i
		}
	}
	// Inside a group the order is alphabetical by slug, so the list is stable
	// across builds rather than following map iteration order.
	for i := 1; i < len(cat); i++ {
		if cat[i].Group == cat[i-1].Group && cat[i].Slug < cat[i-1].Slug {
			t.Fatalf("%q comes after %q inside %q", cat[i].Slug, cat[i-1].Slug, cat[i].Group)
		}
	}
	if _, ok := LookupLifeEventType(EventTypeOther); !ok {
		t.Fatal("the catalogue has no entry for an event that is none of the others")
	}
}

// --- Journal ----------------------------------------------------------------

func entry(over ...func(*JournalInput)) JournalInput {
	in := JournalInput{
		Date:  DayDate{Year: 2026, Month: 3, Day: 14},
		Title: "A good Saturday",
		Body:  "We walked up the hill.",
	}
	for _, f := range over {
		f(&in)
	}
	return in
}

// TestJournalEntryBelongsToADayAndNotToAnybody is the difference between the
// journal and a note, which is the question this phase had to answer before
// adding a table.
func TestJournalEntryBelongsToADayAndNotToAnybody(t *testing.T) {
	s := openTestStore(t)

	alone, err := s.CreateJournalEntry(bookA(), entry())
	if err != nil {
		t.Fatalf("an entry mentioning nobody was refused: %v", err)
	}
	if len(alone.Mentions) != 0 {
		t.Fatalf("mentions = %v, want none", alone.Mentions)
	}

	all, err := s.ListJournalEntries(bookA(), JournalFilter{})
	if err != nil {
		t.Fatalf("ListJournalEntries: %v", err)
	}
	if len(all) != 1 {
		t.Fatalf("the book has %d entries, want the one just written", len(all))
	}
	// It is in the book's journal and on nobody's page.
	mine, err := s.ListJournalEntries(bookA(), JournalFilter{Contact: uid})
	if err != nil {
		t.Fatalf("ListJournalEntries(contact): %v", err)
	}
	if len(mine) != 0 {
		t.Fatalf("an entry that mentions nobody reached a contact's page")
	}
}

// TestJournalMentionsReachTheContactsPage is the other half: an entry that
// names somebody is part of their history.
func TestJournalMentionsReachTheContactsPage(t *testing.T) {
	s := openTestStore(t)

	written, err := s.CreateJournalEntry(bookA(), entry(func(in *JournalInput) {
		// Repeated and blank mentions are interface slips, not statements:
		// they are dropped rather than made into an error that loses what was
		// written.
		in.Mentions = []string{uid, " ", uid, uid2}
	}))
	if err != nil {
		t.Fatalf("CreateJournalEntry: %v", err)
	}
	if len(written.Mentions) != 2 {
		t.Fatalf("mentions = %v, want the two distinct ones", written.Mentions)
	}

	for _, who := range []string{uid, uid2} {
		list, err := s.ListJournalEntries(bookA(), JournalFilter{Contact: who})
		if err != nil {
			t.Fatalf("ListJournalEntries(%s): %v", who, err)
		}
		if len(list) != 1 {
			t.Fatalf("%s sees %d entries, want 1", who, len(list))
		}
	}
	none, err := s.ListJournalEntries(bookA(), JournalFilter{Contact: uid3})
	if err != nil {
		t.Fatalf("ListJournalEntries(uid3): %v", err)
	}
	if len(none) != 0 {
		t.Fatalf("an entry reached a contact it does not mention")
	}
}

// TestJournalEntryNeedsAWholeDayAndSomethingWrittenInIt.
func TestJournalEntryNeedsAWholeDayAndSomethingWrittenInIt(t *testing.T) {
	s := openTestStore(t)

	bad := map[string]JournalInput{
		"no date":            entry(func(in *JournalInput) { in.Date = DayDate{} }),
		"a month and a year": entry(func(in *JournalInput) { in.Date = DayDate{Year: 2026, Month: 3} }),
		"31 February":        entry(func(in *JournalInput) { in.Date = DayDate{Year: 2026, Month: 2, Day: 31} }),
		"nothing written":    entry(func(in *JournalInput) { in.Title, in.Body = "", "   " }),
		"an unknown mood":    entry(func(in *JournalInput) { in.Mood = "fine" }),
	}
	for name, in := range bad {
		if _, err := s.CreateJournalEntry(bookA(), in); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s was accepted: %v", name, err)
		}
	}

	// A body with no title is a diary entry. A title with no body is a day
	// worth marking. Both are entries.
	if _, err := s.CreateJournalEntry(bookA(), entry(func(in *JournalInput) { in.Title = "" })); err != nil {
		t.Fatalf("an untitled entry was refused: %v", err)
	}
	if _, err := s.CreateJournalEntry(bookA(), entry(func(in *JournalInput) { in.Body = "" })); err != nil {
		t.Fatalf("an entry that is only a title was refused: %v", err)
	}
}

// TestJournalMoodIsOptionalAndNeverGuessed: an entry written without a mood
// must not be filed as "ok", which is an answer its writer did not give.
func TestJournalMoodIsOptionalAndNeverGuessed(t *testing.T) {
	s := openTestStore(t)

	silent, err := s.CreateJournalEntry(bookA(), entry())
	if err != nil {
		t.Fatalf("CreateJournalEntry: %v", err)
	}
	if silent.Mood != "" {
		t.Fatalf("mood = %q, want it left unanswered", silent.Mood)
	}

	happy, err := s.CreateJournalEntry(bookA(), entry(func(in *JournalInput) { in.Mood = "GREAT" }))
	if err != nil {
		t.Fatalf("CreateJournalEntry with a mood: %v", err)
	}
	if happy.Mood != "great" {
		t.Fatalf("mood = %q, want it normalised to great", happy.Mood)
	}

	// And it can be taken back off, rather than being stuck once given.
	cleared, err := s.UpdateJournalEntry(userA, happy.ID, entry())
	if err != nil {
		t.Fatalf("UpdateJournalEntry: %v", err)
	}
	if cleared.Mood != "" {
		t.Fatalf("mood = %q after being cleared", cleared.Mood)
	}
}

// TestJournalSearchLooksForTextAndNotForWildcards. A diary is written by a
// person, so it contains percent signs and underscores.
func TestJournalSearchLooksForTextAndNotForWildcards(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.CreateJournalEntry(bookA(), entry(func(in *JournalInput) {
		in.Title, in.Body = "The rate went to 100% today", ""
	})); err != nil {
		t.Fatalf("CreateJournalEntry: %v", err)
	}
	if _, err := s.CreateJournalEntry(bookA(), entry(func(in *JournalInput) {
		in.Date, in.Title, in.Body = DayDate{Year: 2026, Month: 3, Day: 15}, "A quiet day", "Nothing happened."
	})); err != nil {
		t.Fatalf("CreateJournalEntry: %v", err)
	}

	hits, err := s.ListJournalEntries(bookA(), JournalFilter{Query: "100%"})
	if err != nil {
		t.Fatalf("ListJournalEntries(q): %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("searching for 100%% matched %d entries, want the one that says it", len(hits))
	}
	// The body is searched too, not only the title.
	body, err := s.ListJournalEntries(bookA(), JournalFilter{Query: "nothing happened"})
	if err != nil {
		t.Fatalf("ListJournalEntries(body): %v", err)
	}
	if len(body) != 1 {
		t.Fatalf("a phrase in the body matched %d entries", len(body))
	}
}

// TestJournalPeriodsSayWhereTheEntriesAre is why a listing does not report a
// total: the periods answer that before a single entry is read.
func TestJournalPeriodsSayWhereTheEntriesAre(t *testing.T) {
	s := openTestStore(t)

	for _, d := range []DayDate{
		{Year: 2024, Month: 1, Day: 2},
		{Year: 2026, Month: 3, Day: 14},
		{Year: 2026, Month: 7, Day: 1},
	} {
		if _, err := s.CreateJournalEntry(bookA(), entry(func(in *JournalInput) { in.Date = d })); err != nil {
			t.Fatalf("CreateJournalEntry: %v", err)
		}
	}

	periods, err := s.JournalPeriods(bookA())
	if err != nil {
		t.Fatalf("JournalPeriods: %v", err)
	}
	if len(periods) != 2 {
		t.Fatalf("periods = %+v, want one per year holding entries", periods)
	}
	if periods[0].Year != 2026 || periods[0].Entries != 2 {
		t.Fatalf("first period = %+v, want 2026 with 2 entries, newest first", periods[0])
	}
	if periods[1].Year != 2024 || periods[1].Entries != 1 {
		t.Fatalf("second period = %+v, want 2024 with 1", periods[1])
	}

	// The year filter answers the period the list offers.
	only, err := s.ListJournalEntries(bookA(), JournalFilter{Year: 2026})
	if err != nil {
		t.Fatalf("ListJournalEntries(year): %v", err)
	}
	if len(only) != 2 {
		t.Fatalf("the 2026 period returned %d entries, want 2", len(only))
	}
	// A month with no year is ignored rather than answered: "every March" is a
	// question this view does not ask.
	anyMarch, err := s.ListJournalEntries(bookA(), JournalFilter{Month: 3})
	if err != nil {
		t.Fatalf("ListJournalEntries(month): %v", err)
	}
	if len(anyMarch) != 3 {
		t.Fatalf("a month with no year filtered to %d entries, want all 3", len(anyMarch))
	}
}

// --- The views the other phases already had ---------------------------------

// TestNarrativeReachesTheTimeline checks both new sources where they are
// actually read: merged into the history of a contact, in date order with
// everything else.
func TestNarrativeReachesTheTimeline(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.CreateLifeEvent(bookA(), wedding()); err != nil {
		t.Fatalf("CreateLifeEvent: %v", err)
	}
	if _, err := s.CreateJournalEntry(bookA(), entry(func(in *JournalInput) {
		in.Mentions = []string{uid}
	})); err != nil {
		t.Fatalf("CreateJournalEntry: %v", err)
	}
	if _, err := s.CreateJournalEntry(bookA(), entry(func(in *JournalInput) {
		in.Title = "Not about anybody"
	})); err != nil {
		t.Fatalf("CreateJournalEntry: %v", err)
	}

	page, err := s.Timeline(scopeA(), nil, 0)
	if err != nil {
		t.Fatalf("Timeline: %v", err)
	}
	kinds := map[string]int{}
	for _, e := range page.Entries {
		kinds[e.Kind]++
	}
	if kinds[TimelineLifeEvent] != 1 {
		t.Fatalf("life events on the timeline = %d, want 1", kinds[TimelineLifeEvent])
	}
	if kinds[TimelineJournal] != 1 {
		t.Fatalf("journal entries on the timeline = %d, want only the one that mentions them",
			kinds[TimelineJournal])
	}
	// The 2026 entry is newer than the 2010 wedding, and the order is by when
	// things happened rather than by when they were typed.
	if len(page.Entries) < 2 || page.Entries[0].Kind != TimelineJournal {
		t.Fatalf("timeline = %+v, want the 2026 entry first", page.Entries)
	}
	// The life event carries its type, which is what the client labels it by
	// when the event has no title of its own.
	for _, e := range page.Entries {
		if e.Kind == TimelineLifeEvent && e.Meta != "married" {
			t.Fatalf("life event meta = %q, want its type slug", e.Meta)
		}
	}

	// A contact who was at the wedding but is in no journal entry.
	other, err := s.Timeline(Scope{User: userA, Book: book, Contact: uid2}, nil, 0)
	if err != nil {
		t.Fatalf("Timeline(uid2): %v", err)
	}
	if len(other.Entries) != 1 || other.Entries[0].Kind != TimelineLifeEvent {
		t.Fatalf("uid2 timeline = %+v, want the shared wedding and nothing else", other.Entries)
	}
}

// TestNarrativeReachesTheSummary pins the counts the panel badges read.
func TestNarrativeReachesTheSummary(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.CreateLifeEvent(bookA(), wedding()); err != nil {
		t.Fatalf("CreateLifeEvent: %v", err)
	}
	// Two entries about the same contact, so the badge has to be a count and
	// not "there is at least one".
	for _, d := range []DayDate{{Year: 2026, Month: 3, Day: 14}, {Year: 2026, Month: 3, Day: 15}} {
		if _, err := s.CreateJournalEntry(bookA(), entry(func(in *JournalInput) {
			in.Date, in.Mentions = d, []string{uid}
		})); err != nil {
			t.Fatalf("CreateJournalEntry: %v", err)
		}
	}
	// And a second event, so the same holds for the other badge.
	second := wedding()
	second.Type, second.Title = "moved", "They moved"
	second.Date = EventDate{Year: 2012}
	if _, err := s.CreateLifeEvent(bookA(), second); err != nil {
		t.Fatalf("CreateLifeEvent: %v", err)
	}

	sum, err := s.Summary(bookA())
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	mine := sum.Contacts[uid]
	if mine == nil {
		t.Fatal("the contact has no summary entry at all")
	}
	if mine.LifeEvents != 2 || mine.JournalEntries != 2 {
		t.Fatalf("summary = %+v, want two life events and two journal entries", mine)
	}
	// The event counts once for each person at it: it is one event, in two
	// histories.
	theirs := sum.Contacts[uid2]
	if theirs == nil || theirs.LifeEvents != 2 {
		t.Fatalf("the other participant's summary = %+v, want the shared events", theirs)
	}
	if theirs != nil && theirs.JournalEntries != 0 {
		t.Fatalf("a journal entry was counted for a contact it does not mention")
	}
}

// TestOrphanScanSeesParticipantsAndMentions. A UID deleted from CardDAV by a
// phone leaves these pointing at nothing, exactly like a note does.
func TestOrphanScanSeesParticipantsAndMentions(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.CreateLifeEvent(bookA(), wedding()); err != nil {
		t.Fatalf("CreateLifeEvent: %v", err)
	}
	if _, err := s.CreateJournalEntry(bookA(), entry(func(in *JournalInput) {
		in.Mentions = []string{uid2}
	})); err != nil {
		t.Fatalf("CreateJournalEntry: %v", err)
	}

	// uid2 was at the wedding and is mentioned in an entry, and has nothing
	// else: without the child tables in the scan, this contact is invisible.
	contacts, err := s.Contacts(bookA())
	if err != nil {
		t.Fatalf("Contacts: %v", err)
	}
	var found bool
	for _, c := range contacts {
		if c == uid2 {
			found = true
		}
	}
	if !found {
		t.Fatalf("contacts = %v, want the one known only as a participant", contacts)
	}

	orphans, err := s.Orphans(bookA(), []string{uid})
	if err != nil {
		t.Fatalf("Orphans: %v", err)
	}
	if len(orphans) != 1 || orphans[0].Contact != uid2 {
		t.Fatalf("orphans = %+v, want the deleted participant", orphans)
	}
	if orphans[0].LifeEvents != 1 || orphans[0].JournalMentions != 1 {
		t.Fatalf("orphan counts = %+v, want one of each", orphans[0])
	}
}

// TestPurgeRemovesAGuestButNotTheWeddingAndNeverTheDiary is the asymmetry
// between the two child tables, and the one place where getting it wrong
// destroys something the user wrote.
func TestPurgeRemovesAGuestButNotTheWeddingAndNeverTheDiary(t *testing.T) {
	s := openTestStore(t)

	shared, err := s.CreateLifeEvent(bookA(), wedding())
	if err != nil {
		t.Fatalf("CreateLifeEvent: %v", err)
	}
	solo := wedding()
	solo.Title, solo.Participants = "A surgery", []ParticipantInput{{Contact: uid2}}
	solo.Type = "surgery"
	onlyTheirs, err := s.CreateLifeEvent(bookA(), solo)
	if err != nil {
		t.Fatalf("CreateLifeEvent(solo): %v", err)
	}
	diary, err := s.CreateJournalEntry(bookA(), entry(func(in *JournalInput) {
		in.Mentions = []string{uid2}
	}))
	if err != nil {
		t.Fatalf("CreateJournalEntry: %v", err)
	}

	if _, err := s.PurgeContacts(bookA(), []string{uid2}); err != nil {
		t.Fatalf("PurgeContacts: %v", err)
	}

	// The wedding still happened, with one fewer name on the guest list.
	still, err := s.GetLifeEvent(userA, shared.ID)
	if err != nil {
		t.Fatalf("the shared event died with one of its guests: %v", err)
	}
	for _, p := range still.Participants {
		if p.Contact == uid2 {
			t.Fatalf("the purged contact is still a participant")
		}
	}
	if len(still.Participants) != 2 {
		t.Fatalf("participants = %d, want the 2 who are left", len(still.Participants))
	}

	// The event that was only theirs is unreachable from every page, so it
	// goes with them rather than lingering with an empty guest list.
	if _, err := s.GetLifeEvent(userA, onlyTheirs.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an event with nobody left at it survived the purge: %v", err)
	}

	// The diary entry is somebody's writing about a day. It loses the link and
	// keeps the text.
	kept, err := s.GetJournalEntry(userA, diary.ID)
	if err != nil {
		t.Fatalf("a journal entry was deleted because the person it named was: %v", err)
	}
	if len(kept.Mentions) != 0 {
		t.Fatalf("mentions = %v, want the dangling one removed", kept.Mentions)
	}
}

// TestMoveContactTakesTheNarrativeAlongWithinABook, and leaves it behind across
// books, for the reason relationships do: the parent row belongs to the vault
// the event happened in.
func TestMoveContactTakesTheNarrativeAlongWithinABook(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.CreateLifeEvent(bookA(), wedding()); err != nil {
		t.Fatalf("CreateLifeEvent: %v", err)
	}
	if _, err := s.CreateJournalEntry(bookA(), entry(func(in *JournalInput) {
		in.Mentions = []string{uid}
	})); err != nil {
		t.Fatalf("CreateJournalEntry: %v", err)
	}

	from := Scope{Book: book, Contact: uid}
	to := Scope{Book: book, Contact: uid3}
	if _, err := s.MoveContact(userA, from, to); err != nil {
		t.Fatalf("MoveContact: %v", err)
	}

	gone, err := s.ListLifeEvents(bookA(), uid)
	if err != nil {
		t.Fatalf("ListLifeEvents(old uid): %v", err)
	}
	if len(gone) != 0 {
		t.Fatalf("the old UID still reads %d events", len(gone))
	}
	moved, err := s.ListLifeEvents(bookA(), uid3)
	if err != nil {
		t.Fatalf("ListLifeEvents(new uid): %v", err)
	}
	if len(moved) != 1 {
		t.Fatalf("the new UID reads %d events, want the one that travelled", len(moved))
	}
	entries, err := s.ListJournalEntries(bookA(), JournalFilter{Contact: uid3})
	if err != nil {
		t.Fatalf("ListJournalEntries(new uid): %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("the mention did not follow the contact: %d entries", len(entries))
	}
}

// TestMovingOntoSomebodyAlreadyAtTheEventDoesNotFail is the unique index
// talking: the move is a rename, and renaming A to B when B is already at the
// wedding must leave one B there rather than failing the whole move.
func TestMovingOntoSomebodyAlreadyAtTheEventDoesNotFail(t *testing.T) {
	s := openTestStore(t)

	created, err := s.CreateLifeEvent(bookA(), wedding())
	if err != nil {
		t.Fatalf("CreateLifeEvent: %v", err)
	}
	if _, err := s.MoveContact(userA, Scope{Book: book, Contact: uid}, Scope{Book: book, Contact: uid2}); err != nil {
		t.Fatalf("MoveContact onto an existing participant: %v", err)
	}

	e, err := s.GetLifeEvent(userA, created.ID)
	if err != nil {
		t.Fatalf("GetLifeEvent: %v", err)
	}
	var count int
	for _, p := range e.Participants {
		if p.Contact == uid2 {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("the merged participant appears %d times, want exactly once", count)
	}
	for _, p := range e.Participants {
		if p.Contact == uid {
			t.Fatalf("the old UID is still at the event")
		}
	}
}

// TestNarrativeIsScopedToItsOwner. Same rule as everything else here: another
// account's row is not found, never forbidden.
func TestNarrativeIsScopedToItsOwner(t *testing.T) {
	s := openTestStore(t)

	event, err := s.CreateLifeEvent(bookA(), wedding())
	if err != nil {
		t.Fatalf("CreateLifeEvent: %v", err)
	}
	diary, err := s.CreateJournalEntry(bookA(), entry())
	if err != nil {
		t.Fatalf("CreateJournalEntry: %v", err)
	}

	if _, err := s.GetLifeEvent(userB, event.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another owner read the event: %v", err)
	}
	if _, err := s.UpdateLifeEvent(userB, event.ID, wedding()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another owner updated the event: %v", err)
	}
	if _, err := s.DeleteLifeEvent(userB, event.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another owner deleted the event: %v", err)
	}
	if _, err := s.GetJournalEntry(userB, diary.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another owner read the diary: %v", err)
	}
	if err := s.DeleteJournalEntry(userB, diary.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another owner deleted the diary: %v", err)
	}

	otherBook := BookScope{User: userB, Book: book}
	events, err := s.ListLifeEvents(otherBook, uid)
	if err != nil {
		t.Fatalf("ListLifeEvents(other owner): %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("another owner listed %d events of this book", len(events))
	}
	entries, err := s.ListJournalEntries(otherBook, JournalFilter{})
	if err != nil {
		t.Fatalf("ListJournalEntries(other owner): %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("another owner listed %d journal entries", len(entries))
	}
}

// TestEditingADateMovesTheEventInTheTimeline covers the cost of `at` being a
// precomputed sort key rather than something derived per query: an update that
// forgot to recompute it would leave the row ordered by the date it used to
// have, so the panel would show the new date while the timeline kept the event
// in its old place, the same record disagreeing with itself. Nothing is
// asserted about `at` directly, because nothing is allowed to display it: the
// visible consequence is the order.
func TestEditingADateMovesTheEventInTheTimeline(t *testing.T) {
	s := openTestStore(t)

	first := wedding()
	first.Title, first.Date = "the older one", EventDate{Year: 2010, Month: intp(5), Day: intp(15)}
	first.Participants = []ParticipantInput{{Contact: uid}}
	older, err := s.CreateLifeEvent(bookA(), first)
	if err != nil {
		t.Fatalf("CreateLifeEvent: %v", err)
	}
	second := wedding()
	second.Title, second.Date = "the newer one", EventDate{Year: 2012}
	second.Participants = []ParticipantInput{{Contact: uid}}
	if _, err := s.CreateLifeEvent(bookA(), second); err != nil {
		t.Fatalf("CreateLifeEvent: %v", err)
	}

	titles := func() []string {
		t.Helper()
		list, err := s.ListLifeEvents(bookA(), uid)
		if err != nil {
			t.Fatalf("ListLifeEvents: %v", err)
		}
		out := make([]string, 0, len(list))
		for _, e := range list {
			out = append(out, e.Title)
		}
		return out
	}
	if got := titles(); len(got) != 2 || got[0] != "the newer one" {
		t.Fatalf("order before the edit = %v, want the 2012 one first", got)
	}

	// The older event turns out to have happened in 2015, which puts it ahead
	// of the other one.
	first.Date = EventDate{Year: 2015, Month: intp(1), Day: intp(2)}
	if _, err := s.UpdateLifeEvent(userA, older.ID, first); err != nil {
		t.Fatalf("UpdateLifeEvent: %v", err)
	}
	if got := titles(); len(got) != 2 || got[0] != "the older one" {
		t.Fatalf("order after the edit = %v, want the re-dated event first", got)
	}

	// The timeline reads the same key, and it is the view where a stale order
	// is actually seen.
	page, err := s.Timeline(scopeA(), nil, 10)
	if err != nil {
		t.Fatalf("Timeline: %v", err)
	}
	for _, e := range page.Entries {
		if e.Kind != TimelineLifeEvent {
			continue
		}
		if e.Title != "the older one" {
			t.Errorf("first life event on the timeline = %q, want the re-dated one", e.Title)
		}
		break
	}
}

// TestEditingAJournalDateMovesTheEntry is the same check for the diary, whose
// update writes its own sort key too.
func TestEditingAJournalDateMovesTheEntry(t *testing.T) {
	s := openTestStore(t)

	in := entry(func(in *JournalInput) {
		in.Title, in.Date = "the older one", DayDate{Year: 2026, Month: 3, Day: 1}
	})
	older, err := s.CreateJournalEntry(bookA(), in)
	if err != nil {
		t.Fatalf("CreateJournalEntry: %v", err)
	}
	if _, err := s.CreateJournalEntry(bookA(), entry(func(in *JournalInput) {
		in.Title, in.Date = "the newer one", DayDate{Year: 2026, Month: 3, Day: 10}
	})); err != nil {
		t.Fatalf("CreateJournalEntry: %v", err)
	}

	firstTitle := func() string {
		t.Helper()
		list, err := s.ListJournalEntries(bookA(), JournalFilter{})
		if err != nil {
			t.Fatalf("ListJournalEntries: %v", err)
		}
		if len(list) != 2 {
			t.Fatalf("entries = %d, want 2", len(list))
		}
		return list[0].Title
	}
	if got := firstTitle(); got != "the newer one" {
		t.Fatalf("first entry before the edit = %q, want the 10 March one", got)
	}

	in.Date = DayDate{Year: 2026, Month: 3, Day: 20}
	if _, err := s.UpdateJournalEntry(userA, older.ID, in); err != nil {
		t.Fatalf("UpdateJournalEntry: %v", err)
	}
	if got := firstTitle(); got != "the older one" {
		t.Errorf("first entry after the edit = %q, want the re-dated one", got)
	}
}

// TestDeletingAJournalEntryTakesItsMentionsWithIt asserts the cascade the
// schema declares instead of trusting it. DeleteJournalEntry deletes nothing
// but the entry row, and a cascade only fires while PRAGMA foreign_keys is on,
// which the schema cannot ask for: it is turned off to run the migrations and
// switched back on afterwards by the common store, so the guarantee lives two
// packages away. A mention left behind would be the worst row to lose track of: it
// carries no (user, book, contact) of its own, so the orphan scan cannot show
// it, and it would quietly keep a dead entry on somebody's timeline.
func TestDeletingAJournalEntryTakesItsMentionsWithIt(t *testing.T) {
	s := openTestStore(t)

	e, err := s.CreateJournalEntry(bookA(), entry(func(in *JournalInput) {
		in.Mentions = []string{uid, uid2}
	}))
	if err != nil {
		t.Fatalf("CreateJournalEntry: %v", err)
	}
	mentions := func() int {
		t.Helper()
		var n int
		if err := s.db.QueryRow(
			`SELECT COUNT(*) FROM journal_entry_contacts WHERE entry_id = ?`, e.ID).Scan(&n); err != nil {
			t.Fatalf("count mentions: %v", err)
		}
		return n
	}
	if got := mentions(); got != 2 {
		t.Fatalf("mentions before the delete = %d, want 2", got)
	}
	if err := s.DeleteJournalEntry(userA, e.ID); err != nil {
		t.Fatalf("DeleteJournalEntry: %v", err)
	}
	if got := mentions(); got != 0 {
		t.Fatalf("%d mentions survived their entry: the cascade did not fire", got)
	}
}
