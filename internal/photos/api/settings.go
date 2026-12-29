package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/gnacho/ocapps/internal/common/httpx"
	"github.com/gnacho/ocapps/internal/common/webdav"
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
	// ScanRoots is the multi-folder list (#187), empty when the owner has not
	// chosen one (the legacy ScanRoot or the deployment default applies).
	ScanRoots []string `json:"scanRoots"`
	// DefaultScanRoot is what the deployment uses for anyone who has not
	// chosen, so the UI can label the empty field honestly.
	DefaultScanRoot string `json:"defaultScanRoot"`
	// EffectiveScanRoot is the first folder the next scan will actually walk
	// (kept for clients of the single-root version).
	EffectiveScanRoot string `json:"effectiveScanRoot"`
	// EffectiveScanRoots is every folder the next scan will walk.
	EffectiveScanRoots []string `json:"effectiveScanRoots"`
	// IgnoredFolders are the folders under the roots the scan will not walk.
	IgnoredFolders []string `json:"ignoredFolders"`
	// LastScanAt is null until a scan completes. It is here, next to the
	// setting, because "I changed the folder and nothing happened" is answered
	// by comparing the two.
	LastScanAt *int64 `json:"lastScanAt"`
}

// effectiveRoots mirrors store.ScanRootsFor so the response and the scan agree
// about what will be walked.
func effectiveRoots(st store.OwnerSettings, defaultRoot string) []string {
	switch {
	case len(st.ScanRoots) > 0:
		return st.ScanRoots
	case st.ScanRoot != "":
		return []string{st.ScanRoot}
	default:
		return []string{defaultRoot}
	}
}

