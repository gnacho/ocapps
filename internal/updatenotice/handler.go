// Package updatenotice serves the result of the last automatic update, written
// by deploy/ocapps-update.sh, so the web extensions can show it to an
// administrator when it could not be sent by email.
package updatenotice

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"time"

	commonauth "github.com/gnacho/ocapps/internal/common/auth"
)

// FileName is the notice inside the data directory.
const FileName = "update-notice.json"

// successTTL hides a good result after a while. A failure stays until the next
// update, because somebody has to look at it.
const successTTL = 14 * 24 * time.Hour

// Notice is the result of an update.
type Notice struct {
	ID     string    `json:"id"`
	Result string    `json:"result"` // updated | rolled_back | failed
	From   string    `json:"from"`
	To     string    `json:"to"`
	At     time.Time `json:"at"`
}

// AdminChecker tells whether the credentials of a request belong to an
// OpenCloud administrator.
type AdminChecker interface {
	IsAdmin(ctx context.Context, r *http.Request) bool
}

// Handler answers 200 with the notice, or 204 when there is nothing to show to
// this user. It has to be behind the auth middleware.
func Handler(dataDir string, admins AdminChecker) http.Handler {
	path := filepath.Join(dataDir, FileName)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		n, ok := load(path, time.Now())
		// The file goes first: without a notice OpenCloud is not asked.
		if !ok || !admins.IsAdmin(r.Context(), r) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(n)
	})
}

// Register mounts the notice under every given prefix. The extensions reach
// the service through different proxy routes, so each one uses its own.
func Register(mux *http.ServeMux, v *commonauth.GraphValidator, dataDir string, prefixes ...string) {
	h := commonauth.Middleware(v, Handler(dataDir, v))
	for _, p := range prefixes {
		mux.Handle("GET "+p+"/update-notice", h)
	}
}

func load(path string, now time.Time) (Notice, bool) {
	var n Notice
	raw, err := os.ReadFile(path) // #nosec G304 -- fixed name in the data directory
	if err != nil || json.Unmarshal(raw, &n) != nil || n.ID == "" {
		return Notice{}, false
	}
	if n.Result == "updated" && now.Sub(n.At) > successTTL {
		return Notice{}, false
	}
	return n, true
}
