package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/common/auth"
	commonstore "github.com/gnacho/ocapps/internal/common/store"
	"github.com/gnacho/ocapps/internal/common/webdav"
	"github.com/gnacho/ocapps/internal/notes/store"
	"github.com/gnacho/ocapps/internal/notes/webdavtest"
)

// testProvider is a minimal SessionProvider backed by the in-memory fake: it
// builds a fresh Basic client per owner and resolves the personal space through
// ListDrives, exactly like the real registry.
type testProvider struct {
	baseURL string
}

func newTestProvider(baseURL string) *testProvider {
	return &testProvider{baseURL: baseURL}
}

func (p *testProvider) Touch(context.Context, *auth.User, auth.Credential) {}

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

// authHeader is the Authorization header value the test client sends for an
// owner.
func authHeader(owner string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(owner+":test-token"))
}

// newTestServer builds a Server on a temporary store backed by the fake. The
// validator, image proxy and attachment store are nil because the handlers
// under test only use the note store.
func newTestServer(t *testing.T) *Server {
	t.Helper()
	s, _ := newTestServerWithFake(t)
	return s
}

func newTestServerWithFake(t *testing.T) (*Server, *webdavtest.Server) {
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
	return NewServer(Base, "", s, nil, nil, nil, prov), fake
}

// authedRequest builds a request whose context carries the authenticated user,
// mirroring what the middleware injects via the noteKeyType{} key.
func authedRequest(method, path string, body io.Reader) *http.Request {
	req := httptest.NewRequest(method, path, body)
	ctx := context.WithValue(req.Context(), noteKeyType{}, &auth.User{ID: "user-a"})
	return req.WithContext(ctx)
}

func TestCapabilitiesJSON(t *testing.T) {
	s := newTestServer(t)

	req := httptest.NewRequest(http.MethodGet, "/ocs/v2.php/cloud/capabilities", nil)
	req.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	s.handleCapabilities(w, req)

	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}

	var resp capabilitiesResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode capabilities: %v", err)
	}
	if resp.Ocs.Meta.Status != "ok" || resp.Ocs.Meta.StatusCode != 200 || resp.Ocs.Meta.Message != "OK" {
		t.Fatalf("meta = %+v", resp.Ocs.Meta)
	}
	notes := resp.Ocs.Data.Capabilities.Notes
	if len(notes.APIVersion) != 2 || notes.APIVersion[0] != "0.2" || notes.APIVersion[1] != "1.4" {
		t.Fatalf("api_version = %#v, want [0.2 1.4]", notes.APIVersion)
	}
	if notes.Version != Version {
		t.Fatalf("version = %q, want %q", notes.Version, Version)
	}
}

func TestCapabilitiesFormatParam(t *testing.T) {
	s := newTestServer(t)

	req := httptest.NewRequest(http.MethodGet, "/ocs/v2.php/cloud/capabilities?format=json", nil)
	w := httptest.NewRecorder()
	s.handleCapabilities(w, req)

	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	var resp capabilitiesResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode capabilities: %v", err)
	}
	if len(resp.Ocs.Data.Capabilities.Notes.APIVersion) != 2 {
		t.Fatalf("api_version = %#v, want two elements", resp.Ocs.Data.Capabilities.Notes.APIVersion)
	}
}

func TestCapabilitiesXMLDefault(t *testing.T) {
	s := newTestServer(t)

	req := httptest.NewRequest(http.MethodGet, "/ocs/v2.php/cloud/capabilities", nil)
	w := httptest.NewRecorder()
	s.handleCapabilities(w, req)

	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/xml") {
		t.Fatalf("Content-Type = %q, want application/xml", ct)
	}
	if !strings.Contains(w.Body.String(), "<api_version>") {
		t.Fatalf("xml body missing api_version: %s", w.Body.String())
	}
}

