package webdav

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOptionsClasificacion(t *testing.T) {
	o := DefaultOptions()
	for name, want := range map[string]bool{
		"/Fotos/IMG_0001.JPG":  true,
		"/Fotos/foto.heic":     true,
		"/Fotos/video.mov":     true,
		"/Fotos/clip.WEBM":     true,
		"/Fotos/nota.txt":      false,
		"/Fotos/sin-extension": false,
	} {
		if got := o.IsMedia(name); got != want {
			t.Errorf("IsMedia(%q): got %v, want %v", name, got, want)
		}
	}
	if !o.IsImage("a.png") || o.IsVideo("a.png") {
		t.Error("png must be an image and not a video")
	}
	if !o.IsVideo("a.mp4") || o.IsImage("a.mp4") {
		t.Error("mp4 must be a video and not an image")
	}
	// custom options (they go from the client to the scanner, SPEC §2.1)
	custom := Options{ImageExts: []string{".arw"}}
	if !custom.IsImage("foto.ARW") || custom.IsMedia("foto.jpg") {
		t.Error("custom Options not honored")
	}
}

func TestSpaceFileURL(t *testing.T) {
	c := New("https://internal:9200", "u", "t")
	got := c.SpaceFileURL("https://public.example.com/dav/spaces/personal$alice", "/Fotos/Viaje 2025/IMG 1.heic")
	want := "https://internal:9200/dav/spaces/personal$alice/Fotos/Viaje%202025/IMG%201.heic"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	// empty webdavURL -> base + relPath
	if got := c.SpaceFileURL("", "/Fotos/a.jpg"); got != "https://internal:9200/Fotos/a.jpg" {
		t.Fatalf("fallback: %q", got)
	}
}

const multistatusXML = `<?xml version="1.0"?>
<d:multistatus xmlns:d="DAV:">
  <d:response>
    <d:href>/dav/spaces/personal/Fotos/</d:href>
    <d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat>
  </d:response>
  <d:response>
    <d:href>/dav/spaces/personal/Fotos/IMG.jpg</d:href>
    <d:propstat><d:prop>
      <d:resourcetype/>
      <d:getetag>"abc123"</d:getetag>
      <d:getlastmodified>Mon, 02 Jan 2006 15:04:05 GMT</d:getlastmodified>
      <d:getcontentlength>12345</d:getcontentlength>
      <d:getcontenttype>image/jpeg</d:getcontenttype>
    </d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat>
  </d:response>
  <d:response>
    <d:href>/dav/spaces/personal/Fotos/Viajes/</d:href>
    <d:propstat><d:prop>
      <d:resourcetype><d:collection/></d:resourcetype>
    </d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat>
  </d:response>
</d:multistatus>`

func TestPropfind(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PROPFIND" {
			t.Errorf("method: %s", r.Method)
		}
		if r.Header.Get("Depth") != "1" {
			t.Errorf("Depth: %q", r.Header.Get("Depth"))
		}
		u, p, ok := r.BasicAuth()
		if !ok || u != "alice" || p != "tok" {
			t.Errorf("auth: %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = fmt.Fprint(w, multistatusXML)
	}))
	defer srv.Close()

	c := New(srv.URL, "alice", "tok")
	entries, err := c.Propfind(context.Background(), "/dav/spaces/personal/Fotos/", 1)
	if err != nil {
		t.Fatalf("Propfind: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries: got %d, want 2 (self excluded)", len(entries))
	}
	var img, dir *Entry
	for i := range entries {
		switch entries[i].IsDir {
		case false:
			img = &entries[i]
		case true:
			dir = &entries[i]
		}
	}
	if img == nil || img.Href != "/dav/spaces/personal/Fotos/IMG.jpg" ||
		img.ETag != `"abc123"` || img.Size != 12345 || img.ContentType != "image/jpeg" {
		t.Fatalf("image entry: %+v", img)
	}
	if img.LastModified.IsZero() {
		t.Fatal("LastModified not parsed")
	}
	if dir == nil || dir.Href != "/dav/spaces/personal/Fotos/Viajes/" {
		t.Fatalf("dir entry: %+v", dir)
	}

	if _, err := c.Propfind(context.Background(), "/dav/../etc", 1); err == nil {
		t.Fatal("path traversal not rejected")
	}
	if _, err := c.Propfind(context.Background(), "/dav/x", 2); err == nil {
		t.Fatal("depth>1 not rejected")
	}
}

