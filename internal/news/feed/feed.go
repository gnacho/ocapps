// Package feed fetches and normalizes RSS/Atom feeds into the store models.
// Fetcher is an interface to inject fakes in tests and in the API.
package feed

import (
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"io"
	"net/http"
	urlpkg "net/url"
	"regexp"
	"strings"
	"time"

	"github.com/mmcdole/gofeed"

	"github.com/gnacho/ocapps/internal/common/netguard"
	"github.com/gnacho/ocapps/internal/news/privacy"
	"github.com/gnacho/ocapps/internal/news/sanitize"
	"github.com/gnacho/ocapps/internal/news/store"
)

const maxBodyBytes = 10 << 20 // 10 MB cap per feed

// Validators: HTTP response validators of the last fetch (conditional GET, #94).
// Both empty = the server did not send them (or they are not stored yet).
type Validators struct {
	ETag         string
	LastModified string
}

type Fetcher interface {
	// Fetch downloads and parses the feed, error if it cannot be read.
	// authUser/authPass: feed HTTP Basic credentials (empty = no auth).
	// known: validators of the last response, sent as If-None-Match and
	// If-Modified-Since; a 304 Not Modified returns ErrNotModified.
	Fetch(ctx context.Context, url, authUser, authPass string, known Validators) (*store.Feed, []store.NewItem, Validators, error)
	// Discover autodetects RSS/Atom feeds on a web page.
	Discover(ctx context.Context, url string) ([]DiscoveredFeed, error)
}

// ErrAuthRequired: the origin responded 401/403 (feed behind authentication).
var ErrAuthRequired = errors.New("the feed requires authentication")

// ErrNotModified: the origin responded 304, the feed did not change.
var ErrNotModified = errors.New("the feed has not changed")

// The four other ways a fetch ends badly. They existed before as error text
// only, which meant the one caller that cares - subscribing to a new feed -
// could not tell them apart and answered "could not read the feed" to all of
// them, including to a healthy page with no feed in it and to a domain that
// does not resolve (#159). The subscriber then falls back to discovery, and the
// user is told "no feeds found on that page" when there was no page at all.
//
// Sentinels rather than a richer error type: every consumer wants to classify,
// none of them wants the detail, and the detail is already in the wrapped error
// for the log.
var (
	// ErrInvalidURL: it is not a URL the client could even build a request
	// from. Distinct from a URL that is well formed and wrong.
	ErrInvalidURL = errors.New("the feed url is not valid")

	// ErrUnreachable: nothing answered. DNS, connection refused, timeout, TLS.
	// The site, not the feed, is the problem.
	ErrUnreachable = errors.New("the site did not answer")

	// ErrNotFound: the origin answered 404 or 410. The address is wrong or the
	// feed is gone, which is the one case where re-reading the URL helps.
	ErrNotFound = errors.New("the feed is not there")

	// ErrUpstreamStatus: any other non-2xx. The site is up and refusing or
	// failing - 429, 500, 503 - so trying later is the sensible advice, and the
	// status itself stays in the wrapped error.
	ErrUpstreamStatus = errors.New("the site answered with an error")

	// ErrNotAFeed: it answered 200 and what came back does not parse as RSS or
	// Atom. This is the one a discovery fallback can actually fix, and until
	// now it was indistinguishable from the four above.
	ErrNotAFeed = errors.New("the response is not a feed")
)

type HTTPFetcher struct {
	Client *http.Client
}

func NewHTTPFetcher(timeout time.Duration) *HTTPFetcher {
	return &HTTPFetcher{Client: netguard.Client(timeout)}
}

// NewHTTPFetcherAllowLocal creates a fetcher whose transport allows loopback.
// TESTS only (httptest listens on 127.0.0.1).
func NewHTTPFetcherAllowLocal(timeout time.Duration) *HTTPFetcher {
	return &HTTPFetcher{Client: netguard.ClientAllowLocal(timeout)}
}

