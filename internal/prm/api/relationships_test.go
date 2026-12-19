package api

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/gnacho/ocapps/internal/prm/store"
)

const otherUID = "urn:uuid:aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"

// scopedTo builds a collection URL for a contact other than the default one.
func scopedTo(collection, contact string) string {
	q := url.Values{"book": {testBook}, "contact": {contact}}
	return Base + collection + "?" + q.Encode()
}

// TestRelationshipTypesAreServed checks the catalogue endpoint. The client
// renders the picker from it instead of keeping its own copy, so a type that
// is missing here is a type the user cannot record.
func TestRelationshipTypesAreServed(t *testing.T) {
	h := newTestRouter(t)
	rec := do(t, h, http.MethodGet, Base+"relationship-types", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	types := decodeJSON[[]store.RelationshipType](t, rec)
	if len(types) == 0 {
		t.Fatal("the catalogue came back empty")
	}
	bySlug := map[string]store.RelationshipType{}
	for _, ty := range types {
		bySlug[ty.Slug] = ty
	}
	// Every inverse must be served too, or the picker cannot name the row as
	// the other contact sees it.
	for _, ty := range types {
		if _, ok := bySlug[ty.Inverse]; !ok {
			t.Errorf("%q inverts to %q, which is not in the response", ty.Slug, ty.Inverse)
		}
		if ty.Group == "" {
			t.Errorf("%q has no group", ty.Slug)
		}
	}
	// The endpoint needs no scope: it only depends on the build.
	if rec := do(t, h, http.MethodGet, Base+"relationship-types", ""); rec.Code != http.StatusOK {
		t.Fatalf("second call status = %d", rec.Code)
	}
}

// TestRelationshipEndpointReadsFromBothEnds is the API side of the one-row
// design: the contact that was never the subject of the POST still sees the
// relationship, with the type pointing the other way.
func TestRelationshipEndpointReadsFromBothEnds(t *testing.T) {
	h := newTestRouter(t)

	rec := do(t, h, http.MethodPost, scoped("relationships"),
		`{"other":"`+otherUID+`","type":"parent","note":"adopted"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST status = %d: %s", rec.Code, rec.Body.String())
	}
	created := decodeJSON[store.Relationship](t, rec)
	if created.Type != "parent" || created.Reverse {
		t.Fatalf("created = %+v", created)
	}

	rec = do(t, h, http.MethodGet, scopedTo("relationships", otherUID), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET other end status = %d: %s", rec.Code, rec.Body.String())
	}
	list := decodeJSON[[]store.Relationship](t, rec)
	if len(list) != 1 {
		t.Fatalf("other end returned %d rows, want 1: %s", len(list), rec.Body.String())
	}
	switch got := list[0]; {
	case got.ID != created.ID:
		t.Fatalf("other end id = %d, want the same row %d", got.ID, created.ID)
	case got.Type != "child":
		t.Fatalf("other end type = %q, want child", got.Type)
	case !got.Reverse:
		t.Fatal("other end is not flagged as reverse")
	case got.Note != "adopted":
		t.Fatalf("note = %q, the row is shared so it must carry over", got.Note)
	}

	// Correcting the type from the end that displays it keeps the stored
	// direction consistent: the client sends what it shows plus who it is.
	rec = do(t, h, http.MethodPut, Base+"relationships/"+itoa(created.ID),
		`{"type":"grandchild","perspective":"`+otherUID+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT status = %d: %s", rec.Code, rec.Body.String())
	}
	if seen := decodeJSON[store.Relationship](t, rec); seen.Type != "grandchild" || !seen.Reverse {
		t.Fatalf("as seen from the other end = %+v", seen)
	}
	rec = do(t, h, http.MethodGet, scoped("relationships"), "")
	own := decodeJSON[[]store.Relationship](t, rec)
	if len(own) != 1 || own[0].Type != "grandparent" {
		t.Fatalf("owner end = %+v, want grandparent", own)
	}

	// Deleting once removes it from both ends: there is a single row.
	rec = do(t, h, http.MethodDelete, Base+"relationships/"+itoa(created.ID), "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d: %s", rec.Code, rec.Body.String())
	}
	for _, contact := range []string{testUID, otherUID} {
		rec = do(t, h, http.MethodGet, scopedTo("relationships", contact), "")
		if list := decodeJSON[[]store.Relationship](t, rec); len(list) != 0 {
			t.Errorf("%s still sees %d relationships", contact, len(list))
		}
	}
}