func TestGetRangeConOffset(t *testing.T) {
	data := []byte("0123456789abcdef")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var off, end int
		if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &off, &end); err != nil {
			t.Errorf("Range: %q", r.Header.Get("Range"))
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, end, len(data)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(data[off : end+1])
	}))
	defer srv.Close()

	c := New(srv.URL, "u", "t")
	got, err := c.GetRange(context.Background(), "/dav/f.bin", 4, 4)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "4567" {
		t.Fatalf("got %q, want %q", got, "4567")
	}
	if _, err := c.GetRange(context.Background(), "/dav/f.bin", -1, 4); err == nil {
		t.Fatal("negative offset not rejected")
	}
	if _, err := c.GetRange(context.Background(), "/dav/f.bin", 0, 0); err == nil {
		t.Fatal("n=0 not rejected")
	}
}

func TestDownloadYMeID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/graph/v1.0/me":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"id":"id-alice"}`)
		case "/dav/f.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = fmt.Fprint(w, "jpeg-bytes")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := New(srv.URL, "u", "t")
	id, err := c.MeID(context.Background())
	if err != nil || id != "id-alice" {
		t.Fatalf("MeID: %q %v", id, err)
	}
	body, ct, err := c.Download(context.Background(), "/dav/f.jpg")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = body.Close() }()
	b, _ := io.ReadAll(body)
	if string(b) != "jpeg-bytes" || ct != "image/jpeg" {
		t.Fatalf("Download: %q %q", b, ct)
	}
}

// TestNewBearerAuth: NewBearer sends "Authorization: Bearer <token>" in ALL
// the operations (Graph, PROPFIND, GET, Range) and never Basic (H8 §2).
func TestNewBearerAuth(t *testing.T) {
	var auths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auths = append(auths, r.Method+" "+r.Header.Get("Authorization"))
		switch {
		case r.URL.Path == "/graph/v1.0/me":
			_, _ = fmt.Fprint(w, `{"id":"u1"}`)
		case r.URL.Path == "/graph/v1.0/me/drives":
			_, _ = fmt.Fprint(w, `{"value":[]}`)
		case r.Method == "PROPFIND":
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = fmt.Fprint(w, `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:"/>`)
		default:
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = fmt.Fprint(w, "data")
		}
	}))
	defer srv.Close()

	c := NewBearer(srv.URL, "oidc-token-123")
	ctx := context.Background()
	if _, err := c.MeID(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListDrives(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Propfind(ctx, "/dav/spaces/x/", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetRange(ctx, "/dav/spaces/x/a.jpg", 0, 4); err != nil {
		t.Fatal(err)
	}
	rc, _, err := c.Download(ctx, "/dav/spaces/x/a.jpg")
	if err != nil {
		t.Fatal(err)
	}
	_ = rc.Close()
	rc2, _, _, err := c.DownloadRange(ctx, "/dav/spaces/x/a.jpg", "bytes=0-3")
	if err != nil {
		t.Fatal(err)
	}
	_ = rc2.Close()

	if len(auths) != 6 {
		t.Fatalf("requests: %d (%v)", len(auths), auths)
	}
	for _, a := range auths {
		if want := " Bearer oidc-token-123"; !strings.HasSuffix(a, want) {
			t.Fatalf("auth %q: want Bearer, not Basic", a)
		}
	}
}

// TestErrUnauthorized: a 401/403 of any operation wraps ErrUnauthorized
// (errors.Is) so that the scanner/worker abort without a soft-delete (H8 §2).
// A 404 from PROPFIND is NOT ErrUnauthorized.
func TestErrUnauthorized(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
		}))
		c := NewBearer(srv.URL, "expired")
		ctx := context.Background()
		if _, err := c.MeID(ctx); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("MeID %d: %v", code, err)
		}
		if _, err := c.ListDrives(ctx); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("ListDrives %d: %v", code, err)
		}
		if _, err := c.Propfind(ctx, "/dav/x/", 1); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("Propfind %d: %v", code, err)
		}
		if _, err := c.GetRange(ctx, "/dav/x/a", 0, 4); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("GetRange %d: %v", code, err)
		}
		if _, _, err := c.Download(ctx, "/dav/x/a"); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("Download %d: %v", code, err)
		}
		if _, _, _, err := c.DownloadRange(ctx, "/dav/x/a", ""); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("DownloadRange %d: %v", code, err)
		}
		srv.Close()
	}

	// a 404 in PROPFIND is not a credential problem
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	c := New(srv.URL, "u", "t")
	if _, err := c.Propfind(context.Background(), "/dav/noexiste/", 1); err == nil || errors.Is(err, ErrUnauthorized) {
		t.Fatalf("404 must not be ErrUnauthorized: %v", err)
	}
}

