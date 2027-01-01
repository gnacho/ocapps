package store

// Note operations and settings against the WebDAV-backed store: the writes the
// Notes API performs on every edit, and the defaults a new user gets.

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"
)

func newNote(t *testing.T, s *Store, user, title, content, category string) *Note {
	t.Helper()
	n, err := s.CreateNote(context.Background(), user, title, content, category)
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	return n
}

func TestCreateWritesARealFileAndStableID(t *testing.T) {
	s, fake := openTestStoreWithFake(t)
	n := newNote(t, s, "user-a", "Title", "Body", "work")

	if n.ID == 0 {
		t.Fatal("id = 0, want a stable autoincrement id")
	}
	if n.Etag == "" || n.Modified == 0 {
		t.Fatalf("note = %+v, want live etag/modified from WebDAV", n)
	}
	if got, ok := fake.Content(authFor("user-a"), noteFile("work/Title.md")); !ok || string(got) != "Body" {
		t.Fatalf("file content = %q (%v), want the note content as a real file", got, ok)
	}
}

func TestUpdateNoteFields(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	n := newNote(t, s, "user-a", "Title", "Body", "work")

	// One field at a time, leaving the rest untouched.
	title := "New title"
	got, err := s.UpdateNote(ctx, "user-a", n.ID, &title, nil, nil, nil)
	if err != nil {
		t.Fatalf("UpdateNote(title): %v", err)
	}
	if got.Title != title || got.Content != "Body" || got.Category != "work" {
		t.Fatalf("note = %+v, want only the title changed", got)
	}

	content := "New body"
	if got, err = s.UpdateNote(ctx, "user-a", n.ID, nil, &content, nil, nil); err != nil {
		t.Fatalf("UpdateNote(content): %v", err)
	}
	if got.Content != content || got.Title != title {
		t.Fatalf("note = %+v, want only the content changed", got)
	}
	if got.Etag == n.Etag {
		t.Fatalf("etag = %q, want a new one after a content change", got.Etag)
	}

	category := "life"
	if got, err = s.UpdateNote(ctx, "user-a", n.ID, nil, nil, &category, nil); err != nil {
		t.Fatalf("UpdateNote(category): %v", err)
	}
	if got.Category != category {
		t.Fatalf("category = %q", got.Category)
	}

	// The favourite survives the batch update.
	fav := true
	if got, err = s.UpdateNote(ctx, "user-a", n.ID, nil, nil, nil, &fav); err != nil {
		t.Fatalf("UpdateNote(favorite): %v", err)
	}
	if !got.Favorite {
		t.Fatalf("note = %+v, want it starred", got)
	}
	unsfav := false
	if got, err = s.UpdateNote(ctx, "user-a", n.ID, &title, &content, &category, &unsfav); err != nil {
		t.Fatalf("UpdateNote(all): %v", err)
	}
	if got.Favorite {
		t.Fatalf("note = %+v, want the star removed", got)
	}

	// The changes are on the file, not only in the returned struct.
	stored, err := s.GetNote(ctx, "user-a", n.ID)
	if err != nil {
		t.Fatalf("GetNote: %v", err)
	}
	if stored.Title != title || stored.Content != content || stored.Category != category || stored.Favorite {
		t.Fatalf("stored = %+v, want the updated note", stored)
	}

	// Another user cannot touch it.
	if _, err := s.UpdateNote(ctx, "user-b", n.ID, &title, nil, nil, nil); err == nil {
		t.Fatalf("updating a foreign note succeeded, want an error")
	}
	// A note that does not exist either.
	if _, err := s.UpdateNote(ctx, "user-a", 999999, &title, nil, nil, nil); err == nil {
		t.Fatalf("updating a missing note succeeded, want an error")
	}
}