func TestRelationshipBadRequestsAreReported(t *testing.T) {
	h := newTestRouter(t)
	if rec := do(t, h, http.MethodPost, scoped("relationships"),
		`{"other":"`+otherUID+`","type":"parent"}`); rec.Code != http.StatusCreated {
		t.Fatalf("seed status = %d: %s", rec.Code, rec.Body.String())
	}

	cases := []struct {
		name, body string
	}{
		{"self link", `{"other":"` + testUID + `","type":"friend"}`},
		{"unknown type", `{"other":"` + otherUID + `","type":"archnemesis"}`},
		{"no other end", `{"type":"friend"}`},
		{"both ends", `{"other":"` + otherUID + `","other_name":"Rose","type":"friend"}`},
		{"duplicate", `{"other":"` + otherUID + `","type":"parent"}`},
		{"malformed json", `{"other":`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := do(t, h, http.MethodPost, scoped("relationships"), c.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
			if env := decodeJSON[map[string]map[string]string](t, rec); env["error"]["code"] == "" {
				t.Errorf("error envelope without a code: %s", rec.Body.String())
			}
		})
	}

	// Recording the same pair backwards from the other end is the same row.
	rec := do(t, h, http.MethodPost, scopedTo("relationships", otherUID),
		`{"other":"`+testUID+`","type":"child"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("reverse pair status = %d, want 400: %s", rec.Code, rec.Body.String())
	}

	// An unknown type cannot sneak in through an update either.
	rec = do(t, h, http.MethodGet, scoped("relationships"), "")
	id := decodeJSON[[]store.Relationship](t, rec)[0].ID
	if rec := do(t, h, http.MethodPut, Base+"relationships/"+itoa(id),
		`{"type":"archnemesis"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT unknown type status = %d, want 400", rec.Code)
	}
}

// TestRelationshipGraphEndpoint covers the family tree view: it walks family
// links only, honours the depth parameter and reports a clamped depth so the
// client can tell the user what it is looking at.
func TestRelationshipGraphEndpoint(t *testing.T) {
	h := newTestRouter(t)
	const thirdUID = "urn:uuid:99999999-8888-7777-6666-555555555555"
	const workUID = "urn:uuid:dddddddd-dddd-dddd-dddd-dddddddddddd"

	seed := []struct{ scope, body string }{
		{scoped("relationships"), `{"other":"` + otherUID + `","type":"child"}`},
		{scopedTo("relationships", otherUID), `{"other":"` + thirdUID + `","type":"child"}`},
		{scoped("relationships"), `{"other":"` + workUID + `","type":"colleague"}`},
	}
	for i, s := range seed {
		if rec := do(t, h, http.MethodPost, s.scope, s.body); rec.Code != http.StatusCreated {
			t.Fatalf("seed %d status = %d: %s", i, rec.Code, rec.Body.String())
		}
	}

	rec := do(t, h, http.MethodGet, scoped("relationships/graph")+"&depth=2", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	g := decodeJSON[store.Graph](t, rec)
	if g.Root != testUID {
		t.Fatalf("root = %q", g.Root)
	}
	if g.Depth != 2 {
		t.Fatalf("depth = %d, want 2", g.Depth)
	}
	depths := map[string]int{}
	for _, n := range g.Nodes {
		depths[n.Contact] = n.Depth
	}
	if _, ok := depths[workUID]; ok {
		t.Error("a colleague turned up in the family tree")
	}
	if len(depths) != 3 || depths[otherUID] != 1 || depths[thirdUID] != 2 {
		t.Fatalf("nodes = %v, want three generations", depths)
	}
	for _, e := range g.Edges {
		if _, ok := depths[e.From]; !ok {
			t.Errorf("edge from a node that was not returned: %+v", e)
		}
		if _, ok := depths[e.To]; !ok {
			t.Errorf("edge to a node that was not returned: %+v", e)
		}
	}

	// Depth 1 stops at the children, and an absurd depth is clamped rather
	// than refused: the parameter is a hint, like every other limit here.
	rec = do(t, h, http.MethodGet, scoped("relationships/graph")+"&depth=1", "")
	if g := decodeJSON[store.Graph](t, rec); len(g.Nodes) != 2 {
		t.Fatalf("depth 1 returned %d nodes, want 2", len(g.Nodes))
	}
	rec = do(t, h, http.MethodGet, scoped("relationships/graph")+"&depth=99", "")
	if g := decodeJSON[store.Graph](t, rec); g.Depth >= 99 {
		t.Fatalf("depth 99 was not clamped: %d", g.Depth)
	}
	rec = do(t, h, http.MethodGet, scoped("relationships/graph")+"&depth=abc", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("a malformed depth gave %d, want the default graph", rec.Code)
	}

	// Another owner asking for the same contact gets a graph with no family.
	rec = doAs(t, h, bobUser, bobToken, http.MethodGet, scoped("relationships/graph"), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("bob status = %d", rec.Code)
	}
	if g := decodeJSON[store.Graph](t, rec); len(g.Edges) != 0 {
		t.Fatalf("bob sees %d edges of somebody else's family", len(g.Edges))
	}
}