func TestUpdateNoteFavorite(t *testing.T) {
	s := newTestServer(t)

	cases := []struct {
		name string
		body string
		want bool
	}{
		{"one", `{"favorite":1}`, true},
		{"zero", `{"favorite":0}`, false},
		{"true", `{"favorite":true}`, true},
		{"absent", `{"title":"renamed"}`, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// A distinct title per case: the title determines the file path, so
			// two notes with the same title are the same file.
			note, err := s.store.CreateNote(context.Background(), "user-a", "title-"+tc.name, "content", "")
			if err != nil {
				t.Fatalf("CreateNote: %v", err)
			}

			req := authedRequest(http.MethodPut, "/notes", strings.NewReader(tc.body))
			req.Header.Set("If-Match", `"`+note.Etag+`"`)
			w := httptest.NewRecorder()
			s.handleUpdateNote(w, req, note.ID)

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body.String())
			}

			var got store.Note
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if got.Favorite != tc.want {
				t.Fatalf("favorite = %v, want %v", got.Favorite, tc.want)
			}
		})
	}
}

func TestUpdateNoteIfMatchMismatch(t *testing.T) {
	s := newTestServer(t)

	note, err := s.store.CreateNote(context.Background(), "user-a", "title", "content", "")
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}

	req := authedRequest(http.MethodPut, "/notes", strings.NewReader(`{"favorite":1}`))
	req.Header.Set("If-Match", `"wrong-etag"`)
	w := httptest.NewRecorder()
	s.handleUpdateNote(w, req, note.ID)

	if w.Code != http.StatusPreconditionFailed {
		t.Fatalf("status = %d, want 412", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}

	got, err := s.store.GetNote(context.Background(), "user-a", note.ID)
	if err != nil {
		t.Fatalf("GetNote: %v", err)
	}
	if got.Favorite {
		t.Fatal("favorite changed despite mismatched If-Match")
	}
}

func TestReadonlyPresent(t *testing.T) {
	s := newTestServer(t)

	note, err := s.store.CreateNote(context.Background(), "user-a", "title", "content", "")
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}

	// List response.
	req := authedRequest(http.MethodGet, "/notes", nil)
	w := httptest.NewRecorder()
	s.handleGetNotes(w, req)

	var list []map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("list length = %d, want 1", len(list))
	}
	if _, ok := list[0]["readonly"]; !ok {
		t.Fatalf("list note missing readonly: %v", list[0])
	}

	// Single-note response.
	req = authedRequest(http.MethodGet, "/notes/1", nil)
	w = httptest.NewRecorder()
	s.handleGetNote(w, req, note.ID)

	var single map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &single); err != nil {
		t.Fatalf("decode single: %v", err)
	}
	if _, ok := single["readonly"]; !ok {
		t.Fatalf("single note missing readonly: %v", single)
	}
}

func TestPruneBeforeReturnsStubs(t *testing.T) {
	s, fake := newTestServerWithFake(t)
	ctx := context.Background()

	if _, err := s.store.CreateNote(ctx, "user-a", "old", "old body", ""); err != nil {
		t.Fatalf("CreateNote old: %v", err)
	}
	if _, err := s.store.CreateNote(ctx, "user-a", "new", "new body", ""); err != nil {
		t.Fatalf("CreateNote new: %v", err)
	}
	fake.SetModified(authHeader("user-a"), "Notes/old.md", time.Unix(100, 0))
	fake.SetModified(authHeader("user-a"), "Notes/new.md", time.Unix(200, 0))

	req := authedRequest(http.MethodGet, "/notes?pruneBefore=150", nil)
	w := httptest.NewRecorder()
	s.handleGetNotes(w, req)

	var list []map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("list length = %d, want 2 (all notes)", len(list))
	}

	var full, stub map[string]interface{}
	for _, n := range list {
		if _, hasContent := n["content"]; hasContent {
			full = n
		} else {
			stub = n
		}
	}
	if full == nil || stub == nil {
		t.Fatalf("expected one full and one stub note, got %v", list)
	}
	if _, ok := stub["id"]; !ok {
		t.Fatalf("stub missing id: %v", stub)
	}
	if len(stub) != 1 {
		t.Fatalf("stub should only carry id, got %v", stub)
	}

	want := time.Unix(200, 0).Format(http.TimeFormat)
	if got := w.Header().Get("Last-Modified"); got != want {
		t.Fatalf("Last-Modified = %q, want %q", got, want)
	}
}