func (h *HTTPFetcher) Fetch(ctx context.Context, url, authUser, authPass string, known Validators) (*store.Feed, []store.NewItem, Validators, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, nil, Validators{}, fmt.Errorf("invalid url %q: %w: %w", url, ErrInvalidURL, err)
	}
	req.Header.Set("User-Agent", "ocnews/0.5 (+https://github.com/gnacho/ocnews)")
	req.Header.Set("Accept", "application/rss+xml, application/atom+xml, application/xml, text/xml, */*")
	if authUser != "" {
		req.SetBasicAuth(authUser, authPass)
	}
	if known.ETag != "" {
		req.Header.Set("If-None-Match", known.ETag)
	}
	if known.LastModified != "" {
		req.Header.Set("If-Modified-Since", known.LastModified)
	}
	resp, err := h.Client.Do(req)
	if err != nil {
		return nil, nil, Validators{}, fmt.Errorf("download feed: %w: %w", ErrUnreachable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, nil, Validators{}, fmt.Errorf("download feed: HTTP %d: %w", resp.StatusCode, ErrAuthRequired)
	}
	if resp.StatusCode == http.StatusNotModified {
		// The feed did not change: keep the validators that produced the 304.
		return nil, nil, known, ErrNotModified
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		// Separate from the rest because it is the only one where re-reading
		// the address is the useful advice: the others are "the site is having
		// a bad time, try later".
		return nil, nil, Validators{}, fmt.Errorf("download feed: HTTP %d: %w", resp.StatusCode, ErrNotFound)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil, Validators{}, fmt.Errorf("download feed: HTTP %d: %w", resp.StatusCode, ErrUpstreamStatus)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil, nil, Validators{}, fmt.Errorf("read feed: %w", err)
	}
	f, items, err := Parse(body)
	if err != nil {
		return nil, nil, Validators{}, fmt.Errorf("%w: %w", ErrNotAFeed, err)
	}
	// A 200 replaces the validators with whatever the server sent this time:
	// empty if it stopped sending them (so they stop being sent on the next call).
	return f, items, Validators{ETag: resp.Header.Get("ETag"), LastModified: resp.Header.Get("Last-Modified")}, nil
}

// minFullText: plain text threshold to consider that an item arrives
// complete from the feed (typical summaries stay at 100-600 chars).
const minFullText = 900

// HasFullContent says whether ANY item of the batch already brings the whole
// article (heuristic: enough plain text). It is evaluated BEFORE sanitizing.
func HasFullContent(items []store.NewItem) bool {
	for _, it := range items {
		if len(plainTextLen(it.Body)) >= minFullText {
			return true
		}
	}
	return false
}

