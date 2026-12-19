// Package notify: push notifications through ntfy (https://ntfy.sh or a
// self-hosted server).
//
// It lives in common rather than in a module because nothing in it is specific
// to one: news publishes new articles here and prm delivers reminders. Who owns
// a topic, and whether it is global or per user, is the caller's decision - news
// falls back to an env-wide topic because an article is public, prm requires a
// per-user one because a reminder is somebody's private contact list.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gnacho/ocapps/internal/common/netguard"
)

type Notifier struct {
	baseURL string
	topic   string // global topic (empty = per-user only)
	client  *http.Client
	log     *slog.Logger
}

// New creates a Notifier. topic may be empty (notifications only with a
// per-user topic).
func New(baseURL, topic string, log *slog.Logger) *Notifier {
	if baseURL == "" {
		baseURL = "https://ntfy.sh"
	}
	return &Notifier{
		baseURL: baseURL,
		topic:   topic,
		client:  netguard.Client(10 * time.Second),
		log:     log,
	}
}

// NewAllowLocal is like New but allows loopback. TESTS only (httptest).
func NewAllowLocal(baseURL, topic string, log *slog.Logger) *Notifier {
	if baseURL == "" {
		baseURL = "https://ntfy.sh"
	}
	return &Notifier{
		baseURL: baseURL,
		topic:   topic,
		client:  netguard.ClientAllowLocal(10 * time.Second),
		log:     log,
	}
}

// Topic returns the configured global topic ("" if none).
func (n *Notifier) Topic() string { return n.topic }

// publishURL is the JSON publishing endpoint: the base with a single trailing
// slash. The slash is not cosmetic for a self-hosted server living under a path
// prefix, and a doubled one would be a different path.
func (n *Notifier) publishURL() string {
	return strings.TrimRight(n.baseURL, "/") + "/"
}

// publication is ntfy's JSON publishing payload.
//
// Tags is a slice and not a comma-separated string: the comma-separated form
// belongs to the X-Tags *header*, and the JSON field wants an array. Sending a
// string there is not ignored, it is a hard 400 from ntfy
// ("invalid request: request body must be valid JSON"), so this type exists
// mostly to stop that mistake being made again in a map[string]string.
type publication struct {
	Topic   string   `json:"topic"`
	Title   string   `json:"title"`
	Message string   `json:"message"`
	Tags    []string `json:"tags"`
}

// Notify publishes a message on the given topic through ntfy's JSON publishing
// endpoint, which is the server root with the topic inside the body.
//
// Not POST /{topic}: that endpoint takes the *message text* as the body, so
// posting a JSON document to it delivers the document. ntfy answers 200 to
// both, which is how this went unnoticed from September to December with every
// news notification arriving on the phone as a blob of JSON, title and tags
// dropped.
func (n *Notifier) Notify(ctx context.Context, topic, title, message string) error {
	if topic == "" {
		return fmt.Errorf("empty topic")
	}
	body, err := json.Marshal(publication{
		Topic:   topic,
		Title:   title,
		Message: message,
		Tags:    []string{"inbox_tray"},
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.publishURL(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.client.Do(req)
	if err != nil {
		return fmt.Errorf("enviar a ntfy: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("ntfy: HTTP %d", resp.StatusCode)
	}
	return nil
}
