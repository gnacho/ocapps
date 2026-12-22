package api

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/gnacho/ocapps/internal/news/feed"
	"github.com/gnacho/ocapps/internal/news/store"
)

// failingFetcher answers every fetch with one chosen error. The fake in
// api_test.go cannot do this: it fails with a bare `fmt.Errorf`, which is
// exactly the unclassified case and says nothing about the classified ones.
type failingFetcher struct{ err error }

func (f failingFetcher) Fetch(_ context.Context, _, _, _ string, _ feed.Validators) (*store.Feed, []store.NewItem, feed.Validators, error) {
	return nil, nil, feed.Validators{}, f.err
}

func (f failingFetcher) Discover(_ context.Context, _ string) ([]feed.DiscoveredFeed, error) {
	return nil, f.err
}

// errorCode lives in contract_test.go and already fails on a code with no
// message, which is half of what these cases need to assert.

// #159: subscribing answered `feed_unreadable` for five different problems, so
// a client could not tell a page with no feed in it (where falling back to
// discovery is right) from a domain that does not resolve (where it produces
// "no feeds found on that page" for a page nobody fetched).
//
// The status stays 422 for all of them - that is what the News spec asks for -
// so the body is the only place the difference can live.
func TestSubscribeSaysWhichProblemItWas(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "the feed is behind authentication",
			err:  fmt.Errorf("download feed: HTTP 401: %w", feed.ErrAuthRequired),
			want: "feed_auth_required",
		},
		{
			name: "the url is not a url",
			err:  fmt.Errorf("invalid url: %w: %w", feed.ErrInvalidURL, errors.New("bad scheme")),
			want: "invalid_url",
		},
		{
			name: "nothing answered: a typo in the domain, or a site that is down",
			err:  fmt.Errorf("download feed: %w: %w", feed.ErrUnreachable, errors.New("no such host")),
			want: "feed_unreachable",
		},
		{
			name: "the origin answered 404",
			err:  fmt.Errorf("download feed: HTTP 404: %w", feed.ErrNotFound),
			want: "feed_url_not_found",
		},
		{
			name: "the origin is up and failing",
			err:  fmt.Errorf("download feed: HTTP 503: %w", feed.ErrUpstreamStatus),
			want: "feed_site_error",
		},
		{
			name: "it answered 200 and is not a feed - the one discovery can fix",
			err:  fmt.Errorf("%w: %w", feed.ErrNotAFeed, errors.New("expected element type <rss>")),
			want: "feed_not_a_feed",
		},
		{
			name: "anything else keeps the old code, so old clients keep working",
			err:  errors.New("something new in the fetcher"),
			want: "feed_unreadable",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newTestEnv(t, failingFetcher{err: c.err})
			code, body := e.do(t, "POST", "/feeds", e.user, e.pass,
				map[string]string{"url": "https://site.example/rss"})

			if code != 422 {
				t.Fatalf("HTTP %d, want 422: the spec asks for 422 whatever the cause", code)
			}
			if got := errorCode(t, body); got != c.want {
				t.Errorf("error code %q, want %q", got, c.want)
			}
		})
	}
}

// The local 404 and the origin's 404 are different things and must not share a
// code: `feed_not_found` means "no such subscription in your account", and it
// is answered with a 404 rather than a 422.
func TestOriginNotFoundDoesNotBorrowTheLocalNotFoundCode(t *testing.T) {
	e := newTestEnv(t, failingFetcher{err: fmt.Errorf("download feed: HTTP 404: %w", feed.ErrNotFound)})

	_, body := e.do(t, "POST", "/feeds", e.user, e.pass,
		map[string]string{"url": "https://site.example/rss"})
	if got := errorCode(t, body); got == "feed_not_found" {
		t.Errorf("the origin's 404 reuses the code for a subscription that is not yours")
	}

	// And the local one still answers what it always did: a subscription id
	// that is not in this account.
	code, body := e.do(t, "DELETE", "/feeds/999999", e.user, e.pass, nil)
	if code != 404 {
		t.Fatalf("HTTP %d deleting a subscription that is not yours, want 404", code)
	}
	if got := errorCode(t, body); got != "feed_not_found" {
		t.Errorf("the local 404 lost its code: %q", got)
	}
}
