package store

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	commonstore "github.com/gnacho/ocapps/internal/common/store"
)

const (
	uidBob   = "urn:uuid:bbbbbbbb-0000-0000-0000-000000000001"
	uidCarol = "urn:uuid:cccccccc-0000-0000-0000-000000000002"
)

// A lunch with two friends is one activity naming three people, which is the
// whole point of #144: before this, it was three activities and nothing
// afterwards said they were the same lunch.
func TestActivityNamesEverybodyWhoWasThere(t *testing.T) {
	s := openTestStore(t)

	a, err := s.CreateActivity(scopeA(), ActivityInput{
		Kind:         "meeting",
		Summary:      "lunch",
		Participants: []string{uidBob, uidCarol},
	})
	if err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}
	want := []string{uid, uidBob, uidCarol}
	slices.Sort(want)
	if !slices.Equal(a.Participants, want) {
		t.Fatalf("participants = %v, want %v", a.Participants, want)
	}
	if a.Contact != uid {
		t.Fatalf("contact = %q, want the owner %q", a.Contact, uid)
	}
}

// The owner is a participant of its own activity even when the caller never
// mentions them, because the schema files it, not the Go code.
func TestOwnerIsAParticipantWithoutBeingAsked(t *testing.T) {
	s := openTestStore(t)

	a, err := s.CreateActivity(scopeA(), ActivityInput{Kind: "call", Summary: "called"})
	if err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}
	if !slices.Equal(a.Participants, []string{uid}) {
		t.Fatalf("participants = %v, want just the owner %v", a.Participants, []string{uid})
	}
}

// The trigger, not the store, is what holds that invariant: a row written
// straight into the table - which is what the other forty mutation sites could
// do - still gets its owner on the guest list.
func TestOwnerIsFiledEvenOnARawInsert(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.db.Exec(
		`INSERT INTO activities (user, book, contact, kind, summary, description, happened_at, created_at, updated_at)
		 VALUES (?, ?, ?, 'other', 'raw', '', 1, 1, 1)`, userA, book, uid); err != nil {
		t.Fatalf("raw insert: %v", err)
	}
	var n int
	if err := s.db.QueryRow(
		`SELECT COUNT(*) FROM activity_participants WHERE contact = ?`, uid).Scan(&n); err != nil {
		t.Fatalf("count participants: %v", err)
	}
	if n != 1 {
		t.Fatalf("participants for a raw insert = %d, want 1", n)
	}
}

// A guest sees the lunch on their own timeline, which is the read the old
// ownership-only query got wrong.
func TestListActivitiesIsByMembershipNotOwnership(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.CreateActivity(scopeA(), ActivityInput{
		Kind: "meeting", Summary: "lunch", Participants: []string{uidBob},
	}); err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}

	guest := Scope{User: userA, Book: book, Contact: uidBob}
	list, err := s.ListActivities(guest)
	if err != nil {
		t.Fatalf("ListActivities: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("the guest sees %d activities, want 1", len(list))
	}
	if list[0].Summary != "lunch" {
		t.Fatalf("summary = %q, want %q", list[0].Summary, "lunch")
	}
	if !slices.Contains(list[0].Participants, uidBob) {
		t.Fatalf("the listed activity does not name the guest: %v", list[0].Participants)
	}
}

// The behavioural change the issue asked to agree on first: "you have not
// talked to X in five months" counts the lunch X was at, whoever it was filed
// under.
func TestRecallCountsAnActivityForEveryParticipant(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.CreateActivity(scopeA(), ActivityInput{
		Kind: "meeting", Summary: "lunch", HappenedAt: 1700000000,
		Participants: []string{uidBob, uidCarol},
	}); err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}

	sum, err := s.Summary(bookA())
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	for _, who := range []string{uid, uidBob, uidCarol} {
		c, ok := sum.Contacts[who]
		if !ok {
			t.Fatalf("%s has no summary entry: the recall view still reports a silence that did not happen", who)
		}
		if c.Activities != 1 {
			t.Errorf("%s: activities = %d, want 1", who, c.Activities)
		}
		if c.LastActivityAt == nil || *c.LastActivityAt != 1700000000 {
			t.Errorf("%s: last activity = %v, want 1700000000", who, c.LastActivityAt)
		}
	}
}

