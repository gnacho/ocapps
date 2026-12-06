package privacy

import (
	"net/url"
	"strings"
)

// WebURL returns raw when it is an absolute http(s) URL and "" otherwise.
//
// Item, enclosure and website links come straight from the feed document and
// end up as href/src in the web extension, the public share page and the
// mobile clients. A feed author can set <link>javascript:...</link>, so any
// scheme other than http and https is dropped at ingest and again at render
// time for rows stored before this check existed.
func WebURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return s
	}
	return ""
}
