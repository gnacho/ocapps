// Package webdavtest provides a shared in-memory WebDAV + Graph test double
// for exercising the real webdav.Client without a live OpenCloud instance. It
// is imported only from test code across the store, attachments, registry and
// api test packages, and adds no production dependency.
//
// The fake serves two endpoints:
//
//   - GET /graph/v1.0/me/drives answers in the shape webdav.Client.ListDrives
//     parses, deriving the personal-space WebDAV URL from the request's
//     Authorization header so distinct credentials get distinct, isolated
//     spaces.
//   - /dav/{spaceID}/... implements PROPFIND/PUT/GET/DELETE/MKCOL/MOVE over an
//     in-memory tree keyed by paths relative to the space root.
package webdavtest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Server is an in-memory WebDAV + Graph test double.
type Server struct {
	*httptest.Server

	mu      sync.Mutex
	trees   map[string]*memTree
	etagSeq uint64
}

type memEntry struct {
	isDir    bool
	content  []byte
	etag     string
	modified time.Time
}

type memTree struct {
	entries map[string]*memEntry
}

// New starts a fake server. Close it with s.Close() (from httptest.Server).
func New() *Server {
	s := &Server{trees: make(map[string]*memTree)}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	return s
}

// SpaceID is the deterministic space id derived from a credential's raw
// Authorization header value.
func SpaceID(auth string) string {
	sum := sha256.Sum256([]byte(auth))
	return hex.EncodeToString(sum[:8])
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/graph/v1.0/me/drives":
		s.handleDrives(w, r)
	case strings.HasPrefix(r.URL.Path, "/dav/"):
		s.handleDav(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) handleDrives(w http.ResponseWriter, r *http.Request) {
	spaceID := SpaceID(r.Header.Get("Authorization"))
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"value": []map[string]any{{
			"id":        "personal",
			"name":      "Personal",
			"driveType": "personal",
			"root":      map[string]any{"webDavUrl": s.URL + "/dav/" + spaceID},
		}},
	})
}

// treeKey splits a /dav/{spaceID}/... path into the space id and the
// space-root-relative path ("" for the space root).
func treeKey(path string) (spaceID, rel string, ok bool) {
	p := strings.TrimPrefix(path, "/")
	parts := strings.SplitN(p, "/", 3)
	if len(parts) < 2 || parts[0] != "dav" {
		return "", "", false
	}
	spaceID = parts[1]
	if len(parts) >= 3 {
		rel = strings.Trim(parts[2], "/")
	}
	return spaceID, rel, true
}

func (s *Server) tree(spaceID string) *memTree {
	t := s.trees[spaceID]
	if t == nil {
		t = &memTree{entries: make(map[string]*memEntry)}
		s.trees[spaceID] = t
	}
	return t
}

func (s *Server) nextEtag() string {
	s.etagSeq++
	return fmt.Sprintf("%x", s.etagSeq)
}

func (s *Server) handleDav(w http.ResponseWriter, r *http.Request) {
	spaceID, key, ok := treeKey(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.tree(spaceID)

	switch r.Method {
	case "PROPFIND":
		s.propfind(w, r, spaceID, t, key)
	case http.MethodGet:
		s.get(w, r, t, key)
	case http.MethodPut:
		s.put(w, r, t, key)
	case http.MethodDelete:
		s.del(w, r, t, key)
	case "MKCOL":
		s.mkcol(w, r, t, key)
	case "MOVE":
		s.move(w, r, t, key)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) propfind(w http.ResponseWriter, r *http.Request, spaceID string, t *memTree, key string) {
	depth := r.Header.Get("Depth")

	var paths []string
	switch depth {
	case "0":
		if _, ok := t.entries[key]; !ok {
			http.NotFound(w, r)
			return
		}
		paths = []string{key}
	default: // "1" (and anything else, for robustness)
		// A real WebDAV server (RFC 4918) returns the queried collection's own
		// entry FIRST at Depth:1, alongside its children: callers must filter
		// it out themselves. Keeping that self-entry here (instead of
		// skipping it server-side, as earlier) is what let a client-side
		// self-filtering regression slip past every test using this double
		// (found live in production, notes Phase 2 validation, Dec-2026).
		if key != "" {
			if _, ok := t.entries[key]; !ok {
				http.NotFound(w, r)
				return
			}
			paths = []string{key}
		}
		prefix := key
		if prefix != "" {
			prefix += "/"
		}
		for p := range t.entries {
			if p == key {
				continue
			}
			if strings.HasPrefix(p, prefix) {
				rest := strings.TrimPrefix(p, prefix)
				if !strings.Contains(rest, "/") {
					paths = append(paths, p)
				}
			}
		}
	}

	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>`)
	b.WriteString(`<d:multistatus xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns">`)
	for _, p := range paths {
		e := t.entries[p]
		href := hrefFor(spaceID, p)
		if e.isDir {
			// A real WebDAV server always reports a collection's own href
			// WITH a trailing slash (RFC 4918), unlike the plain file path a
			// caller builds to request it. Replicating that mismatch here is
			// what exposes a client-side self-entry filtering regression.
			href += "/"
		}
		b.WriteString(`<d:response><d:href>` + xmlEscape(href) + `</d:href><d:propstat><d:prop>`)
		b.WriteString(`<d:getetag>"` + e.etag + `"</d:getetag>`)
		b.WriteString(`<d:getlastmodified>` + e.modified.UTC().Format(http.TimeFormat) + `</d:getlastmodified>`)
		b.WriteString(`<d:getcontentlength>` + fmt.Sprintf("%d", len(e.content)) + `</d:getcontentlength>`)
		b.WriteString(`<d:getcontenttype>application/octet-stream</d:getcontenttype>`)
		if e.isDir {
			b.WriteString(`<d:resourcetype><d:collection/></d:resourcetype>`)
		} else {
			b.WriteString(`<d:resourcetype/>`)
		}
		b.WriteString(`</d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`)
	}
	b.WriteString(`</d:multistatus>`)

	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusMultiStatus)
	_, _ = w.Write([]byte(b.String()))
}

func (s *Server) get(w http.ResponseWriter, r *http.Request, t *memTree, key string) {
	e, ok := t.entries[key]
	if !ok || e.isDir {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(e.content)
}

func (s *Server) put(w http.ResponseWriter, r *http.Request, t *memTree, key string) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "read body", http.StatusBadRequest)
		return
	}
	if i := strings.LastIndexByte(key, '/'); i >= 0 {
		if dir, ok := t.entries[key[:i]]; !ok || !dir.isDir {
			w.WriteHeader(http.StatusConflict) // RFC 4918 9.7.1
			return
		}
	}
	old, existed := t.entries[key]
	if match := r.Header.Get("If-Match"); (match != "" && (!existed || match != `"`+old.etag+`"`)) ||
		(r.Header.Get("If-None-Match") == "*" && existed) {
		w.WriteHeader(http.StatusPreconditionFailed)
		return
	}
	t.entries[key] = &memEntry{
		isDir:    false,
		content:  body,
		etag:     s.nextEtag(),
		modified: time.Now(),
	}
	if existed {
		w.WriteHeader(http.StatusNoContent)
	} else {
		w.WriteHeader(http.StatusCreated)
	}
}

