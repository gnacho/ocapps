// Package api: Nextcloud Notes API server (v0.2/v1.4) plus OCS, ported to
// ocapps on top of the common packages (SPEC §4.1, §6). The external contract
// (routes, methods, codes, formats and its own headers such as
// X-Notes-API-Versions, X-Notes-Chunk-Cursor, ETag/If-Match and OCS) is kept
// intact. CORS and auth use the unified middlewares (SPEC §4.4, §6.3).
package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gnacho/ocapps/internal/common/auth"
	"github.com/gnacho/ocapps/internal/common/httpx"
	"github.com/gnacho/ocapps/internal/common/imgproxy"
	"github.com/gnacho/ocapps/internal/common/webdav"
	"github.com/gnacho/ocapps/internal/notes/attachments"
	"github.com/gnacho/ocapps/internal/notes/store"
)

const (
	Base               = "/index.php/apps/notes/api/v1/"
	Base14             = "/index.php/apps/notes/api/v1.4/"
	APIVersionsHeader  = "X-Notes-API-Versions"
	AllowedAPIVersions = "0.2, 1.4"
	Version            = "6.0.0"
)

// maxRequestBytes caps the multipart body: the 32 MiB file cap plus 1 MiB of
// multipart overhead. Anything larger is rejected with 413 before parsing.
// It covers the attachment upload ONLY - the JSON handlers are capped by
// maxJSONBytes, which until #152 they were not capped by at all.
const maxRequestBytes = attachments.MaxAttachmentBytes + 1<<20

// maxJSONBytes caps the JSON bodies of this module. A note's content is the
// big one, and 4 MB of it is already an unreasonable note; files belong in
// attachments, which have their own, larger cap above.
const maxJSONBytes = httpx.MaxBodyBytes

// decodeJSON reads a capped JSON body, answering 413 itself when there is too
// much of it and reporting that it has answered. A malformed body is left to
// the caller: every caller answers the oversized case the same way, and none
// of them answers the malformed case the same way as the next.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) (handled bool) {
	if err := httpx.DecodeJSON(r, maxJSONBytes, dst); err != nil {
		if errors.Is(err, httpx.ErrBodyTooLarge) {
			http.Error(w, `{"error":"body too large"}`, http.StatusRequestEntityTooLarge)
			return true
		}
		http.Error(w, `{"error":"invalid json"}`, http.StatusBadRequest)
		return true
	}
	return false
}

type noteKeyType struct{}

// currentUser returns the authenticated user's stable id (graph id) from the
// request context, set by middleware. It is the scoping key for notes, settings
// and attachments; it must not be the username, which may be empty.
func currentUser(r *http.Request) string {
	if u, ok := r.Context().Value(noteKeyType{}).(*auth.User); ok && u != nil {
		return u.ID
	}
	return ""
}

type prunedNote struct {
	ID int64 `json:"id"`
}

// parseExclude reads the `exclude` query parameter, a comma separated list of
// note attributes to leave out of the answer.
//
// Empty and whitespace-only values are dropped, so `?exclude=` and
// `?exclude=,` ask for nothing rather than for a field named "". Names that
// are not note attributes are kept in the set and simply match nothing: the
// API contract says which fields exist, and rejecting an unknown name would
// break a client written against a later version of it.
func parseExclude(raw string) map[string]struct{} {
	if raw == "" {
		return nil
	}
	exclude := make(map[string]struct{})
	for _, field := range strings.Split(raw, ",") {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		exclude[field] = struct{}{}
	}
	if len(exclude) == 0 {
		return nil
	}
	return exclude
}

// noteMap renders a note the way the API answers it, minus the excluded
// fields.
//
// The projection is built by removal from the full note instead of by adding
// the fields that were asked for. Any attribute the API gains is then carried
// by both the plain and the filtered answer, where the opposite order silently
// omits new fields from every request that sends `exclude`.
//
// `deletedAt` follows the `omitempty` of the struct, so a note that is not in
// the trash answers exactly as it did when it was encoded directly.
func noteMap(n store.Note, exclude map[string]struct{}) map[string]interface{} {
	m := map[string]interface{}{
		"id":       n.ID,
		"etag":     n.Etag,
		"readonly": n.Readonly,
		"modified": n.Modified,
		"title":    n.Title,
		"category": n.Category,
		"content":  n.Content,
		"favorite": n.Favorite,
	}
	if n.DeletedAt > 0 {
		m["deletedAt"] = n.DeletedAt
	}
	for field := range exclude {
		delete(m, field)
	}
	return m
}