func TestUpdateNoteWithTheSameTitleKeepsTheRow(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	n := newNote(t, s, "user-a", "Same", "Body", "")

	title := "Same"
	got, err := s.UpdateNote(ctx, "user-a", n.ID, &title, nil, nil, nil)
	if err != nil {
		t.Fatalf("UpdateNote: %v", err)
	}
	if got.Title != "Same" || got.Content != "Body" {
		t.Fatalf("note = %+v, want the unchanged note", got)
	}
}

func TestDeleteNote(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	n := newNote(t, s, "user-a", "Bye", "Body", "")

	// A foreign user cannot delete it.
	if err := s.DeleteNote(ctx, "user-b", n.ID); err == nil {
		t.Fatalf("foreign delete succeeded, want an error")
	}
	if err := s.DeleteNote(ctx, "user-a", n.ID); err != nil {
		t.Fatalf("DeleteNote: %v", err)
	}
	if err := s.DeleteNote(ctx, "user-a", n.ID); err == nil {
		t.Fatalf("second delete succeeded, want an error")
	}
	if _, err := s.GetNote(ctx, "user-a", n.ID); err == nil {
		t.Fatalf("the note is still there after delete")
	}
}

func TestSearchNotes(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	newNote(t, s, "user-a", "Shopping list", "milk, bread", "life")
	newNote(t, s, "user-a", "Meeting", "agenda and milk", "work")
	newNote(t, s, "user-a", "Unrelated", "nothing here", "work")
	newNote(t, s, "user-b", "Shopping for bob", "milk", "life")

	// A match in the title and in the content, scoped to the owner.
	got, err := s.SearchNotes(ctx, "user-a", "milk", 10)
	if err != nil {
		t.Fatalf("SearchNotes: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("results = %d, want the two notes that mention milk", len(got))
	}
	for _, n := range got {
		if n.Title == "Unrelated" || n.Title == "Shopping for bob" {
			t.Fatalf("unexpected result %+v", n)
		}
	}

	// The search is case insensitive.
	if got, err = s.SearchNotes(ctx, "user-a", "SHOPPING", 10); err != nil || len(got) != 1 {
		t.Fatalf("case insensitive search = %d, %v", len(got), err)
	}

	// The limit is honoured.
	if got, err = s.SearchNotes(ctx, "user-a", "milk", 1); err != nil || len(got) != 1 {
		t.Fatalf("limited search = %d, %v, want 1", len(got), err)
	}

	// No match is an empty result, not an error.
	if got, err = s.SearchNotes(ctx, "user-a", "unicorn", 10); err != nil || len(got) != 0 {
		t.Fatalf("no match = %d, %v", len(got), err)
	}
}

// TestListNotesWithCategoriesDoesNotRecurseForever: a root listing recurses
// into every category folder it finds. A WebDAV PROPFIND Depth:1 answers with
// the queried folder's own entry alongside its children (RFC 4918); a client
// that fails to filter that self-entry out recurses into the SAME folder
// again, forever, one real network round trip per iteration - found live in
// production during the notes Phase 2 validation (Dec-2026): a user with any
// note inside a category never got a response from GET /notes. The deadline
// below turns a reintroduced regression into a fast, clear test failure
// instead of a hung `go test`.
func TestListNotesWithCategoriesDoesNotRecurseForever(t *testing.T) {
	s := openTestStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	newNote(t, s, "user-a", "Weekend hiking plan", "pack boots", "Personal")
	newNote(t, s, "user-a", "Team sync", "agenda", "Work")
	newNote(t, s, "user-a", "Uncategorized", "body", "")

	got, err := s.ListNotes(ctx, "user-a", "", 0, 0)
	if err != nil {
		t.Fatalf("ListNotes: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("notes = %d, want 3 (one per category plus the root note)", len(got))
	}
	byTitle := map[string]Note{}
	for _, n := range got {
		byTitle[n.Title] = n
	}
	if byTitle["Weekend hiking plan"].Category != "Personal" {
		t.Fatalf("category = %+v, want Personal", byTitle["Weekend hiking plan"])
	}
	if byTitle["Team sync"].Category != "Work" {
		t.Fatalf("category = %+v, want Work", byTitle["Team sync"])
	}
	if byTitle["Uncategorized"].Category != "" {
		t.Fatalf("category = %+v, want the root (empty)", byTitle["Uncategorized"])
	}

	// A category-scoped listing (non-recursive) must not pick up the sibling
	// categories' notes either.
	personal, err := s.ListNotes(ctx, "user-a", "Personal", 0, 0)
	if err != nil {
		t.Fatalf("ListNotes(category=Personal): %v", err)
	}
	if len(personal) != 1 || personal[0].Title != "Weekend hiking plan" {
		t.Fatalf("personal = %+v, want only Weekend hiking plan", personal)
	}
}

func TestSettingsDefaultsAndUpdates(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	// First read seeds the defaults for the user.
	got, err := s.GetSettings(ctx, "user-a")
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if got["notesPath"] != "Notes" || got["fileSuffix"] != ".md" {
		t.Fatalf("defaults = %+v", got)
	}
	if again, err := s.GetSettings(ctx, "user-a"); err != nil || again["notesPath"] != "Notes" {
		t.Fatalf("second read = %+v, %v, want the same defaults", again, err)
	}

	// An empty value falls back to the default for the known keys and clears
	// the rest.
	updated, err := s.UpdateSettings(ctx, "user-a", Settings{
		"notesPath":  "",
		"fileSuffix": "",
		"theme":      "dark",
		"other":      "",
	})
	if err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	if updated["notesPath"] != "Notes" || updated["fileSuffix"] != ".md" {
		t.Fatalf("known keys = %+v, want the defaults", updated)
	}
	if updated["theme"] != "dark" {
		t.Fatalf("theme = %q, want the stored one", updated["theme"])
	}
	if updated["other"] != "" {
		t.Fatalf("other = %q, want it cleared", updated["other"])
	}

	// The stored settings are the ones read afterwards.
	stored, err := s.GetSettings(ctx, "user-a")
	if err != nil || stored["theme"] != "dark" {
		t.Fatalf("stored = %+v, %v", stored, err)
	}

	// Settings are per user.
	other, err := s.GetSettings(ctx, "user-b")
	if err != nil || other["theme"] == "dark" {
		t.Fatalf("settings of another user = %+v, %v", other, err)
	}
}

func TestStripComments(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"no comments", "CREATE TABLE t (id INTEGER);", "CREATE TABLE t (id INTEGER);"},
		{"line comment", "SELECT 1; -- a note\nSELECT 2;", "SELECT 1; \nSELECT 2;"},
		{"line comment at the end", "SELECT 1; -- trailing", "SELECT 1; "},
		{"block comment", "SELECT /* skip me */ 1;", "SELECT  1;"},
		{"multiline block comment", "SELECT /* one\ntwo */ 1;", "SELECT  1;"},
		// The unterminated block swallows the comment but leaves its last byte:
		// the migrations are embedded, so this never happens in practice.
		{"unterminated block", "SELECT /* never closed", "SELECT d"},
		// The scanner does not track string literals: a marker inside one is
		// stripped as well. The migrations have no such literal, which is why
		// the simple scanner is enough.
		{"marker inside a string is stripped too", "SELECT '--x';", "SELECT '"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stripComments(tc.in); got != tc.want {
				t.Fatalf("stripComments(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestTrashLifecycle(t *testing.T) {
	s, fake := openTestStoreWithFake(t)
	ctx := context.Background()
	n := newNote(t, s, "user-a", "Trash me", "Body", "work")
	file := noteFile("work/Trash me.md")
	auth := authFor("user-a")

	if err := s.DeleteNote(ctx, "user-a", n.ID); err != nil {
		t.Fatalf("DeleteNote: %v", err)
	}

	// Out of the list, the search and the single-note read.
	if live, err := s.ListNotes(ctx, "user-a", "", 0, 0); err != nil || len(live) != 0 {
		t.Fatalf("live notes = %d (%v), want none", len(live), err)
	}
	if hits, err := s.SearchNotes(ctx, "user-a", "Trash", 10); err != nil || len(hits) != 0 {
		t.Fatalf("search hits = %d (%v), want none", len(hits), err)
	}
	if _, err := s.GetNote(ctx, "user-a", n.ID); err == nil {
		t.Fatalf("GetNote of a trashed note succeeded, want an error")
	}
	// The real file stays: the trash is a soft delete.
	if !fake.Exists(auth, file) {
		t.Fatal("the trashed note file was removed from WebDAV, want it kept")
	}

	// In the trash, with its deletion stamp.
	trash, err := s.ListTrash(ctx, "user-a")
	if err != nil {
		t.Fatalf("ListTrash: %v", err)
	}
	if len(trash) != 1 || trash[0].ID != n.ID || trash[0].DeletedAt == 0 {
		t.Fatalf("trash = %+v, want the deleted note with a stamp", trash)
	}
	if other, err := s.ListTrash(ctx, "user-b"); err != nil || len(other) != 0 {
		t.Fatalf("foreign trash = %d (%v), want none", len(other), err)
	}

	// Only the owner restores it, and the note keeps its id.
	if err := s.RestoreNote(ctx, "user-b", n.ID); err == nil {
		t.Fatalf("foreign restore succeeded, want an error")
	}
	if err := s.RestoreNote(ctx, "user-a", n.ID); err != nil {
		t.Fatalf("RestoreNote: %v", err)
	}
	got, err := s.GetNote(ctx, "user-a", n.ID)
	if err != nil {
		t.Fatalf("GetNote after restore: %v", err)
	}
	if got.ID != n.ID || got.DeletedAt != 0 {
		t.Fatalf("restored note = %+v, want the same id and no stamp", got)
	}

	// A live note cannot be purged: purge only removes what is in the trash.
	if err := s.PurgeNote(ctx, "user-a", n.ID); err == nil {
		t.Fatalf("purge of a live note succeeded, want an error")
	}

	// Trash it again and purge for good.
	if err := s.DeleteNote(ctx, "user-a", n.ID); err != nil {
		t.Fatalf("second DeleteNote: %v", err)
	}
	if err := s.PurgeNote(ctx, "user-b", n.ID); err == nil {
		t.Fatalf("foreign purge succeeded, want an error")
	}
	if err := s.PurgeNote(ctx, "user-a", n.ID); err != nil {
		t.Fatalf("PurgeNote: %v", err)
	}
	if _, err := s.GetNote(ctx, "user-a", n.ID); err == nil {
		t.Fatalf("GetNote after purge succeeded, want an error")
	}
	// The real file is gone now.
	if fake.Exists(auth, file) {
		t.Fatal("the purged note file is still in WebDAV")
	}
	if trash, err := s.ListTrash(ctx, "user-a"); err != nil || len(trash) != 0 {
		t.Fatalf("trash after purge = %d (%v), want none", len(trash), err)
	}
}

func TestTrashPurgeByTrashAndExpiry(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	keep := newNote(t, s, "user-a", "Keep", "Body", "")
	drop := newNote(t, s, "user-a", "Drop", "Body", "")
	old := newNote(t, s, "user-a", "Old", "Body", "")

	for _, id := range []int64{keep.ID, drop.ID, old.ID} {
		if err := s.DeleteNote(ctx, "user-a", id); err != nil {
			t.Fatalf("DeleteNote(%d): %v", id, err)
		}
	}

	// Emptying the trash touches only that user.
	ids, err := s.PurgeTrash(ctx, "user-b")
	if err != nil || len(ids) != 0 {
		t.Fatalf("foreign PurgeTrash = %v (%v), want none", ids, err)
	}
	ids, err = s.PurgeTrash(ctx, "user-a")
	if err != nil {
		t.Fatalf("PurgeTrash: %v", err)
	}
	if len(ids) != 3 {
		t.Fatalf("PurgeTrash ids = %v, want the three notes", ids)
	}
	if live, err := s.ListNotes(ctx, "user-a", "", 0, 0); err != nil || len(live) != 0 {
		t.Fatalf("live notes = %d (%v), want none", len(live), err)
	}

	// Expiry purges only the notes deleted before the cutoff.
	expired := newNote(t, s, "user-a", "Expired", "Body", "")
	fresh := newNote(t, s, "user-a", "Fresh", "Body", "")
	for _, id := range []int64{expired.ID, fresh.ID} {
		if err := s.DeleteNote(ctx, "user-a", id); err != nil {
			t.Fatalf("DeleteNote(%d): %v", id, err)
		}
	}
	if _, err := s.db.Exec(`UPDATE notes_index SET deleted_at=? WHERE id=?`, 100, expired.ID); err != nil {
		t.Fatalf("age the trashed note: %v", err)
	}
	ids, err = s.PurgeExpired(ctx, "user-a", 1000)
	if err != nil {
		t.Fatalf("PurgeExpired: %v", err)
	}
	if len(ids) != 1 || ids[0] != expired.ID {
		t.Fatalf("PurgeExpired ids = %v, want only the expired note", ids)
	}
	trash, err := s.ListTrash(ctx, "user-a")
	if err != nil || len(trash) != 1 || trash[0].ID != fresh.ID {
		t.Fatalf("trash = %+v (%v), want only the fresh note", trash, err)
	}
}

func TestCreateWithDuplicateTitleDoesNotOverwrite(t *testing.T) {
	s, fake := openTestStoreWithFake(t)
	ctx := context.Background()
	first := newNote(t, s, "user-a", "hello", "first body", "")
	second := newNote(t, s, "user-a", "hello", "second body", "")
	third := newNote(t, s, "user-a", "hello", "third body", "")

	if second.Title != "hello (2)" || third.Title != "hello (3)" {
		t.Fatalf("titles = %q, %q, want hello (2), hello (3)", second.Title, third.Title)
	}
	if first.ID == second.ID || second.ID == third.ID {
		t.Fatalf("ids = %d, %d, %d, want distinct rows", first.ID, second.ID, third.ID)
	}

	// Each note keeps its own content on its own file.
	for path, want := range map[string]string{
		"hello.md":     "first body",
		"hello (2).md": "second body",
		"hello (3).md": "third body",
	} {
		if got, ok := fake.Content(authFor("user-a"), noteFile(path)); !ok || string(got) != want {
			t.Fatalf("%s = %q (%v), want %q", path, got, ok, want)
		}
	}

	// The second note is readable through its id, not just in the tree.
	got, err := s.GetNote(ctx, "user-a", second.ID)
	if err != nil {
		t.Fatalf("GetNote: %v", err)
	}
	if got.Title != "hello (2)" || got.Content != "second body" {
		t.Fatalf("second note = %+v", got)
	}
}

func TestCreateContinuesAnExistingCounter(t *testing.T) {
	s, fake := openTestStoreWithFake(t)
	newNote(t, s, "user-a", "hello", "a", "")
	newNote(t, s, "user-a", "hello", "b", "")
	// Creating directly with the already-suffixed name does not overwrite either.
	n := newNote(t, s, "user-a", "hello (2)", "c", "")
	if n.Title != "hello (3)" {
		t.Fatalf("title = %q, want hello (3)", n.Title)
	}
	if got, ok := fake.Content(authFor("user-a"), noteFile("hello (2).md")); !ok || string(got) != "b" {
		t.Fatalf("hello (2).md = %q (%v), want the second note untouched", got, ok)
	}
}

func TestCreateWithSameTitleInDifferentCategoriesKeepsBoth(t *testing.T) {
	s, fake := openTestStoreWithFake(t)
	works := newNote(t, s, "user-a", "hello", "w", "work")
	home := newNote(t, s, "user-a", "hello", "h", "home")
	if works.Title != "hello" || home.Title != "hello" {
		t.Fatalf("titles = %q, %q, want both unchanged", works.Title, home.Title)
	}
	if got, ok := fake.Content(authFor("user-a"), noteFile("work/hello.md")); !ok || string(got) != "w" {
		t.Fatalf("work/hello.md = %q (%v)", got, ok)
	}
	if got, ok := fake.Content(authFor("user-a"), noteFile("home/hello.md")); !ok || string(got) != "h" {
		t.Fatalf("home/hello.md = %q (%v)", got, ok)
	}
}

func TestUpdateNoteRenameOntoExistingTitleDoesNotOverwrite(t *testing.T) {
	s, fake := openTestStoreWithFake(t)
	ctx := context.Background()
	one := newNote(t, s, "user-a", "one", "original", "")
	two := newNote(t, s, "user-a", "two", "renamed", "")

	title := "one"
	got, err := s.UpdateNote(ctx, "user-a", two.ID, &title, nil, nil, nil)
	if err != nil {
		t.Fatalf("UpdateNote: %v", err)
	}
	if got.Title != "one (2)" || got.Content != "renamed" {
		t.Fatalf("note = %+v, want title one (2) with its own content", got)
	}
	if c, ok := fake.Content(authFor("user-a"), noteFile("one.md")); !ok || string(c) != "original" {
		t.Fatalf("one.md = %q (%v), want the original note untouched", c, ok)
	}
	if c, ok := fake.Content(authFor("user-a"), noteFile("one (2).md")); !ok || string(c) != "renamed" {
		t.Fatalf("one (2).md = %q (%v), want the renamed note", c, ok)
	}
	// The original note still resolves under its id.
	if stored, err := s.GetNote(ctx, "user-a", one.ID); err != nil || stored.Title != "one" {
		t.Fatalf("original note = %+v (%v)", stored, err)
	}
}

func TestUpdateNoteRenameToItsOwnResolvedTitleKeepsTheNote(t *testing.T) {
	s, fake := openTestStoreWithFake(t)
	ctx := context.Background()
	newNote(t, s, "user-a", "hello", "first", "")
	second := newNote(t, s, "user-a", "hello", "second", "")
	if second.Title != "hello (2)" {
		t.Fatalf("second title = %q, want hello (2)", second.Title)
	}

	title := "hello"
	got, err := s.UpdateNote(ctx, "user-a", second.ID, &title, nil, nil, nil)
	if err != nil {
		t.Fatalf("UpdateNote: %v", err)
	}
	if got.Title != "hello (2)" || got.Content != "second" {
		t.Fatalf("note = %+v, want it kept as hello (2)", got)
	}
	if c, ok := fake.Content(authFor("user-a"), noteFile("hello.md")); !ok || string(c) != "first" {
		t.Fatalf("hello.md = %q (%v), want the first note untouched", c, ok)
	}
	if c, ok := fake.Content(authFor("user-a"), noteFile("hello (2).md")); !ok || string(c) != "second" {
		t.Fatalf("hello (2).md = %q (%v), want the second note kept", c, ok)
	}
}

// TestEditingALargeNoteKeepsItsEnd: a note is read back whole, so saving an
// edit does not cut it.
func TestEditingALargeNoteKeepsItsEnd(t *testing.T) {
	s, fake := openTestStoreWithFake(t)
	ctx := context.Background()
	n := newNote(t, s, "alice", "big", strings.Repeat("x", 1<<20)+"END", "")
	got, err := s.GetNote(ctx, "alice", n.ID)
	if err != nil {
		t.Fatal(err)
	}
	content := "edited " + got.Content
	if _, err := s.UpdateNote(ctx, "alice", n.ID, nil, &content, nil, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := fake.Content(authFor("alice"), noteFile("big.md")); !strings.HasSuffix(string(b), "END") {
		t.Errorf("the note lost its end: %d bytes stored", len(b))
	}
}

// TestListNotesLeavesOutAnOversizedFile: the rest of the notes still load.
func TestListNotesLeavesOutAnOversizedFile(t *testing.T) {
	s, _ := openTestStoreWithFake(t)
	newNote(t, s, "alice", "huge", strings.Repeat("x", 9<<20), "")
	newNote(t, s, "alice", "small", "hi", "")
	notes, err := s.ListNotes(context.Background(), "alice", "", 0, 0)
	if err != nil || len(notes) != 1 || notes[0].Title != "small" {
		t.Errorf("notes = %d, err = %v, want only the small one", len(notes), err)
	}
}

func TestCategoryWithDotsInItsName(t *testing.T) {
	s, _ := openTestStoreWithFake(t)
	newNote(t, s, "alice", "note", "hi", "Misc...")
	notes, err := s.ListNotes(context.Background(), "alice", "", 0, 0)
	if err != nil || len(notes) != 1 || notes[0].Category != "Misc..." {
		t.Errorf("notes = %+v, err = %v", notes, err)
	}
}

// putRaw drops a file into the notes folder from outside the notes API.
func putRaw(t *testing.T, s *Store, user, rel, content string) *noteSession {
	t.Helper()
	ns, err := s.noteSession(context.Background(), user)
	if err != nil {
		t.Fatalf("noteSession: %v", err)
	}
	if err := ns.dav.Put(context.Background(), ns.href(rel), "application/octet-stream", []byte(content)); err != nil {
		t.Fatalf("Put %s: %v", rel, err)
	}
	return ns
}

func TestOnlyTextFilesAreNotes(t *testing.T) {
	s, _ := openTestStoreWithFake(t)
	ctx := context.Background()
	newNote(t, s, "alice", "own", "needle", "")
	for _, rel := range []string{"a.txt", "b.org", "c.markdown", "d.note", "E.MD", "photo.png", "scan.pdf", "noext"} {
		putRaw(t, s, "alice", rel, "needle")
	}

	titles := func(notes []Note) string {
		var out []string
		for _, n := range notes {
			out = append(out, n.Title)
		}
		sort.Strings(out)
		return strings.Join(out, " ")
	}
	const want = "E.MD a.txt b.org c.markdown d.note own"
	notes, err := s.ListNotes(ctx, "alice", "", 0, 0)
	if err != nil || titles(notes) != want {
		t.Errorf("list = %q, err = %v, want %q", titles(notes), err, want)
	}
	found, err := s.SearchNotes(ctx, "alice", "needle", 50)
	if err != nil || titles(found) != want {
		t.Errorf("search = %q, err = %v, want %q", titles(found), err, want)
	}
}

func TestConfiguredSuffixIsAlwaysANote(t *testing.T) {
	s, _ := openTestStoreWithFake(t)
	ctx := context.Background()
	if _, err := s.UpdateSettings(ctx, "alice", Settings{"fileSuffix": ".memo"}); err != nil {
		t.Fatal(err)
	}
	newNote(t, s, "alice", "own", "hi", "")
	notes, err := s.ListNotes(ctx, "alice", "", 0, 0)
	if err != nil || len(notes) != 1 || notes[0].Title != "own" {
		t.Errorf("notes = %+v, err = %v, want the .memo note", notes, err)
	}
}

// An image indexed by an older version still has an id: saving through it
// would replace the file with its content decoded as text.
func TestAnIndexedImageCannotBeOverwritten(t *testing.T) {
	s, fake := openTestStoreWithFake(t)
	ctx := context.Background()
	const png = "\x89PNG\r\n\x1a\n\x00\xff"
	newNote(t, s, "alice", "own", "hi", "") // creates the folder
	ns := putRaw(t, s, "alice", "photo.png", png)
	id, _, _, err := s.indexForPath(ns, "alice", "photo.png")
	if err != nil {
		t.Fatal(err)
	}
	text := "text"
	if _, err := s.UpdateNote(ctx, "alice", id, nil, &text, nil, nil); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("update err = %v, want sql.ErrNoRows", err)
	}
	if got, _ := fake.Content(authFor("alice"), noteFile("photo.png")); string(got) != png {
		t.Errorf("image = %q, want it untouched", got)
	}
}
