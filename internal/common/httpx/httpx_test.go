package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWriteJSON(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteJSON(rec, http.StatusTeapot, map[string]string{"a": "b"})
	res := rec.Result()
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusTeapot {
		t.Fatalf("code: got %d", res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type: got %q", ct)
	}
	var body map[string]string
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil || body["a"] != "b" {
		t.Fatalf("body: %v %v", body, err)
	}
}

func TestErrorStatus(t *testing.T) {
	t.Run("HTTPError", func(t *testing.T) {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/x", nil)
		ErrorStatus(rec, r, NewError(http.StatusConflict, "conflict", "already exists"))
		res := rec.Result()
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode != http.StatusConflict {
			t.Fatalf("code: got %d", res.StatusCode)
		}
		var b struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.NewDecoder(res.Body).Decode(&b); err != nil {
			t.Fatal(err)
		}
		if b.Error.Code != "conflict" || b.Error.Message != "already exists" {
			t.Fatalf("envelope: %+v", b.Error)
		}
	})
	t.Run("generic error -> 500 without leaking the message", func(t *testing.T) {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/x", nil)
		ErrorStatus(rec, r, fmt.Errorf("internal detail: %w", errors.New("boom")))
		res := rec.Result()
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode != http.StatusInternalServerError {
			t.Fatalf("code: got %d", res.StatusCode)
		}
		body, _ := io.ReadAll(res.Body)
		if strings.Contains(string(body), "boom") {
			t.Fatalf("it leaks internal detail to the client: %s", body)
		}
	})
}

func TestDecodeBody(t *testing.T) {
	t.Run("JSON with a wrong content-type", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(` {"a":1}`))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		var dst struct {
			A int `json:"a"`
		}
		if err := DecodeBody(r, &dst); err != nil {
			t.Fatal(err)
		}
		if dst.A != 1 {
			t.Fatalf("dst: %+v", dst)
		}
	})
	t.Run("not JSON: body intact for ParseForm", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("a=1&b=2"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		var dst map[string]any
		if err := DecodeBody(r, &dst); err != nil {
			t.Fatal(err)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if r.Form.Get("a") != "1" || r.Form.Get("b") != "2" {
			t.Fatalf("form: %v", r.Form)
		}
	})
	t.Run("invalid JSON -> error", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"a":`))
		var dst map[string]any
		if err := DecodeBody(r, &dst); err == nil {
			t.Fatal("expected an error")
		}
	})
	t.Run("body nil", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Body = nil
		var dst map[string]any
		if err := DecodeBody(r, &dst); err != nil {
			t.Fatal(err)
		}
	})
}

func TestCORS(t *testing.T) {
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})
	h := CORS(next)

	t.Run("preflight 204 without reaching the handler", func(t *testing.T) {
		called = false
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodOptions, "/api/x", nil))
		res := rec.Result()
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode != http.StatusNoContent {
			t.Fatalf("preflight: got %d", res.StatusCode)
		}
		if called {
			t.Fatal("the preflight reached the handler (it would go through auth)")
		}
		assertCORSHeaders(t, res)
	})

	t.Run("normal request carries the exact union headers", func(t *testing.T) {
		called = false
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/x", nil))
		res := rec.Result()
		defer func() { _ = res.Body.Close() }()
		if !called || res.StatusCode != http.StatusOK {
			t.Fatalf("handler: called=%v code=%d", called, res.StatusCode)
		}
		assertCORSHeaders(t, res)
	})
}

func assertCORSHeaders(t *testing.T, res *http.Response) {
	t.Helper()
	want := map[string]string{
		"Access-Control-Allow-Origin":   "*",
		"Access-Control-Allow-Methods":  "GET, POST, PUT, PATCH, DELETE, OPTIONS",
		"Access-Control-Allow-Headers":  "Authorization, Content-Type, If-Match, OCS-APIRequest, X-Ocapps-Client",
		"Access-Control-Expose-Headers": "ETag, Last-Modified, X-Notes-API-Versions, X-Notes-Chunk-Cursor",
	}
	for k, v := range want {
		if got := res.Header.Get(k); got != v {
			t.Errorf("%s: got %q, want %q", k, got, v)
		}
	}
}

func TestPreflight(t *testing.T) {
	rec := httptest.NewRecorder()
	Preflight().ServeHTTP(rec, httptest.NewRequest(http.MethodOptions, "/x", nil))
	if rec.Result().StatusCode != http.StatusNoContent {
		t.Fatalf("got %d", rec.Result().StatusCode)
	}
}

// endlessBody never finishes, which is the shape of the request the cap exists
// for: a sender that keeps sending. Given to a decoder with no cap it is read
// until the process runs out of memory, so a test using it that FINISHES is
// itself the assertion, and the byte count says where it was stopped.
type endlessBody struct{ read int64 }

func (e *endlessBody) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'A'
	}
	e.read += int64(len(p))
	return len(p), nil
}

// jsonOf builds a document of exactly n bytes, to land on the cap rather than
// near it: the boundary is where an off-by-one would reject a legitimate body.
func jsonOf(n int) string {
	const wrap = `{"title":"` + `"}`
	return `{"title":"` + strings.Repeat("A", n-len(wrap)) + `"}`
}

func TestDecodeBodyCap(t *testing.T) {
	t.Run("a body that never ends is stopped at the cap", func(t *testing.T) {
		body := &endlessBody{}
		r := httptest.NewRequest(http.MethodPost, "/", io.MultiReader(strings.NewReader(`{"title":"`), body))
		var dst map[string]any
		err := DecodeBody(r, &dst)
		if !errors.Is(err, ErrBodyTooLarge) {
			t.Fatalf("err = %v, want ErrBodyTooLarge", err)
		}
		// The point of the fix: not just that it refuses, but that it refuses
		// after reading a bounded amount. Before #152 this was io.LimitReader,
		// which also bounded the read but then answered "malformed JSON".
		if body.read > MaxBodyBytes+1 {
			t.Fatalf("read %d bytes, cap is %d", body.read, MaxBodyBytes)
		}
	})

	t.Run("over the cap is not reported as malformed JSON", func(t *testing.T) {
		// The regression this replaces: a truncated body reaches the decoder as
		// a string that never closes, so a client was told its syntax was wrong
		// when the only thing wrong was the size.
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(jsonOf(MaxBodyBytes+4096)))
		var dst map[string]any
		err := DecodeBody(r, &dst)
		if !errors.Is(err, ErrBodyTooLarge) {
			t.Fatalf("err = %v, want ErrBodyTooLarge", err)
		}
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) {
			t.Fatal("reported as a syntax error, which is what the fix was about")
		}
	})

	t.Run("a body of exactly the cap is accepted", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(jsonOf(MaxBodyBytes)))
		var dst struct {
			Title string `json:"title"`
		}
		if err := DecodeBody(r, &dst); err != nil {
			t.Fatalf("a body on the cap was refused: %v", err)
		}
		if len(dst.Title) == 0 {
			t.Fatal("decoded nothing")
		}
	})

	t.Run("a body under the cap is untouched", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"a":1}`))
		var dst struct {
			A int `json:"a"`
		}
		if err := DecodeBody(r, &dst); err != nil || dst.A != 1 {
			t.Fatalf("err=%v dst=%+v", err, dst)
		}
	})
}

func TestDecodeJSON(t *testing.T) {
	t.Run("a body that never ends is stopped at the cap", func(t *testing.T) {
		body := &endlessBody{}
		r := httptest.NewRequest(http.MethodPost, "/", io.MultiReader(strings.NewReader(`{"title":"`), body))
		var dst map[string]any
		if err := DecodeJSON(r, 1<<20, &dst); !errors.Is(err, ErrBodyTooLarge) {
			t.Fatalf("err = %v, want ErrBodyTooLarge", err)
		}
		if body.read > 1<<20+1 {
			t.Fatalf("read %d bytes, cap is %d", body.read, 1<<20)
		}
	})

	t.Run("the cap is the one the caller passes", func(t *testing.T) {
		// Each module sizes its own: a photos body is a flag or a name, a note
		// body is the note. A single number for both would be wrong for one.
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(jsonOf(8192)))
		var dst map[string]any
		if err := DecodeJSON(r, 4096, &dst); !errors.Is(err, ErrBodyTooLarge) {
			t.Fatalf("err = %v, want ErrBodyTooLarge", err)
		}
		r = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(jsonOf(8192)))
		if err := DecodeJSON(r, 1<<20, &dst); err != nil {
			t.Fatalf("the same body under a bigger cap: %v", err)
		}
	})

	t.Run("a body that is not JSON is an error, unlike DecodeBody", func(t *testing.T) {
		// The reason these handlers cannot just call DecodeBody: it answers nil
		// to a form body and leaves it for ParseForm, which in handleCreateNote
		// would store an empty note and answer 200 to a request that asked for
		// something else.
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("title=hello"))
		var dst map[string]any
		if err := DecodeJSON(r, 1<<20, &dst); err == nil {
			t.Fatal("a form body was accepted as JSON")
		}

		r = httptest.NewRequest(http.MethodPost, "/", strings.NewReader("title=hello"))
		if err := DecodeBody(r, &dst); err != nil {
			t.Fatalf("DecodeBody is the tolerant one and must stay so: %v", err)
		}
	})

	t.Run("an unknown field is still accepted and dropped", func(t *testing.T) {
		// Pins the decision of #150, closed as not planned: this change is
		// about how much is read, not about what is in it. A client sending a
		// field this server is too old to know must keep getting its 2xx.
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"a":1,"invented":true}`))
		var dst struct {
			A int `json:"a"`
		}
		if err := DecodeJSON(r, 1<<20, &dst); err != nil {
			t.Fatalf("an unknown field was refused: %v", err)
		}
		if dst.A != 1 {
			t.Fatalf("dst: %+v", dst)
		}
	})
}