func (s *Server) del(w http.ResponseWriter, r *http.Request, t *memTree, key string) {
	if _, ok := t.entries[key]; !ok {
		http.NotFound(w, r)
		return
	}
	prefix := key + "/"
	for p := range t.entries {
		if p == key || strings.HasPrefix(p, prefix) {
			delete(t.entries, p)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) mkcol(w http.ResponseWriter, r *http.Request, t *memTree, key string) {
	if key == "" {
		// The space root already exists implicitly.
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if e, ok := t.entries[key]; ok && e.isDir {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	t.entries[key] = &memEntry{
		isDir:    true,
		etag:     s.nextEtag(),
		modified: time.Now(),
	}
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) move(w http.ResponseWriter, r *http.Request, t *memTree, key string) {
	dest := r.Header.Get("Destination")
	u, err := url.Parse(dest)
	if err != nil {
		http.Error(w, "bad destination", http.StatusBadRequest)
		return
	}
	_, destRel, ok := treeKey(u.Path)
	if !ok {
		http.Error(w, "bad destination", http.StatusBadRequest)
		return
	}
	if _, ok := t.entries[key]; !ok {
		http.NotFound(w, r)
		return
	}

	if _, ok := t.entries[destRel]; ok && r.Header.Get("Overwrite") == "F" {
		w.WriteHeader(http.StatusPreconditionFailed)
		return
	}

	// Collect the source subtree.
	type pair struct{ src, dst string }
	var moves []pair
	prefix := key + "/"
	for p := range t.entries {
		if p == key {
			moves = append(moves, pair{p, destRel})
		} else if strings.HasPrefix(p, prefix) {
			moves = append(moves, pair{p, destRel + "/" + strings.TrimPrefix(p, prefix)})
		}
	}

	// Remove any existing destination subtree.
	dstPrefix := destRel + "/"
	for p := range t.entries {
		if p == destRel || strings.HasPrefix(p, dstPrefix) {
			delete(t.entries, p)
		}
	}

	for _, m := range moves {
		e := t.entries[m.src]
		delete(t.entries, m.src)
		t.entries[m.dst] = e
	}
	w.WriteHeader(http.StatusNoContent)
}

// hrefFor builds the percent-encoded absolute href of a space-root-relative
// path, mirroring what a real WebDAV server returns.
func hrefFor(spaceID, key string) string {
	base := "/dav/" + spaceID
	if key == "" {
		return base
	}
	var b strings.Builder
	b.WriteString(base)
	for _, seg := range strings.Split(key, "/") {
		b.WriteString("/")
		b.WriteString(url.PathEscape(seg))
	}
	return b.String()
}

func xmlEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// entry resolves an entry for the credential, creating the tree if needed.
// Callers must hold s.mu.
func (s *Server) entry(spaceID, path string) (*memEntry, bool) {
	e, ok := s.tree(spaceID).entries[path]
	return e, ok
}

// Exists reports whether path (space-root-relative) exists for the credential.
func (s *Server) Exists(auth, path string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.entry(SpaceID(auth), path)
	return ok
}

// IsDir reports whether path exists and is a collection for the credential.
func (s *Server) IsDir(auth, path string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entry(SpaceID(auth), path)
	return ok && e.isDir
}

// Content returns the stored file content for path (false if missing or a dir).
func (s *Server) Content(auth, path string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entry(SpaceID(auth), path)
	if !ok || e.isDir {
		return nil, false
	}
	return e.content, true
}

// SetModified overrides the modified time for path, so tests can exercise
// pruneBefore semantics deterministically.
func (s *Server) SetModified(auth, path string, t time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entry(SpaceID(auth), path); ok {
		e.modified = t
	}
}