func TestPutEscribeContenido(t *testing.T) {
	var gotMethod, gotType, gotBody, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotType = r.Header.Get("Content-Type")
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	c := New(srv.URL, "nacho", "token")
	if err := c.Put(context.Background(), "/Fotos/IMG_1.jpg.xmp", "application/rdf+xml", []byte("<xmp/>")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if gotMethod != http.MethodPut {
		t.Errorf("method: got %q, want PUT", gotMethod)
	}
	if gotType != "application/rdf+xml" {
		t.Errorf("content-type: got %q", gotType)
	}
	if gotBody != "<xmp/>" {
		t.Errorf("body: got %q", gotBody)
	}
	if gotAuth == "" {
		t.Error("missing Authorization")
	}
}

func TestPutError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	c := New(srv.URL, "nacho", "token")
	err := c.Put(context.Background(), "/Fotos/IMG_1.jpg.xmp", "application/rdf+xml", []byte("<xmp/>"))
	if err == nil {
		t.Fatal("expected an error on 403")
	}
	if !errors.Is(err, ErrUnauthorized) {
		t.Errorf("expected ErrUnauthorized, got %v", err)
	}
}

func TestGetSmallNoEncontrado(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := New(srv.URL, "nacho", "token")
	data, found, err := c.GetSmall(context.Background(), "/Fotos/IMG_1.jpg.xmp")
	if err != nil {
		t.Fatalf("GetSmall: %v", err)
	}
	if found || data != nil {
		t.Errorf("expected found=false without data, got found=%v data=%q", found, data)
	}
}

func TestGetSmallLeeContenido(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<xmp>hello</xmp>"))
	}))
	defer srv.Close()

	c := New(srv.URL, "nacho", "token")
	data, found, err := c.GetSmall(context.Background(), "/Fotos/IMG_1.jpg.xmp")
	if err != nil {
		t.Fatalf("GetSmall: %v", err)
	}
	if !found || string(data) != "<xmp>hello</xmp>" {
		t.Errorf("got found=%v data=%q", found, data)
	}
}