// plainTextLen: approximate text length (tags out).
func plainTextLen(html string) string {
	var b strings.Builder
	inTag := false
	for _, r := range html {
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
		case !inTag:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// SanitizeItems cleans the HTML of the bodies of a batch of items.
// ONLY entry path to the DB: the subscription (API) and the
// refresher (scheduler) call it, never persist bodies without going through here.
func SanitizeItems(items []store.NewItem) {
	for i := range items {
		items[i].Body = sanitize.Body(items[i].Body)
	}
}

// Parse normalizes an RSS/Atom document (separable from the network for tests).
func Parse(body []byte) (*store.Feed, []store.NewItem, error) {
	fp := gofeed.NewParser()
	parsed, err := fp.ParseString(string(body))
	if err != nil {
		return nil, nil, fmt.Errorf("parse feed: %w", err)
	}

	f := &store.Feed{
		URL:   parsed.FeedLink,
		Title: strings.TrimSpace(parsed.Title),
		Link:  privacy.WebURL(websiteLink(parsed)),
		Added: time.Now().Unix(),
		Hub:   hubFromBody(body),
	}
	if f.Title == "" {
		f.Title = "feed without title"
	}

	items := make([]store.NewItem, 0, len(parsed.Items))
	for _, it := range parsed.Items {
		guid := it.GUID
		if guid == "" {
			guid = it.Link
		}
		if guid == "" {
			continue // without an identifier it is not deduplicable
		}
		pubDate := time.Now().Unix()
		if it.PublishedParsed != nil {
			pubDate = it.PublishedParsed.Unix()
		} else if it.UpdatedParsed != nil {
			pubDate = it.UpdatedParsed.Unix()
		}
		body := it.Content
		if body == "" {
			body = it.Description
		}
		ni := store.NewItem{
			GUID:     guid,
			GUIDHash: hashGUID(guid),
			URL:      itemLink(f.Link, it.Link),
			Title:    strings.TrimSpace(it.Title),
			Author:   authorOf(it),
			PubDate:  pubDate,
			Body:     body,
		}
		if len(it.Enclosures) > 0 {
			if link := privacy.WebURL(it.Enclosures[0].URL); link != "" {
				mime := it.Enclosures[0].Type
				ni.EnclosureMime, ni.EnclosureLink = &mime, &link
			}
		}
		if thumb, ok := mediaExt(it, "thumbnail", "url"); ok && privacy.WebURL(thumb) != "" {
			ni.MediaThumbnail = &thumb
		}
		if desc, ok := mediaExt(it, "description", ""); ok {
			ni.MediaDescription = &desc
		}
		applyPrivacy(&ni)
		ni.Fingerprint = fingerprint(ni)
		ni.ClusterKey = clusterKey(ni)
		items = append(items, ni)
	}
	return f, items, nil
}

// itemLink resolves a relative item link against the website link (some RSS
// feeds ship "/post/1") and keeps it only if the result is http(s): a
// javascript: or data: link would become a clickable href in every client.
func itemLink(site, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if base, err := urlpkg.Parse(site); err == nil && site != "" {
		if ref, err := urlpkg.Parse(raw); err == nil && !ref.IsAbs() {
			raw = base.ResolveReference(ref).String()
		}
	}
	return privacy.WebURL(raw)
}

// clusterKey groups the same story across several feeds: hash over the title
// and the beginning of the normalized body (without URL, which differs per site).
func clusterKey(ni store.NewItem) string {
	title := normalizeText(ni.Title)
	body := normalizeText(plainTextLen(ni.Body))
	if len(body) > 300 {
		body = body[:300]
	}
	sum := md5.Sum([]byte(title + "\x00" + body))
	return fmt.Sprintf("%x", sum)
}

// normalizeText: lowercase and collapsed whitespace to compare titles.
func normalizeText(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// applyPrivacy cleans tracking parameters and pixel trackers from the item BEFORE
// the fingerprint (the URL and the body enter the hash already clean).
func applyPrivacy(ni *store.NewItem) {
	ni.URL = privacy.StripParams(ni.URL)
	if ni.EnclosureLink != nil {
		v := privacy.StripParams(*ni.EnclosureLink)
		ni.EnclosureLink = &v
	}
	if ni.MediaThumbnail != nil {
		v := privacy.StripParams(*ni.MediaThumbnail)
		ni.MediaThumbnail = &v
	}
	ni.Body = privacy.RemovePixels(ni.Body)
}

func websiteLink(f *gofeed.Feed) string {
	switch {
	case f.Link != "":
		return f.Link
	case len(f.Links) > 0:
		return f.Links[0]
	case f.FeedLink != "":
		return f.FeedLink
	}
	return ""
}

func authorOf(it *gofeed.Item) string {
	if it.Author != nil {
		return strings.TrimSpace(it.Author.Name)
	}
	for _, a := range it.Authors {
		if a != nil && a.Name != "" {
			return strings.TrimSpace(a.Name)
		}
	}
	return ""
}

// mediaExt extracts media:* extensions (RSS with media namespaces).
func mediaExt(it *gofeed.Item, name, attr string) (string, bool) {
	exts, ok := it.Extensions["media"]
	if !ok {
		return "", false
	}
	list, ok := exts[name]
	if !ok || len(list) == 0 {
		return "", false
	}
	if attr == "" {
		if list[0].Value == "" {
			return "", false
		}
		return list[0].Value, true
	}
	v, ok := list[0].Attrs[attr]
	return v, ok && v != ""
}

func hashGUID(guid string) string {
	sum := md5.Sum([]byte(guid))
	return fmt.Sprintf("%x", sum)
}

// fingerprint: hash over title+body+url+enclosure (dedupe across feeds).
func fingerprint(ni store.NewItem) string {
	enc := ""
	if ni.EnclosureLink != nil {
		enc = *ni.EnclosureLink
	}
	sum := md5.Sum([]byte(ni.Title + "\x00" + ni.Body + "\x00" + ni.URL + "\x00" + enc))
	return fmt.Sprintf("%x", sum)
}

// DiscoveredFeed: a candidate feed detected on the page of a site.
type DiscoveredFeed struct {
	URL   string `json:"url"`
	Title string `json:"title"`
	Type  string `json:"type"` // rss | atom
}

var feedLinkRe = regexp.MustCompile(`(?i)<link[^>]*rel=["']\s*alternate\s*["'][^>]*>`)
var hubLinkRe = regexp.MustCompile(`(?i)<link[^>]*rel=["']\s*hub\s*["'][^>]*>`)

// hubFromBody extracts the first rel="hub" href of the document (WebSub, #44).
func hubFromBody(body []byte) string {
	for _, m := range hubLinkRe.FindAll(body, -1) {
		if href := linkAttr(string(m), "href"); href != "" {
			return href
		}
	}
	return ""
}

// Discover downloads a page and detects its RSS/Atom feeds (autodiscovery).
// It downloads ONCE: it first tries to parse the body as a feed, if it
// is not a feed, it extracts the <link rel="alternate" type="rss|atom"> from the HTML.
func (h *HTTPFetcher) Discover(ctx context.Context, url string) ([]DiscoveredFeed, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("invalid url: %w", err)
	}
	req.Header.Set("User-Agent", "ocnews/0.5 (+https://github.com/gnacho/ocnews)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/rss+xml,application/atom+xml,application/xml,*/*")
	resp, err := h.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}

	// Is it a feed? We try it first to avoid scraping HTML.
	if f, items, err := Parse(body); err == nil {
		_ = items
		return []DiscoveredFeed{{URL: url, Title: f.Title, Type: feedKind(f.URL)}}, nil
	}

	// It is not a feed: extract the feeds from the <link rel="alternate">.
	base, _ := urlpkg.Parse(url)
	out := []DiscoveredFeed{}
	seen := map[string]bool{}
	for _, m := range feedLinkRe.FindAll(body, -1) {
		link := linkAttr(string(m), "href")
		typ := strings.ToLower(linkAttr(string(m), "type"))
		if link == "" {
			continue
		}
		if !strings.Contains(typ, "rss") && !strings.Contains(typ, "atom") && !strings.HasSuffix(link, ".xml") {
			continue
		}
		abs, err := base.Parse(link)
		if err != nil {
			continue
		}
		kind := "rss"
		if strings.Contains(typ, "atom") {
			kind = "atom"
		}
		if seen[abs.String()] {
			continue
		}
		seen[abs.String()] = true
		out = append(out, DiscoveredFeed{URL: privacy.StripParams(abs.String()), Title: titleFromFeedLink(string(m)), Type: kind})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no feeds found on the page")
	}
	return out, nil
}

func feedKind(u string) string {
	if strings.Contains(strings.ToLower(u), "atom") {
		return "atom"
	}
	return "rss"
}

func linkAttr(tag, attr string) string {
	re := regexp.MustCompile(`(?i)` + attr + `\s*=\s*["']([^"']*)["']`)
	m := re.FindStringSubmatch(tag)
	if len(m) == 2 {
		return m[1]
	}
	return ""
}

func titleFromFeedLink(tag string) string {
	if t := linkAttr(tag, "title"); t != "" {
		return t
	}
	return ""
}