// ---------------------------------------------------------------------------
// Extended /ocs/v2.php/cloud/user (SPEC §4.2, H5): the only handler on the
// route in the unified service. XML mode by default (Iotas) plus JSON mode for
// news-android (id=username, displayname, display-name, 401 with no auth).
// ---------------------------------------------------------------------------

// newTestServerWithGraph builds a Server whose validator talks to a fake
// Graph that only admits Basic nacho:app-token.
func newTestServerWithGraph(t *testing.T) *Server {
	t.Helper()
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "nacho" || p != "app-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"id": "uuid-nacho", "displayName": "Nacho",
			"onPremisesSamAccountName": "nacho",
		})
	}))
	t.Cleanup(graph.Close)

	path := filepath.Join(t.TempDir(), "notes.db")
	db, err := commonstore.Open(path)
	if err != nil {
		t.Fatalf("common store.Open: %v", err)
	}
	fake := webdavtest.New()
	t.Cleanup(fake.Close)
	prov := newTestProvider(fake.URL)
	s, err := store.Open(db, path, "", prov)
	if err != nil {
		_ = db.Close()
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	v := auth.NewGraphValidator(graph.URL, auth.MultiTenant(), nil)
	return NewServer(Base, "", s, v, nil, nil, prov)
}

func TestUserInfoJSONWithAuth(t *testing.T) {
	s := newTestServerWithGraph(t)
	for _, variant := range []string{"?format=json", "accept"} {
		req := httptest.NewRequest(http.MethodGet, "/ocs/v2.php/cloud/user", nil)
		if variant == "?format=json" {
			req = httptest.NewRequest(http.MethodGet, "/ocs/v2.php/cloud/user?format=json", nil)
		} else {
			req.Header.Set("Accept", "application/json")
			req.Header.Set("OCS-APIRequest", "true")
		}
		req.SetBasicAuth("nacho", "app-token")
		w := httptest.NewRecorder()
		s.handleUserInfo(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("%s: status = %d (%s)", variant, w.Code, w.Body.String())
		}
		body := w.Body.String()
		for _, want := range []string{`"ocs"`, `"status":"ok"`, `"statuscode":200`,
			`"id":"nacho"`, `"displayname":"Nacho"`, `"display-name":"Nacho"`} {
			if !strings.Contains(body, want) {
				t.Fatalf("%s: missing %s in %s", variant, want, body)
			}
		}
	}
}

func TestUserInfoJSONWithoutAuth(t *testing.T) {
	s := newTestServerWithGraph(t)
	req := httptest.NewRequest(http.MethodGet, "/ocs/v2.php/cloud/user?format=json", nil)
	w := httptest.NewRecorder()
	s.handleUserInfo(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("JSON without auth: status = %d, want 401", w.Code)
	}
	if w.Header().Get("WWW-Authenticate") == "" {
		t.Fatal("JSON without auth: missing WWW-Authenticate")
	}
	if !strings.Contains(w.Body.String(), `"statuscode":401`) {
		t.Fatalf("JSON without auth: body = %s", w.Body.String())
	}
}

