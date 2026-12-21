package attachments

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/gnacho/ocapps/internal/common/webdav"
	"github.com/gnacho/ocapps/internal/notes/webdavtest"
)

// newTestEnv builds a store, the fake server, a WebDAV client for one user, the
// resolved notes root URL and the Authorization header (for asserting on the
// fake tree).
func newTestEnv(t *testing.T) (*Store, *webdavtest.Server, *webdav.Client, string, string) {
	t.Helper()
	fake := webdavtest.New()
	t.Cleanup(fake.Close)
	s, err := New(slog.Default())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	dav := webdav.New(fake.URL, "user-a", "tok")
	auth := "Basic " + base64.StdEncoding.EncodeToString([]byte("user-a:tok"))
	drives, err := dav.ListDrives(context.Background())
	if err != nil {
		t.Fatalf("ListDrives: %v", err)
	}
	notesRoot := dav.SpaceFileURL(drives[0].WebDAVURL, "Notes")
	return s, fake, dav, notesRoot, auth
}

func TestSaveOpenRoundtrip(t *testing.T) {
	s, fake, dav, notesRoot, auth := newTestEnv(t)
	ctx := context.Background()

	apiPath, err := s.Save(ctx, dav, notesRoot, "", 7, "note.txt", strings.NewReader("hello world"))
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if apiPath != ".attachments.7/note.txt" {
		t.Fatalf("apiPath = %q, want %q", apiPath, ".attachments.7/note.txt")
	}

	rc, size, ct, err := s.Open(ctx, dav, notesRoot, "", 7, apiPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = rc.Close() }()

	body, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(body) != "hello world" {
		t.Fatalf("body = %q, want %q", body, "hello world")
	}
	if size != int64(len("hello world")) {
		t.Fatalf("size = %d, want %d", size, len("hello world"))
	}
	if !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("content type = %q, want text/plain", ct)
	}
	// The file is a real entry in the user's space.
	if got, ok := fake.Content(auth, "Notes/.attachments.7/note.txt"); !ok || string(got) != "hello world" {
		t.Fatalf("file content = %q (%v)", got, ok)
	}
}

func TestSaveDetectsImageContentType(t *testing.T) {
	s, _, dav, notesRoot, _ := newTestEnv(t)
	ctx := context.Background()

	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)
	apiPath, err := s.Save(ctx, dav, notesRoot, "", 1, "photo.png", bytes.NewReader(png))
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	rc, _, ct, err := s.Open(ctx, dav, notesRoot, "", 1, apiPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = rc.Close() }()

	if ct != "image/png" {
		t.Fatalf("content type = %q, want image/png", ct)
	}
}

func TestSaveDeduplicatesNames(t *testing.T) {
	s, _, dav, notesRoot, _ := newTestEnv(t)
	ctx := context.Background()

	first, err := s.Save(ctx, dav, notesRoot, "", 7, "photo.png", strings.NewReader("first"))
	if err != nil {
		t.Fatalf("Save first: %v", err)
	}
	second, err := s.Save(ctx, dav, notesRoot, "", 7, "photo.png", strings.NewReader("second"))
	if err != nil {
		t.Fatalf("Save second: %v", err)
	}
	third, err := s.Save(ctx, dav, notesRoot, "", 7, "photo.png", strings.NewReader("third"))
	if err != nil {
		t.Fatalf("Save third: %v", err)
	}

	if first != ".attachments.7/photo.png" {
		t.Fatalf("first = %q", first)
	}
	if second != ".attachments.7/photo (1).png" {
		t.Fatalf("second = %q, want .attachments.7/photo (1).png", second)
	}
	if third != ".attachments.7/photo (2).png" {
		t.Fatalf("third = %q, want .attachments.7/photo (2).png", third)
	}

	// Each upload keeps its own content.
	for want, path := range map[string]string{"first": first, "second": second, "third": third} {
		rc, _, _, err := s.Open(ctx, dav, notesRoot, "", 7, path)
		if err != nil {
			t.Fatalf("Open %s: %v", path, err)
		}
		body, _ := io.ReadAll(rc)
		_ = rc.Close()
		if string(body) != want {
			t.Fatalf("%s content = %q, want %q", path, body, want)
		}
	}
}

