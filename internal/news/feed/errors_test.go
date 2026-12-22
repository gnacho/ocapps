package feed

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The API classifies a failed subscription by matching sentinels (#159). That
// only works if the fetcher actually wraps them, and a test that fabricates the
// errors by hand - as the API test must - cannot tell whether it does. These
// go through the real HTTPFetcher.
func TestFetchWrapsTheReasonItFailed(t *testing.T) {
	t.Run("the origin answered 404", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		_, _, _, err := NewHTTPFetcherAllowLocal(5*time.Second).
			Fetch(context.Background(), srv.URL+"/rss", "", "", Validators{})

		if !errors.Is(err, ErrNotFound) {
			t.Errorf("err = %v, want it to wrap ErrNotFound", err)
		}
		// 404 is not "the site is having a bad time": the two lead to different
		// advice, so they must not both match the generic one.
		if errors.Is(err, ErrUpstreamStatus) {
			t.Errorf("a 404 also matches ErrUpstreamStatus, so the two cannot be told apart: %v", err)
		}
	})

	t.Run("the origin is up and failing", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv.Close()

		_, _, _, err := NewHTTPFetcherAllowLocal(5*time.Second).
			Fetch(context.Background(), srv.URL+"/rss", "", "", Validators{})

		if !errors.Is(err, ErrUpstreamStatus) {
			t.Errorf("err = %v, want it to wrap ErrUpstreamStatus", err)
		}
		// The status stays in the message: it is the first thing anybody
		// reading the log wants.
		if got := err.Error(); !strings.Contains(got, "503") {
			t.Errorf("the error does not name the status: %s", got)
		}
	})

	t.Run("it answers 200 with something that is not a feed", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<!doctype html><html><body>a web page</body></html>"))
		}))
		defer srv.Close()

		_, _, _, err := NewHTTPFetcherAllowLocal(5*time.Second).
			Fetch(context.Background(), srv.URL, "", "", Validators{})

		// The one case where falling back to discovery is the right move.
		if !errors.Is(err, ErrNotAFeed) {
			t.Errorf("err = %v, want it to wrap ErrNotAFeed", err)
		}
		if errors.Is(err, ErrUnreachable) {
			t.Errorf("a page that answered 200 is reported as unreachable: %v", err)
		}
	})

	t.Run("nothing answered", func(t *testing.T) {
		// A server that is created and immediately closed gives a refused
		// connection on a port nothing else is bound to, which is the local
		// equivalent of a domain that does not resolve.
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		url := srv.URL + "/rss"
		srv.Close()

		_, _, _, err := NewHTTPFetcherAllowLocal(2*time.Second).
			Fetch(context.Background(), url, "", "", Validators{})

		if !errors.Is(err, ErrUnreachable) {
			t.Errorf("err = %v, want it to wrap ErrUnreachable", err)
		}
		if errors.Is(err, ErrNotAFeed) {
			t.Errorf("a site that never answered is reported as not being a feed: %v", err)
		}
	})

	t.Run("the url cannot even be requested", func(t *testing.T) {
		_, _, _, err := NewHTTPFetcherAllowLocal(2*time.Second).
			Fetch(context.Background(), "://nope", "", "", Validators{})

		if !errors.Is(err, ErrInvalidURL) {
			t.Errorf("err = %v, want it to wrap ErrInvalidURL", err)
		}
	})

	t.Run("401 keeps meaning authentication, not a site error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer srv.Close()

		_, _, _, err := NewHTTPFetcherAllowLocal(5*time.Second).
			Fetch(context.Background(), srv.URL+"/rss", "", "", Validators{})

		if !errors.Is(err, ErrAuthRequired) {
			t.Errorf("err = %v, want it to wrap ErrAuthRequired", err)
		}
		// It is handled before the generic status branch, and staying there is
		// what keeps the credentials prompt from turning into "try later".
		if errors.Is(err, ErrUpstreamStatus) {
			t.Errorf("a 401 now also matches ErrUpstreamStatus: %v", err)
		}
	})
}
