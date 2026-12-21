package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/gnacho/ocapps/internal/common/httpx"
	"github.com/gnacho/ocapps/internal/photos/store"
)

// RootChecker reports whether a folder exists in at least one of the spaces
// the owner can see. It is injected by the module (SetRootChecker) instead of
// being reached through SessionProvider, for the same reason the EXIF worker
// and the hub are: the API has no business knowing the session registry.
//
// Without a checker the API accepts any well-formed root. That is the right
// default for tests, and it is explicitly NOT good enough for production: a
// root no space contains makes every scan log "space skipped: root folder not
// reachable" and leaves the gallery silently empty, which took reading the
// journal of the server to diagnose on drive.domatix.cloud.
type RootChecker func(ctx context.Context, owner, root string) (bool, error)

// SetRootChecker enables the existence check of PUT /api/settings.
func (s *Server) SetRootChecker(c RootChecker) { s.rootCheck = c }

// settingsResponse is deliberately more than the stored value. A user who is
// only shown the effective root cannot tell whether they chose it or inherited
// it, and one who is only shown their own cannot tell what happens if they
// clear it.
type settingsResponse struct {
	// ScanRoot as the owner stored it, "" when they never configured one.
	ScanRoot string `json:"scanRoot"`
	// DefaultScanRoot is what the deployment uses for anyone who has not
	// chosen, so the UI can label the empty field honestly.
	DefaultScanRoot string `json:"defaultScanRoot"`
	// EffectiveScanRoot is the one the next scan will actually walk.
	EffectiveScanRoot string `json:"effectiveScanRoot"`
	// LastScanAt is null until a scan completes. It is here, next to the
	// setting, because "I changed the folder and nothing happened" is answered
	// by comparing the two.
	LastScanAt *int64 `json:"lastScanAt"`
}

func (s *Server) settingsFor(ctx context.Context, owner string) (settingsResponse, error) {
	st, err := s.st.OwnerSettings(ctx, owner)
	if err != nil {
		return settingsResponse{}, err
	}
	eff := st.ScanRoot
	if eff == "" {
		eff = s.cfg.DefaultScanRoot
	}
	return settingsResponse{
		ScanRoot:          st.ScanRoot,
		DefaultScanRoot:   s.cfg.DefaultScanRoot,
		EffectiveScanRoot: eff,
		LastScanAt:        st.LastScanAt,
	}, nil
}

// GET /api/settings
func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	out, err := s.settingsFor(r.Context(), OwnerFrom(r.Context()))
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	writeJSON(w, out)
}

// PUT /api/settings with {"scanRoot": "..."}. An absent field is not the same
// as an empty one: the first leaves the setting alone, the second clears it
// back to the deployment default. Without that distinction a client that sends
// a partial object would silently reset what it did not mention.
func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	owner := OwnerFrom(r.Context())
	var body struct {
		ScanRoot *string `json:"scanRoot"`
	}
	// 4 KB rather than the module's 1 MB: the whole body is one folder path,
	// and a path that does not fit in 4 KB is not a path. It answers 413
	// through the same helper as the rest since #152 - it used to answer 400
	// with "http: request body too large" pasted into the message, which is
	// the module giving two different answers to one condition.
	err := httpx.DecodeJSON(r, 4<<10, &body)
	if tooLargeBody(w, err) {
		return
	}
	if err != nil {
		http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if body.ScanRoot == nil {
		out, err := s.settingsFor(r.Context(), owner)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeJSON(w, out)
		return
	}

	clean, err := store.NormaliseScanRoot(*body.ScanRoot)
	if err != nil {
		// The message quotes the offending value on purpose: a bare "invalid
		// folder" sends the user back to guessing.
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// The check runs before storing, and only for a real folder: "" is "use
	// the default" and "/" is the space itself, neither of which can be
	// missing.
	if s.rootCheck != nil && clean != "" && clean != store.WholeSpaceScanRoot {
		ok, err := s.rootCheck(r.Context(), owner, clean)
		if err != nil {
			// A failure to ask is not a failure to exist. Storing the value
			// anyway would be worse than refusing: it would be a setting the
			// user believes is verified. 503 says "ask again".
			s.log.Warn("scan root not verifiable", "owner", owner, "root", clean, "err", err)
			http.Error(w, "the folder could not be verified right now, try again", http.StatusServiceUnavailable)
			return
		}
		if !ok {
			http.Error(w, "the folder "+strings.TrimSpace(clean)+" does not exist in any of your spaces", http.StatusBadRequest)
			return
		}
	}

	previous, err := s.st.OwnerSettings(r.Context(), owner)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if _, err := s.st.SetScanRoot(r.Context(), owner, clean); err != nil {
		if errors.Is(err, store.ErrInvalidScanRoot) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		http.Error(w, err.Error(), 500)
		return
	}

	// A root that actually changed triggers a scan: the user just told the
	// server where their photos are, and waiting up to ScanEvery to act on it
	// looks exactly like the setting not working. An unchanged value does not,
	// so that saving the same form twice is not a way to queue scans.
	if previous.ScanRoot != clean && s.provider != nil {
		s.provider.RequestScan(owner)
	}

	out, err := s.settingsFor(r.Context(), owner)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	writeJSON(w, out)
}