func TestSaveDeduplicatesWithoutExtension(t *testing.T) {
	s, _, dav, notesRoot, _ := newTestEnv(t)
	ctx := context.Background()

	first, err := s.Save(ctx, dav, notesRoot, "", 3, "notes", strings.NewReader("a"))
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	second, err := s.Save(ctx, dav, notesRoot, "", 3, "notes", strings.NewReader("b"))
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if first != ".attachments.3/notes" {
		t.Fatalf("first = %q", first)
	}
	if second != ".attachments.3/notes (1)" {
		t.Fatalf("second = %q, want .attachments.3/notes (1)", second)
	}
}

func TestSaveSanitizesPathLikeName(t *testing.T) {
	s, fake, dav, notesRoot, auth := newTestEnv(t)
	ctx := context.Background()

	apiPath, err := s.Save(ctx, dav, notesRoot, "", 4, "../../evil.txt", strings.NewReader("x"))
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if apiPath != ".attachments.4/evil.txt" {
		t.Fatalf("apiPath = %q, want .attachments.4/evil.txt", apiPath)
	}
	if _, ok := fake.Content(auth, "Notes/.attachments.4/evil.txt"); !ok {
		t.Fatalf("expected the file inside the note folder")
	}
}

func TestSaveRejectsEmptyName(t *testing.T) {
	s, _, dav, notesRoot, _ := newTestEnv(t)
	ctx := context.Background()

	for _, name := range []string{"", ".", ".."} {
		if _, err := s.Save(ctx, dav, notesRoot, "", 5, name, strings.NewReader("x")); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("Save(%q) error = %v, want ErrInvalidPath", name, err)
		}
	}
}

func TestSaveTooLarge(t *testing.T) {
	s, fake, dav, notesRoot, auth := newTestEnv(t)
	ctx := context.Background()

	_, err := s.Save(ctx, dav, notesRoot, "", 9, "big.bin", io.LimitReader(zeroReader{}, maxAttachmentBytes+1))
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("error = %v, want ErrTooLarge", err)
	}

	// No partial file must be left behind.
	if fake.Exists(auth, "Notes/.attachments.9/big.bin") {
		t.Fatalf("leftover file after a failed upload")
	}
}

func TestOpenRejectsInvalidPaths(t *testing.T) {
	s, _, dav, notesRoot, _ := newTestEnv(t)
	ctx := context.Background()

	if _, err := s.Save(ctx, dav, notesRoot, "", 7, "photo.png", strings.NewReader("x")); err != nil {
		t.Fatalf("Save: %v", err)
	}

	bad := []string{
		"",
		"photo.png",
		".attachments.7/",
		".attachments.7/..",
		".attachments.7/../secret",
		".attachments.7/sub/photo.png",
		".attachments.8/photo.png",
		".attachments.7photo.png",
	}
	for _, p := range bad {
		if _, _, _, err := s.Open(ctx, dav, notesRoot, "", 7, p); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("Open(%q) error = %v, want ErrInvalidPath", p, err)
		}
	}

	if _, _, _, err := s.Open(ctx, dav, notesRoot, "", 7, ".attachments.7/photo.png"); err != nil {
		t.Fatalf("Open of the valid path failed: %v", err)
	}
}

func TestDeleteNote(t *testing.T) {
	s, _, dav, notesRoot, _ := newTestEnv(t)
	ctx := context.Background()

	apiPath, err := s.Save(ctx, dav, notesRoot, "", 11, "photo.png", strings.NewReader("x"))
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := s.DeleteNote(ctx, dav, notesRoot, "", 11); err != nil {
		t.Fatalf("DeleteNote: %v", err)
	}
	if _, _, _, err := s.Open(ctx, dav, notesRoot, "", 11, apiPath); err == nil {
		t.Fatal("Open after DeleteNote succeeded, want error")
	}
	// Deleting an unknown note is not an error.
	if err := s.DeleteNote(ctx, dav, notesRoot, "", 12); err != nil {
		t.Fatalf("DeleteNote(unknown) = %v, want nil", err)
	}
}

// zeroReader yields zero bytes forever, used to exercise the size cap without
// allocating a large buffer.
type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}