// An update replaces the guest list, which is how a name added by mistake gets
// removed.
func TestUpdateReplacesTheGuestList(t *testing.T) {
	s := openTestStore(t)

	a, err := s.CreateActivity(scopeA(), ActivityInput{
		Kind: "meeting", Summary: "lunch", Participants: []string{uidBob, uidCarol},
	})
	if err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}
	updated, err := s.UpdateActivity(userA, a.ID, ActivityInput{
		Kind: "meeting", Summary: "lunch", Participants: []string{uidBob},
	})
	if err != nil {
		t.Fatalf("UpdateActivity: %v", err)
	}
	want := []string{uid, uidBob}
	slices.Sort(want)
	if !slices.Equal(updated.Participants, want) {
		t.Fatalf("participants = %v, want %v", updated.Participants, want)
	}
}

// Removing somebody from their own activity is deleting it, so an update that
// names nobody keeps the owner rather than reading as "it was just me" on a
// client that simply did not send the field.
func TestUpdateCannotDropTheOwner(t *testing.T) {
	s := openTestStore(t)

	a, err := s.CreateActivity(scopeA(), ActivityInput{Kind: "call", Summary: "called"})
	if err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}
	updated, err := s.UpdateActivity(userA, a.ID, ActivityInput{
		Kind: "call", Summary: "called back", Participants: []string{},
	})
	if err != nil {
		t.Fatalf("UpdateActivity: %v", err)
	}
	if !slices.Equal(updated.Participants, []string{uid}) {
		t.Fatalf("participants = %v, want the owner kept %v", updated.Participants, []string{uid})
	}
}

// One activity edited is one entry in the change log, not one per guest: a
// three-person lunch must not cost three rows every time somebody fixes a typo.
func TestEditingAThreePersonActivityIsOneChange(t *testing.T) {
	s := openTestStore(t)

	a, err := s.CreateActivity(scopeA(), ActivityInput{
		Kind: "meeting", Summary: "lunch", Participants: []string{uidBob, uidCarol},
	})
	if err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}
	if _, err := s.UpdateActivity(userA, a.ID, ActivityInput{
		Kind: "meeting", Summary: "lunch with the team", Participants: []string{uidBob, uidCarol},
	}); err != nil {
		t.Fatalf("UpdateActivity: %v", err)
	}

	var rows int
	if err := s.db.QueryRow(
		`SELECT COUNT(*) FROM changes WHERE user = ? AND book = ? AND kind = 'activity'`,
		userA, book).Scan(&rows); err != nil {
		t.Fatalf("count changes: %v", err)
	}
	if rows != 1 {
		t.Fatalf("change log rows = %d, want 1 for one activity", rows)
	}
}

// Guest list edits have to reach the log at all, or a phone that synced the
// lunch never hears that somebody was added to it.
func TestAddingAGuestMovesTheActivityForward(t *testing.T) {
	s := openTestStore(t)

	a, err := s.CreateActivity(scopeA(), ActivityInput{Kind: "meeting", Summary: "lunch"})
	if err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}
	var before int64
	if err := s.db.QueryRow(
		`SELECT seq FROM changes WHERE user = ? AND book = ? AND kind = 'activity' AND id = ?`,
		userA, book, a.ID).Scan(&before); err != nil {
		t.Fatalf("read seq: %v", err)
	}
	if _, err := s.UpdateActivity(userA, a.ID, ActivityInput{
		Kind: "meeting", Summary: "lunch", Participants: []string{uidBob},
	}); err != nil {
		t.Fatalf("UpdateActivity: %v", err)
	}
	var after int64
	if err := s.db.QueryRow(
		`SELECT seq FROM changes WHERE user = ? AND book = ? AND kind = 'activity' AND id = ?`,
		userA, book, a.ID).Scan(&after); err != nil {
		t.Fatalf("read seq: %v", err)
	}
	if after <= before {
		t.Fatalf("seq did not move: before %d, after %d", before, after)
	}
}

