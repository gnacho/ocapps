package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"testing"
)

// changeEntry mirrors what the mobile client parses, field by field, so a
// rename on this side fails here rather than on a phone.
type changeEntry struct {
	Seq  int64           `json:"seq"`
	Kind string          `json:"kind"`
	Op   string          `json:"op"`
	ID   int64           `json:"id"`
	Item json.RawMessage `json:"item"`
}

type changePage struct {
	Changes []changeEntry `json:"changes"`
	Next    int64         `json:"next"`
	More    bool          `json:"more"`
}

func changesURL(params map[string]string) string {
	q := url.Values{"book": {testBook}}
	for k, v := range params {
		q.Set(k, v)
	}
	return Base + "changes?" + q.Encode()
}

// TestChangesServesTheRowsOfTheBook walks the endpoint the way a client does:
// write through the normal collection routes, then read the log and find the
// rows in it.
func TestChangesServesTheRowsOfTheBook(t *testing.T) {
	h := newTestRouter(t)

	if rec := do(t, h, http.MethodPost, scoped("notes"), `{"body":"hello"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create note: status %d", rec.Code)
	}
	if rec := do(t, h, http.MethodPost, scoped("tasks"), `{"title":"send the book"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create task: status %d", rec.Code)
	}

	rec := do(t, h, http.MethodGet, changesURL(nil), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	page := decodeJSON[changePage](t, rec)
	if len(page.Changes) != 2 {
		t.Fatalf("changes = %d, want 2: %+v", len(page.Changes), page.Changes)
	}
	if page.More {
		t.Fatal("more = true on a two row log")
	}

	kinds := map[string]changeEntry{}
	for _, c := range page.Changes {
		if c.Op != "upsert" {
			t.Fatalf("%s op = %q, want upsert", c.Kind, c.Op)
		}
		if c.Seq <= 0 || c.ID <= 0 {
			t.Fatalf("%s has seq %d and id %d", c.Kind, c.Seq, c.ID)
		}
		kinds[c.Kind] = c
	}
	note, ok := kinds["note"]
	if !ok {
		t.Fatalf("no note entry in %+v", page.Changes)
	}

	// The item is the row the collection endpoint serves, which is what lets
	// the client store the server's own shape instead of a second one.
	var row struct {
		ID      int64  `json:"id"`
		Book    string `json:"book"`
		Contact string `json:"contact"`
		Body    string `json:"body"`
	}
	if err := json.Unmarshal(note.Item, &row); err != nil {
		t.Fatalf("decode item %s: %v", note.Item, err)
	}
	if row.ID != note.ID || row.Book != testBook || row.Contact != testUID || row.Body != "hello" {
		t.Fatalf("item = %+v, want the created note", row)
	}
	if _, ok := kinds["task"]; !ok {
		t.Fatalf("no task entry in %+v", page.Changes)
	}
	if page.Next <= 0 {
		t.Fatalf("next = %d, want the cursor of the last entry", page.Next)
	}
}

// TestChangesFromACursorReturnsOnlyWhatIsNew is the whole point of the
// endpoint: a client that already synced asks again and is told about the one
// row that moved.
func TestChangesFromACursorReturnsOnlyWhatIsNew(t *testing.T) {
	h := newTestRouter(t)

	rec := do(t, h, http.MethodPost, scoped("notes"), `{"body":"first"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create note: status %d", rec.Code)
	}
	first := decodeJSON[changePage](t, do(t, h, http.MethodGet, changesURL(nil), ""))

	rec = do(t, h, http.MethodPost, scoped("notes"), `{"body":"second"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create second note: status %d", rec.Code)
	}
	second := decodeJSON[changePage](t, do(t, h, http.MethodGet,
		changesURL(map[string]string{"since": strconv.FormatInt(first.Next, 10)}), ""))

	if len(second.Changes) != 1 {
		t.Fatalf("changes since %d = %d, want 1: %+v", first.Next, len(second.Changes), second.Changes)
	}
	if second.Next <= first.Next {
		t.Fatalf("next = %d, want more than %d", second.Next, first.Next)
	}
}

// TestChangesPageLimit: `more` tells a client with a small page that the walk
// is not over.
func TestChangesPageLimit(t *testing.T) {
	h := newTestRouter(t)
	for _, body := range []string{`{"body":"a"}`, `{"body":"b"}`, `{"body":"c"}`} {
		if rec := do(t, h, http.MethodPost, scoped("notes"), body); rec.Code != http.StatusCreated {
			t.Fatalf("create %s: status %d", body, rec.Code)
		}
	}
	page := decodeJSON[changePage](t, do(t, h, http.MethodGet, changesURL(map[string]string{"limit": "2"}), ""))
	if len(page.Changes) != 2 || !page.More {
		t.Fatalf("page = %d entries, more = %v; want 2 and true", len(page.Changes), page.More)
	}

	// A malformed limit is a hint gone wrong, not a bad request.
	full := decodeJSON[changePage](t, do(t, h, http.MethodGet, changesURL(map[string]string{"limit": "lots"}), ""))
	if len(full.Changes) != 3 {
		t.Fatalf("with a malformed limit: %d entries, want all 3", len(full.Changes))
	}
}

// TestLatestChangeStartsAClientInThePresent.
func TestLatestChangeStartsAClientInThePresent(t *testing.T) {
	h := newTestRouter(t)
	latestURL := Base + "changes/latest?" + url.Values{"book": {testBook}}.Encode()

	empty := decodeJSON[struct {
		Seq  int64 `json:"seq"`
		Next int64 `json:"next"`
	}](t, do(t, h, http.MethodGet, latestURL, ""))
	if empty.Seq != 0 || empty.Next != 0 {
		t.Fatalf("empty book latest = %+v, want zeros", empty)
	}

	if rec := do(t, h, http.MethodPost, scoped("notes"), `{"body":"hello"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create note: status %d", rec.Code)
	}
	after := decodeJSON[struct {
		Seq  int64 `json:"seq"`
		Next int64 `json:"next"`
	}](t, do(t, h, http.MethodGet, latestURL, ""))
	if after.Seq <= 0 || after.Next != after.Seq {
		t.Fatalf("latest = %+v, want a positive cursor in both fields", after)
	}

	// Syncing from there sees nothing, which is what "start in the present"
	// means.
	page := decodeJSON[changePage](t, do(t, h, http.MethodGet,
		changesURL(map[string]string{"since": strconv.FormatInt(after.Seq, 10)}), ""))
	if len(page.Changes) != 0 {
		t.Fatalf("starting at the latest cursor replayed %+v", page.Changes)
	}
}

// TestChangesNeedsABookAndAnOwner: the log is scoped like every other read of
// the module, and another owner's book is empty rather than forbidden.
func TestChangesNeedsABookAndAnOwner(t *testing.T) {
	h := newTestRouter(t)

	if rec := do(t, h, http.MethodGet, Base+"changes", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("no book: status = %d, want 400", rec.Code)
	}
	if rec := do(t, h, http.MethodGet, Base+"changes/latest", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("latest with no book: status = %d, want 400", rec.Code)
	}
	if rec := doAs(t, h, "", "", http.MethodGet, changesURL(nil), ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated: status = %d, want 401", rec.Code)
	}

	if rec := do(t, h, http.MethodPost, scoped("notes"), `{"body":"alice only"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create note: status %d", rec.Code)
	}
	page := decodeJSON[changePage](t, doAs(t, h, bobUser, bobToken, http.MethodGet, changesURL(nil), ""))
	if len(page.Changes) != 0 {
		t.Fatalf("bob read %d of alice's entries", len(page.Changes))
	}
}
