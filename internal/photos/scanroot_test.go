package photos

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/common/auth"
	"github.com/gnacho/ocapps/internal/common/config"
)

// fakeTwoFolderOpenCloud serves a personal space with two sibling folders,
// "Fotos" and "Camera", each holding one file. Two folders is the whole point:
// with a single one a scan that ignored the configured root would still index
// the same thing, and the test would pass while proving nothing.
func fakeTwoFolderOpenCloud(t *testing.T) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/graph/v1.0/me":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "user-1", "onPremisesSamAccountName": "admin"})
		case r.URL.Path == "/graph/v1.0/me/drives":
			_ = json.NewEncoder(w).Encode(map[string]any{"value": []map[string]any{
				{"id": "p1", "name": "Personal", "driveType": "personal",
					"root": map[string]any{"webDavUrl": srv.URL + "/dav/spaces/p"}},
			}})
		case r.Method == "PROPFIND":
			var body string
			switch r.URL.Path {
			case "/dav/spaces/p/", "/dav/spaces/p":
				// The radix lists two COLLECTIONS. multistatusXML cannot be
				// reused here: it reports every entry as a file, so the two
				// folders would arrive as non-image files and the whole-space
				// walk would find nothing - which is a property of the fake,
				// not of the scanner.
				body = collectionsXML("/dav/spaces/p/", "/dav/spaces/p/Fotos/", "/dav/spaces/p/Camera/")
			case "/dav/spaces/p/Fotos/", "/dav/spaces/p/Fotos":
				body = multistatusXML("/dav/spaces/p/Fotos/", "/dav/spaces/p/Fotos/in-fotos.jpg")
			case "/dav/spaces/p/Camera/", "/dav/spaces/p/Camera":
				body = multistatusXML("/dav/spaces/p/Camera/", "/dav/spaces/p/Camera/in-camera.jpg")
			default:
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = fmt.Fprint(w, body)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// collectionsXML is multistatusXML for a folder listing whose entries are
// folders: resourcetype carries <d:collection/> and there is no content
// length, which is how a real PROPFIND distinguishes a directory.
func collectionsXML(self string, dirs ...string) string {
	dir := func(href string) string {
		return `<d:response><d:href>` + href + `</d:href><d:propstat><d:prop>` +
			`<d:resourcetype><d:collection/></d:resourcetype>` +
			`<d:getetag>"e-` + href + `"</d:getetag>` +
			`</d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`
	}
	out := `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:">` + dir(self)
	for _, d := range dirs {
		out += dir(d)
	}
	return out + `</d:multistatus>`
}

// scanWithRoot runs one full scan pass for user-1 and returns the filenames
// that ended up indexed, after optionally configuring a per-owner root.
func scanWithRoot(t *testing.T, deploymentRoot, ownerRoot string) ([]string, *Module) {
	t.Helper()
	srv := fakeTwoFolderOpenCloud(t)
	m := newSpacesModule(t, srv, config.PhotosConfig{ScanRoot: deploymentRoot})
	ctx := context.Background()
	m.reg.Touch(ctx, &auth.User{ID: "user-1"}, auth.Credential{Bearer: "tok"})
	if ownerRoot != "" {
		if _, err := m.st.SetScanRoot(ctx, "user-1", ownerRoot); err != nil {
			t.Fatal(err)
		}
	}

	m.sched.scanOne(ctx, "user-1")

	rows, err := m.st.AssetsPage(ctx, "user-1", 1<<62-1, 1<<62-1, 50, false, false, "", "")
	if err != nil {
		t.Fatalf("read back the index: %v", err)
	}
	var names []string
	for _, a := range rows {
		names = append(names, a.Filename)
	}
	return names, m
}

// TestScanUsesTheOwnerRootOverTheDeployment is the behaviour issue #37 asks
// for: the deployment says "Fotos", the owner says "Camera", and the scan has
// to follow the owner. Where somebody keeps their photos is a property of
// their library, not of the server.
func TestScanUsesTheOwnerRootOverTheDeployment(t *testing.T) {
	names, _ := scanWithRoot(t, "Fotos", "Camera")
	if len(names) != 1 || names[0] != "in-camera.jpg" {
		t.Fatalf("indexed %v, want only in-camera.jpg: the scan ignored the root of the owner and walked the one of the deployment", names)
	}
}

// TestScanFallsBackToTheDeploymentRoot: an owner who never opened the setting
// keeps working exactly as before. This is the regression that would hurt
// most, because it is every existing installation.
func TestScanFallsBackToTheDeploymentRoot(t *testing.T) {
	names, _ := scanWithRoot(t, "Fotos", "")
	if len(names) != 1 || names[0] != "in-fotos.jpg" {
		t.Fatalf("indexed %v, want only in-fotos.jpg from the deployment default", names)
	}
}

// TestScanWithTheWholeSpaceRoot: "/" asked for explicitly walks the space from
// its radix and finds both folders. The value has to survive the round trip
// through the database as "/" and not as "", which would read back as unset
// and silently become the default (the inverse of issue #36).
func TestScanWithTheWholeSpaceRoot(t *testing.T) {
	names, _ := scanWithRoot(t, "Fotos", "/")
	if len(names) != 2 {
		t.Fatalf("indexed %v, want both files: an explicit whole-space root must walk the radix", names)
	}
}

// TestCompletedScanIsRecorded: the scheduler keeps the last scan time in a map
// in memory, so it dies on every restart, which is every deploy. The
// persisted copy is the only one a user can be shown, and it must be there
// after a pass that completed.
func TestCompletedScanIsRecorded(t *testing.T) {
	before := time.Now().Add(-time.Second)
	_, m := scanWithRoot(t, "Fotos", "")

	got, err := m.st.OwnerSettings(context.Background(), "user-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.LastScanAt == nil {
		t.Fatal("last scan is NULL after a scan that completed: the app cannot tell a fresh index from one that never ran")
	}
	if *got.LastScanAt < before.Unix() {
		t.Errorf("last scan = %d, older than this test (%d)", *got.LastScanAt, before.Unix())
	}
	// Writing the timestamp must not have disturbed the setting, which lives
	// in the same row and is written by the same upsert.
	if got.ScanRoot != "" {
		t.Errorf("scan root = %q after a scan, want it still unset", got.ScanRoot)
	}
}

// TestScanOfAnOwnerWithoutStoredSettingsDoesNotCrash guards the path a fresh
// install takes: no row, no setting, straight into a scan.
func TestNoRowMeansTheDeploymentRoot(t *testing.T) {
	srv := fakeTwoFolderOpenCloud(t)
	m := newSpacesModule(t, srv, config.PhotosConfig{ScanRoot: "Camera"})
	ctx := context.Background()
	got, err := m.st.ScanRootFor(ctx, "user-1", m.sched.defaultRoot)
	if err != nil {
		t.Fatal(err)
	}
	if got != "Camera" {
		t.Errorf("resolved %q, want the deployment root %q", got, "Camera")
	}
}

// TestChangingTheRootRetiresTheOldLibrary is the consequence of letting the
// owner move the root: without this, every change leaves the previous folder
// indexed forever, listed in a gallery that points at files nobody is tracking
// any more. The real instance ended up with 11.472 such rows.
func TestChangingTheRootRetiresTheOldLibrary(t *testing.T) {
	srv := fakeTwoFolderOpenCloud(t)
	m := newSpacesModule(t, srv, config.PhotosConfig{ScanRoot: "Fotos"})
	ctx := context.Background()
	m.reg.Touch(ctx, &auth.User{ID: "user-1"}, auth.Credential{Bearer: "tok"})

	live := func() []string {
		rows, err := m.st.AssetsPage(ctx, "user-1", 1<<62-1, 1<<62-1, 50, false, false, "", "")
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, a := range rows {
			names = append(names, a.Filename)
		}
		return names
	}

	m.sched.scanOne(ctx, "user-1")
	if got := live(); len(got) != 1 || got[0] != "in-fotos.jpg" {
		t.Fatalf("after the first scan: %v, want in-fotos.jpg", got)
	}

	if _, err := m.st.SetScanRoot(ctx, "user-1", "Camera"); err != nil {
		t.Fatal(err)
	}
	m.sched.scanOne(ctx, "user-1")
	if got := live(); len(got) != 1 || got[0] != "in-camera.jpg" {
		t.Fatalf("after moving the root: %v, want only in-camera.jpg - the old folder is still listed", got)
	}

	// Soft, so moving back restores the library instead of re-downloading and
	// re-thumbnailing it.
	if _, err := m.st.SetScanRoot(ctx, "user-1", "Fotos"); err != nil {
		t.Fatal(err)
	}
	m.sched.scanOne(ctx, "user-1")
	if got := live(); len(got) != 1 || got[0] != "in-fotos.jpg" {
		t.Fatalf("after moving the root back: %v, want in-fotos.jpg resurrected", got)
	}
}

// TestWholeSpaceRootRetiresNothing: with "/" every asset of the space is
// inside the root, so the retirement pass must be a no-op rather than a
// wipe. This is the case where an off-by-one in the prefix comparison would
// delete an entire library.
func TestWholeSpaceRootRetiresNothing(t *testing.T) {
	srv := fakeTwoFolderOpenCloud(t)
	m := newSpacesModule(t, srv, config.PhotosConfig{ScanRoot: "/"})
	ctx := context.Background()
	m.reg.Touch(ctx, &auth.User{ID: "user-1"}, auth.Credential{Bearer: "tok"})

	m.sched.scanOne(ctx, "user-1")
	rows, err := m.st.AssetsPage(ctx, "user-1", 1<<62-1, 1<<62-1, 50, false, false, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("live assets = %d, want both files kept", len(rows))
	}
}
