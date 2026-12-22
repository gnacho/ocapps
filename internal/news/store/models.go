package store

// Domain models. Nullable fields map to pointers to
// serialize them as null in JSON (API v1.3 contract).

type User struct {
	ID           int64
	Username     string
	PasswordHash string
	DisplayName  string
	Role         string
	Language     string // auto|es|en
	OCID         string // OpenCloud uuid (canonical shadow identity)
	CreatedAt    int64
	LastLoginAt  int64
}

type Folder struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	ParentID *int64 `json:"parentId"` // subfolder (#41), nil = root
}

type Feed struct {
	ID               int64   `json:"id"`
	URL              string  `json:"url"`
	Title            string  `json:"title"`
	FaviconLink      string  `json:"faviconLink"`
	Added            int64   `json:"added"`
	NextUpdateTime   int64   `json:"nextUpdateTime"`
	FolderID         *int64  `json:"folderId"`
	UnreadCount      int64   `json:"unreadCount"`
	Ordering         int     `json:"ordering"`
	Link             string  `json:"link"`
	Pinned           bool    `json:"pinned"`
	UpdateErrorCount int     `json:"updateErrorCount"`
	LastUpdateError  *string `json:"lastUpdateError"`
	URLHash          string  `json:"urlHash"` // md5(url) for the public favicon
	UserID           int64   `json:"-"`
	NoNewStreak      int     `json:"-"`         // internal: adaptive scheduler
	FullContent      bool    `json:"-"`         // the feed already serves full articles
	RetentionDays    int     `json:"-"`         // per-feed retention override, 0 = global
	IsPodcast        bool    `json:"isPodcast"` // feed with audio/video enclosures
	AuthUser         string  `json:"authUser"`  // feed Basic user ("" = no auth)
	AuthPassEnc      string  `json:"-"`         // encrypted password (internal/cred), NEVER exposed by the API
	Hub              string  `json:"-"`         // WebSub hub detected in the feed (#44)
	HTTPETag         string  `json:"-"`         // ETag validator of the last fetch (conditional GET, #94)
	HTTPLastModified string  `json:"-"`         // Last-Modified validator of the last fetch (conditional GET, #94)
}

// FeedFilter: keywords that discard articles from a feed (News 28.4.0).
// Each field is a comma separated keyword list, matched
// case-insensitive against the item title/body/url.
type FeedFilter struct {
	FeedID        int64  `json:"feedId"`
	TitleKeywords string `json:"titleKeywords"`
	BodyKeywords  string `json:"bodyKeywords"`
	URLKeywords   string `json:"urlKeywords"`
}

// Matches evaluates whether the item must be discarded (filtered) by the filter.
func (f FeedFilter) Matches(it NewItem) bool {
	if f.TitleKeywords != "" && containsAnyFold(it.Title, f.TitleKeywords) {
		return true
	}
	if f.BodyKeywords != "" && containsAnyFold(plain(it.Body), f.BodyKeywords) {
		return true
	}
	if f.URLKeywords != "" && containsAnyFold(it.URL, f.URLKeywords) {
		return true
	}
	return false
}

// HasFilter says whether the filter has any keyword configured.
func (f FeedFilter) HasFilter() bool {
	return f.TitleKeywords != "" || f.BodyKeywords != "" || f.URLKeywords != ""
}

// NewItem: item received from the fetcher, before persisting.
type NewItem struct {
	GUID             string
	GUIDHash         string
	URL              string
	Title            string
	Author           string
	PubDate          int64
	Body             string
	EnclosureMime    *string
	EnclosureLink    *string
	MediaThumbnail   *string
	MediaDescription *string
	Fingerprint      string
	ClusterKey       string // grouping of the same story across several feeds
	Filtered         bool
}

type Item struct {
	ID               int64   `json:"id"`
	GUID             string  `json:"guid"`
	GUIDHash         string  `json:"guidHash"`
	URL              string  `json:"url"`
	Title            string  `json:"title"`
	Author           string  `json:"author"`
	PubDate          int64   `json:"pubDate"`
	Body             string  `json:"body"`
	EnclosureMime    *string `json:"enclosureMime"`
	EnclosureLink    *string `json:"enclosureLink"`
	MediaThumbnail   *string `json:"mediaThumbnail"`
	MediaDescription *string `json:"mediaDescription"`
	FeedID           int64   `json:"feedId"`
	Unread           bool    `json:"unread"`
	Starred          bool    `json:"starred"`
	Filtered         bool    `json:"filtered"`
	RTL              bool    `json:"rtl"`
	LastModified     int64   `json:"lastModified"`
	Fingerprint      string  `json:"fingerprint"`
	ClusterSize      int64   `json:"clusterSize,omitempty"`      // number of items in the cluster (#42)
	ClusterPrimaryID int64   `json:"clusterPrimaryId,omitempty"` // primary cluster id
	FeedFullContent  bool    `json:"feedFullContent"`            // the feed already serves the whole article
}

// ItemFilter defines the parameters of GET /items and /items/updated.
// Type: 0=feed, 1=folder, 2=starred, 3=all (id=0 for starred/all).
type ItemFilter struct {
	UserID int64
	Type   int
	ID     int64
	// GetRead is the News spec's "include the read ones too": false returns
	// unread items only, true returns both. Two states, which is why the
	// third one needs its own field.
	GetRead bool
	// OnlyRead returns ONLY read items, which GetRead cannot express (#161).
	// Without it there is no read view at all: "both, newest first" is the
	// closest thing, and on an account whose feeds publish all day the unread
	// ones fill the whole first page, so it is indistinguishable from the
	// unread view and the archive is unreachable.
	//
	// It wins over GetRead when both are set, because asking for the read
	// items is more specific than asking for all of them.
	OnlyRead    bool
	BatchSize   int64 // -1 = no limit
	OffsetID    int64 // item id cursor, 0 = no cursor
	OldestFirst bool
	// IncludeFiltered: if true, it also returns the items discarded by
	// the feed keyword filter (News 28.4.0: filtered=true).
	IncludeFiltered bool
	// UpdatedSince: if > 0, only items with last_modified >= value.
	UpdatedSince int64
}
