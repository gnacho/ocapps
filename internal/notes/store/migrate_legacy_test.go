package store

import (
	"context"
	"testing"
)

// seedLegacyNote inserts a row directly into the legacy `notes` table (the
// table the migrations create and never drop), mirroring the store_test.go
// fixture style, and returns its assigned id.
func seedLegacyNote(t *testing.T, s *Store, user, title, content, category string, favorite bool, deletedAt int64) int64 {
	t.Helper()
	favInt := 0
	if favorite {
		favInt = 1
	}
	res, err := s.db.Exec(
		`INSERT INTO notes (title, content, category, favorite, modified, etag, user, deleted_at) VALUES (?,?,?,?,0,'',?,?)`,
		title, content, category, favInt, user, deletedAt,
	)
	if err != nil {
		t.Fatalf("seedLegacyNote: %v", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("LastInsertId: %v", err)
	}
	return id
}

func TestMigrateLegacyNotesDryRunWritesNothing(t *testing.T) {
	s, fake := openTestStoreWithFake(t)
	ctx := context.Background()
	user := "user-a"
	seedLegacyNote(t, s, user, "My note", "body", "work", true, 0)

	results, err := s.MigrateLegacyNotes(ctx, user, true)
	if err != nil {
		t.Fatalf("MigrateLegacyNotes dry-run: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("results = %d, want 1", len(results))
	}
	r := results[0]
	if r.Path != "work/My note.md" {
		t.Fatalf("path = %q, want %q", r.Path, "work/My note.md")
	}
	if r.Bytes != len("body") {
		t.Fatalf("bytes = %d, want %d", r.Bytes, len("body"))
	}
	if !r.Favorite {
		t.Fatalf("favorite = false, want true")
	}
	if r.Applied {
		t.Fatalf("applied = true, want false on dry run")
	}
	if fake.Exists(authFor(user), noteFile("work/My note.md")) {
		t.Fatalf("dry run wrote a WebDAV file")
	}

	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM notes_index`).Scan(&n); err != nil {
		t.Fatalf("count notes_index: %v", err)
	}
	if n != 0 {
		t.Fatalf("dry run wrote %d notes_index rows, want 0", n)
	}
}

func TestMigrateLegacyNotesApplyPreservesIDAndState(t *testing.T) {
	s, fake := openTestStoreWithFake(t)
	ctx := context.Background()
	user := "user-a"
	id := seedLegacyNote(t, s, user, "My note", "body", "work", true, 0)
	trashID := seedLegacyNote(t, s, user, "Trashed", "trash body", "", false, 12345)

	results, err := s.MigrateLegacyNotes(ctx, user, false)
	if err != nil {
		t.Fatalf("MigrateLegacyNotes apply: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("results = %d, want 2", len(results))
	}
	if !results[0].Applied {
		t.Fatalf("applied = false, want true")
	}

	content, ok := fake.Content(authFor(user), noteFile("work/My note.md"))
	if !ok {
		t.Fatalf("note file not found after apply")
	}
	if string(content) != "body" {
		t.Fatalf("file content = %q, want %q", content, "body")
	}

	got, err := s.GetNote(ctx, user, id)
	if err != nil {
		t.Fatalf("GetNote: %v", err)
	}
	if got.ID != id {
		t.Fatalf("GetNote id = %d, want legacy id %d", got.ID, id)
	}
	if !got.Favorite {
		t.Fatalf("GetNote favorite = false, want true")
	}

	// The trashed legacy note migrated too, preserving its trash state.
	trash, err := s.ListTrash(ctx, user)
	if err != nil {
		t.Fatalf("ListTrash: %v", err)
	}
	if len(trash) != 1 {
		t.Fatalf("ListTrash len = %d, want 1", len(trash))
	}
	if trash[0].ID != trashID {
		t.Fatalf("trash id = %d, want %d", trash[0].ID, trashID)
	}
	if trash[0].DeletedAt != 12345 {
		t.Fatalf("trash deleted_at = %d, want 12345", trash[0].DeletedAt)
	}
}

func TestMigrateLegacyNotesIdempotent(t *testing.T) {
	s, _ := openTestStoreWithFake(t)
	ctx := context.Background()
	user := "user-a"
	seedLegacyNote(t, s, user, "My note", "body", "work", false, 0)

	if _, err := s.MigrateLegacyNotes(ctx, user, false); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	if _, err := s.MigrateLegacyNotes(ctx, user, false); err != nil {
		t.Fatalf("second apply: %v", err)
	}

	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM notes_index WHERE user=?`, user).Scan(&n); err != nil {
		t.Fatalf("count notes_index: %v", err)
	}
	if n != 1 {
		t.Fatalf("notes_index count = %d, want 1 (no duplicate)", n)
	}
}

func TestMigrateLegacyNotesIsolatedPerUser(t *testing.T) {
	s, _ := openTestStoreWithFake(t)
	ctx := context.Background()
	seedLegacyNote(t, s, "user-a", "alice note", "alice body", "cat", false, 0)
	seedLegacyNote(t, s, "user-b", "bob note", "bob body", "cat", false, 0)

	results, err := s.MigrateLegacyNotes(ctx, "user-a", false)
	if err != nil {
		t.Fatalf("MigrateLegacyNotes user-a: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("results = %d, want 1", len(results))
	}

	bob, err := s.ListNotes(ctx, "user-b", "", 0, 0)
	if err != nil {
		t.Fatalf("ListNotes user-b: %v", err)
	}
	if len(bob) != 0 {
		t.Fatalf("user-b sees %d notes, want 0 (migration leaked)", len(bob))
	}

	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM notes_index WHERE user='user-b'`).Scan(&n); err != nil {
		t.Fatalf("count user-b notes_index: %v", err)
	}
	if n != 0 {
		t.Fatalf("user-b notes_index rows = %d, want 0", n)
	}
}
