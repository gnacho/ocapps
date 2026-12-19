package store

import (
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	commonstore "github.com/gnacho/ocapps/internal/common/store"
)

const (
	uidB = "urn:uuid:aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	uidC = "urn:uuid:99999999-8888-7777-6666-555555555555"
)

func scopeFor(contact string) Scope { return Scope{User: userA, Book: book, Contact: contact} }

// latestEmbeddedMigration is the highest version among the shipped migrations,
// which is the user_version a fully migrated database must end at.
func latestEmbeddedMigration(t *testing.T) int {
	t.Helper()
	files, err := fs.Glob(migrationsFS, "migrations/*.sql")
	if err != nil {
		t.Fatalf("list migrations: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("no migrations are embedded")
	}
	highest := 0
	for _, f := range files {
		v, err := migrationVersion(f)
		if err != nil {
			t.Fatalf("migrationVersion(%q): %v", f, err)
		}
		if v > highest {
			highest = v
		}
	}
	return highest
}

// TestRelationshipCatalogueInverts is the guard that keeps a relationship from
// vanishing at one of its ends: every inverse must itself be a known type, and
// inverting twice must come back to where it started. Without it, a typo in
// the catalogue hides rows from half the address book.
func TestRelationshipCatalogueInverts(t *testing.T) {
	types := RelationshipTypes()
	if len(types) == 0 {
		t.Fatal("the catalogue is empty")
	}
	for _, ty := range types {
		inv, ok := LookupRelationshipType(ty.Inverse)
		if !ok {
			t.Fatalf("%q inverts to %q, which is not a type", ty.Slug, ty.Inverse)
		}
		if inv.Inverse != ty.Slug {
			t.Fatalf("%q inverts to %q, which inverts to %q", ty.Slug, ty.Inverse, inv.Inverse)
		}
		if inv.Group != ty.Group {
			t.Fatalf("%q is in group %q but its inverse %q is in %q", ty.Slug, ty.Group, inv.Slug, inv.Group)
		}
	}
	if _, ok := LookupRelationshipType("definitely-not-a-type"); ok {
		t.Fatal("an unknown slug resolved")
	}
}

// TestRelationshipReadFromBothEnds is the core of the one-row design: the same
// row answers both contacts, with the asymmetric type pointing the right way.
func TestRelationshipReadFromBothEnds(t *testing.T) {
	s := openTestStore(t)

	// "A is B's parent", recorded on B's sheet.
	created, err := s.CreateRelationship(scopeFor(uid), RelationshipInput{Other: uidB, Type: "parent"})
	if err != nil {
		t.Fatalf("CreateRelationship: %v", err)
	}
	if created.Type != "parent" || created.Other != uidB || created.Reverse {
		t.Fatalf("created = %+v", created)
	}
	if created.Group != GroupFamily {
		t.Fatalf("group = %q, want %q", created.Group, GroupFamily)
	}

	own, err := s.ListRelationships(scopeFor(uid))
	if err != nil {
		t.Fatalf("ListRelationships(owner end): %v", err)
	}
	if len(own) != 1 || own[0].Type != "parent" || own[0].Other != uidB || own[0].Reverse {
		t.Fatalf("owner end = %+v", own)
	}

	// Read from B, the same row says the opposite thing.
	other, err := s.ListRelationships(scopeFor(uidB))
	if err != nil {
		t.Fatalf("ListRelationships(other end): %v", err)
	}
	if len(other) != 1 {
		t.Fatalf("other end returned %d rows, want 1", len(other))
	}
	got := other[0]
	switch {
	case got.ID != created.ID:
		t.Fatalf("other end id = %d, want %d (there must be only one row)", got.ID, created.ID)
	case got.Type != "child":
		t.Fatalf("other end type = %q, want %q", got.Type, "child")
	case got.Contact != uidB || got.Other != uid:
		t.Fatalf("other end ends = %q/%q", got.Contact, got.Other)
	case !got.Reverse:
		t.Fatal("other end is not marked as reverse")
	}
}

func TestRelationshipSymmetricTypeReadsTheSame(t *testing.T) {
	s := openTestStore(t)
	if _, err := s.CreateRelationship(scopeFor(uid), RelationshipInput{Other: uidB, Type: "sibling"}); err != nil {
		t.Fatalf("CreateRelationship: %v", err)
	}
	for _, end := range []string{uid, uidB} {
		rels, err := s.ListRelationships(scopeFor(end))
		if err != nil {
			t.Fatalf("ListRelationships(%s): %v", end, err)
		}
		if len(rels) != 1 || rels[0].Type != "sibling" {
			t.Fatalf("end %s = %+v", end, rels)
		}
	}
}

func TestRelationshipRejectsBadInput(t *testing.T) {
	s := openTestStore(t)
	if _, err := s.CreateRelationship(scopeFor(uid), RelationshipInput{Other: uidB, Type: "parent"}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	cases := map[string]RelationshipInput{
		"self link":       {Other: uid, Type: "friend"},
		"unknown type":    {Other: uidB, Type: "archnemesis"},
		"no other end":    {Type: "friend"},
		"both ends given": {Other: uidC, OtherName: "Someone", Type: "friend"},
		"duplicate":       {Other: uidB, Type: "parent"},
		"empty type":      {Other: uidC, Type: ""},
		"named, no type":  {OtherName: "Nobody", Type: ""},
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := s.CreateRelationship(scopeFor(uid), in); err == nil {
				t.Fatal("accepted, want rejected")
			} else if !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}

	// The reverse pair recorded from the other end is the same row backwards.
	if _, err := s.CreateRelationship(scopeFor(uidB), RelationshipInput{Other: uid, Type: "child"}); err == nil {
		t.Fatal("the reverse pair was accepted, want rejected")
	} else if !errors.Is(err, ErrInvalid) {
		t.Fatalf("reverse pair err = %v, want ErrInvalid", err)
	}

	// One seeded row and nothing else got through.
	rels, err := s.ListRelationships(scopeFor(uid))
	if err != nil {
		t.Fatalf("ListRelationships: %v", err)
	}
	if len(rels) != 1 {
		t.Fatalf("%d rows survived, want 1", len(rels))
	}
}

// TestRelationshipToAFreeTextName covers the end with no vCard: it is visible
// from the contact that recorded it and nowhere else, because the module never
// writes to the address book and cannot conjure the missing contact.
func TestRelationshipToAFreeTextName(t *testing.T) {
	s := openTestStore(t)
	r, err := s.CreateRelationship(scopeFor(uid), RelationshipInput{OtherName: "Grandma Rose", Type: "grandparent"})
	if err != nil {
		t.Fatalf("CreateRelationship: %v", err)
	}
	if r.Other != "" || r.OtherName != "Grandma Rose" {
		t.Fatalf("created = %+v", r)
	}
	// Two namesakes are two relationships: a name is not an identity.
	if _, err := s.CreateRelationship(scopeFor(uid), RelationshipInput{OtherName: "Grandma Rose", Type: "grandparent"}); err != nil {
		t.Fatalf("a second row with the same name was refused: %v", err)
	}
	rels, err := s.ListRelationships(scopeFor(uid))
	if err != nil {
		t.Fatalf("ListRelationships: %v", err)
	}
	if len(rels) != 2 {
		t.Fatalf("%d rows, want 2", len(rels))
	}
}

// TestUpdateRelationshipFromTheOtherEnd checks the perspective handling: a
// client editing the row from the end it displays sends the slug it shows, and
// the store stores the direction.
func TestUpdateRelationshipFromTheOtherEnd(t *testing.T) {
	s := openTestStore(t)
	created, err := s.CreateRelationship(scopeFor(uid), RelationshipInput{Other: uidB, Type: "parent"})
	if err != nil {
		t.Fatalf("CreateRelationship: %v", err)
	}

	// From B the row reads "child". Correcting it to "grandchild" there must
	// leave "grandparent" on the stored side.
	updated, err := s.UpdateRelationship(userA, created.ID, RelationshipInput{
		Type: "grandchild", Note: "adopted", Perspective: uidB,
	})
	if err != nil {
		t.Fatalf("UpdateRelationship: %v", err)
	}
	if updated.Type != "grandchild" || !updated.Reverse {
		t.Fatalf("as seen from B = %+v", updated)
	}
	own, err := s.ListRelationships(scopeFor(uid))
	if err != nil {
		t.Fatalf("ListRelationships: %v", err)
	}
	if len(own) != 1 || own[0].Type != "grandparent" {
		t.Fatalf("stored side = %+v, want grandparent", own)
	}
	if own[0].Note != "adopted" {
		t.Fatalf("note = %q", own[0].Note)
	}

	// Editing without a perspective means the stored direction.
	if _, err := s.UpdateRelationship(userA, created.ID, RelationshipInput{Type: "parent"}); err != nil {
		t.Fatalf("UpdateRelationship(no perspective): %v", err)
	}
	own, err = s.ListRelationships(scopeFor(uid))
	if err != nil {
		t.Fatalf("ListRelationships: %v", err)
	}
	if own[0].Type != "parent" {
		t.Fatalf("stored side = %q, want parent", own[0].Type)
	}
}

// TestSummaryCountsRelationshipsAtBothEnds: the panel shows a badge per tab
// from the book summary, so a relationship the other end cannot see in its
// counter is a tab the user never opens.
func TestSummaryCountsRelationshipsAtBothEnds(t *testing.T) {
	s := openTestStore(t)
	if _, err := s.CreateRelationship(scopeFor(uid), RelationshipInput{Other: uidB, Type: "parent"}); err != nil {
		t.Fatalf("CreateRelationship(pair): %v", err)
	}
	if _, err := s.CreateRelationship(scopeFor(uid), RelationshipInput{OtherName: "Grandma Rose", Type: "grandparent"}); err != nil {
		t.Fatalf("CreateRelationship(name): %v", err)
	}

	sum, err := s.Summary(bookA())
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if got := sum.Contacts[uid]; got == nil || got.Relationships != 2 {
		t.Fatalf("subject end = %+v, want 2 relationships", got)
	}
	if got := sum.Contacts[uidB]; got == nil || got.Relationships != 1 {
		t.Fatalf("other end = %+v, want 1 relationship", got)
	}
	// A free text name is not a contact of the book: it gets no summary row.
	if _, ok := sum.Contacts["Grandma Rose"]; ok {
		t.Error("a free text name was summarised as a contact")
	}
}

func TestRelationshipIsScopedToItsOwner(t *testing.T) {
	s := openTestStore(t)
	created, err := s.CreateRelationship(scopeFor(uid), RelationshipInput{Other: uidB, Type: "friend"})
	if err != nil {
		t.Fatalf("CreateRelationship: %v", err)
	}
	if _, err := s.GetRelationship(userB, created.ID, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another owner read it: %v", err)
	}
	if err := s.DeleteRelationship(userB, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another owner deleted it: %v", err)
	}
	if _, err := s.UpdateRelationship(userB, created.ID, RelationshipInput{Type: "friend"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another owner updated it: %v", err)
	}
	// Another owner's address book does not see it either.
	rels, err := s.ListRelationships(Scope{User: userB, Book: book, Contact: uid})
	if err != nil {
		t.Fatalf("ListRelationships: %v", err)
	}
	if len(rels) != 0 {
		t.Fatalf("another owner listed %d rows", len(rels))
	}
}

func TestDeleteRelationshipRemovesItFromBothEnds(t *testing.T) {
	s := openTestStore(t)
	created, err := s.CreateRelationship(scopeFor(uid), RelationshipInput{Other: uidB, Type: "spouse"})
	if err != nil {
		t.Fatalf("CreateRelationship: %v", err)
	}
	if err := s.DeleteRelationship(userA, created.ID); err != nil {
		t.Fatalf("DeleteRelationship: %v", err)
	}
	for _, end := range []string{uid, uidB} {
		rels, err := s.ListRelationships(scopeFor(end))
		if err != nil {
			t.Fatalf("ListRelationships(%s): %v", end, err)
		}
		if len(rels) != 0 {
			t.Fatalf("end %s still sees %d rows", end, len(rels))
		}
	}
}

// TestOrphansAndPurgeCoverBothEnds is the regression guard for the loops that
// used to assume a single `contact` column: a contact that only ever appears
// as somebody else's "other" still has state, and must be reported and purged.
func TestOrphansAndPurgeCoverBothEnds(t *testing.T) {
	s := openTestStore(t)
	if _, err := s.CreateRelationship(scopeFor(uid), RelationshipInput{Other: uidB, Type: "parent"}); err != nil {
		t.Fatalf("CreateRelationship: %v", err)
	}

	contacts, err := s.Contacts(bookA())
	if err != nil {
		t.Fatalf("Contacts: %v", err)
	}
	seen := map[string]bool{}
	for _, c := range contacts {
		seen[c] = true
	}
	if !seen[uid] || !seen[uidB] {
		t.Fatalf("Contacts = %v, want both ends", contacts)
	}

	// B was deleted from CardDAV; A is still there.
	orphans, err := s.Orphans(bookA(), []string{uid})
	if err != nil {
		t.Fatalf("Orphans: %v", err)
	}
	if len(orphans) != 1 || orphans[0].Contact != uidB {
		t.Fatalf("orphans = %+v", orphans)
	}
	if orphans[0].Relationships != 1 {
		t.Fatalf("orphan relationship count = %d, want 1", orphans[0].Relationships)
	}

	n, err := s.PurgeContacts(bookA(), []string{uidB})
	if err != nil {
		t.Fatalf("PurgeContacts: %v", err)
	}
	if n != 1 {
		t.Fatalf("purged %d rows, want 1", n)
	}
	// The surviving contact must not keep a link to a vCard that is gone.
	rels, err := s.ListRelationships(scopeFor(uid))
	if err != nil {
		t.Fatalf("ListRelationships: %v", err)
	}
	if len(rels) != 0 {
		t.Fatalf("the survivor still has %d relationships", len(rels))
	}
}

func TestMoveContactRepointsBothEndsWithinABook(t *testing.T) {
	s := openTestStore(t)
	if _, err := s.CreateRelationship(scopeFor(uid), RelationshipInput{Other: uidB, Type: "parent"}); err != nil {
		t.Fatalf("CreateRelationship: %v", err)
	}
	// B is rewritten under a new UID in the same book.
	if _, err := s.MoveContact(userA,
		Scope{Book: book, Contact: uidB},
		Scope{Book: book, Contact: uidC}); err != nil {
		t.Fatalf("MoveContact: %v", err)
	}
	rels, err := s.ListRelationships(scopeFor(uid))
	if err != nil {
		t.Fatalf("ListRelationships: %v", err)
	}
	if len(rels) != 1 || rels[0].Other != uidC {
		t.Fatalf("after the move = %+v, want the other end at %s", rels, uidC)
	}
	moved, err := s.ListRelationships(scopeFor(uidC))
	if err != nil {
		t.Fatalf("ListRelationships(moved): %v", err)
	}
	if len(moved) != 1 || moved[0].Type != "child" {
		t.Fatalf("moved contact sees %+v", moved)
	}
}

// TestMoveContactAcrossBooksLeavesPairsBehind pins the deliberate choice: a
// vault is a closed world, so a link between two contacts cannot follow one of
// them into another book. The row stays where it is, which the orphan scan
// then reports, rather than being deleted.
func TestMoveContactAcrossBooksLeavesPairsBehind(t *testing.T) {
	s := openTestStore(t)
	const otherBook = "/remote.php/dav/addressbooks/users/alice/work/"

	if _, err := s.CreateRelationship(scopeFor(uid), RelationshipInput{Other: uidB, Type: "parent"}); err != nil {
		t.Fatalf("CreateRelationship(pair): %v", err)
	}
	if _, err := s.CreateRelationship(scopeFor(uid), RelationshipInput{OtherName: "Grandma Rose", Type: "grandparent"}); err != nil {
		t.Fatalf("CreateRelationship(name): %v", err)
	}

	if _, err := s.MoveContact(userA,
		Scope{Book: book, Contact: uid},
		Scope{Book: otherBook, Contact: uid}); err != nil {
		t.Fatalf("MoveContact: %v", err)
	}

	// The free text link travelled: it has no other end to strand.
	moved, err := s.ListRelationships(Scope{User: userA, Book: otherBook, Contact: uid})
	if err != nil {
		t.Fatalf("ListRelationships(new book): %v", err)
	}
	if len(moved) != 1 || moved[0].OtherName != "Grandma Rose" {
		t.Fatalf("new book = %+v, want only the free text link", moved)
	}
	// The pair stayed behind, still readable from B.
	stayed, err := s.ListRelationships(scopeFor(uidB))
	if err != nil {
		t.Fatalf("ListRelationships(old book): %v", err)
	}
	if len(stayed) != 1 || stayed[0].Other != uid {
		t.Fatalf("old book = %+v, want the pair still there", stayed)
	}
}

// TestRelationshipGraphWalksFamilyOnly checks the three properties the family
// tree depends on: it follows family and romantic links only, it stops at the
// requested depth, and every edge lands on a node it returned.
func TestRelationshipGraphWalksFamilyOnly(t *testing.T) {
	s := openTestStore(t)
	const uidD = "urn:uuid:dddddddd-dddd-dddd-dddd-dddddddddddd"

	// uid -> uidB (child) -> uidC (child): two generations.
	if _, err := s.CreateRelationship(scopeFor(uid), RelationshipInput{Other: uidB, Type: "child"}); err != nil {
		t.Fatalf("seed child: %v", err)
	}
	if _, err := s.CreateRelationship(scopeFor(uidB), RelationshipInput{Other: uidC, Type: "child"}); err != nil {
		t.Fatalf("seed grandchild: %v", err)
	}
	// A colleague must not appear in a family tree.
	if _, err := s.CreateRelationship(scopeFor(uid), RelationshipInput{Other: uidD, Type: "colleague"}); err != nil {
		t.Fatalf("seed colleague: %v", err)
	}

	g, err := s.RelationshipGraph(scopeFor(uid), 1)
	if err != nil {
		t.Fatalf("RelationshipGraph(1): %v", err)
	}
	if len(g.Nodes) != 2 {
		t.Fatalf("depth 1 returned %d nodes, want 2: %+v", len(g.Nodes), g.Nodes)
	}
	for _, n := range g.Nodes {
		if n.Contact == uidD {
			t.Fatal("the colleague is in the family tree")
		}
	}

	g, err = s.RelationshipGraph(scopeFor(uid), 2)
	if err != nil {
		t.Fatalf("RelationshipGraph(2): %v", err)
	}
	nodes := map[string]int{}
	for _, n := range g.Nodes {
		nodes[n.Contact] = n.Depth
	}
	if len(nodes) != 3 {
		t.Fatalf("depth 2 returned %v, want three generations", nodes)
	}
	if nodes[uidB] != 1 || nodes[uidC] != 2 {
		t.Fatalf("depths = %v", nodes)
	}
	if len(g.Edges) != 2 {
		t.Fatalf("%d edges, want 2: %+v", len(g.Edges), g.Edges)
	}
	for _, e := range g.Edges {
		if _, ok := nodes[e.From]; !ok {
			t.Fatalf("edge from an unreturned node: %+v", e)
		}
		if _, ok := nodes[e.To]; !ok {
			t.Fatalf("edge to an unreturned node: %+v", e)
		}
	}
	if g.Truncated {
		t.Fatal("a three node graph was reported as truncated")
	}
}

func TestRelationshipGraphClampsDepth(t *testing.T) {
	s := openTestStore(t)
	for _, depth := range []int{0, -3} {
		g, err := s.RelationshipGraph(scopeFor(uid), depth)
		if err != nil {
			t.Fatalf("RelationshipGraph(%d): %v", depth, err)
		}
		if g.Depth != defaultGraphDepth {
			t.Fatalf("depth %d became %d, want the default %d", depth, g.Depth, defaultGraphDepth)
		}
	}
	g, err := s.RelationshipGraph(scopeFor(uid), 99)
	if err != nil {
		t.Fatalf("RelationshipGraph(99): %v", err)
	}
	if g.Depth != maxGraphDepth {
		t.Fatalf("depth 99 became %d, want the cap %d", g.Depth, maxGraphDepth)
	}
	// A contact with no relationships is still a graph: itself.
	if len(g.Nodes) != 1 || g.Nodes[0].Contact != uid {
		t.Fatalf("lone contact graph = %+v", g.Nodes)
	}
}

// TestMigrationAddsRelationshipsToAnExistingDatabase applies 001 on its own,
// the way a deployment that has been running since phase 1 looks, and then
// opens the store so the real runner applies 002 on top with data present.
func TestMigrationAddsRelationshipsToAnExistingDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prm.db")

	first, err := migrationsFS.ReadFile("migrations/001_initial.sql")
	if err != nil {
		t.Fatalf("read 001: %v", err)
	}
	only001 := fstest.MapFS{"migrations/001_initial.sql": &fstest.MapFile{Data: first}}

	db, err := commonstore.Open(path)
	if err != nil {
		t.Fatalf("commonstore.Open: %v", err)
	}
	if err := commonstore.Migrate(db, only001, "migrations"); err != nil {
		t.Fatalf("migrate to 001: %v", err)
	}
	// Phase 1 data, which the upgrade must not disturb.
	if _, err := db.Exec(
		`INSERT INTO notes (user, book, contact, title, body, emotion, pinned, created_at, updated_at)
		 VALUES (?, ?, ?, '', 'from phase 1', '', 0, 1, 1)`, userA, book, uid); err != nil {
		t.Fatalf("seed note: %v", err)
	}
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	if version != 1 {
		t.Fatalf("user_version = %d before the upgrade, want 1", version)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	db, err = commonstore.Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	s, err := Open(db, path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	s.SetClock(func() time.Time { return fixedNow })
	defer func() { _ = s.Close() }()

	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	// The expected version is read from the embedded migrations rather than
	// written here. What this asserts is "opening the store applies every
	// migration it ships with", which stays true as phases are added; a
	// literal would have to be bumped by each one, and a number edited to make
	// a test pass stops being an assertion.
	if want := latestEmbeddedMigration(t); version != want {
		t.Fatalf("user_version = %d after the upgrade, want %d", version, want)
	}
	notes, err := s.ListNotes(scopeFor(uid))
	if err != nil {
		t.Fatalf("ListNotes: %v", err)
	}
	if len(notes) != 1 || notes[0].Body != "from phase 1" {
		t.Fatalf("the phase 1 note did not survive: %+v", notes)
	}
	if _, err := s.CreateRelationship(scopeFor(uid), RelationshipInput{Other: uidB, Type: "sibling"}); err != nil {
		t.Fatalf("CreateRelationship on the upgraded database: %v", err)
	}
}