// TestFileURL: the characters that break the URL are escaped and what already
// comes percent-encoded is respected (a double escape would give 404 on
// everything).
func TestFileURL(t *testing.T) {
	c := &Client{base: "https://cloud.example"}
	cases := map[string]string{
		"/dav/spaces/s/Fotos/a.jpg":         "https://cloud.example/dav/spaces/s/Fotos/a.jpg",
		"/dav/spaces/s/Fotos/Bug #14_1.png": "https://cloud.example/dav/spaces/s/Fotos/Bug%20%2314_1.png",
		"/dav/spaces/s/Fotos/a%20b.jpg":     "https://cloud.example/dav/spaces/s/Fotos/a%20b.jpg",
		"/dav/spaces/s/Fotos/100%.png":      "https://cloud.example/dav/spaces/s/Fotos/100%25.png",
		"/dav/spaces/s/Fotos/qué tal.jpg":   "https://cloud.example/dav/spaces/s/Fotos/qué%20tal.jpg",
	}
	for in, want := range cases {
		if got := c.FileURL(in); got != want {
			t.Errorf("FileURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestPropfindExcludesSelfWithEscapedNames: the server sends the hrefs
// percent-encoded, so a folder with a space or an accent must still be
// recognised as the resource itself and left out of the children. Missing it
// made the photos scanner queue the same folder again and again (issue #72).
func TestPropfindExcludesSelfWithEscapedNames(t *testing.T) {
	const body = `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:">
  <d:response><d:href>/dav/spaces/x/Marca%20Domatix/Dise%C3%B1o/</d:href>
    <d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop>
    <d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
  <d:response><d:href>/dav/spaces/x/Marca%20Domatix/Dise%C3%B1o/logo.png</d:href>
    <d:propstat><d:prop><d:resourcetype/><d:getetag>"e1"</d:getetag></d:prop>
    <d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
</d:multistatus>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = fmt.Fprint(w, body)
	}))
	defer srv.Close()

	c := New(srv.URL, "alice", "tok")
	entries, err := c.Propfind(context.Background(), "/dav/spaces/x/Marca%20Domatix/Dise%C3%B1o/", 1)
	if err != nil {
		t.Fatalf("Propfind: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries: got %d, want 1 (self excluded): %+v", len(entries), entries)
	}
	if entries[0].IsDir || entries[0].Href != "/dav/spaces/x/Marca%20Domatix/Dise%C3%B1o/logo.png" {
		t.Errorf("entry: %+v", entries[0])
	}
}

// TestPropfindExcludesSelfWithoutRequestTrailingSlash: SpaceFileURL never
// appends a trailing slash to a non-root folder's URL, but the server always
// answers a collection's own entry WITH one. Missing this made a caller that
// recurses into every subdirectory it sees (notes' collectNoteFiles) recurse
// into itself forever, one real network round trip per iteration: found live
// in production during the notes Phase 2 validation (Dec-2026).
func TestPropfindExcludesSelfWithoutRequestTrailingSlash(t *testing.T) {
	const body = `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:">
  <d:response><d:href>/dav/spaces/x/Notes/Personal/</d:href>
    <d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop>
    <d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
  <d:response><d:href>/dav/spaces/x/Notes/Personal/Weekend%20hiking%20plan.md</d:href>
    <d:propstat><d:prop><d:resourcetype/><d:getetag>"e1"</d:getetag></d:prop>
    <d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
</d:multistatus>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = fmt.Fprint(w, body)
	}))
	defer srv.Close()

	c := New(srv.URL, "alice", "tok")
	// Request href WITHOUT a trailing slash, as ns.href(dir) builds it for any
	// non-root folder.
	entries, err := c.Propfind(context.Background(), "/dav/spaces/x/Notes/Personal", 1)
	if err != nil {
		t.Fatalf("Propfind: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries: got %d, want 1 (self excluded despite the trailing-slash mismatch): %+v", len(entries), entries)
	}
	if entries[0].IsDir {
		t.Errorf("entry: %+v (the self-entry leaked through as a child directory)", entries[0])
	}
}

func TestMkcolCreadoYExistente(t *testing.T) {
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		if len(methods) == 1 {
			w.WriteHeader(http.StatusCreated)
			return
		}
		// second call: the collection already exists -> 405 is success
		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	defer srv.Close()

	c := New(srv.URL, "alice", "tok")
	ctx := context.Background()
	if err := c.Mkcol(ctx, "/dav/spaces/x/Notes/work"); err != nil {
		t.Fatalf("Mkcol (create): %v", err)
	}
	if err := c.Mkcol(ctx, "/dav/spaces/x/Notes/work"); err != nil {
		t.Fatalf("Mkcol (existing, 405): %v", err)
	}
	if methods[0] != "MKCOL" || methods[1] != "MKCOL" {
		t.Fatalf("methods = %v, want MKCOL twice", methods)
	}
}

func TestMkcolError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	c := New(srv.URL, "alice", "tok")
	err := c.Mkcol(context.Background(), "/dav/spaces/x/Notes")
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Mkcol 403 = %v, want ErrUnauthorized", err)
	}
}