func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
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
	effRoots := effectiveRoots(st, s.cfg.DefaultScanRoot)
	if len(st.ScanRoots) > 0 {
		eff = st.ScanRoots[0]
	}
	return settingsResponse{
		ScanRoot:           st.ScanRoot,
		ScanRoots:          nonNil(st.ScanRoots),
		DefaultScanRoot:    s.cfg.DefaultScanRoot,
		EffectiveScanRoot:  eff,
		EffectiveScanRoots: nonNil(effRoots),
		IgnoredFolders:     nonNil(st.IgnoredFolders),
		LastScanAt:         st.LastScanAt,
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

// checkRootExists verifies a normalised folder against the spaces, writing
// the error response itself when it cannot be accepted. "" and "/" need no
// check: they are the deployment default and the whole space.
func (s *Server) checkRootExists(w http.ResponseWriter, r *http.Request, owner, root string) bool {
	if s.rootCheck == nil || root == "" || root == store.WholeSpaceScanRoot {
		return true
	}
	ok, err := s.rootCheck(r.Context(), owner, root)
	if err != nil {
		// A failure to ask is not a failure to exist. Storing the value
		// anyway would be worse than refusing: it would be a setting the
		// user believes is verified. 503 says "ask again".
		s.log.Warn("scan root not verifiable", "owner", owner, "root", root, "err", err)
		http.Error(w, "the folder could not be verified right now, try again", http.StatusServiceUnavailable)
		return false
	}
	if !ok {
		http.Error(w, "the folder "+strings.TrimSpace(root)+" does not exist in any of your spaces", http.StatusBadRequest)
		return false
	}
	return true
}

// PUT /api/settings with {"scanRoot": "..."}, {"scanRoots": ["...", "..."]}
// and/or {"ignoredFolders": ["..."]}. An absent field is not the same as an
// empty one: the first leaves the setting alone, the second clears it.
// "scanRoot" and "scanRoots" are two ways to name the same setting and are
// refused together instead of silently picking one.
func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	owner := OwnerFrom(r.Context())
	var body struct {
		ScanRoot       *string   `json:"scanRoot"`
		ScanRoots      *[]string `json:"scanRoots"`
		IgnoredFolders *[]string `json:"ignoredFolders"`
	}
	// 16 KB: a list of folders, still far from a payload worth streaming.
	err := httpx.DecodeJSON(r, 16<<10, &body)
	if tooLargeBody(w, err) {
		return
	}
	if err != nil {
		http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if body.ScanRoot == nil && body.ScanRoots == nil && body.IgnoredFolders == nil {
		out, err := s.settingsFor(r.Context(), owner)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeJSON(w, out)
		return
	}
	if body.ScanRoot != nil && body.ScanRoots != nil {
		http.Error(w, "send scanRoot or scanRoots, not both", http.StatusBadRequest)
		return
	}

	previous, err := s.st.OwnerSettings(r.Context(), owner)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	// Everything is normalised and validated BEFORE writing anything: a PUT
	// with a valid root list and an ignore folder outside it must answer 400
	// and leave the stored settings as they were, not half applied.
	nextLegacyRoot := previous.ScanRoot
	nextRoots := previous.ScanRoots
	if body.ScanRoot != nil {
		clean, err := store.NormaliseScanRoot(*body.ScanRoot)
		if err != nil {
			// The message quotes the offending value on purpose: a bare
			// "invalid folder" sends the user back to guessing.
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if !s.checkRootExists(w, r, owner, clean) {
			return
		}
		nextLegacyRoot = clean
		nextRoots = nil // SetScanRoot clears the list
	}
	if body.ScanRoots != nil {
		cleanList, err := store.NormaliseScanRoots(*body.ScanRoots)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, root := range cleanList {
			if !s.checkRootExists(w, r, owner, root) {
				return
			}
		}
		nextRoots = cleanList
		nextLegacyRoot = "" // SetScanRoots clears the legacy root
	}

	nextIgnored := previous.IgnoredFolders
	if body.IgnoredFolders != nil {
		cleanIgnored, err := store.NormaliseIgnoredFolders(*body.IgnoredFolders)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		roots := effectiveRoots(store.OwnerSettings{ScanRoot: nextLegacyRoot, ScanRoots: nextRoots}, s.cfg.DefaultScanRoot)
		for _, folder := range cleanIgnored {
			if !store.FolderUnderAnyRoot(folder, roots) {
				http.Error(w, "the folder "+folder+" is not inside the scanned folders", http.StatusBadRequest)
				return
			}
		}
		nextIgnored = cleanIgnored
	}

	changed := false
	if body.ScanRoot != nil {
		if _, err := s.st.SetScanRoot(r.Context(), owner, nextLegacyRoot); err != nil {
			if errors.Is(err, store.ErrInvalidScanRoot) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			http.Error(w, err.Error(), 500)
			return
		}
		if previous.ScanRoot != nextLegacyRoot || len(previous.ScanRoots) > 0 {
			changed = true
		}
	}
	if body.ScanRoots != nil {
		if _, err := s.st.SetScanRoots(r.Context(), owner, nextRoots); err != nil {
			if errors.Is(err, store.ErrInvalidScanRoot) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			http.Error(w, err.Error(), 500)
			return
		}
		if !slices.Equal(previous.ScanRoots, nextRoots) || previous.ScanRoot != "" {
			changed = true
		}
	}
	if body.IgnoredFolders != nil {
		if _, err := s.st.SetIgnoredFolders(r.Context(), owner, nextIgnored); err != nil {
			if errors.Is(err, store.ErrInvalidScanRoot) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			http.Error(w, err.Error(), 500)
			return
		}
		if !slices.Equal(previous.IgnoredFolders, nextIgnored) {
			changed = true
		}
	}

	// A setting that actually changed triggers a scan: the user just told the
	// server where their photos are (or what to leave out), and waiting up to
	// ScanEvery to act on it looks exactly like the setting not working. An
	// unchanged value does not, so that saving the same form twice is not a
	// way to queue scans.
	if changed && s.provider != nil {
		s.provider.RequestScan(owner)
	}

	out, err := s.settingsFor(r.Context(), owner)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	writeJSON(w, out)
}

// GET /api/settings/folders?path=Fotos[&space=<id>] lists the real subfolders
// of a folder inside a space (the personal one unless a space is named), for
// the folder pickers of the web and Android settings (#187). The index cannot
// answer this: a folder the user has not scanned yet has no rows there, and
// picking a folder that is not indexed yet is exactly the case the settings
// screen exists for.
func (s *Server) settingsFolders(w http.ResponseWriter, r *http.Request) {
	owner := OwnerFrom(r.Context())
	rel, err := store.NormaliseScanRoot(r.URL.Query().Get("path"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if rel == store.WholeSpaceScanRoot {
		rel = ""
	}
	if s.provider == nil {
		http.Error(w, "folders are not available", http.StatusServiceUnavailable)
		return
	}
	space, folders, err := s.provider.ListSubfolders(r.Context(), owner, r.URL.Query().Get("space"), rel)
	if err != nil {
		if errors.Is(err, webdav.ErrUnauthorized) {
			http.Error(w, "the folder could not be listed right now, try again", http.StatusServiceUnavailable)
			return
		}
		s.log.Warn("settings: subfolders not listable", "owner", owner, "path", rel, "err", err)
		http.Error(w, "the folder could not be listed right now, try again", http.StatusServiceUnavailable)
		return
	}
	if folders == nil {
		folders = []string{}
	}
	writeJSON(w, map[string]any{"path": rel, "space": space, "folders": folders})
}