// The guest list is cleaned on the way in: blanks, duplicates and surrounding
// space do not become participants, and naming the owner again is harmless.
func TestGuestListIsCleanedOnTheWayIn(t *testing.T) {
	s := openTestStore(t)

	a, err := s.CreateActivity(scopeA(), ActivityInput{
		Kind:    "meeting",
		Summary: "lunch",
		Participants: []string{
			"  " + uidBob + "  ", uidBob, "", "   ", uid,
		},
	})
	if err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}
	want := []string{uid, uidBob}
	slices.Sort(want)
	if !slices.Equal(a.Participants, want) {
		t.Fatalf("participants = %v, want %v", a.Participants, want)
	}
}

// Deleting the activity takes its guest list with it, so a purge or a delete
// cannot leave rows pointing at an activity that is gone.
func TestDeletingAnActivityRemovesItsGuests(t *testing.T) {
	s := openTestStore(t)

	a, err := s.CreateActivity(scopeA(), ActivityInput{
		Kind: "meeting", Summary: "lunch", Participants: []string{uidBob},
	})
	if err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}
	if err := s.DeleteActivity(userA, a.ID); err != nil {
		t.Fatalf("DeleteActivity: %v", err)
	}
	var n int
	if err := s.db.QueryRow(
		`SELECT COUNT(*) FROM activity_participants WHERE activity_id = ?`, a.ID).Scan(&n); err != nil {
		t.Fatalf("count participants: %v", err)
	}
	if n != 0 {
		t.Fatalf("participants left behind = %d, want 0", n)
	}
}

// Moving a contact within a book carries their participations, or the guest
// list would keep naming a UID that no longer exists there.
func TestMovingAContactCarriesTheirParticipations(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.CreateActivity(scopeA(), ActivityInput{
		Kind: "meeting", Summary: "lunch", Participants: []string{uidBob},
	}); err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}
	from := Scope{User: userA, Book: book, Contact: uidBob}
	to := Scope{User: userA, Book: book, Contact: uidCarol}
	if _, err := s.MoveContact(userA, from, to); err != nil {
		t.Fatalf("MoveContact: %v", err)
	}

	var moved, left int
	if err := s.db.QueryRow(
		`SELECT COUNT(*) FROM activity_participants WHERE contact = ?`, uidCarol).Scan(&moved); err != nil {
		t.Fatalf("count moved: %v", err)
	}
	if err := s.db.QueryRow(
		`SELECT COUNT(*) FROM activity_participants WHERE contact = ?`, uidBob).Scan(&left); err != nil {
		t.Fatalf("count left: %v", err)
	}
	if moved != 1 || left != 0 {
		t.Fatalf("after the move: %d rows on the new UID and %d on the old, want 1 and 0", moved, left)
	}
}

// Moving the owner rewrites activities.contact, and the guest list has to
// follow it rather than keep naming the UID that left.
func TestMovingTheOwnerUpdatesTheirParticipation(t *testing.T) {
	s := openTestStore(t)

	a, err := s.CreateActivity(scopeA(), ActivityInput{Kind: "call", Summary: "called"})
	if err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}
	from := Scope{User: userA, Book: book, Contact: uid}
	to := Scope{User: userA, Book: book, Contact: uidCarol}
	if _, err := s.MoveContact(userA, from, to); err != nil {
		t.Fatalf("MoveContact: %v", err)
	}

	got, err := s.GetActivity(userA, a.ID)
	if err != nil {
		t.Fatalf("GetActivity: %v", err)
	}
	if got.Contact != uidCarol {
		t.Fatalf("owner = %q, want %q", got.Contact, uidCarol)
	}
	if !slices.Equal(got.Participants, []string{uidCarol}) {
		t.Fatalf("participants = %v, want %v", got.Participants, []string{uidCarol})
	}
}

// The merged history of a contact has to show the lunch they were at, not only
// the ones filed under them. This read was the same ownership-only query as
// ListActivities and had to move with it: a guest whose summary counted the
// lunch but whose timeline did not would be the module contradicting itself on
// two screens of the same app.
func TestTimelineShowsAnActivityToItsGuests(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.CreateActivity(scopeA(), ActivityInput{
		Kind: "meeting", Summary: "lunch", HappenedAt: 1700000000,
		Participants: []string{uidBob},
	}); err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}

	page, err := s.Timeline(Scope{User: userA, Book: book, Contact: uidBob}, nil, 0)
	if err != nil {
		t.Fatalf("Timeline: %v", err)
	}
	var found int
	for _, e := range page.Entries {
		if e.Kind == "activity" && e.Title == "lunch" {
			found++
		}
	}
	if found != 1 {
		t.Fatalf("the guest's timeline shows the lunch %d times, want 1 (entries: %+v)", found, page.Entries)
	}
}

