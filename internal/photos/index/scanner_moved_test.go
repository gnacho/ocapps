package index

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/gnacho/ocapps/internal/photos/store"
)

// TestScanFollowsAMovedPhoto: a file keeps its etag when it moves, so the old
// path must go and what the user set on the photo must not.
func TestScanFollowsAMovedPhoto(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	const folder = "/dav/spaces/x/Fotos/"
	// multistatusV derives the etag from the path: give both paths the same one
	sameETag := func(body string) string {
		return strings.ReplaceAll(body, `"etag-`+folder+`sub/a.jpg-v1"`, `"etag-`+folder+`a.jpg-v1"`)
	}
	tree := map[string]string{
		folder:          multistatusV(folder, "v1", folder+"a.jpg", folder+"b.jpg", folder+"sub/"),
		folder + "sub/": multistatusV(folder+"sub/", "v1"),
	}
	srv := davFake(t, func(p string) (int, string) {
		if body, ok := tree[p]; ok {
			return http.StatusMultiStatus, body
		}
		return http.StatusInternalServerError, ""
	})
	sc := newTestScanner(t, srv, st)
	space := Space{ID: "x", Name: "x", WebDAVURL: srv.URL + "/dav/spaces/x"}
	scan := func() []store.Asset {
		t.Helper()
		if err := sc.ScanSpace(ctx, "alice", space, "Fotos"); err != nil {
			t.Fatal(err)
		}
		live, err := st.AssetsPage(ctx, "alice", 1<<62, 1<<62, 100, false, false, "", "")
		if err != nil {
			t.Fatal(err)
		}
		return live
	}
	scan()
	a, err := st.AssetByPath(ctx, "alice", folder+"a.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetFavorite(ctx, "alice", a.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := st.SetTags(ctx, "alice", a.ID, []string{"sea"}); err != nil {
		t.Fatal(err)
	}
	album, err := st.CreateAlbum(ctx, "alice", "Trip")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddToAlbum(ctx, "alice", album, []int64{a.ID}); err != nil {
		t.Fatal(err)
	}

	tree[folder] = multistatusV(folder, "v1", folder+"b.jpg", folder+"sub/")
	tree[folder+"sub/"] = sameETag(multistatusV(folder+"sub/", "v1", folder+"sub/a.jpg"))
	if live := scan(); len(live) != 2 {
		t.Errorf("live photos = %d, want 2", len(live))
	}
	moved, err := st.AssetByPath(ctx, "alice", folder+"sub/a.jpg")
	if err != nil {
		t.Fatal(err)
	}
	tags, _ := st.AssetTags(ctx, "alice", moved.ID)
	in, _ := st.AlbumAssets(ctx, "alice", album)
	if !moved.IsFavorite || len(tags) != 1 || len(in) != 1 || in[0].ID != moved.ID {
		t.Errorf("favourite = %v, tags = %v, album = %+v, want them on the new path", moved.IsFavorite, tags, in)
	}

	// A folder that fails to list keeps its photos until it answers again.
	delete(tree, folder+"sub/")
	if live := scan(); len(live) != 2 {
		t.Errorf("live photos = %d, want 2 while a folder cannot be read", len(live))
	}
}