func TestUserInfoXMLDefaultMode(t *testing.T) {
	s := newTestServerWithGraph(t)

	// no auth: historical behaviour (Iotas) -> 200 "User"
	req := httptest.NewRequest(http.MethodGet, "/ocs/v2.php/cloud/user", nil)
	w := httptest.NewRecorder()
	s.handleUserInfo(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("XML without auth: status = %d, want 200", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "<id>User</id>") || !strings.Contains(body, "<displayname>User</displayname>") {
		t.Fatalf("XML without auth: body = %s", body)
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/xml") {
		t.Fatalf("XML without auth: Content-Type = %q", ct)
	}

	// with auth: id/displayname = display name of the Graph user
	req2 := httptest.NewRequest(http.MethodGet, "/ocs/v2.php/cloud/user", nil)
	req2.SetBasicAuth("nacho", "app-token")
	w2 := httptest.NewRecorder()
	s.handleUserInfo(w2, req2)
	if w2.Code != http.StatusOK || !strings.Contains(w2.Body.String(), "<id>Nacho</id>") {
		t.Fatalf("XML with auth: %d %s", w2.Code, w2.Body.String())
	}
}

func TestCapabilitiesMergeCoreJSON(t *testing.T) {
	var gotAuth, gotFormat string
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotFormat = r.URL.Query().Get("format")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ocs":{"meta":{"status":"ok","statuscode":200,"message":"OK"},`+
			`"data":{"capabilities":{"core":{"status":{"productversion":"8.0.1","versionstring":"0.1.0"}},`+
			`"files":{"bigfilechunking":true}}}}}`)
	}))
	defer core.Close()

	s := NewServer(Base, core.URL, nil, nil, nil, nil, nil)
	req := httptest.NewRequest(http.MethodGet, "/ocs/v2.php/cloud/capabilities?format=json", nil)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("OCS-APIRequest", "true")
	req.SetBasicAuth("nacho", "app-token")
	w := httptest.NewRecorder()
	s.handleCapabilities(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	if gotAuth == "" {
		t.Fatal("the core did not receive the Authorization header")
	}
	if gotFormat != "json" {
		t.Fatalf("the core received format=%q, want json", gotFormat)
	}
	var doc map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	caps := doc["ocs"].(map[string]any)["data"].(map[string]any)["capabilities"].(map[string]any)
	if _, ok := caps["core"]; !ok {
		t.Fatalf("missing the core block: %s", w.Body.String())
	}
	notes, ok := caps["notes"].(map[string]any)
	if !ok {
		t.Fatalf("missing the notes block: %s", w.Body.String())
	}
	if notes["version"] != Version {
		t.Fatalf("notes.version = %v, want %s", notes["version"], Version)
	}
}

func TestCapabilitiesMergeCoreXML(t *testing.T) {
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		_, _ = io.WriteString(w, `<?xml version="1.0"?><ocs><meta><status>ok</status>`+
			`<statuscode>100</statuscode><message>OK</message></meta><data><capabilities>`+
			`<core><status><productversion>8.0.1</productversion></status></core>`+
			`</capabilities></data></ocs>`)
	}))
	defer core.Close()

	s := NewServer(Base, core.URL, nil, nil, nil, nil, nil)
	req := httptest.NewRequest(http.MethodGet, "/ocs/v2.php/cloud/capabilities", nil)
	w := httptest.NewRecorder()
	s.handleCapabilities(w, req)

	body := w.Body.String()
	if !strings.Contains(body, "<core>") || !strings.Contains(body, "8.0.1") {
		t.Fatalf("missing the core block: %s", body)
	}
	if !strings.Contains(body, "<notes>") || !strings.Contains(body, Version) {
		t.Fatalf("missing the notes block: %s", body)
	}
	if i := strings.Index(body, "</capabilities>"); i < 0 || strings.Index(body, "<notes>") > i {
		t.Fatalf("notes must go inside capabilities: %s", body)
	}
}

