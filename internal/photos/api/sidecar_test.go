package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/common/webdav"
)

// TestFavoriteKeepsTheSidecarOfAnotherProgram: editors like darktable store
// their whole history in a file with the name of our sidecar.
func TestFavoriteKeepsTheSidecarOfAnotherProgram(t *testing.T) {
	const foreign = `<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#"><rdf:Description xmlns:xmp="http://ns.adobe.com/xap/1.0/" xmlns:darktable="http://darktable.sf.net/" xmp:Rating="3"><darktable:history>my edits</darktable:history></rdf:Description></rdf:RDF></x:xmpmeta>`
	marked := strings.Replace(foreign, `xmp:Rating="3"`, `xmp:Rating="5"`, 1)
	cases := map[string]struct {
		sidecar, want string
		changeOnce    bool // another program saves between our read and our write
	}{
		"edited":          {foreign, marked, false},
		"changed by both": {foreign, strings.Replace(marked, "my edits", "newer edits", 1), true},
		"not understood":  {"<broken", "<broken", false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s, st, fp := newMultiServer(t)
			sidecar, version, change := c.sidecar, 1, c.changeOnce
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPut {
					if change {
						change = false
						sidecar = strings.Replace(sidecar, "my edits", "newer edits", 1)
						version++
					}
					if r.Header.Get("If-Match") != strconv.Quote(strconv.Itoa(version)) {
						w.WriteHeader(http.StatusPreconditionFailed)
						return
					}
					b, _ := io.ReadAll(r.Body)
					sidecar = string(b)
					version++
				}
				w.Header().Set("ETag", strconv.Quote(strconv.Itoa(version)))
				if r.Method == http.MethodGet {
					_, _ = io.WriteString(w, sidecar)
				}
			}))
			defer srv.Close()
			fp.dav = webdav.New(srv.URL, "user", "token")
			ctx := context.Background()
			id, _, err := st.UpsertByETag(ctx, "id-alice", "/dav/spaces/sa/Fotos/a.jpg", "e1", "a.jpg", "image", time.Now(), 100)
			if err != nil {
				t.Fatal(err)
			}
			if err := st.SetSidecarETag(ctx, "id-alice", id, `"1"`); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, PublicPrefix+"/api/assets/"+strconv.FormatInt(id, 10)+"/favorite", strings.NewReader(`{"favorite":true}`))
			req.Header.Set("Authorization", "Bearer tok-alice")
			rr := httptest.NewRecorder()
			s.Handler().ServeHTTP(rr, req)
			if rr.Code != http.StatusNoContent {
				t.Fatalf("favorite -> %d", rr.Code)
			}
			if sidecar != c.want {
				t.Errorf("sidecar:\n%s\nwant:\n%s", sidecar, c.want)
			}
			// The edit of another program is still news for the next scan, ours is not.
			want := `"1"`
			if name == "edited" {
				want = `"2"`
			}
			if got, _ := st.SidecarETag(ctx, "id-alice", id); got != want {
				t.Errorf("applied sidecar etag = %s, want %s", got, want)
			}
		})
	}
}