// jsonBool decodes a JSON value that may be a boolean (true/false) or an
// integer (1/0), as Iotas sends favorite as 1|0 while the Notes API uses
// booleans. A null value leaves Set false, meaning "do not change".
type jsonBool struct {
	Set   bool
	Value bool
}

func (b *jsonBool) UnmarshalJSON(data []byte) error {
	switch strings.TrimSpace(string(data)) {
	case "null":
		b.Set = false
		return nil
	case "true", "1":
		b.Set, b.Value = true, true
		return nil
	case "false", "0":
		b.Set, b.Value = true, false
		return nil
	}
	return fmt.Errorf("invalid favorite value %s", string(data))
}

// SessionProvider connects the API with the in-memory session registry of the
// module (mirroring internal/photos/api). The api package defines its own
// minimal interface to avoid importing package notes.
type SessionProvider interface {
	// Touch registers the owner activity with the credential of the request.
	Touch(ctx context.Context, u *auth.User, cred auth.Credential)
	// DavFor returns the DAV client of the owner session (nil if there is none).
	DavFor(ctx context.Context, owner string) *webdav.Client
}

type Server struct {
	base        string
	coreURL     string
	store       *store.Store
	validator   *auth.GraphValidator
	images      *imgproxy.Proxy
	attachments *attachments.Store
	provider    SessionProvider
}

// NewServer builds the notes API server. coreURL is the root of the OpenCloud
// server (OCAPPS_OPENCLOUD_URL); it is used to merge the real core capabilities
// into the OCS response so modern clients can read the server version. When it
// is empty the capabilities handler falls back to the notes-only response.
// provider supplies the per-user WebDAV session for notes and attachments.
func NewServer(base, coreURL string, s *store.Store, v *auth.GraphValidator, images *imgproxy.Proxy, attachments *attachments.Store, provider SessionProvider) *Server {
	return &Server{
		base:        base,
		coreURL:     strings.TrimRight(coreURL, "/"),
		store:       s,
		validator:   v,
		images:      images,
		attachments: attachments,
		provider:    provider,
	}
}

func (s *Server) Router() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc(s.base+"notes", s.handleNotes)
	// The trash routes are registered before the generic notes/ handler so the
	// longest pattern wins and "trash" is never parsed as a note id.
	mux.HandleFunc(s.base+"notes/trash", s.handleTrash)
	mux.HandleFunc(s.base+"notes/trash/", s.handleTrashItem)
	mux.HandleFunc(s.base+"notes/", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, s.base), "/")
		if len(parts) >= 2 && parts[0] == "notes" && parts[1] != "" {
			if len(parts) >= 3 && parts[2] == "restore" {
				s.handleRestoreNote(w, r, parts[1])
				return
			}
			idStr := parts[1]
			s.handleNoteByID(w, r, idStr)
			return
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc(s.base+"settings", s.handleSettings)
	mux.HandleFunc(s.base+"img/sign", s.handleImgSign)
	mux.HandleFunc(Base14+"attachment/", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, Base14), "/")
		if len(parts) >= 2 && parts[0] == "attachment" && parts[1] != "" {
			s.handleAttachment(w, r, parts[1])
			return
		}
		http.NotFound(w, r)
	})

	// OCS endpoints for clients (capabilities, user info)
	ocsMux := http.NewServeMux()
	ocsMux.HandleFunc("/ocs/v2.php/cloud/capabilities", s.handleCapabilities)
	ocsMux.HandleFunc("/ocs/v2.php/cloud/user", s.handleUserInfo)

	// Unified API chain (SPEC §4.4, §6.3): own versions header -> unified
	// CORS (OPTIONS preflight -> 204 with no auth) -> common auth middleware ->
	// injection of the shadow user into the notes context key (scoped by graph
	// ID on the `user` column, as always).
	apiHandler := s.withAPIVersions(httpx.CORS(auth.Middleware(s.validator, s.shadowUser(mux))))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// img: PUBLIC signed route (the browser <img> carries no auth)
		if s.images != nil && r.URL.Path == s.base+"img" {
			s.images.Serve(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/ocs/v2.php/") {
			ocsMux.ServeHTTP(w, r)
			return
		}
		apiHandler.ServeHTTP(w, r)
	})
}

// withAPIVersions sets X-Notes-API-Versions on EVERY API response (including
// 401 and preflight), as the original ocnotes middleware did.
func (s *Server) withAPIVersions(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(APIVersionsHeader, AllowedAPIVersions)
		next.ServeHTTP(w, r)
	})
}

