package api

// The retention window of the trash has to apply to everybody, including the
// user who never opens the trash view.

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	commonstore "github.com/gnacho/ocapps/internal/common/store"
	"github.com/gnacho/ocapps/internal/notes/store"
	"github.com/gnacho/ocapps/internal/notes/webdavtest"
)

// newServerWithDB is newTestServer plus the handle to the database, so a test
// can age a trashed note without going through the API.
func newServerWithDB(t *testing.T) (*Server, *sql.DB) {
	t.Helper()
	fake := webdavtest.New()
	t.Cleanup(fake.Close)
	path := filepath.Join(t.TempDir(), "notes.db")
	db, err := commonstore.Open(path)
	if err != nil {
		t.Fatalf("common store.Open: %v", err)
	}
	prov := newTestProvider(fake.URL)
	s, err := store.Open(db, path, "", prov)
	if err != nil {
		_ = db.Close()
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return NewServer(Base, "", s, nil, nil, nil, prov), db
}

func TestTrashRetentionAppliesWithoutOpeningTheTrash(t *testing.T) {
	s, db := newServerWithDB(t)
	ctx := context.Background()

	old, err := s.store.CreateNote(ctx, "user-a", "old", "body", "")
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := s.store.CreateNote(ctx, "user-a", "fresh", "body", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.DeleteNote(ctx, "user-a", old.ID); err != nil {
		t.Fatal(err)
	}
	// Age the first one past the retention window.
	expired := time.Now().Add(-trashRetention - time.Hour).Unix()
	if _, err := db.Exec(`UPDATE notes_index SET deleted_at=? WHERE id=?`, expired, old.ID); err != nil {
		t.Fatal(err)
	}

	// Trashing another note is the only thing the user does: no GET of the
	// trash, which is where the sweep used to live.
	req := authedRequest(http.MethodDelete, Base+"notes/"+strconv.FormatInt(fresh.ID, 10), nil)
	w := httptest.NewRecorder()
	s.handleDeleteNote(w, req, fresh.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("delete = %d, want 200 (%s)", w.Code, w.Body.String())
	}

	var rows int
	if err := db.QueryRow(`SELECT count(*) FROM notes_index WHERE id=?`, old.ID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatal("the expired note survived: the retention only applies when the trash is listed")
	}
	// The one just trashed stays: it is inside the window.
	if err := db.QueryRow(`SELECT count(*) FROM notes_index WHERE id=? AND deleted_at>0`, fresh.ID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatal("the note just trashed was purged with the expired ones")
	}
}
