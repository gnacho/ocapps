package notify

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakeNtfy behaves like the real server does, which is the whole point: the
// previous version of this test accepted any path and decoded the body into a
// struct whose Tags was a string, so it asserted the shape of the bug. It
// passed while every notification arrived as raw JSON with no title.
//
// Modelled on ntfy.sh, measured one variable at a time (#136):
//
//   - POST /          with tags as an array  -> 200, title and tags honoured
//   - POST /          with tags as a string  -> 400 "request body must be valid JSON"
//   - POST /{topic}   with any JSON          -> 200, and the document *is* the message
type fakeNtfy struct {
	path     string
	received publication
	asText   string
}

func (f *fakeNtfy) server(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.path = r.URL.Path
		raw, _ := io.ReadAll(r.Body)

		// The plain-text endpoint: whatever arrives is the message, verbatim.
		if r.URL.Path != "/" {
			f.asText = string(raw)
			w.WriteHeader(http.StatusOK)
			return
		}

		// The JSON endpoint, as strict as the real one about the tags type.
		var probe struct {
			Tags json.RawMessage `json:"tags"`
		}
		if err := json.Unmarshal(raw, &probe); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(probe.Tags) > 0 && probe.Tags[0] != '[' {
			// 40024: invalid request: request body must be valid JSON
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := json.Unmarshal(raw, &f.received); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
}

func TestNotify(t *testing.T) {
	fake := &fakeNtfy{}
	ts := fake.server(t)
	defer ts.Close()

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	n := NewAllowLocal(ts.URL, "", log)
	// Accented, because the text comes from whatever the user typed as a
	// reminder label or from an article title.
	if err := n.Notify(context.Background(), "mytopic", "Cumpleaños de Ana", "Vence hoy"); err != nil {
		t.Fatal(err)
	}

	// The endpoint, not just the payload. Posting this document to /{topic}
	// also answers 200 and delivers the document as the message text, so the
	// path is the assertion that would have caught #136.
	if fake.path != "/" {
		t.Errorf("published to %q, want the JSON endpoint %q", fake.path, "/")
	}
	if fake.asText != "" {
		t.Errorf("delivered as plain text, which is the bug: %s", fake.asText)
	}
	if fake.received.Topic != "mytopic" {
		t.Errorf("topic %q, want mytopic - on the JSON endpoint it travels in the body", fake.received.Topic)
	}
	if fake.received.Title != "Cumpleaños de Ana" {
		t.Errorf("title %q: a dropped title is what makes the notification unreadable", fake.received.Title)
	}
	if fake.received.Message != "Vence hoy" {
		t.Errorf("message %q", fake.received.Message)
	}
	if len(fake.received.Tags) != 1 || fake.received.Tags[0] != "inbox_tray" {
		t.Errorf("tags %v, want exactly [inbox_tray] as an array", fake.received.Tags)
	}
}

func TestNotifyRejectsTagsAsString(t *testing.T) {
	// Guards the half-fix: moving the request to the JSON endpoint while
	// leaving tags as a comma-separated string is a 400 from ntfy, which
	// delivers nothing at all - worse than delivering JSON, because nothing
	// shows up on the phone to tell anybody.
	fake := &fakeNtfy{}
	ts := fake.server(t)
	defer ts.Close()

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	n := NewAllowLocal(ts.URL, "", log)
	if err := n.Notify(context.Background(), "mytopic", "T", "M"); err != nil {
		t.Fatalf("the payload this sends is rejected by ntfy: %v", err)
	}
}

func TestPublishURL(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, tc := range []struct{ base, want string }{
		{"https://ntfy.sh", "https://ntfy.sh/"},
		// A doubled slash is a different path on a server behind a prefix, and
		// a missing one is not the publishing endpoint at all.
		{"https://ntfy.sh/", "https://ntfy.sh/"},
		{"https://example.com/ntfy///", "https://example.com/ntfy/"},
	} {
		if got := NewAllowLocal(tc.base, "", log).publishURL(); got != tc.want {
			t.Errorf("publishURL(%q) = %q, want %q", tc.base, got, tc.want)
		}
	}
}

func TestNotifyHTTPError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer ts.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	n := NewAllowLocal(ts.URL, "", log)
	if err := n.Notify(context.Background(), "t", "x", "y"); err == nil {
		t.Error("HTTP 500 should return an error")
	}
}

func TestNotifyEmptyTopic(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	n := NewAllowLocal("http://127.0.0.1:9", "", log)
	if err := n.Notify(context.Background(), "", "x", "y"); err == nil {
		t.Error("empty topic should fail without touching the network")
	}
}
