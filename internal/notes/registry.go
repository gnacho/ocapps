package notes

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/gnacho/ocapps/internal/common/auth"
	"github.com/gnacho/ocapps/internal/common/webdav"
)

// sessionTTL is the inactivity after which a Bearer session is purged (same
// constant and semantics as internal/photos). Basic sessions (durable app
// password) are NOT purged.
const sessionTTL = 24 * time.Hour

// session is the IN-MEMORY session of an owner: its DAV client with the
// credential of the request and the cached webDavUrl of its personal space. It
// is NEVER persisted to disk.
type session struct {
	dav       *webdav.Client
	webdavURL string // resolved personal space (lazy), "" if pending
	isBasic   bool   // Basic app-password credential (durable)
	lastSeen  time.Time
}

// registry is the ownerID -> session map of the notes module. It is a strict
// subset of internal/photos's registry: notes has no background scheduler, so
// there are no scan/drive-selection hooks.
type registry struct {
	baseURL string
	log     *slog.Logger

	mu       sync.Mutex
	sessions map[string]*session
}

func newRegistry(baseURL string, log *slog.Logger) *registry {
	if log == nil {
		log = slog.Default()
	}
	return &registry{
		baseURL:  baseURL,
		log:      log,
		sessions: map[string]*session{},
	}
}

// Touch registers owner activity with the credential of the request: it creates
// or updates the session (the DAV client is rebuilt with the FRESH credential,
// an expired Bearer is replaced by the new token).
func (r *registry) Touch(_ context.Context, u *auth.User, cred auth.Credential) {
	if u == nil || u.ID == "" {
		return
	}
	r.mu.Lock()
	sess, ok := r.sessions[u.ID]
	if !ok {
		sess = &session{}
		r.sessions[u.ID] = sess
	}
	if cred.Bearer != "" {
		sess.dav = webdav.NewBearer(r.baseURL, cred.Bearer)
		sess.isBasic = false
	} else {
		sess.dav = webdav.New(r.baseURL, cred.Username, cred.Password)
		sess.isBasic = true
	}
	sess.lastSeen = time.Now()
	r.mu.Unlock()
}

// get returns a COPY of the owner session (or nil), taken under the lock.
func (r *registry) get(owner string) *session {
	r.mu.Lock()
	defer r.mu.Unlock()
	if sess, ok := r.sessions[owner]; ok {
		cp := *sess
		return &cp
	}
	return nil
}

// DavFor returns the DAV client of the owner session: nil if there is no
// session.
func (r *registry) DavFor(_ context.Context, owner string) *webdav.Client {
	r.mu.Lock()
	defer r.mu.Unlock()
	if sess, ok := r.sessions[owner]; ok {
		return sess.dav
	}
	return nil
}

// PersonalSpace resolves (lazily, then cached) the webDavUrl of the owner's
// personal space via ListDrives with the credential of its session.
func (r *registry) PersonalSpace(ctx context.Context, owner string) (string, error) {
	sess := r.get(owner)
	if sess == nil || sess.dav == nil {
		return "", errors.New("no active session for this owner")
	}
	if sess.webdavURL != "" {
		return sess.webdavURL, nil
	}
	drives, err := sess.dav.ListDrives(ctx)
	if err != nil {
		return "", err
	}
	personal := ""
	for _, d := range drives {
		if d.DriveType == "personal" && d.WebDAVURL != "" {
			personal = d.WebDAVURL
			break
		}
	}
	if personal == "" {
		r.log.Warn("no personal space available", "owner", owner)
		return "", errors.New("no personal space available")
	}
	r.mu.Lock()
	if cur, ok := r.sessions[owner]; ok {
		cur.webdavURL = personal
	}
	r.mu.Unlock()
	return personal, nil
}

// purge removes the Bearer sessions without activity for more than sessionTTL
// (24h). Basic sessions are not purged. It returns how many were purged.
func (r *registry) purge(now time.Time) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for owner, sess := range r.sessions {
		if sess.isBasic {
			continue
		}
		if now.Sub(sess.lastSeen) > sessionTTL {
			delete(r.sessions, owner)
			n++
		}
	}
	return n
}
