package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/common/auth"
	commonstore "github.com/gnacho/ocapps/internal/common/store"
	"github.com/gnacho/ocapps/internal/prm/store"
)

const (
	aliceUser  = "alice"
	aliceToken = "app-token"
	aliceID    = "graph-id-alice"
	bobUser    = "bob"
	bobToken   = "bob-token"
	bobID      = "graph-id-bob"
	testBook   = "/remote.php/dav/addressbooks/users/alice/contacts/"
	testUID    = "urn:uuid:11111111-2222-3333-4444-555555555555"
)

var testNow = time.Date(2026, time.March, 15, 10, 0, 0, 0, time.UTC)

// graphStub answers /graph/v1.0/me for two known Basic credentials, so the
// router is exercised through its real authentication middleware instead of a
// faked context.
func graphStub(t *testing.T) *httptest.Server {
	t.Helper()
	users := map[string]struct{ token, id string }{
		aliceUser: {aliceToken, aliceID},
		bobUser:   {bobToken, bobID},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/graph/v1.0/me" {
			http.NotFound(w, r)
			return
		}
		u, p, ok := r.BasicAuth()
		known, found := users[u]
		if !ok || !found || p != known.token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"id":                       known.id,
			"displayName":              u,
			"onPremisesSamAccountName": u,
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newTestRouter(t *testing.T) http.Handler {
	t.Helper()
	path := filepath.Join(t.TempDir(), "prm.db")
	db, err := commonstore.Open(path)
	if err != nil {
		t.Fatalf("commonstore.Open: %v", err)
	}
	st, err := store.Open(db, path)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	st.SetClock(func() time.Time { return testNow })
	t.Cleanup(func() { _ = st.Close() })

	g := graphStub(t)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	v := auth.NewGraphValidator(g.URL, auth.MultiTenant(), quiet)
	return NewServer(Base, st, v, quiet).Router()
}

// do performs a request authenticated as alice unless another user is given.
func do(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	return doAs(t, h, aliceUser, aliceToken, method, path, body)
}

func doAs(t *testing.T, h http.Handler, user, token, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if user != "" {
		req.SetBasicAuth(user, token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// scoped builds a collection URL with the book and contact query parameters
// properly escaped.
func scoped(collection string) string {
	q := url.Values{"book": {testBook}, "contact": {testUID}}
	return Base + collection + "?" + q.Encode()
}

func bookOnly(collection string) string {
	return Base + collection + "?" + url.Values{"book": {testBook}}.Encode()
}

func decodeJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	return out
}

func TestUnauthenticatedRequestsAreRejected(t *testing.T) {
	h := newTestRouter(t)
	rec := doAs(t, h, "", "", http.MethodGet, scoped("notes"), "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	rec = doAs(t, h, aliceUser, "wrong-token", http.MethodGet, scoped("notes"), "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad password status = %d, want 401", rec.Code)
	}
}

// TestPreflightNeedsNoAuth: the browser sends OPTIONS without credentials, so
// a 401 there would break every cross-origin call from the app.
func TestPreflightNeedsNoAuth(t *testing.T) {
	h := newTestRouter(t)
	req := httptest.NewRequest(http.MethodOptions, scoped("notes"), nil)
	req.Header.Set("Origin", "https://drive.example")
	req.Header.Set("Access-Control-Request-Method", "POST")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") == "" {
		t.Error("missing CORS allow-origin header")
	}
}

func TestScopeIsRequired(t *testing.T) {
	h := newTestRouter(t)
	for _, path := range []string{
		Base + "notes",
		Base + "notes?book=" + url.QueryEscape(testBook),
		Base + "notes?contact=" + url.QueryEscape(testUID),
		Base + "timeline?book=" + url.QueryEscape(testBook),
		Base + "summary",
		Base + "relationships",
		Base + "relationships/graph?book=" + url.QueryEscape(testBook),
	} {
		rec := do(t, h, http.MethodGet, path, "")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s: status = %d, want 400", path, rec.Code)
		}
	}
}

func TestNotesEndpointRoundTrip(t *testing.T) {
	h := newTestRouter(t)

	rec := do(t, h, http.MethodPost, scoped("notes"), `{"title":"tea","body":"drinks green tea","pinned":true}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	created := decodeJSON[store.Note](t, rec)
	if created.ID == 0 || !created.Pinned || created.Book != testBook {
		t.Fatalf("created note = %+v", created)
	}

	rec = do(t, h, http.MethodGet, scoped("notes"), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", rec.Code)
	}
	list := decodeJSON[[]store.Note](t, rec)
	if len(list) != 1 {
		t.Fatalf("list = %+v, want one note", list)
	}

	rec = do(t, h, http.MethodPut, Base+"notes/"+itoa(created.ID), `{"title":"tea","body":"prefers oolong"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if updated := decodeJSON[store.Note](t, rec); updated.Body != "prefers oolong" {
		t.Errorf("updated note = %+v", updated)
	}

	rec = do(t, h, http.MethodDelete, Base+"notes/"+itoa(created.ID), "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", rec.Code)
	}
	rec = do(t, h, http.MethodDelete, Base+"notes/"+itoa(created.ID), "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("second DELETE status = %d, want 404", rec.Code)
	}
}

// TestEveryCollectionCanBeEdited walks the five collections through their
// update route, which is the one a client hits on every inline edit.
func TestEveryCollectionCanBeEdited(t *testing.T) {
	h := newTestRouter(t)
	cases := []struct {
		collection, create, update, want string
	}{
		{"dates", `{"label":"met","kind":"custom","month":5,"day":4}`,
			`{"label":"first met","kind":"custom","month":5,"day":5}`, "first met"},
		{"reminders", `{"label":"ring","frequency":"monthly","month":5,"day":4}`,
			`{"label":"ring her","frequency":"monthly","month":5,"day":4}`, "ring her"},
		{"activities", `{"kind":"call","summary":"talked"}`,
			`{"kind":"meeting","summary":"had lunch"}`, "had lunch"},
		{"tasks", `{"title":"buy flowers"}`,
			`{"title":"buy tulips"}`, "buy tulips"},
		{"notes", `{"body":"likes jazz"}`,
			`{"body":"likes free jazz"}`, "likes free jazz"},
		{"relationships", `{"other_name":"Rose","type":"friend","note":"from school"}`,
			`{"type":"colleague","note":"from work"}`, "from work"},
	}
	for _, c := range cases {
		t.Run(c.collection, func(t *testing.T) {
			rec := do(t, h, http.MethodPost, scoped(c.collection), c.create)
			if rec.Code != http.StatusCreated {
				t.Fatalf("POST status = %d: %s", rec.Code, rec.Body.String())
			}
			created := decodeJSON[map[string]any](t, rec)
			id, ok := created["id"].(float64)
			if !ok || id == 0 {
				t.Fatalf("created object without an id: %s", rec.Body.String())
			}
			path := Base + c.collection + "/" + itoa(int64(id))
			rec = do(t, h, http.MethodPut, path, c.update)
			if rec.Code != http.StatusOK {
				t.Fatalf("PUT status = %d: %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), c.want) {
				t.Errorf("update not reflected in %s", rec.Body.String())
			}
			// Another owner must not be able to edit it either.
			rec = doAs(t, h, bobUser, bobToken, http.MethodPut, path, c.update)
			if rec.Code != http.StatusNotFound {
				t.Errorf("cross-owner PUT status = %d, want 404", rec.Code)
			}
			// A malformed body is a client error, not a silent no-op.
			rec = do(t, h, http.MethodPut, path, `{"`)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("malformed PUT status = %d, want 400", rec.Code)
			}
		})
	}
}

// TestOneOwnerCannotReachAnother is the API side of the isolation property.
func TestOneOwnerCannotReachAnother(t *testing.T) {
	h := newTestRouter(t)
	rec := do(t, h, http.MethodPost, scoped("notes"), `{"body":"private"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST status = %d: %s", rec.Code, rec.Body.String())
	}
	note := decodeJSON[store.Note](t, rec)

	// Bob asks for the very same address book and contact.
	rec = doAs(t, h, bobUser, bobToken, http.MethodGet, scoped("notes"), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("bob GET status = %d, want 200", rec.Code)
	}
	if list := decodeJSON[[]store.Note](t, rec); len(list) != 0 {
		t.Errorf("bob sees %d notes, want 0", len(list))
	}
	for _, m := range []string{http.MethodPut, http.MethodDelete} {
		body := ""
		if m == http.MethodPut {
			body = `{"body":"hijacked"}`
		}
		rec = doAs(t, h, bobUser, bobToken, m, Base+"notes/"+itoa(note.ID), body)
		if rec.Code != http.StatusNotFound {
			t.Errorf("bob %s status = %d, want 404", m, rec.Code)
		}
	}
}

func TestBadRequestsAreReported(t *testing.T) {
	h := newTestRouter(t)
	cases := []struct {
		name, method, path, body string
		want                     int
	}{
		{"malformed json", http.MethodPost, scoped("notes"), `{"body":`, http.StatusBadRequest},
		{"empty note", http.MethodPost, scoped("notes"), `{"title":"  "}`, http.StatusBadRequest},
		{"impossible date", http.MethodPost, scoped("dates"), `{"label":"x","month":2,"day":31}`, http.StatusBadRequest},
		{"unknown kind", http.MethodPost, scoped("activities"), `{"kind":"telepathy","summary":"x"}`, http.StatusBadRequest},
		{"task without title", http.MethodPost, scoped("tasks"), `{"description":"x"}`, http.StatusBadRequest},
		{"non numeric id", http.MethodDelete, Base + "notes/abc", "", http.StatusBadRequest},
		{"zero id", http.MethodDelete, Base + "notes/0", "", http.StatusBadRequest},
		{"missing note", http.MethodDelete, Base + "notes/4242", "", http.StatusNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := do(t, h, c.method, c.path, c.body)
			if rec.Code != c.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, c.want, rec.Body.String())
			}
			if c.want == http.StatusBadRequest || c.want == http.StatusNotFound {
				env := decodeJSON[map[string]map[string]string](t, rec)
				if env["error"]["code"] == "" {
					t.Errorf("error envelope without a code: %s", rec.Body.String())
				}
			}
		})
	}
}

func TestDatesRemindersAndDismiss(t *testing.T) {
	h := newTestRouter(t)

	rec := do(t, h, http.MethodPost, scoped("dates"),
		`{"label":"birthday","kind":"birthday","year":1980,"month":6,"day":10}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST date status = %d: %s", rec.Code, rec.Body.String())
	}
	date := decodeJSON[store.ImportantDate](t, rec)

	rec = do(t, h, http.MethodPost, scoped("reminders"),
		`{"label":"wish her a happy birthday","frequency":"yearly","year":1980,"month":6,"day":10,"date_id":`+itoa(date.ID)+`}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST reminder status = %d: %s", rec.Code, rec.Body.String())
	}
	rem := decodeJSON[store.Reminder](t, rec)
	if rem.NextAt == nil {
		t.Fatal("reminder stored with no next occurrence")
	}

	rec = do(t, h, http.MethodGet, bookOnly("reminders/upcoming")+"&until="+itoa(testNow.AddDate(1, 0, 0).Unix()), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("upcoming status = %d: %s", rec.Code, rec.Body.String())
	}
	if up := decodeJSON[[]store.Reminder](t, rec); len(up) != 1 {
		t.Fatalf("upcoming = %+v, want one reminder", up)
	}

	// The default window is a month, so a birthday in June is out of it.
	rec = do(t, h, http.MethodGet, bookOnly("reminders/upcoming"), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("default window status = %d", rec.Code)
	}
	if up := decodeJSON[[]store.Reminder](t, rec); len(up) != 0 {
		t.Errorf("default window = %+v, want empty", up)
	}

	// A window that ends before it starts is a client bug, not an empty list.
	rec = do(t, h, http.MethodGet, bookOnly("reminders/upcoming")+"&from=200&until=100", "")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("inverted window status = %d, want 400", rec.Code)
	}

	rec = do(t, h, http.MethodPost, Base+"reminders/"+itoa(rem.ID)+"/dismiss", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("dismiss status = %d: %s", rec.Code, rec.Body.String())
	}
	dismissed := decodeJSON[store.Reminder](t, rec)
	if dismissed.LastFiredAt == nil {
		t.Error("last_fired_at not set after dismissing")
	}
	// Dismissing a reminder three months before it is due records the
	// acknowledgement without skipping the occurrence the user is waiting for.
	if dismissed.NextAt == nil || *dismissed.NextAt != *rem.NextAt {
		t.Errorf("next_at = %v, want the untouched %d", dismissed.NextAt, *rem.NextAt)
	}
}

func TestTimelineSummaryAndTasksViews(t *testing.T) {
	h := newTestRouter(t)

	if rec := do(t, h, http.MethodPost, scoped("activities"), `{"kind":"call","summary":"called her"}`); rec.Code != http.StatusCreated {
		t.Fatalf("POST activity status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, h, http.MethodPost, scoped("notes"), `{"body":"likes hiking"}`); rec.Code != http.StatusCreated {
		t.Fatalf("POST note status = %d", rec.Code)
	}
	rec := do(t, h, http.MethodPost, scoped("tasks"), `{"title":"return the book"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST task status = %d", rec.Code)
	}
	task := decodeJSON[store.Task](t, rec)

	rec = do(t, h, http.MethodGet, scoped("timeline"), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("timeline status = %d: %s", rec.Code, rec.Body.String())
	}
	page := decodeJSON[store.TimelinePage](t, rec)
	if len(page.Entries) != 2 {
		t.Fatalf("timeline = %+v, want the note and the activity", page.Entries)
	}

	// A single page with a limit of one must hand back a usable cursor.
	rec = do(t, h, http.MethodGet, scoped("timeline")+"&limit=1", "")
	first := decodeJSON[store.TimelinePage](t, rec)
	if first.Next == nil {
		t.Fatal("no cursor returned for a partial page")
	}
	q := url.Values{
		"book": {testBook}, "contact": {testUID},
		"cursor_at": {itoa(first.Next.At)}, "cursor_kind": {first.Next.Kind}, "cursor_id": {itoa(first.Next.ID)},
	}
	rec = do(t, h, http.MethodGet, Base+"timeline?"+q.Encode(), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("second page status = %d: %s", rec.Code, rec.Body.String())
	}
	second := decodeJSON[store.TimelinePage](t, rec)
	if len(second.Entries) != 1 || second.Entries[0].ID == first.Entries[0].ID && second.Entries[0].Kind == first.Entries[0].Kind {
		t.Errorf("second page repeated the first entry: %+v", second.Entries)
	}

	// A half-filled cursor is a client bug: it must not silently read page one.
	rec = do(t, h, http.MethodGet, scoped("timeline")+"&cursor_at=1700000000", "")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("partial cursor status = %d, want 400", rec.Code)
	}

	rec = do(t, h, http.MethodGet, bookOnly("tasks/open"), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("open tasks status = %d", rec.Code)
	}
	if open := decodeJSON[[]store.Task](t, rec); len(open) != 1 || open[0].ID != task.ID {
		t.Errorf("open tasks = %+v", open)
	}

	rec = do(t, h, http.MethodGet, bookOnly("summary"), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("summary status = %d: %s", rec.Code, rec.Body.String())
	}
	sum := decodeJSON[store.BookSummary](t, rec)
	c := sum.Contacts[testUID]
	if c == nil {
		t.Fatalf("summary = %+v, contact missing", sum)
	}
	if c.OpenTasks != 1 || c.Notes != 1 || c.Activities != 1 || c.LastActivityAt == nil {
		t.Errorf("contact summary = %+v", c)
	}
}

func TestOrphanMaintenanceEndpoints(t *testing.T) {
	h := newTestRouter(t)
	goneUID := "urn:uuid:deleted-elsewhere"
	goneScope := url.Values{"book": {testBook}, "contact": {goneUID}}.Encode()

	if rec := do(t, h, http.MethodPost, Base+"notes?"+goneScope, `{"body":"orphan"}`); rec.Code != http.StatusCreated {
		t.Fatalf("POST orphan note status = %d", rec.Code)
	}
	if rec := do(t, h, http.MethodPost, scoped("notes"), `{"body":"alive"}`); rec.Code != http.StatusCreated {
		t.Fatalf("POST live note status = %d", rec.Code)
	}

	rec := do(t, h, http.MethodGet, bookOnly("contacts"), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("contacts status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := decodeJSON[map[string][]string](t, rec); len(got["contacts"]) != 2 {
		t.Fatalf("contacts = %+v, want two uids", got)
	}

	rec = do(t, h, http.MethodPost, bookOnly("orphans/scan"), `{"contacts":["`+testUID+`"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("scan status = %d: %s", rec.Code, rec.Body.String())
	}
	scan := decodeJSON[map[string][]store.Orphan](t, rec)
	if len(scan["orphans"]) != 1 || scan["orphans"][0].Contact != goneUID {
		t.Fatalf("orphans = %+v", scan["orphans"])
	}

	// An empty list of living contacts is refused: it looks exactly like a
	// failed CardDAV read, and answering it would invite a full wipe.
	rec = do(t, h, http.MethodPost, bookOnly("orphans/scan"), `{"contacts":[]}`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("empty scan status = %d, want 400", rec.Code)
	}
	rec = do(t, h, http.MethodPost, bookOnly("orphans/purge"), `{"contacts":[]}`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("empty purge status = %d, want 400", rec.Code)
	}

	rec = do(t, h, http.MethodPost, bookOnly("orphans/purge"), `{"contacts":["`+goneUID+`"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("purge status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := decodeJSON[map[string]int64](t, rec); got["removed"] != 1 {
		t.Errorf("removed = %v, want 1", got)
	}
	// The living contact kept its note.
	rec = do(t, h, http.MethodGet, scoped("notes"), "")
	if list := decodeJSON[[]store.Note](t, rec); len(list) != 1 {
		t.Errorf("the living contact has %d notes, want 1", len(list))
	}
}

func TestMoveContactEndpoint(t *testing.T) {
	h := newTestRouter(t)
	if rec := do(t, h, http.MethodPost, scoped("notes"), `{"body":"history"}`); rec.Code != http.StatusCreated {
		t.Fatalf("POST note status = %d", rec.Code)
	}

	destBook := "/remote.php/dav/addressbooks/users/alice/work/"
	destUID := "urn:uuid:new-uid"
	body := `{"from_book":"` + testBook + `","from_contact":"` + testUID + `",` +
		`"to_book":"` + destBook + `","to_contact":"` + destUID + `"}`
	rec := do(t, h, http.MethodPost, Base+"contacts/move", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("move status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := decodeJSON[map[string]int64](t, rec); got["moved"] != 1 {
		t.Errorf("moved = %v, want 1", got)
	}

	moved := url.Values{"book": {destBook}, "contact": {destUID}}.Encode()
	rec = do(t, h, http.MethodGet, Base+"notes?"+moved, "")
	if list := decodeJSON[[]store.Note](t, rec); len(list) != 1 {
		t.Errorf("the destination has %d notes, want 1", len(list))
	}

	rec = do(t, h, http.MethodPost, Base+"contacts/move", `{"from_book":"x"}`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("incomplete move status = %d, want 400", rec.Code)
	}
	rec = doAs(t, h, "", "", http.MethodPost, Base+"contacts/move", body)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("unauthenticated move status = %d, want 401", rec.Code)
	}
}

// itoa keeps the URL building in the tests readable.
func itoa(v int64) string { return strconv.FormatInt(v, 10) }
