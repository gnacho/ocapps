// Package httpx: HTTP helpers shared by the three modules (SPEC §2.1, §4.4).
// It unifies writeJSON/errorStatus/decodeBody/withCORS from ocnews, ocnotes
// and ocphotos. CORS keeps ACAO * (no cookies, header auth) with the union of
// methods and headers of the three services.
package httpx

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
)

// Unified CORS headers (SPEC §4.4): union of those of news, notes and photos.
// No Access-Control-Allow-Credentials: there are no cookies.
const (
	corsAllowOrigin   = "*"
	corsAllowMethods  = "GET, POST, PUT, PATCH, DELETE, OPTIONS"
	corsAllowHeaders  = "Authorization, Content-Type, If-Match, OCS-APIRequest, X-Ocapps-Client"
	corsExposeHeaders = "ETag, Last-Modified, X-Notes-API-Versions, X-Notes-Chunk-Cursor"
)

// WriteJSON writes v as JSON with the given code. It sets Content-Type BEFORE
// WriteHeader (fixes the minor ocphotos bug that always wrote 200).
func WriteJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("write JSON response", "err", err)
	}
}

// HTTPError is an error with an HTTP code, a stable code for clients and a
// presentable message. Handlers return it and ErrorStatus writes it.
type HTTPError struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *HTTPError) Error() string { return e.Code + ": " + e.Message }

// NewError builds an HTTPError.
func NewError(status int, code, msg string) *HTTPError {
	return &HTTPError{Status: status, Code: code, Message: msg}
}

// ErrorStatus writes the {"error":{"code","message"}} envelope. If err is (or
// wraps) an *HTTPError it uses its status/code/message, otherwise 500
// "internal" without leaking the internal message to the client (it goes to
// the log).
func ErrorStatus(w http.ResponseWriter, r *http.Request, err error) {
	var he *HTTPError
	if !errors.As(err, &he) {
		slog.Error("internal error", "path", r.URL.Path, "err", err)
		he = &HTTPError{Status: http.StatusInternalServerError, Code: "internal", Message: "internal error"}
	}
	if he.Status < 400 || he.Status > 599 {
		he.Status = http.StatusInternalServerError
	}
	WriteJSON(w, he.Status, map[string]*HTTPError{"error": he})
}

// MaxBodyBytes is the default read cap for API bodies (4 MB, like ocnews).
// Handlers whose body is a fixed little object pass a smaller one.
const MaxBodyBytes = 4 << 20

// ErrBodyTooLarge reports a request body over the cap. It is deliberately not
// an *HTTPError: each module answers it in its own error envelope (news has an
// object, notes a JSON string, photos plain text) and unifying those would
// break the clients already parsing them. Callers test it with errors.Is and
// answer 413.
var ErrBodyTooLarge = errors.New("httpx: request body over the cap")

// cappedReader stops at the cap with an error, where io.LimitReader stops with
// a clean EOF. Truncating is the worse of the two and was the bug this
// replaces: a body cut mid-string reaches the decoder as JSON that never ends,
// so an oversized request was reported as a malformed one and sent the caller
// looking for a syntax error it had not made.
//
// It is given one byte more than the cap so that a body of exactly the cap
// still reads to EOF rather than tripping it.
type cappedReader struct {
	r    io.Reader
	left int64
}

func capped(r io.Reader, max int64) *cappedReader {
	return &cappedReader{r: r, left: max + 1}
}

func (c *cappedReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, ErrBodyTooLarge
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}

// DecodeBody decodes tolerant JSON (port of ocnews): it decides by the
// CONTENT (first non-blank byte '{' or '['), not by the Content-Type -
// `curl -d` sends form-urlencoded even when the body is JSON. If it is not
// JSON, it leaves the body intact (returns nil) so the handler can ParseForm.
//
// Over MaxBodyBytes it returns ErrBodyTooLarge.
func DecodeBody(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	br := bufio.NewReader(capped(r.Body, MaxBodyBytes))
	lead, err := peekNonSpace(br)
	if err != nil || (lead != '{' && lead != '[') {
		r.Body = io.NopCloser(br)
		return nil
	}
	return json.NewDecoder(br).Decode(dst)
}

// DecodeJSON decodes a body the handler REQUIRES to be JSON, capped at max
// bytes, returning ErrBodyTooLarge when it is bigger than that.
//
// DecodeBody is the tolerant one and is not a substitute here: it returns nil
// for a body that is not JSON, leaving it for ParseForm, which in a create
// handler means storing an empty row and answering 201 to a request nobody
// meant to send that way.
//
// It is not stricter than the decoder it replaces in any other respect -
// unknown fields are still accepted and dropped, as decided in #150. This is
// about how much is read, not about what is in it.
func DecodeJSON(r *http.Request, max int64, dst any) error {
	if r.Body == nil {
		// Same answer the decoder gives for an empty body, so a handler that
		// requires JSON treats "no body" and "nothing in the body" alike.
		return io.EOF
	}
	return json.NewDecoder(capped(r.Body, max)).Decode(dst)
}

func peekNonSpace(br *bufio.Reader) (byte, error) {
	for i := 0; i < 64; i++ {
		b, err := br.Peek(1)
		if err != nil {
			return 0, err
		}
		switch b[0] {
		case ' ', '\t', '\r', '\n':
			_, _ = br.ReadByte()
		default:
			return b[0], nil
		}
	}
	return 0, nil
}

// CORS is the unified middleware (SPEC §4.4). The OPTIONS preflight is
// answered here with 204 WITHOUT going through auth or the next handler.
func CORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", corsAllowOrigin)
		h.Set("Access-Control-Allow-Methods", corsAllowMethods)
		h.Set("Access-Control-Allow-Headers", corsAllowHeaders)
		h.Set("Access-Control-Expose-Headers", corsExposeHeaders)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Preflight returns a 204 handler to explicitly register
// "OPTIONS <prefix>/" before the authenticated handler (ocnews pattern).
func Preflight() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
}
