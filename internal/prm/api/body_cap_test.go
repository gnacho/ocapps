package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gnacho/ocapps/internal/common/httpx"
)

// endlessBody never finishes: the request a cap exists for. This module was
// already capped, at httpx.MaxBodyBytes, so the test is not about whether the
// read is bounded - it is about what the caller is TOLD when it is.
type endlessBody struct{ read int64 }

func (e *endlessBody) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'A'
	}
	e.read += int64(len(p))
	return len(p), nil
}

func postReader(t *testing.T, h http.Handler, path string, body io.Reader) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, body)
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(aliceUser, aliceToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestOversizedBodyIsNotReportedAsMalformed is the regression for the second
// half of #152. The cap here worked, but it was an io.LimitReader: the body was
// TRUNCATED at 4 MB, so the decoder met a string that never closed and the
// client was told "malformed JSON body". It was not malformed. There was too
// much of it, and the two have different fixes - one is a bug in the client,
// the other is a smaller request.
func TestOversizedBodyIsNotReportedAsMalformed(t *testing.T) {
	h := newTestRouter(t)
	counter := &endlessBody{}
	body := io.MultiReader(strings.NewReader(`{"summary":"`), counter)

	rec := postReader(t, h, scoped("notes"), body)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413 (body %q)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "body_too_large") {
		t.Fatalf("body = %q, want the body_too_large code", rec.Body.String())
	}
	if counter.read > httpx.MaxBodyBytes+1 {
		t.Fatalf("read %d bytes, cap is %d", counter.read, httpx.MaxBodyBytes)
	}
}

// TestMalformedBodyIsStill400: the new 413 must not swallow the answer that
// was already correct. One function serves all 26 handlers of this module, so
// getting this wrong would get it wrong everywhere at once.
func TestMalformedBodyIsStill400(t *testing.T) {
	h := newTestRouter(t)

	rec := postReader(t, h, scoped("notes"), strings.NewReader(`{"summary":`))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body %q)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "invalid_body") {
		t.Fatalf("body = %q, want the invalid_body code", rec.Body.String())
	}
}
