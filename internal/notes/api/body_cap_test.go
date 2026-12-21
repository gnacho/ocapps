package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// endlessBody never finishes, which is the request the cap exists for: a
// sender that keeps sending. Handed to a decoder with no cap - which is what
// these handlers had before #152 - it is read until the process runs out of
// memory, so a test using it that finishes AT ALL is the assertion. The byte
// count says where it was stopped.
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
	return io.MultiReader(strings.NewReader(`{"title":"`), e), e
}

// TestJSONBodiesAreCapped covers every handler of this module that decodes a
// request body, named one by one rather than discovered: the defect was not
// one handler doing it wrong, it was four doing the same thing with nothing
// watching.
func TestJSONBodiesAreCapped(t *testing.T) {
	t.Run("create a note", func(t *testing.T) {
		s := newTestServer(t)
		body, counter := endlessJSON()
		w := httptest.NewRecorder()
		s.handleCreateNote(w, authedRequest(http.MethodPost, "/notes", body))
		assertRefusedAfterBoundedRead(t, w, counter)
	})

	t.Run("update a note", func(t *testing.T) {
		s := newTestServer(t)
		note, err := s.store.CreateNote(context.Background(), "user-a", "title", "content", "")
		if err != nil {
			t.Fatalf("CreateNote: %v", err)
		}
		body, counter := endlessJSON()
		req := authedRequest(http.MethodPut, "/notes", body)
		req.Header.Set("If-Match", `"`+note.Etag+`"`)
		w := httptest.NewRecorder()
		s.handleUpdateNote(w, req, note.ID)
		assertRefusedAfterBoundedRead(t, w, counter)
	})

	t.Run("put settings", func(t *testing.T) {
		s := newTestServer(t)
		body, counter := endlessJSON()
		w := httptest.NewRecorder()
		s.handlePutSettings(w, authedRequest(http.MethodPut, "/settings", body))
		assertRefusedAfterBoundedRead(t, w, counter)
	})

	t.Run("sign image URLs", func(t *testing.T) {
		// This one needs the full server: with no image proxy configured the
		// handler answers 503 before reading anything, so newTestServer would
		// make the test pass for the wrong reason.
		s, _ := newRouterServer(t)
		body, counter := endlessJSON()
		w := httptest.NewRecorder()
		s.handleImgSign(w, authedRequest(http.MethodPost, "/img/sign", body))
		assertRefusedAfterBoundedRead(t, w, counter)
	})
}

func assertRefusedAfterBoundedRead(t *testing.T, w *httptest.ResponseRecorder, counter *endlessBody) {
	t.Helper()
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413 (body %q)", w.Code, w.Body.String())
	}
	if got := strings.TrimSpace(w.Body.String()); got != `{"error":"body too large"}` {
		t.Fatalf("body = %q, want this module's JSON envelope", got)
	}
	// Refusing is half of it. Refusing after a bounded read is the half that
	// matters: the decoder's peak heap is about four times what it is given, so
	// an unbounded read on a 2 GB container is one request away from an OOM.
	if counter.read > maxJSONBytes+1 {
		t.Fatalf("read %d bytes before refusing, cap is %d", counter.read, maxJSONBytes)
	}
}

// TestTheCapIsSmallEnoughToBeSafe exists because the test above measures the
// read against maxJSONBytes, so raising the constant raises the assertion with
// it and the test keeps passing - which is exactly what happened when this was
// checked by putting the defect back. A test that measures against the thing
// it is testing pins nothing.
//
// So pin the property that makes the number safe rather than the number: the
// decoder's peak heap is about four times the body it is handed (measured:
// 256 MB in, 1 GB of heap), and the smallest container this runs on has 2 GB
// for the whole system. A cap in the tens of megabytes leaves that intact; one
// in the hundreds does not, however capped it technically is.
func TestTheCapIsSmallEnoughToBeSafe(t *testing.T) {
	peakPerRequest := int64(maxJSONBytes) * 4
	const budget = 32 << 20
	if peakPerRequest > budget {
		t.Fatalf("one request can ask for %d MB of heap, over the %d MB this cap is meant to keep it under",
			peakPerRequest>>20, budget>>20)
	}
}

// TestMalformedBodyStillAnswers400: the cap must not turn a malformed body
// into an oversized one. Both are 400-or-413 to a careless reader and they are
// not the same thing to a client trying to work out what it did wrong.
func TestMalformedBodyStillAnswers400(t *testing.T) {
	s := newTestServer(t)
	w := httptest.NewRecorder()
	s.handleCreateNote(w, authedRequest(http.MethodPost, "/notes", strings.NewReader(`{"title":`)))

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
	if got := strings.TrimSpace(w.Body.String()); got != `{"error":"invalid json"}` {
		t.Fatalf("body = %q, want the message this module already answered", got)
	}
}

// TestABodyOnTheCapIsAccepted pins the boundary. An off-by-one here rejects a
// legitimate note, which is a worse bug than the one being fixed: the cap is
// meant to be invisible to everybody except an attacker.
func TestABodyOnTheCapIsAccepted(t *testing.T) {
	s := newTestServer(t)
	const wrap = `{"title":"on-the-cap","content":"` + `"}`
	body := `{"title":"on-the-cap","content":"` + strings.Repeat("A", maxJSONBytes-len(wrap)) + `"}`
	if len(body) != maxJSONBytes {
		t.Fatalf("test built a %d byte body, meant to build %d", len(body), maxJSONBytes)
	}

	w := httptest.NewRecorder()
	s.handleCreateNote(w, authedRequest(http.MethodPost, "/notes", strings.NewReader(body)))

	if w.Code != http.StatusOK && w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want the note stored (body %q)", w.Code, w.Body.String())
	}
}
