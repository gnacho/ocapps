package api

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"time"

	"github.com/gnacho/ocapps/internal/news/privacy"
	"github.com/gnacho/ocapps/internal/news/store"
)

// createShare: enables the public URL of an article (POST /items/{id}/share).
func (s *Server) createShare(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("itemId"))
	if err != nil || id <= 0 {
		errorStatus(w, r, http.StatusNotFound, "item_not_found")
		return
	}
	u := user(r)
	exists, err := s.store.ItemExists(u.ID, id)
	if err != nil {
		s.logError(w, r, "comprobar item", err)
		return
	}
	if !exists {
		errorStatus(w, r, http.StatusNotFound, "item_not_found")
		return
	}
	token, err := s.store.CreateShare(u.ID, id)
	if err != nil {
		s.logError(w, r, "create share", err)
		return
	}
	url := Base + "/share/" + token
	writeJSON(w, http.StatusOK, map[string]any{"share": store.Share{Token: token, ItemID: id, URL: url}})
}

// listShares: inventory of the articles with a public URL (GET /shares).
//
// Sharing created a public link without any way to enumerate them afterwards:
// the item payload carries nothing about shares and there is no per-article
// GET. The reader fetches this list once and uses it both for the inventory
// and to know whether the open article is already shared (gnacho/ocnews#141).
// The extension 0.2.8 calls it on opening any article, so without this route
// every open shows "Could not load shared articles: HTTP 404" (gnacho/ocapps#185).
func (s *Server) listShares(w http.ResponseWriter, r *http.Request) {
	shares, err := s.store.ListShares(user(r).ID)
	if err != nil {
		s.logError(w, r, "list shares", err)
		return
	}
	for i := range shares {
		shares[i].URL = Base + "/share/" + shares[i].Token
	}
	writeJSON(w, http.StatusOK, map[string]any{"shares": shares})
}

// deleteShare: disables the public URL of an article (DELETE /items/{id}/share).
func (s *Server) deleteShare(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("itemId"))
	if err != nil || id <= 0 {
		errorStatus(w, r, http.StatusNotFound, "item_not_found")
		return
	}
	if err := s.store.DeleteShare(user(r).ID, id); err != nil {
		s.logError(w, r, "delete share", err)
		return
	}
	writeEmpty(w)
}

// shareRouter: PUBLIC route (no auth) of the shared article view.
// The security comes from the random token, the view is read-only.
func (s *Server) shareRouter() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /share/{token}", s.sharePage)
	return mux
}

// sharePage: minimal read-only HTML for a public shared URL.
func (s *Server) sharePage(w http.ResponseWriter, r *http.Request) {
	it, feed, err := s.store.ItemByShareToken(r.PathValue("token"))
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if err != nil {
		s.logError(w, r, "read shared item", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	level := s.ownerLinkHygiene(it.FeedID)
	body := s.rewriteBody(it.Body, level)
	link := privacy.WebURL(privacy.CleanHref(it.URL, level))
	media := ""
	if it.EnclosureLink != nil && it.EnclosureMime != nil && privacy.WebURL(*it.EnclosureLink) != "" {
		if len(*it.EnclosureMime) >= 6 && (*it.EnclosureMime)[:6] == "audio/" {
			media = `<audio src="` + html.EscapeString(*it.EnclosureLink) + `" controls preload="metadata" style="width:100%;margin:0 0 12px"></audio>`
		} else if len(*it.EnclosureMime) >= 6 && (*it.EnclosureMime)[:6] == "video/" {
			media = `<video src="` + html.EscapeString(*it.EnclosureLink) + `" controls preload="metadata" style="width:100%;border-radius:8px;margin:0 0 12px;max-height:60vh;background:#000"></video>`
		}
	}
	date := ""
	if it.PubDate > 0 {
		date = time.Unix(it.PubDate, 0).UTC().Format("2006-01-02 15:04")
	}
	author := html.EscapeString(it.Author)
	if author != "" {
		author = " · " + author
	}
	page := fmt.Sprintf(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex"><title>%s</title>
<style>body{font-family:system-ui,-apple-system,'Segoe UI',Roboto,sans-serif;margin:0;background:#f5f5f5;color:#1a1a1a}
main{max-width:760px;margin:0 auto;padding:32px 20px;background:#fff;min-height:100vh;box-sizing:border-box}
h1{font-size:24px;line-height:1.3;margin:0 0 8px}.meta{font-size:13px;opacity:.6;margin:0 0 20px}
img{max-width:100%%;height:auto;border-radius:8px;margin:.4em 0 1em}
a{color:#2563eb;text-decoration:underline}.news-body p{margin:0 0 .9em;line-height:1.65}
.news-body h1,.news-body h2,.news-body h3,.news-body h4{margin:1.2em 0 .5em;line-height:1.3}
.news-body ul,.news-body ol{margin:0 0 1em;padding-left:1.4em}.news-body blockquote{margin:0 0 1em;padding:.4em 1em;border-left:3px solid #d5d5d5;opacity:.9}
.news-body pre{background:#f0f0f0;border-radius:8px;padding:.8em 1em;overflow-x:auto}.news-body table{border-collapse:collapse;margin-bottom:1em}
.news-body th,.news-body td{border:1px solid #d5d5d5;padding:.4em .7em}
footer{margin-top:32px;font-size:12px;opacity:.5;border-top:1px solid #e5e5e5;padding-top:12px}</style></head>
<body><main><h1><a href="%s" rel="noopener noreferrer" style="color:inherit;text-decoration:none">%s</a></h1>
<p class="meta">%s%s%s</p>%s<div class="news-body">%s</div>
<footer>Shared from ocnews · <a href="%s" rel="noopener noreferrer">Open original</a></footer></main></body></html>`,
		html.EscapeString(it.Title),
		html.EscapeString(link), html.EscapeString(it.Title),
		html.EscapeString(feed.Title), author, date, media, body, html.EscapeString(link))
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	// The page is public and lives on the OpenCloud origin: no script may run
	// in it, whatever ends up in the stored item (defence in depth on top of
	// bluemonday and WebURL). Images and media are the only remote loads.
	h.Set("Content-Security-Policy", "default-src 'none'; img-src * data:; media-src *; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(page))
}
