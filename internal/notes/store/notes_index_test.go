package store

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	commonstore "github.com/gnacho/ocapps/internal/common/store"
	"github.com/gnacho/ocapps/internal/notes/webdavtest"
)

// rawDav changes the user's files without going through the store, like the
// OpenCloud web does.
func rawDav(t *testing.T, fake *webdavtest.Server, method, rel, body string) {
	t.Helper()
	req, err := http.NewRequest(method, fake.URL+"/dav/"+webdavtest.SpaceID(authFor("alice"))+"/"+rel, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", authFor("alice"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 {
		t.Fatalf("%s %s = %s", method, rel, resp.Status)
	}
}

func wantFile(t *testing.T, fake *webdavtest.Server, rel, want string) {
	t.Helper()
	if b, ok := fake.Content(authFor("alice"), rel); !ok || string(b) != want {
		t.Errorf("%s = %q (exists %v), want %q", rel, b, ok, want)
	}
}

func ptr(s string) *string { return &s }

func TestEditingAFileWithAnotherExtension(t *testing.T) {
	s, fake := openTestStoreWithFake(t)
	ctx := context.Background()
	newNote(t, s, "alice", "seed", "", "")
	rawDav(t, fake, "PUT", "Notes/todo.txt", "original")
	var id int64
	notes, err := s.ListNotes(ctx, "alice", "", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range notes {
		if n.Title == "todo.txt" {
			id = n.ID
		}
	}

	if _, err := s.UpdateNote(ctx, "alice", id, ptr("todo.txt"), ptr("edited"), ptr(""), nil); err != nil {
		t.Fatal(err)
	}
	wantFile(t, fake, "Notes/todo.txt", "edited")
	if fake.Exists(authFor("alice"), "Notes/todo.txt.md") {
		t.Error("the edit created a second file")
	}

	n, err := s.UpdateNote(ctx, "alice", id, ptr("list"), nil, ptr("work"), nil)
	if err != nil || n.Title != "list.txt" {
		t.Fatalf("rename = %+v, %v", n, err)
	}
	wantFile(t, fake, "Notes/work/list.txt", "edited")
}

func TestTrashBelongsToItsFolder(t *testing.T) {
	s, fake := openTestStoreWithFake(t)
	ctx := context.Background()
	n := newNote(t, s, "alice", "ideas", "old", "")
	if err := s.DeleteNote(ctx, "alice", n.ID); err != nil {
		t.Fatal(err)
	}
	rawDav(t, fake, "MKCOL", "Docs", "")
	rawDav(t, fake, "PUT", "Docs/ideas.md", "another note")
	if _, err := s.UpdateSettings(ctx, "alice", Settings{"notesPath": "Docs"}); err != nil {
		t.Fatal(err)
	}

	if live, err := s.ListNotes(ctx, "alice", "", 0, 0); err != nil || len(live) != 1 {
		t.Errorf("live notes = %d, %v, want the one in Docs", len(live), err)
	}
	if trash, err := s.ListTrash(ctx, "alice"); err != nil || len(trash) != 0 {
		t.Errorf("trash = %d, %v, want none in this folder", len(trash), err)
	}
	if err := s.PurgeNote(ctx, "alice", n.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("PurgeNote = %v, want ErrNoRows", err)
	}
	if _, err := s.PurgeTrash(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	wantFile(t, fake, "Docs/ideas.md", "another note")

	// Back in the first folder the trash is still there and can be emptied.
	if _, err := s.UpdateSettings(ctx, "alice", Settings{"notesPath": "Notes"}); err != nil {
		t.Fatal(err)
	}
	if ids, err := s.PurgeTrash(ctx, "alice"); err != nil || len(ids) != 1 {
		t.Errorf("purged = %v, %v, want the note", ids, err)
	}
	if fake.Exists(authFor("alice"), noteFile("ideas.md")) {
		t.Error("the trashed note is still there")
	}
}

// TestPurgeSkipsTrashOfUnknownFolder: rows from before the folder was recorded
// stay in the trash, where they can be restored or purged one by one.
func TestPurgeSkipsTrashOfUnknownFolder(t *testing.T) {
	s, fake := openTestStoreWithFake(t)
	ctx := context.Background()
	n := newNote(t, s, "alice", "old", "body", "")
	if err := s.DeleteNote(ctx, "alice", n.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE notes_index SET root=NULL`); err != nil {
		t.Fatal(err)
	}
	for name, purge := range map[string]func() ([]int64, error){
		"PurgeTrash":   func() ([]int64, error) { return s.PurgeTrash(ctx, "alice") },
		"PurgeExpired": func() ([]int64, error) { return s.PurgeExpired(ctx, "alice", 1<<40) },
	} {
		if ids, err := purge(); err != nil || len(ids) != 0 {
			t.Errorf("%s = %v, %v, want nothing purged", name, ids, err)
		}
	}
	wantFile(t, fake, noteFile("old.md"), "body")
	if live, err := s.ListNotes(ctx, "alice", "", 0, 0); err != nil || len(live) != 0 {
		t.Errorf("live = %d, %v, want the note still in the trash", len(live), err)
	}
	if err := s.PurgeNote(ctx, "alice", n.ID); err != nil {
		t.Errorf("PurgeNote: %v", err)
	}
}

func TestNewNoteIsNotBornInTheTrash(t *testing.T) {
	s, fake := openTestStoreWithFake(t)
	ctx := context.Background()
	old := newNote(t, s, "alice", "shopping", "v1", "")
	if err := s.DeleteNote(ctx, "alice", old.ID); err != nil {
		t.Fatal(err)
	}
	rawDav(t, fake, "DELETE", "Notes/shopping.md", "")

	n := newNote(t, s, "alice", "shopping", "v2", "")
	if got, err := s.GetNote(ctx, "alice", n.ID); err != nil || got.Content != "v2" {
		t.Errorf("GetNote = %+v, %v", got, err)
	}
	if n.ID == old.ID {
		t.Error("the new note took the id of the deleted one")
	}
}

func TestAttachmentsFollowTheCategory(t *testing.T) {
	s, fake := openTestStoreWithFake(t)
	ctx := context.Background()
	n := newNote(t, s, "alice", "a", "", "")
	dir := attachmentsRel("", n.ID)
	rawDav(t, fake, "MKCOL", "Notes/"+dir, "")
	rawDav(t, fake, "PUT", "Notes/"+dir+"/x.png", "first")
	if _, err := s.UpdateNote(ctx, "alice", n.ID, nil, nil, ptr("work"), nil); err != nil {
		t.Fatal(err)
	}
	wantFile(t, fake, "Notes/work/"+dir+"/x.png", "first")

	// A folder already there, left by an earlier move, keeps its files.
	rawDav(t, fake, "MKCOL", "Notes/"+dir, "")
	rawDav(t, fake, "PUT", "Notes/"+dir+"/old.png", "old")
	if _, err := s.UpdateNote(ctx, "alice", n.ID, nil, nil, ptr(""), nil); err != nil {
		t.Fatal(err)
	}
	wantFile(t, fake, "Notes/"+dir+"/x.png", "first")
	wantFile(t, fake, "Notes/"+dir+"/old.png", "old")
}

func TestConcurrentCreatesKeepEveryNote(t *testing.T) {
	s, _ := openTestStoreWithFake(t)
	ctx := context.Background()
	newNote(t, s, "alice", "warm", "", "")
	titles := make([]string, 8)
	var wg sync.WaitGroup
	for i := range titles {
		wg.Go(func() {
			if n, err := s.CreateNote(ctx, "alice", "same", "body", ""); err != nil {
				t.Error(err)
			} else {
				titles[i] = n.Title
			}
		})
	}
	wg.Wait()
	seen := map[string]bool{}
	for _, title := range titles {
		if seen[title] {
			t.Errorf("two notes were written to %q", title)
		}
		seen[title] = true
	}
}

// TestUpdateIfMatchRejectsAChangeInBetween: the file changes after the store
// read it, so only the condition sent with the write can notice.
func TestUpdateIfMatchRejectsAChangeInBetween(t *testing.T) {
	s, fake := openTestStoreWithFake(t)
	ctx := context.Background()
	n := newNote(t, s, "alice", "a", "v1", "")
	rawDav(t, fake, "PUT", "Notes/a.md", "from another device")
	_, err := s.UpdateNoteIfMatch(ctx, "alice", n.ID, n.Etag, ptr("b"), ptr("mine"), nil, nil)
	if !errors.Is(err, ErrConflict) {
		t.Errorf("err = %v, want ErrConflict", err)
	}
	dav := s.provider.DavFor(ctx, "alice")
	ns, err := s.noteSession(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := dav.PutIfMatch(ctx, ns.href("a.md"), "", []byte("mine"), n.Etag); err == nil {
		t.Error("PutIfMatch replaced a newer version")
	}
	wantFile(t, fake, "Notes/a.md", "from another device")
}

// TestIndexMigrationKeepsIds: rows keep their id, and the ids of purged notes
// are not used again.
func TestIndexMigrationKeepsIds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.db")
	db, err := commonstore.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, f := range []string{"001_initial", "002_multiuser", "003_notes_trash", "004_webdav_index"} {
		b, err := migrationsFS.ReadFile("migrations/" + f + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(b)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`PRAGMA user_version = 4;
		INSERT INTO notes_index (id, user, path, favorite, deleted_at) VALUES (7, 'alice', 'a.md', 1, 0), (9, 'alice', 'b.md', 0, 5);
		DELETE FROM notes_index WHERE id = 9`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(db, path, ""); err != nil {
		t.Fatal(err)
	}
	var id, fav int64
	if err := db.QueryRow(`SELECT id, favorite FROM notes_index WHERE path='a.md' AND root IS NULL`).Scan(&id, &fav); err != nil || id != 7 || fav != 1 {
		t.Errorf("row = %d, %d, %v, want 7, 1", id, fav, err)
	}
	res, err := db.Exec(`INSERT INTO notes_index (user, root, path) VALUES ('alice', 'Notes', 'c.md')`)
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := res.LastInsertId(); id != 10 {
		t.Errorf("new id = %d, want 10", id)
	}
}

func TestTitleWithASlash(t *testing.T) {
	s, _ := openTestStoreWithFake(t)
	ctx := context.Background()
	n, err := s.CreateNote(ctx, "alice", "1/2 cup", "body", "")
	if err != nil || n.Title != "1-2 cup" || n.Category != "" {
		t.Fatalf("create = %+v, %v", n, err)
	}
	if n, err = s.UpdateNote(ctx, "alice", n.ID, ptr("3/4 cup"), nil, nil, nil); err != nil || n.Title != "3-4 cup" || n.Category != "" {
		t.Errorf("rename = %+v, %v", n, err)
	}
}