func TestDeleteIdempotente(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		// second call: already gone -> 404 is success
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := New(srv.URL, "alice", "tok")
	ctx := context.Background()
	if err := c.Delete(ctx, "/dav/spaces/x/Notes/todo.md"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := c.Delete(ctx, "/dav/spaces/x/Notes/todo.md"); err != nil {
		t.Fatalf("Delete (404): %v", err)
	}
}

func TestDeleteError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	c := New(srv.URL, "alice", "tok")
	err := c.Delete(context.Background(), "/dav/spaces/x/Notes/todo.md")
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Delete 401 = %v, want ErrUnauthorized", err)
	}
}

func TestMoveConDestinoYOverwrite(t *testing.T) {
	var gotDest, gotOverwrite, gotMethod, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotDest = r.Header.Get("Destination")
		gotOverwrite = r.Header.Get("Overwrite")
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	c := New(srv.URL, "alice", "tok")
	if err := c.Move(context.Background(), "/dav/spaces/x/Notes/a.md", "/dav/spaces/x/Notes/work/a.md"); err != nil {
		t.Fatalf("Move: %v", err)
	}
	if gotMethod != "MOVE" {
		t.Errorf("method = %q, want MOVE", gotMethod)
	}
	if gotDest != srv.URL+"/dav/spaces/x/Notes/work/a.md" {
		t.Errorf("Destination = %q", gotDest)
	}
	if gotOverwrite != "T" {
		t.Errorf("Overwrite = %q, want T", gotOverwrite)
	}
	if gotAuth == "" {
		t.Error("missing Authorization")
	}
}

func TestMoveNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := New(srv.URL, "alice", "tok")
	err := c.Move(context.Background(), "/dav/spaces/x/Notes/a.md", "/dav/spaces/x/Notes/b.md")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("Move 404 = %v, want ErrNotFound", err)
	}
}

// TestPropfindAcceptsDotsInsideANameOnly: only a ".." segment climbs, a folder
// called "Trip..." is an ordinary name.
func TestPropfindAcceptsDotsInsideANameOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(`<d:multistatus xmlns:d="DAV:"></d:multistatus>`))
	}))
	defer srv.Close()
	c := New(srv.URL, "nacho", "token")
	for href, ok := range map[string]bool{
		"/dav/Trip.../":   true,
		"/dav/a..b/":      true,
		"/dav/../etc":     false,
		"/dav/%2e%2e/etc": false,
		"/dav/..":         false,
	} {
		if _, err := c.Propfind(context.Background(), href, 1); (err == nil) != ok {
			t.Errorf("Propfind(%q) err = %v, want accepted = %v", href, err, ok)
		}
	}
}

func TestGetSmallNeverTruncates(t *testing.T) {
	size := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(make([]byte, size))
	}))
	defer srv.Close()
	c := New(srv.URL, "nacho", "token")

	size = maxSmallFile
	if data, found, err := c.GetSmall(context.Background(), "/a.md"); err != nil || !found || len(data) != size {
		t.Errorf("at the limit: len = %d, found = %v, err = %v", len(data), found, err)
	}
	size = maxSmallFile + 1
	if data, _, err := c.GetSmall(context.Background(), "/a.md"); !errors.Is(err, ErrTooLarge) || data != nil {
		t.Errorf("over the limit: len = %d, err = %v, want ErrTooLarge", len(data), err)
	}
}
