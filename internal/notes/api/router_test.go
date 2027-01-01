package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/common/auth"
	"github.com/gnacho/ocapps/internal/common/imgproxy"
	"github.com/gnacho/ocapps/internal/notes/attachments"
	"github.com/gnacho/ocapps/internal/notes/store"
)

const (
	testUser     = "alice"
	testAppToken = "app-token"
	testGraphID  = "id-alice"
)

// graphStub answers /graph/v1.0/me with a single valid Basic credential, so the
// router can be exercised through its real authentication middleware.
func graphStub(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/graph/v1.0/me" {
			http.NotFound(w, r)
			return
		}
		u, p, ok := r.BasicAuth()
		if !ok || u != testUser || p != testAppToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"id":                       testGraphID,
			"displayName":              "Alice Liddell",
			"onPremisesSamAccountName": testUser,
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// newRouterServer builds the full Server (validator, image proxy and
// attachments included) over a temporary store and returns it with its router.
func newRouterServer(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	s := newTestServer(t)
	dataDir := t.TempDir()

	images, err := imgproxy.New(dataDir, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("imgproxy.New: %v", err)
	}
	atts, err := attachments.New(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("attachments.New: %v", err)
	}

	g := graphStub(t)
	s.validator = auth.NewGraphValidator(g.URL, auth.MultiTenant(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.images = images
	s.attachments = atts
	return s, s.Router()
}

// do performs an authenticated request against the router.
func do(t *testing.T, h http.Handler, method, path string, body io.Reader) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, body)
	req.SetBasicAuth(testUser, testAppToken)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestRouterRejectsRequestsWithoutCredentials(t *testing.T) {
	_, h := newRouterServer(t)

	req := httptest.NewRequest(http.MethodGet, Base+"notes", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
	// The versions header is set on every API response, 401 included.
	if got := w.Header().Get(APIVersionsHeader); got != AllowedAPIVersions {
		t.Fatalf("%s = %q, want %q", APIVersionsHeader, got, AllowedAPIVersions)
	}
	if got := w.Header().Get("WWW-Authenticate"); !strings.Contains(got, "Basic") {
		t.Fatalf("WWW-Authenticate = %q, want a Basic challenge", got)
	}
}

func TestRouterPreflightNeedsNoAuth(t *testing.T) {
	_, h := newRouterServer(t)

	req := httptest.NewRequest(http.MethodOptions, Base+"notes", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", w.Code)
	}
	if got := w.Header().Get(APIVersionsHeader); got != AllowedAPIVersions {
		t.Fatalf("%s = %q on the preflight", APIVersionsHeader, got)
	}
}

// TestRouterNoteLifecycle walks the whole CRUD chain through the router, which
// also covers the handler dispatchers (notes, notes/{id}) and the shadow user
// injection of the middleware chain.
func TestRouterNoteLifecycle(t *testing.T) {
	_, h := newRouterServer(t)

	// Create.
	w := do(t, h, http.MethodPost, Base+"notes", strings.NewReader(`{"title":"Shopping","content":"milk","category":"life"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("create status = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	var created store.Note
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created note: %v", err)
	}
	// The note is scoped by the graph id the validator returned, never by the
	// username.
	if created.ID == 0 {
		t.Fatalf("created note has no id: %+v", created)
	}

	// List.
	w = do(t, h, http.MethodGet, Base+"notes", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", w.Code)
	}
	var list []store.Note
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("list = %+v, want the created note", list)
	}

	notePath := fmt.Sprintf("%snotes/%d", Base, created.ID)

	// Read.
	w = do(t, h, http.MethodGet, notePath, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get status = %d, want 200", w.Code)
	}
	if etag := w.Header().Get("ETag"); etag == "" || etag != created.Etag {
		t.Fatalf("ETag = %q, want %q", etag, created.Etag)
	}

	// Update.
	w = do(t, h, http.MethodPut, notePath, strings.NewReader(`{"title":"Shopping 2","favorite":1}`))
	if w.Code != http.StatusOK {
		t.Fatalf("update status = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	var updated store.Note
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated note: %v", err)
	}
	if updated.Title != "Shopping 2" || !updated.Favorite {
		t.Fatalf("updated note = %+v, want the new title and favorite", updated)
	}

	// Delete.
	w = do(t, h, http.MethodDelete, notePath, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("delete status = %d, want 200", w.Code)
	}
	if strings.TrimSpace(w.Body.String()) != "{}" {
		t.Fatalf("delete body = %q, want {}", w.Body.String())
	}

	// Gone.
	w = do(t, h, http.MethodGet, notePath, nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("get after delete = %d, want 404", w.Code)
	}
}

func TestRouterCreateNoteDefaultsTheTitle(t *testing.T) {
	_, h := newRouterServer(t)

	w := do(t, h, http.MethodPost, Base+"notes", strings.NewReader(`{"content":"no title"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	var created store.Note
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if created.Title != "New note" {
		t.Fatalf("title = %q, want the default", created.Title)
	}
}

func TestRouterCreateNoteRejectsInvalidJSON(t *testing.T) {
	_, h := newRouterServer(t)

	w := do(t, h, http.MethodPost, Base+"notes", strings.NewReader(`{`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestRouterUpdateNoteRejectsInvalidFavorite(t *testing.T) {
	_, h := newRouterServer(t)

	created := createNote(t, h, "T", "c")
	w := do(t, h, http.MethodPut, fmt.Sprintf("%snotes/%d", Base, created.ID), strings.NewReader(`{"favorite":"yes"}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for an unusable favorite value", w.Code)
	}
}

func TestRouterUpdateNoteHonoursIfMatch(t *testing.T) {
	_, h := newRouterServer(t)

	created := createNote(t, h, "T", "c")
	req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("%snotes/%d", Base, created.ID), strings.NewReader(`{"title":"x"}`))
	req.SetBasicAuth(testUser, testAppToken)
	req.Header.Set("If-Match", `"stale-etag"`)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusPreconditionFailed {
		t.Fatalf("status = %d, want 412 on a stale If-Match", w.Code)
	}
	var current store.Note
	if err := json.Unmarshal(w.Body.Bytes(), &current); err != nil {
		t.Fatalf("decode current note: %v", err)
	}
	if current.Title != "T" {
		t.Fatalf("title = %q, the note must not change on 412", current.Title)
	}
}

func TestRouterNoteIDValidation(t *testing.T) {
	_, h := newRouterServer(t)

	if w := do(t, h, http.MethodGet, Base+"notes/not-a-number", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
	// A trailing slash with no id is not a note.
	if w := do(t, h, http.MethodGet, Base+"notes/", nil); w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

func TestRouterMethodNotAllowed(t *testing.T) {
	_, h := newRouterServer(t)

	if w := do(t, h, http.MethodPatch, Base+"notes", nil); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("notes PATCH status = %d, want 405", w.Code)
	}
	if w := do(t, h, http.MethodPatch, Base+"settings", nil); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("settings PATCH status = %d, want 405", w.Code)
	}
	created := createNote(t, h, "T", "c")
	if w := do(t, h, http.MethodPost, fmt.Sprintf("%snotes/%d", Base, created.ID), nil); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("note POST status = %d, want 405", w.Code)
	}
}

func TestRouterSettings(t *testing.T) {
	_, h := newRouterServer(t)

	w := do(t, h, http.MethodGet, Base+"settings", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get status = %d, want 200", w.Code)
	}

	w = do(t, h, http.MethodPut, Base+"settings", strings.NewReader(`{"notesPath":"Notes","theme":"dark"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("put status = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	var settings store.Settings
	if err := json.Unmarshal(w.Body.Bytes(), &settings); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	if settings["theme"] != "dark" {
		t.Fatalf("settings = %+v, want the stored theme", settings)
	}

	w = do(t, h, http.MethodPut, Base+"settings", strings.NewReader(`{`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid json status = %d, want 400", w.Code)
	}
}

func TestRouterImgSign(t *testing.T) {
	s, h := newRouterServer(t)

	w := do(t, h, http.MethodPost, Base+"img/sign", strings.NewReader(`{"urls":["https://example.com/a.jpg","ftp://example.com/skip.jpg"]}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	var out struct {
		Signed map[string]string `json:"signed"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// Only the usable URL is signed, with the expected signature.
	url := "https://example.com/a.jpg"
	if len(out.Signed) != 1 {
		t.Fatalf("signed = %+v, want a single entry", out.Signed)
	}
	if got, want := out.Signed[url], imgproxy.ProxiedURL(s.base, url, s.images.Sign(url)); got != want {
		t.Fatalf("signed url = %q, want %q", got, want)
	}

	if w := do(t, h, http.MethodGet, Base+"img/sign", nil); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", w.Code)
	}
	if w := do(t, h, http.MethodPost, Base+"img/sign", strings.NewReader(`{`)); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid json status = %d, want 400", w.Code)
	}
	if w := do(t, h, http.MethodPost, Base+"img/sign", strings.NewReader(`{"urls":[]}`)); w.Code != http.StatusBadRequest {
		t.Fatalf("empty urls status = %d, want 400", w.Code)
	}
}

func TestRouterImgSignUnavailableWithoutProxy(t *testing.T) {
	s, _ := newRouterServer(t)
	s.images = nil
	h := s.Router()

	if w := do(t, h, http.MethodPost, Base+"img/sign", strings.NewReader(`{"urls":["https://example.com/a.jpg"]}`)); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", w.Code)
	}
}

func TestRouterAttachmentUploadAndDownload(t *testing.T) {
	_, h := newRouterServer(t)
	created := createNote(t, h, "With attachment", "c")
	attPath := fmt.Sprintf("%sattachment/%d", Base14, created.ID)

	body, contentType := multipartBody(t, "file", "notes.txt", []byte("hello attachment"))
	req := httptest.NewRequest(http.MethodPost, attPath, body)
	req.SetBasicAuth(testUser, testAppToken)
	req.Header.Set("Content-Type", contentType)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("upload status = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	var up struct {
		Filename string `json:"filename"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &up); err != nil {
		t.Fatalf("decode upload: %v", err)
	}
	if !strings.HasPrefix(up.Filename, fmt.Sprintf(".attachments.%d/", created.ID)) {
		t.Fatalf("filename = %q, want the attachment api path", up.Filename)
	}

	// Download it back.
	w = do(t, h, http.MethodGet, attPath+"?path="+up.Filename, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("download status = %d, want 200", w.Code)
	}
	if got := w.Body.String(); got != "hello attachment" {
		t.Fatalf("downloaded body = %q, want the uploaded bytes", got)
	}
	if ct := w.Header().Get("Content-Type"); ct == "" {
		t.Fatal("download must set a Content-Type")
	}
}

func TestRouterAttachmentErrors(t *testing.T) {
	_, h := newRouterServer(t)
	created := createNote(t, h, "T", "c")
	attPath := fmt.Sprintf("%sattachment/%d", Base14, created.ID)

	if w := do(t, h, http.MethodGet, Base14+"attachment/not-a-number", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid id status = %d, want 400", w.Code)
	}
	if w := do(t, h, http.MethodGet, Base14+"attachment/", nil); w.Code != http.StatusNotFound {
		t.Fatalf("no id status = %d, want 404", w.Code)
	}
	// A note that does not exist cannot own attachments.
	if w := do(t, h, http.MethodGet, Base14+"attachment/999999", nil); w.Code != http.StatusNotFound {
		t.Fatalf("missing note status = %d, want 404", w.Code)
	}
	// Method outside GET/POST.
	if w := do(t, h, http.MethodPut, attPath, nil); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT status = %d, want 405", w.Code)
	}
	// Download without a path.
	if w := do(t, h, http.MethodGet, attPath, nil); w.Code != http.StatusNotFound {
		t.Fatalf("download without path status = %d, want 404", w.Code)
	}
	// Download of an attachment that was never stored.
	if w := do(t, h, http.MethodGet, attPath+"?path=.attachments.1/none.txt", nil); w.Code != http.StatusNotFound {
		t.Fatalf("missing attachment status = %d, want 404", w.Code)
	}
	// Upload with no file field.
	body, contentType := multipartBody(t, "other", "notes.txt", []byte("x"))
	req := httptest.NewRequest(http.MethodPost, attPath, body)
	req.SetBasicAuth(testUser, testAppToken)
	req.Header.Set("Content-Type", contentType)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing file field status = %d, want 400", w.Code)
	}
	// Upload that is not multipart at all.
	if w := do(t, h, http.MethodPost, attPath, strings.NewReader("plain text")); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid multipart status = %d, want 400", w.Code)
	}
}

func TestRouterAttachmentUnavailableWithoutStore(t *testing.T) {
	s, _ := newRouterServer(t)
	created := createNote(t, s.Router(), "T", "c")
	s.attachments = nil
	h := s.Router()

	if w := do(t, h, http.MethodGet, fmt.Sprintf("%sattachment/%d", Base14, created.ID), nil); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", w.Code)
	}
}

func TestRouterTrashKeepsAttachmentsUntilPurged(t *testing.T) {
	_, h := newRouterServer(t)
	created := createNote(t, h, "T", "c")
	attPath := fmt.Sprintf("%sattachment/%d", Base14, created.ID)
	notePath := fmt.Sprintf("%snotes/%d", Base, created.ID)

	body, contentType := multipartBody(t, "file", "a.txt", []byte("x"))
	req := httptest.NewRequest(http.MethodPost, attPath, body)
	req.SetBasicAuth(testUser, testAppToken)
	req.Header.Set("Content-Type", contentType)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("upload status = %d, want 200", w.Code)
	}
	var uploaded struct {
		Filename string `json:"filename"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &uploaded); err != nil || uploaded.Filename == "" {
		t.Fatalf("decode upload: %v (%s)", err, w.Body.String())
	}
	attPath += "?path=" + url.QueryEscape(uploaded.Filename)

	// Trashing the note takes it out of the API, and its attachment stops being
	// served, but the blob survives because the note can still be restored.
	if w := do(t, h, http.MethodDelete, notePath, nil); w.Code != http.StatusOK {
		t.Fatalf("delete note status = %d, want 200", w.Code)
	}
	if w := do(t, h, http.MethodGet, notePath, nil); w.Code != http.StatusNotFound {
		t.Fatalf("trashed note status = %d, want 404", w.Code)
	}
	if w := do(t, h, http.MethodGet, attPath, nil); w.Code != http.StatusNotFound {
		t.Fatalf("attachment of a trashed note status = %d, want 404", w.Code)
	}

	// Restore brings the note and its attachment back.
	if w := do(t, h, http.MethodPost, notePath+"/restore", nil); w.Code != http.StatusOK {
		t.Fatalf("restore status = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	if w := do(t, h, http.MethodGet, notePath, nil); w.Code != http.StatusOK {
		t.Fatalf("restored note status = %d, want 200", w.Code)
	}
	if w := do(t, h, http.MethodGet, attPath, nil); w.Code != http.StatusOK {
		t.Fatalf("attachment after restore status = %d, want 200", w.Code)
	}

	// Purging deletes the note for good, attachments included.
	if w := do(t, h, http.MethodDelete, notePath, nil); w.Code != http.StatusOK {
		t.Fatalf("second delete status = %d, want 200", w.Code)
	}
	if w := do(t, h, http.MethodDelete, fmt.Sprintf("%snotes/trash/%d", Base, created.ID), nil); w.Code != http.StatusOK {
		t.Fatalf("purge status = %d, want 200", w.Code)
	}
	if w := do(t, h, http.MethodGet, attPath, nil); w.Code != http.StatusNotFound {
		t.Fatalf("attachment of a purged note status = %d, want 404", w.Code)
	}
}

func TestRouterTrashEndpoints(t *testing.T) {
	_, h := newRouterServer(t)
	a := createNote(t, h, "A", "one")
	b := createNote(t, h, "B", "two")

	for _, n := range []store.Note{a, b} {
		if w := do(t, h, http.MethodDelete, fmt.Sprintf("%snotes/%d", Base, n.ID), nil); w.Code != http.StatusOK {
			t.Fatalf("delete note %d status = %d, want 200", n.ID, w.Code)
		}
	}
	if w := do(t, h, http.MethodGet, Base+"notes", nil); w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"A"`) {
		t.Fatalf("list still shows the trashed notes: %d %s", w.Code, w.Body.String())
	}

	w := do(t, h, http.MethodGet, Base+"notes/trash", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("trash status = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	var trash []map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &trash); err != nil {
		t.Fatalf("decode trash: %v", err)
	}
	if len(trash) != 2 {
		t.Fatalf("trash has %d notes, want 2 (%s)", len(trash), w.Body.String())
	}
	for _, n := range trash {
		if at, _ := n["deletedAt"].(float64); at <= 0 {
			t.Fatalf("trashed note without deletedAt: %v", n)
		}
	}

	// Restoring a note that is not in the trash is a 404.
	if w := do(t, h, http.MethodPost, fmt.Sprintf("%snotes/%d/restore", Base, a.ID), nil); w.Code != http.StatusOK {
		t.Fatalf("restore status = %d, want 200", w.Code)
	}
	if w := do(t, h, http.MethodPost, fmt.Sprintf("%snotes/%d/restore", Base, a.ID), nil); w.Code != http.StatusNotFound {
		t.Fatalf("second restore status = %d, want 404", w.Code)
	}
	// Purging a live note is refused.
	if w := do(t, h, http.MethodDelete, fmt.Sprintf("%snotes/trash/%d", Base, a.ID), nil); w.Code != http.StatusNotFound {
		t.Fatalf("purge of a live note status = %d, want 404", w.Code)
	}

	// Emptying the trash leaves it empty.
	if w := do(t, h, http.MethodDelete, Base+"notes/trash", nil); w.Code != http.StatusOK {
		t.Fatalf("empty trash status = %d, want 200", w.Code)
	}
	w = do(t, h, http.MethodGet, Base+"notes/trash", nil)
	var rest []map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &rest); err != nil {
		t.Fatalf("decode empty trash: %v", err)
	}
	if len(rest) != 0 {
		t.Fatalf("trash after emptying = %d notes, want 0", len(rest))
	}

	if w := do(t, h, http.MethodPost, Base+"notes/trash", nil); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST trash status = %d, want 405", w.Code)
	}
}

func TestRouterOCSCapabilitiesAndUser(t *testing.T) {
	_, h := newRouterServer(t)

	req := httptest.NewRequest(http.MethodGet, "/ocs/v2.php/cloud/capabilities?format=json", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("capabilities status = %d, want 200", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}

	// User info in JSON mode requires credentials.
	req = httptest.NewRequest(http.MethodGet, "/ocs/v2.php/cloud/user?format=json", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated user info status = %d, want 401", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/ocs/v2.php/cloud/user?format=json", nil)
	req.SetBasicAuth(testUser, testAppToken)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("user info status = %d, want 200 (%s)", w.Code, w.Body.String())
	}
}

func TestCurrentUserWithoutContext(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, Base+"notes", nil)
	if got := currentUser(req); got != "" {
		t.Fatalf("currentUser = %q, want the empty string with no user in context", got)
	}
}

// createNote creates a note through the router and returns it.
func createNote(t *testing.T, h http.Handler, title, content string) store.Note {
	t.Helper()
	body := fmt.Sprintf(`{"title":%q,"content":%q}`, title, content)
	w := do(t, h, http.MethodPost, Base+"notes", strings.NewReader(body))
	if w.Code != http.StatusOK {
		t.Fatalf("create note status = %d (%s)", w.Code, w.Body.String())
	}
	var note store.Note
	if err := json.Unmarshal(w.Body.Bytes(), &note); err != nil {
		t.Fatalf("decode created note: %v", err)
	}
	return note
}

// multipartBody builds a multipart form with a single file field.
func multipartBody(t *testing.T, field, filename string, content []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile(field, filename)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatalf("write form content: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	return &buf, mw.FormDataContentType()
}

func TestRouterGetNotesFilters(t *testing.T) {
	_, h := newRouterServer(t)
	createNote(t, h, "work note", "w")
	w2 := do(t, h, http.MethodPost, Base+"notes", strings.NewReader(`{"title":"life note","content":"l","category":"life"}`))
	if w2.Code != http.StatusOK {
		t.Fatalf("create with category status = %d", w2.Code)
	}

	// Category filter.
	w := do(t, h, http.MethodGet, Base+"notes?category=life", nil)
	var byCategory []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &byCategory); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(byCategory) != 1 || byCategory[0]["title"] != "life note" {
		t.Fatalf("category filter = %+v, want the life note only", byCategory)
	}

	// Excluding fields strips every one of them from every note and keeps the
	// rest. This used to assert only that content was gone, which it was for
	// the wrong reason: the projection dropped content whatever was named and
	// kept etag regardless.
	w = do(t, h, http.MethodGet, Base+"notes?exclude=content,etag", nil)
	var withoutContent []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &withoutContent); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(withoutContent) != 2 {
		t.Fatalf("notes = %d, want 2", len(withoutContent))
	}
	for _, n := range withoutContent {
		if _, hasContent := n["content"]; hasContent {
			t.Fatalf("note %+v still carries content", n)
		}
		if _, hasEtag := n["etag"]; hasEtag {
			t.Fatalf("note %+v still carries etag", n)
		}
		if n["title"] == nil || n["id"] == nil {
			t.Fatalf("note %+v lost the fields that must stay", n)
		}
	}
}

// The exclude parameter is the one most clients send, and it was broken for
// its most common value: a single field never trimmed anything, because the
// projection was only built for two or more values (issue #57).
func TestRouterGetNotesExclude(t *testing.T) {
	_, h := newRouterServer(t)
	createNote(t, h, "note", "body")

	list := func(t *testing.T, query string) map[string]any {
		t.Helper()
		w := do(t, h, http.MethodGet, Base+"notes"+query, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", w.Code)
		}
		var notes []map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &notes); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(notes) != 1 {
			t.Fatalf("notes = %d, want 1", len(notes))
		}
		return notes[0]
	}

	t.Run("a single field is trimmed", func(t *testing.T) {
		n := list(t, "?exclude=content")
		if _, has := n["content"]; has {
			t.Fatalf("note %+v still carries content", n)
		}
		if n["title"] != "note" || n["id"] == nil || n["etag"] == nil {
			t.Fatalf("note %+v lost a field that was not excluded", n)
		}
	})

	t.Run("any attribute can be excluded, not only content", func(t *testing.T) {
		n := list(t, "?exclude=title")
		if _, has := n["title"]; has {
			t.Fatalf("note %+v still carries title", n)
		}
		if n["content"] != "body" {
			t.Fatalf("note %+v lost content, which was not excluded", n)
		}
	})

	// The mirror of the original bug: content used to be dropped whenever two
	// or more fields were named, even when none of them was content.
	t.Run("a field that was not named survives", func(t *testing.T) {
		n := list(t, "?exclude=title,category")
		if n["content"] != "body" {
			t.Fatalf("note %+v dropped content nobody excluded", n)
		}
	})

	t.Run("an empty or unknown value asks for nothing", func(t *testing.T) {
		for _, query := range []string{"?exclude=", "?exclude=,", "?exclude=%20", "?exclude=nosuchfield"} {
			n := list(t, query)
			if n["content"] != "body" || n["title"] != "note" {
				t.Fatalf("%q trimmed something: %+v", query, n)
			}
		}
	})

	t.Run("whitespace around a field name is ignored", func(t *testing.T) {
		n := list(t, "?exclude=%20content%20,%20title")
		if _, has := n["content"]; has {
			t.Fatalf("note %+v still carries content", n)
		}
		if _, has := n["title"]; has {
			t.Fatalf("note %+v still carries title", n)
		}
	})
}

// The API documents exclude on a single note too, where it was ignored.
func TestRouterGetNoteExclude(t *testing.T) {
	_, h := newRouterServer(t)
	note := createNote(t, h, "note", "body")
	id := note.ID

	w := do(t, h, http.MethodGet, fmt.Sprintf("%snotes/%d?exclude=content", Base, id), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	var trimmed map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &trimmed); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, has := trimmed["content"]; has {
		t.Fatalf("note %+v still carries content", trimmed)
	}
	if trimmed["title"] != "note" || trimmed["id"] == nil {
		t.Fatalf("note %+v lost a field that was not excluded", trimmed)
	}

	// Without the parameter the answer is unchanged, including the ETag the
	// concurrency control depends on.
	plain := do(t, h, http.MethodGet, fmt.Sprintf("%snotes/%d", Base, id), nil)
	var full map[string]any
	if err := json.Unmarshal(plain.Body.Bytes(), &full); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if full["content"] != "body" {
		t.Fatalf("plain note %+v lost its content", full)
	}
	if plain.Header().Get("ETag") == "" || plain.Header().Get("ETag") != w.Header().Get("ETag") {
		t.Fatalf("ETag = %q and %q, want the same non-empty value", plain.Header().Get("ETag"), w.Header().Get("ETag"))
	}
}

// exclude and pruneBefore are sent together by syncing clients: the notes that
// survive the cutoff are full notes and must honour it, while a pruned note
// keeps the id that is the whole point of pruning.
func TestRouterGetNotesExcludeWithPruneBefore(t *testing.T) {
	_, h := newRouterServer(t)
	createNote(t, h, "note", "body")

	future := time.Now().Add(time.Hour).Unix()
	past := time.Now().Add(-time.Hour).Unix()

	w := do(t, h, http.MethodGet, fmt.Sprintf("%snotes?exclude=content&pruneBefore=%d", Base, past), nil)
	var kept []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &kept); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(kept) != 1 {
		t.Fatalf("notes = %+v, want one", kept)
	}
	if _, has := kept[0]["content"]; has {
		t.Fatalf("surviving note %+v still carries content", kept[0])
	}
	if kept[0]["title"] != "note" {
		t.Fatalf("surviving note %+v is not a full note", kept[0])
	}

	w = do(t, h, http.MethodGet, fmt.Sprintf("%snotes?exclude=id,content&pruneBefore=%d", Base, future), nil)
	var pruned []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &pruned); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(pruned) != 1 || pruned[0]["id"] == nil {
		t.Fatalf("pruned note %+v lost the id that identifies it", pruned)
	}
}

func TestRouterGetNotesPruneBefore(t *testing.T) {
	_, h := newRouterServer(t)
	createNote(t, h, "old", "c")

	// A cutoff in the future prunes every existing note down to id and etag.
	future := time.Now().Add(time.Hour).Unix()
	w := do(t, h, http.MethodGet, fmt.Sprintf("%snotes?pruneBefore=%d", Base, future), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	var pruned []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &pruned); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(pruned) != 1 {
		t.Fatalf("pruned = %+v, want one entry", pruned)
	}
	// A pruned note is reduced to its id, clients refetch the rest.
	if len(pruned[0]) != 1 {
		t.Fatalf("pruned note = %+v, want only the id", pruned[0])
	}
	if pruned[0]["id"] == nil {
		t.Fatalf("pruned note = %+v, want the id", pruned[0])
	}
}

func TestRouterGetNotesChunking(t *testing.T) {
	_, h := newRouterServer(t)
	for i := 0; i < 3; i++ {
		createNote(t, h, fmt.Sprintf("note %d", i), "c")
	}

	w := do(t, h, http.MethodGet, Base+"notes?chunkSize=2", nil)
	var chunk []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &chunk); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(chunk) != 2 {
		t.Fatalf("chunk = %d notes, want 2", len(chunk))
	}
	if cursor := w.Header().Get("X-Notes-Chunk-Cursor"); cursor == "" {
		t.Fatal("a truncated chunk must carry X-Notes-Chunk-Cursor")
	}
}

func TestRouterGetNotesChunksReachEveryNote(t *testing.T) {
	_, h := newRouterServer(t)
	for i := range 5 {
		createNote(t, h, fmt.Sprintf("note %d", i), "c")
	}

	full := map[any]bool{}
	query := "notes?chunkSize=2"
	for request := 1; ; request++ {
		w := do(t, h, http.MethodGet, Base+query, nil)
		var chunk []map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &chunk); err != nil {
			t.Fatalf("decode: %v", err)
		}
		ids := map[any]bool{}
		for _, n := range chunk {
			ids[n["id"]] = true
			if n["content"] != nil {
				if full[n["id"]] {
					t.Fatalf("note %v was sent twice", n["id"])
				}
				full[n["id"]] = true
			}
		}
		cursor := w.Header().Get("X-Notes-Chunk-Cursor")
		if cursor == "" {
			if request != 3 || len(full) != 5 || len(ids) != 5 {
				t.Fatalf("request %d: %d full notes and %d ids, want 5 and 5", request, len(full), len(ids))
			}
			return
		}
		if want := strconv.Itoa(5 - len(full)); len(chunk) != 2 || w.Header().Get("X-Notes-Chunk-Pending") != want {
			t.Fatalf("chunk of %d notes, pending %q, want 2 and %s", len(chunk), w.Header().Get("X-Notes-Chunk-Pending"), want)
		}
		query = "notes?chunkSize=2&chunkCursor=" + cursor
	}
}

func TestRouterGetNotesEmptyList(t *testing.T) {
	_, h := newRouterServer(t)

	w := do(t, h, http.MethodGet, Base+"notes", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if body := strings.TrimSpace(w.Body.String()); body != "[]" {
		t.Fatalf("body = %q, want an empty JSON array", body)
	}
	if etag := w.Header().Get("ETag"); etag != "" {
		t.Fatalf("ETag = %q, an empty list must not carry one", etag)
	}
	// Without the header Go sniffs "[]" as text/plain, and the web extension
	// reads a body that is not JSON as a route missing from the proxy.
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("empty list Content-Type = %q, want application/json", ct)
	}
}

func TestCredentialParsing(t *testing.T) {
	cases := []struct {
		name   string
		header string
		wantOK bool
	}{
		{"basic", "Basic " + base64.StdEncoding.EncodeToString([]byte("alice:token")), true},
		{"basic without colon", "Basic " + base64.StdEncoding.EncodeToString([]byte("alice")), false},
		{"basic without user", "Basic " + base64.StdEncoding.EncodeToString([]byte(":token")), false},
		{"basic with broken base64", "Basic !!!", false},
		{"bearer", "Bearer a-token", true},
		{"empty bearer", "Bearer ", false},
		{"no header", "", false},
		{"unknown scheme", "Digest abc", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			if _, ok := credential(req); ok != tc.wantOK {
				t.Fatalf("credential(%q) ok = %v, want %v", tc.header, ok, tc.wantOK)
			}
		})
	}
}

func TestJsonBoolAcceptsNullAsUnset(t *testing.T) {
	var b jsonBool
	if err := json.Unmarshal([]byte(`null`), &b); err != nil {
		t.Fatalf("unmarshal null: %v", err)
	}
	if b.Set {
		t.Fatal("null must leave the value unset")
	}
	if err := json.Unmarshal([]byte(`"yes"`), &b); err == nil {
		t.Fatal("an unusable value must be rejected")
	}
}

func TestRouterCreateWithDuplicateTitleKeepsBothNotes(t *testing.T) {
	_, h := newRouterServer(t)

	var created []store.Note
	for _, body := range []string{
		`{"title":"hello","content":"first"}`,
		`{"title":"hello","content":"second"}`,
	} {
		w := do(t, h, http.MethodPost, Base+"notes", strings.NewReader(body))
		if w.Code != http.StatusOK {
			t.Fatalf("create status = %d, want 200 (%s)", w.Code, w.Body.String())
		}
		var n store.Note
		if err := json.Unmarshal(w.Body.Bytes(), &n); err != nil {
			t.Fatalf("decode created note: %v", err)
		}
		created = append(created, n)
	}
	if created[0].Title != "hello" || created[1].Title != "hello (2)" {
		t.Fatalf("titles = %q, %q, want hello, hello (2)", created[0].Title, created[1].Title)
	}
	if created[0].ID == created[1].ID {
		t.Fatalf("ids = %d, %d, want distinct", created[0].ID, created[1].ID)
	}

	w := do(t, h, http.MethodGet, Base+"notes", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", w.Code)
	}
	var list []store.Note
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	contents := map[string]string{}
	for _, n := range list {
		contents[n.Title] = n.Content
	}
	if len(contents) != 2 || contents["hello"] != "first" || contents["hello (2)"] != "second" {
		t.Fatalf("list = %+v, want both notes with their own content", list)
	}
}