// shadowUser copies the *auth.User the common middleware leaves in the context
// into the notes own key (noteKeyType{}), preserving the shadow user semantics
// and the scoping by graph ID without touching the handlers.
func (s *Server) shadowUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u := auth.FromContext(r.Context()); u != nil {
			r = r.WithContext(context.WithValue(r.Context(), noteKeyType{}, u))
			if s.provider != nil {
				if cred, ok := credential(r); ok {
					s.provider.Touch(r.Context(), u, cred)
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// handleImgSign signs a batch of image URLs for the web client preview.
// The note content is NOT mutated: the signature only lives at render time.
func (s *Server) handleImgSign(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}
	if s.images == nil {
		http.Error(w, `{"error":"unavailable"}`, http.StatusServiceUnavailable)
		return
	}
	var input struct {
		URLs []string `json:"urls"`
	}
	if decodeJSON(w, r, &input) {
		return
	}
	if len(input.URLs) == 0 || len(input.URLs) > 32 {
		http.Error(w, `{"error":"invalid url count"}`, http.StatusBadRequest)
		return
	}
	signed := make(map[string]string, len(input.URLs))
	for _, u := range input.URLs {
		if len(u) > 2048 || (!strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://")) {
			continue
		}
		signed[u] = imgproxy.ProxiedURL(s.base, u, s.images.Sign(u))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"signed": signed})
}

// handleAttachment serves the Nextcloud Notes API v1.4 attachment endpoints.
// POST uploads the multipart `file` field; GET streams a stored attachment.
func (s *Server) handleAttachment(w http.ResponseWriter, r *http.Request, idStr string) {
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, `{"error":"invalid id"}`, http.StatusBadRequest)
		return
	}

	user := currentUser(r)
	note, err := s.store.GetNote(r.Context(), user, id)
	if err != nil {
		if err == sql.ErrNoRows {
			w.Header().Set(APIVersionsHeader, AllowedAPIVersions)
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
			return
		}
		http.Error(w, `{"error":"database error"}`, http.StatusInternalServerError)
		return
	}

	if s.attachments == nil {
		http.Error(w, `{"error":"unavailable"}`, http.StatusServiceUnavailable)
		return
	}

	dav, notesRoot, err := s.attachmentContext(r)
	if err != nil {
		http.Error(w, `{"error":"unavailable"}`, http.StatusServiceUnavailable)
		return
	}

	switch r.Method {
	case http.MethodPost:
		s.handleAttachmentUpload(w, r, id, dav, notesRoot, note.Category)
	case http.MethodGet:
		s.handleAttachmentDownload(w, r, id, dav, notesRoot, note.Category)
	default:
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
	}
}

// attachmentContext resolves the WebDAV client and the notes root of the
// request's user (for attachments). It fails when there is no session.
func (s *Server) attachmentContext(r *http.Request) (*webdav.Client, string, error) {
	user := currentUser(r)
	if s.provider == nil {
		return nil, "", errors.New("no session provider")
	}
	dav := s.provider.DavFor(r.Context(), user)
	if dav == nil {
		return nil, "", errors.New("no active session")
	}
	notesRoot, err := s.store.NotesRoot(r.Context(), user)
	if err != nil {
		return nil, "", err
	}
	return dav, notesRoot, nil
}

func (s *Server) handleAttachmentUpload(w http.ResponseWriter, r *http.Request, id int64, dav *webdav.Client, notesRoot, category string) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)

	err := r.ParseMultipartForm(1 << 20)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, `{"error":"attachment too large"}`, http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, `{"error":"invalid multipart form"}`, http.StatusBadRequest)
		return
	}
	defer func() { _ = r.MultipartForm.RemoveAll() }()

	file, header, err := r.FormFile("file")
	if err != nil {
		http.Error(w, `{"error":"missing file field"}`, http.StatusBadRequest)
		return
	}
	defer func() { _ = file.Close() }()

	apiPath, err := s.attachments.Save(r.Context(), dav, notesRoot, category, id, header.Filename, file)
	if err != nil {
		if err == attachments.ErrTooLarge {
			http.Error(w, `{"error":"attachment too large"}`, http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, `{"error":"save failed"}`, http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"filename": apiPath})
}

