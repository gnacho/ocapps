package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"path/filepath"
	"testing"

	commonstore "github.com/gnacho/ocapps/internal/common/store"
	"github.com/gnacho/ocapps/internal/common/webdav"
	"github.com/gnacho/ocapps/internal/notes/webdavtest"
)

// testProvider is a minimal SessionProvider backed by the in-memory fake: it
// builds a fresh Basic client per owner (distinct owners get distinct spaces)
// and resolves the personal space through ListDrives, exactly like the real
// registry.
type testProvider struct {
	baseURL string
}

func newTestProvider(baseURL string) *testProvider {
	return &testProvider{baseURL: baseURL}
}

func (p *testProvider) DavFor(_ context.Context, owner string) *webdav.Client {
	return webdav.New(p.baseURL, owner, "test-token")
}

func (p *testProvider) PersonalSpace(ctx context.Context, owner string) (string, error) {
	drives, err := p.DavFor(ctx, owner).ListDrives(ctx)
	if err != nil {
		return "", err
	}
	for _, d := range drives {
		if d.DriveType == "personal" {
			return d.WebDAVURL, nil
		}
	}
	return "", errors.New("no personal space available")
}

// authFor is the Authorization header value the test client sends for an owner.
func authFor(owner string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(owner+":test-token"))
}

// noteFile is the space-root-relative path of a note file (default notesPath).
func noteFile(rel string) string { return "Notes/" + rel }

func openStoreAt(t *testing.T, dir string) (*Store, error) {
	t.Helper()
	path := filepath.Join(dir, "notes.db")
	db, err := commonstore.Open(path)
	if err != nil {
		return nil, err
	}
	fake := webdavtest.New()
	t.Cleanup(fake.Close)
	s, err := Open(db, path, "", newTestProvider(fake.URL))
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func openTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := openStoreAt(t, t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// openTestStoreWithFake returns the store plus the fake so a test can assert on
// the WebDAV tree directly.
func openTestStoreWithFake(t *testing.T) (*Store, *webdavtest.Server) {
	t.Helper()
	fake := webdavtest.New()
	t.Cleanup(fake.Close)
	path := filepath.Join(t.TempDir(), "notes.db")
	db, err := commonstore.Open(path)
	if err != nil {
		t.Fatalf("common store.Open: %v", err)
	}
	s, err := Open(db, path, "", newTestProvider(fake.URL))
	if err != nil {
		_ = db.Close()
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, fake
}

func TestNotesIsolatedPerUser(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.CreateNote(ctx, "user-a", "alice note", "content", "cat"); err != nil {
		t.Fatalf("CreateNote: %v", err)
	}

	alice, err := s.ListNotes(ctx, "user-a", "", 0, 0)
	if err != nil {
		t.Fatalf("ListNotes alice: %v", err)
	}
	if len(alice) != 1 {
		t.Fatalf("alice sees %d notes, want 1", len(alice))
	}

	bob, err := s.ListNotes(ctx, "user-b", "", 0, 0)
	if err != nil {
		t.Fatalf("ListNotes bob: %v", err)
	}
	if len(bob) != 0 {
		t.Fatalf("bob sees %d notes, want 0", len(bob))
	}
}

func TestGetNoteCrossUserNotFound(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	n, err := s.CreateNote(ctx, "user-a", "t", "c", "cat")
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if _, err := s.GetNote(ctx, "user-b", n.ID); err != sql.ErrNoRows {
		t.Fatalf("GetNote cross-user err = %v, want sql.ErrNoRows", err)
	}
	if _, err := s.GetNote(ctx, "user-a", n.ID); err != nil {
		t.Fatalf("GetNote owner err = %v, want nil", err)
	}
}

func TestUpdateNoteCrossUserNotFound(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	n, err := s.CreateNote(ctx, "user-a", "t", "c", "cat")
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	title := "hijack"
	if _, err := s.UpdateNote(ctx, "user-b", n.ID, &title, nil, nil, nil); err != sql.ErrNoRows {
		t.Fatalf("UpdateNote cross-user err = %v, want sql.ErrNoRows", err)
	}
	got, err := s.GetNote(ctx, "user-a", n.ID)
	if err != nil {
		t.Fatalf("GetNote owner: %v", err)
	}
	if got.Title != "t" {
		t.Fatalf("title = %q, want %q (cross-user update leaked)", got.Title, "t")
	}
}

func TestDeleteNoteCrossUserNotFound(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	n, err := s.CreateNote(ctx, "user-a", "t", "c", "cat")
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if err := s.DeleteNote(ctx, "user-b", n.ID); err != sql.ErrNoRows {
		t.Fatalf("DeleteNote cross-user err = %v, want sql.ErrNoRows", err)
	}
	if _, err := s.GetNote(ctx, "user-a", n.ID); err != nil {
		t.Fatalf("note should still exist for alice: %v", err)
	}
	if err := s.DeleteNote(ctx, "user-a", n.ID); err != nil {
		t.Fatalf("DeleteNote owner err = %v, want nil", err)
	}
}

func TestSettingsIsolatedPerUser(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.UpdateSettings(ctx, "user-a", Settings{"notesPath": "AliceNotes"}); err != nil {
		t.Fatalf("UpdateSettings alice: %v", err)
	}
	bob, err := s.GetSettings(ctx, "user-b")
	if err != nil {
		t.Fatalf("GetSettings bob: %v", err)
	}
	if bob["notesPath"] != "Notes" {
		t.Fatalf("bob notesPath = %q, want default %q", bob["notesPath"], "Notes")
	}
	alice, err := s.GetSettings(ctx, "user-a")
	if err != nil {
		t.Fatalf("GetSettings alice: %v", err)
	}
	if alice["notesPath"] != "AliceNotes" {
		t.Fatalf("alice notesPath = %q, want %q", alice["notesPath"], "AliceNotes")
	}
}

func TestSettingsLazyDefaults(t *testing.T) {
	s := openTestStore(t)
	got, err := s.GetSettings(context.Background(), "user-c")
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if got["notesPath"] != "Notes" || got["fileSuffix"] != ".md" {
		t.Fatalf("lazy defaults = %v, want notesPath=Notes fileSuffix=.md", got)
	}
}