// The path every already deployed server takes. The rest of the suite starts
// from an empty file, where a missing backfill looks exactly like a working
// one: the new queries read the guest list, so an activity recorded before this
// migration and left out of it would vanish from its own contact's timeline and
// from the recall counts - a library that silently reports no encounters at all.
func TestUpgradingADatabaseWithActivitiesBackfillsTheGuestList(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prm.db")
	db, err := commonstore.Open(path)
	if err != nil {
		t.Fatalf("commonstore.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	// The schema as it was before this migration: everything up to 006.
	for _, name := range []string{
		"migrations/001_initial.sql",
		"migrations/002_relationships.sql",
		"migrations/003_belongings.sql",
		"migrations/004_narrative.sql",
		"migrations/005_settings.sql",
		"migrations/006_changes.sql",
	} {
		sqlText, readErr := migrationsFS.ReadFile(name)
		if readErr != nil {
			t.Fatalf("read %s: %v", name, readErr)
		}
		if _, err := db.Exec(string(sqlText)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	if _, err := db.Exec(`PRAGMA user_version = 6`); err != nil {
		t.Fatalf("set user_version: %v", err)
	}

	// Two encounters written by the old build, which knows nothing about guests.
	if _, err := db.Exec(
		`INSERT INTO activities (user, book, contact, kind, summary, description, happened_at, created_at, updated_at)
		 VALUES (?, ?, ?, 'call', 'called before the upgrade', '', 100, 100, 100),
		        (?, ?, ?, 'meeting', 'met before the upgrade', '', 200, 200, 200)`,
		userA, book, uid, userA, book, uidBob); err != nil {
		t.Fatalf("seed activities: %v", err)
	}

	s, err := Open(db, path)
	if err != nil {
		t.Fatalf("Open (migrating to 007): %v", err)
	}
	s.SetClock(func() time.Time { return fixedNow })

	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	if version < 7 {
		t.Fatalf("user_version = %d, want at least 7", version)
	}

	// Each old activity now names its own contact, so the reads answer exactly
	// what they answered before the upgrade.
	for _, who := range []string{uid, uidBob} {
		list, err := s.ListActivities(Scope{User: userA, Book: book, Contact: who})
		if err != nil {
			t.Fatalf("ListActivities(%s): %v", who, err)
		}
		if len(list) != 1 {
			t.Fatalf("%s sees %d activities after the upgrade, want 1", who, len(list))
		}
		if !slices.Equal(list[0].Participants, []string{who}) {
			t.Errorf("%s: participants = %v, want %v", who, list[0].Participants, []string{who})
		}
	}

	sum, err := s.Summary(bookA())
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if c, ok := sum.Contacts[uid]; !ok || c.Activities != 1 {
		t.Fatalf("recall for a pre-upgrade activity = %+v, want one encounter", c)
	}
}

// The orphan scan separates the two cases: a contact's own encounters are
// Activities, and being named in somebody else's is ActivityGuests. Counting
// every participant row in both would report the same lunch twice.
func TestOrphanCountsSeparateOwnActivitiesFromBeingAGuest(t *testing.T) {
	s := openTestStore(t)

	// One of their own, and one they were merely at.
	if _, err := s.CreateActivity(Scope{User: userA, Book: book, Contact: uidBob},
		ActivityInput{Kind: "call", Summary: "their own call"}); err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}
	if _, err := s.CreateActivity(scopeA(), ActivityInput{
		Kind: "meeting", Summary: "lunch", Participants: []string{uidBob},
	}); err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}

	got, err := s.countsOf(bookA(), uidBob)
	if err != nil {
		t.Fatalf("countsOf: %v", err)
	}
	if got.Activities != 1 {
		t.Errorf("own activities = %d, want 1", got.Activities)
	}
	if got.ActivityGuests != 1 {
		t.Errorf("guest appearances = %d, want 1", got.ActivityGuests)
	}
}