func (s *Server) handleAttachmentDownload(w http.ResponseWriter, r *http.Request, id int64, dav *webdav.Client, notesRoot, category string) {
	path := r.URL.Query().Get("path")
	if path == "" {
		http.Error(w, `{"error":"missing path"}`, http.StatusNotFound)
		return
	}

	rc, size, ct, err := s.attachments.Open(r.Context(), dav, notesRoot, category, id, path)
	if err != nil {
		http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		return
	}
	defer func() { _ = rc.Close() }()

	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("Content-Length", strconv.FormatInt(size, 10))
	// Attachments are arbitrary user uploads served from the OpenCloud origin:
	// an uploaded .html or .svg opened in the browser (directly or as a blob
	// by a client) must not run script there. Images stay inline for the
	// Markdown preview, everything else is a download.
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; img-src data:; style-src 'unsafe-inline'; sandbox")
	if !inlineSafe(ct) {
		h.Set("Content-Disposition", "attachment")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
}

// inlineSafe: raster images and plain media can be shown inline. SVG, HTML,
// XML and anything unknown are forced to download.
func inlineSafe(ct string) bool {
	ct = strings.ToLower(ct)
	switch {
	case strings.HasPrefix(ct, "image/svg"):
		return false
	case strings.HasPrefix(ct, "image/"), strings.HasPrefix(ct, "audio/"), strings.HasPrefix(ct, "video/"):
		return true
	}
	return false
}

// xmlEscape escapes text for an XML element (the OCS user document is built
// by hand, and the display name comes from the IdP).
func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// authenticate validates Basic/Bearer against the shared Graph validator. It
// is used by handleUserInfo (OCS): in XML mode auth is optional (200 "User"
// with no credentials), in JSON mode it is mandatory (401 on failure,
// SPEC §4.2).
func (s *Server) authenticate(r *http.Request) (*auth.User, error) {
	if s.validator == nil {
		return nil, fmt.Errorf("no validator")
	}
	cred, ok := credential(r)
	if !ok {
		return nil, fmt.Errorf("no auth header")
	}
	u, ok := s.validator.Validate(r.Context(), cred)
	if !ok {
		return nil, fmt.Errorf("invalid credentials")
	}
	return u, nil
}

// credential extracts Basic or Bearer from the Authorization header (same
// shape as common/auth, whose parser is not exported).
func credential(r *http.Request) (auth.Credential, bool) {
	h := r.Header.Get("Authorization")
	switch {
	case strings.HasPrefix(h, "Basic "):
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(h, "Basic "))
		if err != nil {
			return auth.Credential{}, false
		}
		user, pass, ok := strings.Cut(string(raw), ":")
		if !ok || user == "" {
			return auth.Credential{}, false
		}
		return auth.Credential{Username: user, Password: pass}, true
	case strings.HasPrefix(h, "Bearer "):
		tok := strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
		if tok == "" {
			return auth.Credential{}, false
		}
		return auth.Credential{Bearer: tok}, true
	}
	return auth.Credential{}, false
}

