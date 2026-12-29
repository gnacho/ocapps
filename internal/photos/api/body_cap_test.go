package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// endlessBody never finishes, which is the request the cap exists for: a
// sender that keeps sending. Handed to a decoder with no cap - which is what
// every handler below had before #152 - it is read until the process runs out
// of memory, so a test using it that finishes AT ALL is the assertion. The
// byte count says where it was stopped.
type endlessBody struct{ read int64 }

func (e *endlessBody) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'A'
	}
	e.read += int64(len(p))
	return len(p), nil
}

func endlessJSON() (io.Reader, *endlessBody) {
	e := &endlessBody{}
	return io.MultiReader(strings.NewReader(`{"name":"`), e), e
}

func sendBody(t *testing.T, h http.Handler, method, path string, body io.Reader) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, body)
	req.Header.Set("Authorization", "Bearer test-token")
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// TestJSONBodiesAreCapped covers every handler of this module that decodes a
// request body. They are listed one by one rather than checked with a grep
// because the point is that NONE is left out: the defect was not one handler
// doing it wrong, it was six doing the same thing and no test noticing.
func TestJSONBodiesAreCapped(t *testing.T) {
	cases := []struct {
		name   string
		method string
		path   string
	}{
		{"favorite", "POST", PublicPrefix + "/api/assets/1/favorite"},
		{"archive", "POST", PublicPrefix + "/api/assets/1/archive"},
		{"addTag", "POST", PublicPrefix + "/api/assets/1/tags"},
		{"createAlbum", "POST", PublicPrefix + "/api/albums"},
		{"renameAlbum", "PATCH", PublicPrefix + "/api/albums/1"},
		{"addToAlbum", "POST", PublicPrefix + "/api/albums/1/assets"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := newTestServer(t)
			body, counter := endlessJSON()
			rr := sendBody(t, s.Handler(), tc.method, tc.path, body)

			if rr.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("status = %d, want 413 (body %q)", rr.Code, rr.Body.String())
			}
			// Refusing is half of it. Refusing after a bounded read is the half
			// that matters: the decoder's peak heap is about four times what it
			// is given, so an unbounded read on a 2 GB box is one request.
			if counter.read > maxJSONBytes+1 {
				t.Fatalf("read %d bytes before refusing, cap is %d", counter.read, maxJSONBytes)
			}
		})
	}
}

// TestTheCapIsSmallEnoughToBeSafe: the test above measures the read against
// maxJSONBytes, so raising the constant raises the assertion with it and the
// test keeps passing - verified by putting the defect back, which this test
// now catches and that one does not.
//
// The property that makes the number safe, rather than the number: the
// decoder's peak heap is about four times the body it is handed (measured:
// 256 MB in, 1 GB of heap), and the smallest container this runs on has 2 GB
// for the whole system.
func TestTheCapIsSmallEnoughToBeSafe(t *testing.T) {
	peakPerRequest := int64(maxJSONBytes) * 4
	const budget = 32 << 20
	if peakPerRequest > budget {
		t.Fatalf("one request can ask for %d MB of heap, over the %d MB this cap is meant to keep it under",
			peakPerRequest>>20, budget>>20)
	}
}

// TestMalformedBodyKeepsItsOwnMessage: the cap is not allowed to flatten the
// answers that were already there. These handlers fold a malformed body into
// their own validation message, and "name required" tells the caller more than
// a generic "bad request" would, so the 413 was added as a branch in front of
// that rather than as a replacement for it.
func TestMalformedBodyKeepsItsOwnMessage(t *testing.T) {
	cases := []struct {
		name   string
		method string
		path   string
		body   string
		want   string
	}{
		{"createAlbum, malformed", "POST", PublicPrefix + "/api/albums", `{"name":`, "name required"},
		{"createAlbum, empty name", "POST", PublicPrefix + "/api/albums", `{"name":"  "}`, "name required"},
		{"addTag, malformed", "POST", PublicPrefix + "/api/assets/1/tags", `{"tag":`, "tag required"},
		{"addToAlbum, empty list", "POST", PublicPrefix + "/api/albums/1/assets", `{"assetIds":[]}`, "assetIds required"},
		{"favorite, malformed", "POST", PublicPrefix + "/api/assets/1/favorite", `{"favorite":`, "bad request"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := newTestServer(t)
			rr := sendBody(t, s.Handler(), tc.method, tc.path, strings.NewReader(tc.body))

			if rr.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %q)", rr.Code, rr.Body.String())
			}
			if got := strings.TrimSpace(rr.Body.String()); got != tc.want {
				t.Fatalf("body = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestSettingsBodyCapIsEnforced covers the one cap this module already had
// (now 16 KB because it carries folder lists since #187) and which nothing was
// checking. Found while auditing the others; a cap with no test is a cap that
// can be removed by accident.
func TestSettingsBodyCapIsEnforced(t *testing.T) {
	s, _, _ := newTestServer(t)
	over := `{"scanRoot":"` + strings.Repeat("A", 32<<10) + `"}`

	rr := putSettingsBody(t, s.Handler(), over)
	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413 (body %q)", rr.Code, rr.Body.String())
	}

	// And the cap does not get in the way of an ordinary body.
	if rr := putSettingsBody(t, s.Handler(), `{"scanRoot":"Camera"}`); rr.Code != http.StatusOK {
		t.Fatalf("an ordinary settings body = %d: %s", rr.Code, rr.Body.String())
	}
}