// A client asks for the capabilities before it has a valid token (the Android
// app does this while refreshing it). The authenticated endpoint answers 401,
// and the public one must keep the core block so the client still learns the
// product version instead of falling back to the notes-only envelope.
func TestCapabilitiesMergeCoreFromPublicEndpoint(t *testing.T) {
	var paths []string
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/ocs/v2.php/cloud/capabilities" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ocs":{"meta":{"status":"ok","statuscode":100,"message":"OK"},`+
			`"data":{"capabilities":{"core":{"status":{"productversion":"9.1.0","versionstring":"0.1.0"}}},`+
			`"files":{"bigfilechunking":true}}}}`)
	}))
	defer core.Close()

	s := NewServer(Base, core.URL, nil, nil, nil, nil, nil)
	req := httptest.NewRequest(http.MethodGet, "/ocs/v2.php/cloud/capabilities?format=json", nil)
	req.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	s.handleCapabilities(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	if len(paths) != 2 || paths[1] != "/ocs/v1.php/cloud/capabilities" {
		t.Fatalf("requested endpoints = %#v, want v2 and then v1", paths)
	}
	var doc map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	caps := doc["ocs"].(map[string]any)["data"].(map[string]any)["capabilities"].(map[string]any)
	coreBlock, ok := caps["core"].(map[string]any)
	if !ok {
		t.Fatalf("missing the core block: %s", w.Body.String())
	}
	status, ok := coreBlock["status"].(map[string]any)
	if !ok || status["productversion"] != "9.1.0" {
		t.Fatalf("productversion = %v, want 9.1.0", status["productversion"])
	}
	if _, ok := caps["notes"].(map[string]any); !ok {
		t.Fatalf("missing the notes block: %s", w.Body.String())
	}
}

func TestCapabilitiesMergeCoreXMLFromPublicEndpoint(t *testing.T) {
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ocs/v2.php/cloud/capabilities" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		_, _ = io.WriteString(w, `<?xml version="1.0"?><ocs><meta><status>ok</status>`+
			`<statuscode>100</statuscode><message>OK</message></meta><data><capabilities>`+
			`<core><status><productversion>9.1.0</productversion></status></core>`+
			`</capabilities></data></ocs>`)
	}))
	defer core.Close()

	s := NewServer(Base, core.URL, nil, nil, nil, nil, nil)
	req := httptest.NewRequest(http.MethodGet, "/ocs/v2.php/cloud/capabilities", nil)
	w := httptest.NewRecorder()
	s.handleCapabilities(w, req)

	body := w.Body.String()
	if !strings.Contains(body, "<core>") || !strings.Contains(body, "9.1.0") {
		t.Fatalf("missing the core block: %s", body)
	}
	if !strings.Contains(body, "<notes>") {
		t.Fatalf("missing the notes block: %s", body)
	}
}

func TestCapabilitiesFallbackWhenCoreFails(t *testing.T) {
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer core.Close()

	s := NewServer(Base, core.URL, nil, nil, nil, nil, nil)
	req := httptest.NewRequest(http.MethodGet, "/ocs/v2.php/cloud/capabilities?format=json", nil)
	w := httptest.NewRecorder()
	s.handleCapabilities(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	var resp capabilitiesResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Ocs.Data.Capabilities.Notes.Version != Version {
		t.Fatalf("the fallback did not return notes: %s", w.Body.String())
	}
	if strings.Contains(w.Body.String(), `"core"`) {
		t.Fatalf("the fallback must not include core: %s", w.Body.String())
	}
}

// noteMap is the single place that decides which fields an answer carries, so
// the contract is pinned here rather than only through the router.
func TestNoteMapProjection(t *testing.T) {
	note := store.Note{
		ID: 7, Etag: "e", Readonly: true, Modified: 42,
		Title: "t", Category: "c", Content: "body", Favorite: true,
	}

	full := noteMap(note, nil)
	want := []string{"id", "etag", "readonly", "modified", "title", "category", "content", "favorite"}
	for _, field := range want {
		if _, has := full[field]; !has {
			t.Fatalf("full note %+v is missing %q", full, field)
		}
	}
	if len(full) != len(want) {
		t.Fatalf("full note %+v carries fields beyond the API contract", full)
	}
	// A note outside the trash answers exactly as the struct did, where
	// deletedAt is omitempty.
	if _, has := full["deletedAt"]; has {
		t.Fatalf("a live note %+v reports a deletion date", full)
	}

	deleted := note
	deleted.DeletedAt = 99
	if got := noteMap(deleted, nil)["deletedAt"]; got != int64(99) {
		t.Fatalf("deletedAt = %v, want 99", got)
	}

	// Excluding every field is allowed by the API and leaves an empty object:
	// the alternative is second-guessing a request the contract permits.
	if got := noteMap(note, parseExclude(strings.Join(want, ","))); len(got) != 0 {
		t.Fatalf("note = %+v, want nothing left", got)
	}
}