func (s *Server) handleNotes(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleGetNotes(w, r)
	case http.MethodPost:
		s.handleCreateNote(w, r)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleNoteByID(w http.ResponseWriter, r *http.Request, idStr string) {
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, `{"error":"invalid id"}`, http.StatusBadRequest)
		return
	}

	switch r.Method {
	case http.MethodGet:
		s.handleGetNote(w, r, id)
	case http.MethodPut:
		s.handleUpdateNote(w, r, id)
	case http.MethodDelete:
		s.handleDeleteNote(w, r, id)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleGetSettings(w, r)
	case http.MethodPut:
		s.handlePutSettings(w, r)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleGetNotes(w http.ResponseWriter, r *http.Request) {
	category := r.URL.Query().Get("category")
	exclude := parseExclude(r.URL.Query().Get("exclude"))
	pruneBeforeStr := r.URL.Query().Get("pruneBefore")
	chunkSizeStr := r.URL.Query().Get("chunkSize")

	var pruneBefore int64
	if pruneBeforeStr != "" {
		pruneBefore, _ = strconv.ParseInt(pruneBeforeStr, 10, 64)
	}

	var chunkSize int
	if chunkSizeStr != "" {
		chunkSize, _ = strconv.Atoi(chunkSizeStr)
	}

	user := currentUser(r)
	notes, err := s.store.ListNotes(r.Context(), user, category, 0, pruneBefore)
	if err != nil {
		http.Error(w, `{"error":"database error"}`, http.StatusInternalServerError)
		return
	}

	if len(notes) > 0 {
		w.Header().Set("ETag", fmt.Sprintf("%x", sha256.Sum256([]byte(notes[0].Etag))))
		var newest int64
		for _, n := range notes {
			if n.Modified > newest {
				newest = n.Modified
			}
		}
		w.Header().Set("Last-Modified", time.Unix(newest, 0).Format(http.TimeFormat))
	}

	if len(notes) == 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode([]interface{}{})
		return
	}

	if chunkSize > 0 {
		writeNotesChunk(w, notes, exclude, pruneBefore, chunkSize, r.URL.Query().Get("chunkCursor"))
		return
	}

	if pruneBefore > 0 {
		pruned := make([]interface{}, 0, len(notes))
		for _, n := range notes {
			if n.Modified >= pruneBefore {
				// A note that survived the pruning is a full note, so it
				// honours exclude like any other.
				pruned = append(pruned, noteMap(n, exclude))
			} else {
				// A pruned note is defined by the API as carrying its id and
				// nothing else, which is what lets a client tell an unchanged
				// note from a deleted one. Excluding fields from it would
				// leave an answer with no way to identify the note at all.
				pruned = append(pruned, &prunedNote{ID: n.ID})
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(pruned)
		return
	}

	result := make([]map[string]interface{}, 0, len(notes))
	for _, n := range notes {
		result = append(result, noteMap(n, exclude))
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

// writeNotesChunk answers a request with chunkSize: that many full notes, from
// the oldest change to the newest, and a cursor for the next request. The last
// chunk has no cursor and also carries the id of every other note, which is what
// a client needs to find out which ones were deleted.
func writeNotesChunk(w http.ResponseWriter, notes []store.Note, exclude map[string]struct{}, pruneBefore int64, size int, cursor string) {
	sort.Slice(notes, func(i, j int) bool {
		if notes[i].Modified != notes[j].Modified {
			return notes[i].Modified < notes[j].Modified
		}
		return notes[i].ID < notes[j].ID
	})
	var afterModified, afterID int64
	_, _ = fmt.Sscanf(cursor, "%d-%d", &afterModified, &afterID)

	full, others, pending := []any{}, []any{}, 0
	var last store.Note
	for _, n := range notes {
		sent := n.Modified < afterModified || (n.Modified == afterModified && n.ID <= afterID)
		switch {
		case sent || n.Modified < pruneBefore:
			others = append(others, &prunedNote{ID: n.ID})
		case len(full) < size:
			full = append(full, noteMap(n, exclude))
			last = n
		default:
			pending++
		}
	}
	if pending > 0 {
		w.Header().Set("X-Notes-Chunk-Cursor", fmt.Sprintf("%d-%d", last.Modified, last.ID))
		w.Header().Set("X-Notes-Chunk-Pending", strconv.Itoa(pending))
	} else {
		full = append(full, others...)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(full)
}

func (s *Server) handleCreateNote(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Title    string `json:"title"`
		Content  string `json:"content"`
		Category string `json:"category"`
	}
	if decodeJSON(w, r, &input) {
		return
	}

	if input.Title == "" {
		input.Title = "New note"
	}
	user := currentUser(r)
	note, err := s.store.CreateNote(r.Context(), user, input.Title, input.Content, input.Category)
	if err != nil {
		slog.Warn("notes: create failed", "title", input.Title, "err", err)
		http.Error(w, `{"error":"database error"}`, http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(note)
}

func (s *Server) handleGetNote(w http.ResponseWriter, r *http.Request, id int64) {
	user := currentUser(r)
	note, err := s.store.GetNote(r.Context(), user, id)
	if err == sql.ErrNoRows {
		http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, `{"error":"database error"}`, http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("ETag", note.Etag)
	// The API accepts exclude on a single note too, so a client that asks for
	// a note without its content gets that here as well as from the list.
	if exclude := parseExclude(r.URL.Query().Get("exclude")); exclude != nil {
		_ = json.NewEncoder(w).Encode(noteMap(*note, exclude))
		return
	}
	_ = json.NewEncoder(w).Encode(note)
}

func (s *Server) handleUpdateNote(w http.ResponseWriter, r *http.Request, id int64) {
	user := currentUser(r)
	var input struct {
		Title    *string  `json:"title"`
		Content  *string  `json:"content"`
		Category *string  `json:"category"`
		Favorite jsonBool `json:"favorite"`
	}
	if decodeJSON(w, r, &input) {
		return
	}

	var favorite *bool
	if input.Favorite.Set {
		favorite = &input.Favorite.Value
	}

	etag := strings.Trim(r.Header.Get("If-Match"), "\"")
	updated, err := s.store.UpdateNoteIfMatch(r.Context(), user, id, etag, input.Title, input.Content, input.Category, favorite)
	if errors.Is(err, store.ErrConflict) {
		// The answer carries the current note, so the client can keep both.
		var note *store.Note
		if note, err = s.store.GetNote(r.Context(), user, id); err == nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusPreconditionFailed)
			_ = json.NewEncoder(w).Encode(note)
			return
		}
	}
	if err == sql.ErrNoRows {
		http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		return
	}
	if err != nil {
		slog.Warn("notes: update failed", "note", id, "err", err)
		http.Error(w, `{"error":"database error"}`, http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(updated)
}

func (s *Server) handleDeleteNote(w http.ResponseWriter, r *http.Request, id int64) {
	user := currentUser(r)
	err := s.store.DeleteNote(r.Context(), user, id)
	if err == sql.ErrNoRows {
		http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, `{"error":"database error"}`, http.StatusInternalServerError)
		return
	}

	// Poda la papelera al meter algo en ella. Si el barrido viviera solo en
	// GET /notes/trash, a quien nunca abre la papelera no se le aplicaría la
	// retención y las notas borradas se quedarían con sus adjuntos para siempre.
	s.purgeExpiredTrash(r.Context(), user)

	// The note is in the trash, not gone: its attachments stay attached until
	// the note is purged for good.
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintln(w, `{}`)
}

// trashRetention is how long a trashed note is kept before it is purged.
const trashRetention = 30 * 24 * time.Hour

// handleTrash lists the trash and empties it.
func (s *Server) handleTrash(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	switch r.Method {
	case http.MethodGet:
		s.purgeExpiredTrash(r.Context(), user)
		notes, err := s.store.ListTrash(r.Context(), user)
		if err != nil {
			http.Error(w, `{"error":"database error"}`, http.StatusInternalServerError)
			return
		}
		result := make([]map[string]interface{}, 0, len(notes))
		for _, n := range notes {
			result = append(result, map[string]interface{}{
				"id":        n.ID,
				"etag":      n.Etag,
				"modified":  n.Modified,
				"title":     n.Title,
				"category":  n.Category,
				"content":   n.Content,
				"favorite":  n.Favorite,
				"readonly":  n.Readonly,
				"deletedAt": n.DeletedAt,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	case http.MethodDelete:
		if _, err := s.store.PurgeTrash(r.Context(), user); err != nil {
			http.Error(w, `{"error":"database error"}`, http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintln(w, `{}`)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleTrashItem purges a single trashed note.
func (s *Server) handleTrashItem(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	idStr := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, s.base+"notes/trash/"), "/")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, `{"error":"invalid id"}`, http.StatusBadRequest)
		return
	}
	err = s.store.PurgeNote(r.Context(), currentUser(r), id)
	if err == sql.ErrNoRows {
		http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, `{"error":"database error"}`, http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintln(w, `{}`)
}

// handleRestoreNote takes a note out of the trash.
func (s *Server) handleRestoreNote(w http.ResponseWriter, r *http.Request, idStr string) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, `{"error":"invalid id"}`, http.StatusBadRequest)
		return
	}
	err = s.store.RestoreNote(r.Context(), currentUser(r), id)
	if err == sql.ErrNoRows {
		http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, `{"error":"database error"}`, http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintln(w, `{}`)
}

// purgeExpiredTrash removes the user's notes that have been in the trash for
// longer than the retention window, with their attachments.
func (s *Server) purgeExpiredTrash(ctx context.Context, user string) {
	before := time.Now().Add(-trashRetention).Unix()
	if _, err := s.store.PurgeExpired(ctx, user, before); err != nil {
		slog.Default().Error("purge expired trash", "err", err)
	}
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	settings, err := s.store.GetSettings(r.Context(), user)
	if err != nil {
		http.Error(w, `{"error":"database error"}`, http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(settings)
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var input store.Settings
	if decodeJSON(w, r, &input) {
		return
	}

	user := currentUser(r)
	result, err := s.store.UpdateSettings(r.Context(), user, input)
	if err != nil {
		http.Error(w, `{"error":"database error"}`, http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

// capabilitiesResponse mirrors the OCS capabilities envelope returned when a
// client asks for JSON, matching the shape Iotas expects.
type capabilitiesResponse struct {
	Ocs capabilitiesOcs `json:"ocs"`
}

type capabilitiesOcs struct {
	Meta capabilitiesMeta `json:"meta"`
	Data capabilitiesData `json:"data"`
}

type capabilitiesMeta struct {
	Status     string `json:"status"`
	StatusCode int    `json:"statuscode"`
	Message    string `json:"message"`
}

type capabilitiesData struct {
	Capabilities capabilitiesCaps `json:"capabilities"`
}

type capabilitiesCaps struct {
	Notes capabilitiesNotes `json:"notes"`
}

type capabilitiesNotes struct {
	APIVersion []string `json:"api_version"`
	Version    string   `json:"version"`
}

// coreHTTPClient performs the upstream capabilities request. The short timeout
// keeps a stalled core from holding the caller's request.
var coreHTTPClient = &http.Client{Timeout: 10 * time.Second}

// handleCapabilities serves /ocs/v2.php/cloud/capabilities.
//
// Modern OpenCloud clients read the server version from this endpoint (the
// core.status block). Because ocapps owns the route, it must not answer with
// the notes capability ALONE: it forwards the request to the OpenCloud core
// (preserving the caller's credentials) and injects the notes block on top of
// the core capabilities. When the core is not configured, is unreachable or
// returns a non-200, it falls back to the previous notes-only response.
func (s *Server) handleCapabilities(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	wantsJSON := strings.Contains(r.Header.Get("Accept"), "application/json") ||
		r.URL.Query().Get("format") == "json"

	if s.mergeCoreCapabilities(w, r, wantsJSON) {
		return
	}

	if wantsJSON {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(capabilitiesResponse{
			Ocs: capabilitiesOcs{
				Meta: capabilitiesMeta{Status: "ok", StatusCode: 200, Message: "OK"},
				Data: capabilitiesData{Capabilities: capabilitiesCaps{Notes: capabilitiesNotes{
					APIVersion: []string{"0.2", "1.4"},
					Version:    Version,
				}}},
			},
		})
		return
	}

	xml := fmt.Sprintf(`<?xml version="1.0"?>
<ocs>
 <meta>
  <status>ok</status>
  <statuscode>200</statuscode>
  <message>OK</message>
 </meta>
 <data>
  <capabilities>
   <notes>
    <api_version>["0.2","1.4"]</api_version>
    <version>%s</version>
   </notes>
  </capabilities>
 </data>
</ocs>`, Version)

	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	_, _ = fmt.Fprint(w, xml)
}

// notesCapabilityJSON is the notes block injected into the core capabilities.
func notesCapabilityJSON() map[string]any {
	return map[string]any{
		"api_version": []string{"0.2", "1.4"},
		"version":     Version,
	}
}

// coreCapabilitiesEndpoints lists the upstream OCS endpoints asked for the
// capabilities, in the order they are tried. The v2 endpoint authenticates the
// caller so the core answers with the session capabilities. The v1 endpoint
// answers without credentials and still returns the whole core block: it covers
// the case of a client that asks for the capabilities before (or while) it
// refreshes its token, where v2 would answer 401 and the notes-only fallback
// would hide the product version (clients then report an unsupported server).
var coreCapabilitiesEndpoints = []string{
	"/ocs/v2.php/cloud/capabilities",
	"/ocs/v1.php/cloud/capabilities",
}

// coreCapabilitiesURL builds the upstream URL for one endpoint, forcing the
// response format to match what the caller asked for.
func (s *Server) coreCapabilitiesURL(r *http.Request, endpoint string, wantsJSON bool) string {
	q := r.URL.Query()
	if wantsJSON {
		q.Set("format", "json")
	}
	u := s.coreURL + endpoint
	if enc := q.Encode(); enc != "" {
		u += "?" + enc
	}
	return u
}

// fetchCoreCapabilities performs one upstream capabilities request, forwarding
// the caller credentials and OCS headers. It reports false on any transport
// error or non-200 answer.
func (s *Server) fetchCoreCapabilities(r *http.Request, endpoint string, wantsJSON bool) ([]byte, bool) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.coreCapabilitiesURL(r, endpoint, wantsJSON), nil)
	if err != nil {
		return nil, false
	}
	for k, vs := range r.Header {
		switch http.CanonicalHeaderKey(k) {
		case "Host", "Connection", "Content-Length", "Accept-Encoding", "Transfer-Encoding", "Te", "Trailer", "Upgrade":
			continue
		}
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}

	resp, err := coreHTTPClient.Do(req)
	if err != nil {
		return nil, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, false
	}
	return body, true
}

// mergeCoreCapabilities fetches the OpenCloud core capabilities and writes the
// merged response (core + notes). It returns false, without writing anything,
// when no upstream endpoint can be merged so the caller can answer with the
// fallback.
func (s *Server) mergeCoreCapabilities(w http.ResponseWriter, r *http.Request, wantsJSON bool) bool {
	if s.coreURL == "" {
		return false
	}

	for _, endpoint := range coreCapabilitiesEndpoints {
		body, ok := s.fetchCoreCapabilities(r, endpoint, wantsJSON)
		if !ok {
			continue
		}
		if wantsJSON {
			merged, ok := injectNotesJSON(body)
			if !ok {
				continue
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(merged)
			return true
		}
		merged, ok := injectNotesXML(body)
		if !ok {
			continue
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(merged))
		return true
	}
	return false
}

// injectNotesJSON adds the notes block to a JSON capabilities document.
func injectNotesJSON(body []byte) ([]byte, bool) {
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, false
	}
	ocs, ok := doc["ocs"].(map[string]any)
	if !ok {
		return nil, false
	}
	data, ok := ocs["data"].(map[string]any)
	if !ok {
		return nil, false
	}
	caps, ok := data["capabilities"].(map[string]any)
	if !ok {
		return nil, false
	}
	caps["notes"] = notesCapabilityJSON()
	merged, err := json.Marshal(doc)
	if err != nil {
		return nil, false
	}
	return merged, true
}

// injectNotesXML inserts the notes block before the closing </capabilities> tag
// of an XML capabilities document.
func injectNotesXML(body []byte) (string, bool) {
	idx := strings.LastIndex(string(body), "</capabilities>")
	if idx < 0 {
		return "", false
	}
	notes := fmt.Sprintf(`<notes><api_version>["0.2","1.4"]</api_version><version>%s</version></notes>`, Version)
	return string(body)[:idx] + notes + string(body)[idx:], true
}

// ocsUserJSON is the OCS v2 JSON payload of /ocs/v2.php/cloud/user that
// news-android expects for the drawer (SPEC §4.2: a stub in news served it
// before, since H5 THIS handler serves it, the only one registered on the
// route).
type ocsUserJSON struct {
	Ocs struct {
		Meta struct {
			Status     string `json:"status"`
			StatusCode int    `json:"statuscode"`
			Message    string `json:"message"`
		} `json:"meta"`
		Data struct {
			ID             string `json:"id"`
			DisplayName    string `json:"displayname"`
			DisplayNameAlt string `json:"display-name"`
		} `json:"data"`
	} `json:"ocs"`
}

func newOCSUserJSON(id, displayName string) *ocsUserJSON {
	var v ocsUserJSON
	v.Ocs.Meta.Status = "ok"
	v.Ocs.Meta.StatusCode = 200
	v.Ocs.Meta.Message = "OK"
	v.Ocs.Data.ID = id
	v.Ocs.Data.DisplayName = displayName
	v.Ocs.Data.DisplayNameAlt = displayName
	return &v
}

// handleUserInfo serves /ocs/v2.php/cloud/user (the only handler on the route
// after resolving the news-stub vs notes-real collision, SPEC §4.2). Two modes:
//
//   - XML (default, Notes clients such as Iotas): auth is OPTIONAL, with no
//     auth it answers 200 with "User" (preserved historical behaviour).
//   - JSON (?format=json or Accept: application/json, the same heuristic as
//     handleCapabilities and what the news stub asked for, which always
//     answered JSON): auth is MANDATORY (401 without valid credentials) and
//     data carries id=username, displayname and display-name (the fields
//     news-android needs and the XML does not emit).
func (s *Server) handleUserInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	user, _ := s.authenticate(r)

	wantsJSON := r.URL.Query().Get("format") == "json" ||
		strings.Contains(r.Header.Get("Accept"), "application/json")
	if wantsJSON {
		if user == nil {
			w.Header().Set("WWW-Authenticate", auth.Challenge(r, "ocapps"))
			var fail ocsUserJSON
			fail.Ocs.Meta.Status = "failure"
			fail.Ocs.Meta.StatusCode = 401
			fail.Ocs.Meta.Message = "Unauthorised"
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(&fail)
			return
		}
		id := user.Username
		if id == "" {
			id = user.ID
		}
		displayName := user.DisplayName
		if displayName == "" {
			displayName = id
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(newOCSUserJSON(id, displayName))
		return
	}

	displayName := "User"
	if user != nil {
		displayName = user.DisplayName
	}

	xml := fmt.Sprintf(`<?xml version="1.0"?>
<ocs>
 <meta>
  <status>ok</status>
  <statuscode>200</statuscode>
  <message>OK</message>
 </meta>
 <data>
  <id>%s</id>
  <displayname>%s</displayname>
 </data>
</ocs>`, xmlEscape(displayName), xmlEscape(displayName))

	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	_, _ = fmt.Fprint(w, xml)
}
