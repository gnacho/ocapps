package notes

import (
	"context"
	"encoding/base64"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/common/auth"
	"github.com/gnacho/ocapps/internal/notes/webdavtest"
)

func basicAuthHeader(user, pass string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
}

func TestTouchResolvesPersonalSpace(t *testing.T) {
	fake := webdavtest.New()
	defer fake.Close()

	reg := newRegistry(fake.URL, slog.New(slog.NewTextHandler(io.Discard, nil)))
	u := &auth.User{ID: "owner-1", Username: "alice"}
	cred := auth.Credential{Username: "alice", Password: "tok"}

	reg.Touch(context.Background(), u, cred)

	if reg.DavFor(context.Background(), "owner-1") == nil {
		t.Fatal("DavFor = nil, want a client")
	}
	got, err := reg.PersonalSpace(context.Background(), "owner-1")
	if err != nil {
		t.Fatalf("PersonalSpace: %v", err)
	}
	want := fake.URL + "/dav/" + webdavtest.SpaceID(basicAuthHeader("alice", "tok"))
	if got != want {
		t.Fatalf("PersonalSpace = %q, want %q", got, want)
	}
	// cached: second call returns the same without another ListDrives
	again, err := reg.PersonalSpace(context.Background(), "owner-1")
	if err != nil || again != want {
		t.Fatalf("cached PersonalSpace = %q, %v", again, err)
	}
}

func TestDavForUnknownOwnerIsNil(t *testing.T) {
	reg := newRegistry("http://x", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if reg.DavFor(context.Background(), "nobody") != nil {
		t.Fatal("DavFor(unknown) = non-nil")
	}
}

func TestPurgeKeepsBasicAndDropsIdleBearer(t *testing.T) {
	reg := newRegistry("http://x", slog.New(slog.NewTextHandler(io.Discard, nil)))

	basic := &auth.User{ID: "basic-user", Username: "bob"}
	reg.Touch(context.Background(), basic, auth.Credential{Username: "bob", Password: "tok"})
	bearer := &auth.User{ID: "bearer-user", Username: "carol"}
	reg.Touch(context.Background(), bearer, auth.Credential{Bearer: "token-1"})

	// immediately: nothing purged
	if n := reg.purge(time.Now()); n != 0 {
		t.Fatalf("purge(now) = %d, want 0", n)
	}
	// far future: only the Bearer session is dropped
	if n := reg.purge(time.Now().Add(sessionTTL + time.Hour)); n != 1 {
		t.Fatalf("purge(+ttl) = %d, want 1", n)
	}
	if reg.DavFor(context.Background(), "basic-user") == nil {
		t.Fatal("Basic session was purged")
	}
	if reg.DavFor(context.Background(), "bearer-user") != nil {
		t.Fatal("Bearer session survived the purge")
	}
}
