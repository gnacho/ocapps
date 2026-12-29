package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func putSettingsBody(t *testing.T, h http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("PUT", PublicPrefix+"/api/settings", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer test-token")
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func decodeSettings(t *testing.T, rr *httptest.ResponseRecorder) settingsResponse {
	t.Helper()
	var out settingsResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("body %q: %v", rr.Body.String(), err)
	}
	return out
}

// TestGetSettingsReportsBothRoots: an owner who never configured anything gets
// their empty value AND the default they are inheriting. Reporting only the
// effective root would leave them unable to tell whether they chose it.
func TestGetSettingsReportsBothRoots(t *testing.T) {
	s, _, _ := newTestServer(t)
	s.cfg.DefaultScanRoot = "Fotos"

	rr := do(t, s.Handler(), "GET", PublicPrefix+"/api/settings", "Bearer test-token")
	if rr.Code != 200 {
		t.Fatalf("GET /api/settings = %d: %s", rr.Code, rr.Body.String())
	}
	got := decodeSettings(t, rr)
	if got.ScanRoot != "" {
		t.Errorf("scanRoot = %q, want empty for an owner who never chose", got.ScanRoot)
	}
	if got.DefaultScanRoot != "Fotos" || got.EffectiveScanRoot != "Fotos" {
		t.Errorf("default=%q effective=%q, want both Fotos", got.DefaultScanRoot, got.EffectiveScanRoot)
	}
	if got.LastScanAt != nil {
		t.Errorf("lastScanAt = %v, want null before any scan", got.LastScanAt)
	}
}

// TestPutSettingsStoresAndRescans: saving a new root stores the normalised
// value and asks for a scan. Waiting up to ScanEvery after the user just told
// the server where the photos are looks exactly like the setting not working.
func TestPutSettingsStoresAndRescans(t *testing.T) {
	s, st, fp := newTestServer(t)
	s.cfg.DefaultScanRoot = "Fotos"

	rr := putSettingsBody(t, s.Handler(), `{"scanRoot":"/Camera/"}`)
	if rr.Code != 200 {
		t.Fatalf("PUT = %d: %s", rr.Code, rr.Body.String())
	}
	got := decodeSettings(t, rr)
	if got.ScanRoot != "Camera" || got.EffectiveScanRoot != "Camera" {
		t.Errorf("response %+v, want the normalised Camera", got)
	}
	stored, err := st.OwnerSettings(context.Background(), "legacy-owner")
	if err != nil || stored.ScanRoot != "Camera" {
		t.Errorf("stored %+v (%v), want Camera", stored, err)
	}
	fp.mu.Lock()
	scans := append([]string(nil), fp.scans...)
	fp.mu.Unlock()
	if len(scans) != 1 || scans[0] != "legacy-owner" {
		t.Errorf("scans = %v, want one for legacy-owner: a new root has to be acted on", scans)
	}

	// Saving the same value again must not queue another scan, so that
	// pressing save twice is not a way to make the server work for nothing.
	if rr := putSettingsBody(t, s.Handler(), `{"scanRoot":"Camera"}`); rr.Code != 200 {
		t.Fatalf("second PUT = %d: %s", rr.Code, rr.Body.String())
	}
	fp.mu.Lock()
	n := len(fp.scans)
	fp.mu.Unlock()
	if n != 1 {
		t.Errorf("scans = %d after saving an unchanged value, want 1", n)
	}
}

// TestPutSettingsRejectsAnEscapingRoot: the 400 has to name the offending
// value, because a bare "invalid folder" sends the user back to guessing.
func TestPutSettingsRejectsAnEscapingRoot(t *testing.T) {
	s, st, _ := newTestServer(t)
	rr := putSettingsBody(t, s.Handler(), `{"scanRoot":"Fotos/../etc"}`)
	if rr.Code != 400 {
		t.Fatalf("PUT = %d, want 400: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "Fotos/../etc") {
		t.Errorf("message %q does not name the rejected value", rr.Body.String())
	}
	stored, _ := st.OwnerSettings(context.Background(), "legacy-owner")
	if stored.ScanRoot != "" {
		t.Errorf("a rejected value was stored: %q", stored.ScanRoot)
	}
}

// TestPutSettingsAbsentFieldChangesNothing: an absent scanRoot is not an empty
// one. A client sending a partial object must not silently reset a setting it
// never mentioned.
func TestPutSettingsAbsentFieldChangesNothing(t *testing.T) {
	s, st, fp := newTestServer(t)
	s.cfg.DefaultScanRoot = "Fotos"
	if _, err := st.SetScanRoot(context.Background(), "legacy-owner", "Camera"); err != nil {
		t.Fatal(err)
	}

	rr := putSettingsBody(t, s.Handler(), `{}`)
	if rr.Code != 200 {
		t.Fatalf("PUT = %d: %s", rr.Code, rr.Body.String())
	}
	if got := decodeSettings(t, rr); got.ScanRoot != "Camera" {
		t.Errorf("scanRoot = %q after an empty object, want Camera untouched", got.ScanRoot)
	}
	fp.mu.Lock()
	n := len(fp.scans)
	fp.mu.Unlock()
	if n != 0 {
		t.Errorf("an object that changed nothing queued %d scans", n)
	}
}

// TestPutSettingsEmptyStringClearsTheRoot: clearing it on purpose returns the
// owner to the deployment default, which is a different intent from the absent
// field above and has to keep working.
func TestPutSettingsEmptyStringClearsTheRoot(t *testing.T) {
	s, st, _ := newTestServer(t)
	s.cfg.DefaultScanRoot = "Fotos"
	if _, err := st.SetScanRoot(context.Background(), "legacy-owner", "Camera"); err != nil {
		t.Fatal(err)
	}
	rr := putSettingsBody(t, s.Handler(), `{"scanRoot":""}`)
	if rr.Code != 200 {
		t.Fatalf("PUT = %d: %s", rr.Code, rr.Body.String())
	}
	got := decodeSettings(t, rr)
	if got.ScanRoot != "" || got.EffectiveScanRoot != "Fotos" {
		t.Errorf("response %+v, want an unset root falling back to Fotos", got)
	}
}

// TestPutSettingsChecksTheFolderExists is the check that would have saved the
// afternoon this issue came from: a root no space contains is refused with a
// message, instead of being accepted and leaving the gallery silently empty.
func TestPutSettingsChecksTheFolderExists(t *testing.T) {
	s, st, _ := newTestServer(t)
	var asked []string
	s.SetRootChecker(func(_ context.Context, _, root string) (bool, error) {
		asked = append(asked, root)
		return root == "Camera", nil
	})

	rr := putSettingsBody(t, s.Handler(), `{"scanRoot":"Fotos"}`)
	if rr.Code != 400 {
		t.Fatalf("missing folder = %d, want 400: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "Fotos") {
		t.Errorf("message %q does not name the folder", rr.Body.String())
	}
	if stored, _ := st.OwnerSettings(context.Background(), "legacy-owner"); stored.ScanRoot != "" {
		t.Errorf("a folder that does not exist was stored: %q", stored.ScanRoot)
	}

	if rr := putSettingsBody(t, s.Handler(), `{"scanRoot":"Camera"}`); rr.Code != 200 {
		t.Fatalf("existing folder = %d, want 200: %s", rr.Code, rr.Body.String())
	}
	if len(asked) != 2 {
		t.Errorf("the checker was asked %d times, want 2", len(asked))
	}

	// Neither "" nor "/" can be missing, so they are not worth a round trip to
	// the server - and asking would make clearing the setting fail whenever
	// the deployment default happens not to exist.
	before := len(asked)
	if rr := putSettingsBody(t, s.Handler(), `{"scanRoot":"/"}`); rr.Code != 200 {
		t.Fatalf("whole-space root = %d, want 200: %s", rr.Code, rr.Body.String())
	}
	if rr := putSettingsBody(t, s.Handler(), `{"scanRoot":""}`); rr.Code != 200 {
		t.Fatalf("cleared root = %d, want 200: %s", rr.Code, rr.Body.String())
	}
	if len(asked) != before {
		t.Errorf("the checker was asked about %v, which cannot be missing", asked[before:])
	}
}

// TestPutSettingsChecksTheNormalisedValue: the folder is verified in the exact
// form that will be stored and later joined onto a space URL. Asking about
// "/Camera/" and storing "Camera" would mean the settings screen confirmed a
// different string from the one the scanner walks, which is the kind of
// mismatch that only shows up as an empty gallery.
func TestPutSettingsChecksTheNormalisedValue(t *testing.T) {
	s, _, _ := newTestServer(t)
	var asked string
	s.SetRootChecker(func(_ context.Context, _, root string) (bool, error) {
		asked = root
		return true, nil
	})
	if rr := putSettingsBody(t, s.Handler(), `{"scanRoot":"  /Camera/  "}`); rr.Code != 200 {
		t.Fatalf("PUT = %d: %s", rr.Code, rr.Body.String())
	}
	if asked != "Camera" {
		t.Errorf("the checker was asked about %q, want the normalised %q", asked, "Camera")
	}
}

// TestPutSettingsUnverifiableFolderIs503: not being able to ask is not an
// answer. Storing the value anyway would hand the user a setting they believe
// was verified.
func TestPutSettingsUnverifiableFolderIs503(t *testing.T) {
	s, st, _ := newTestServer(t)
	s.SetRootChecker(func(context.Context, string, string) (bool, error) {
		return false, errors.New("opencloud unreachable")
	})
	rr := putSettingsBody(t, s.Handler(), `{"scanRoot":"Fotos"}`)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("PUT = %d, want 503: %s", rr.Code, rr.Body.String())
	}
	if stored, _ := st.OwnerSettings(context.Background(), "legacy-owner"); stored.ScanRoot != "" {
		t.Errorf("stored %q despite not being able to verify it", stored.ScanRoot)
	}
}

// TestGetSettingsReportsTheLastScan: the timestamp the scheduler keeps in
// memory dies on every deploy, so this persisted one is what the app shows to
// answer "I changed the folder and nothing happened".
func TestGetSettingsReportsTheLastScan(t *testing.T) {
	s, st, _ := newTestServer(t)
	at := time.Unix(1766000000, 0)
	if err := st.MarkScanned(context.Background(), "legacy-owner", at); err != nil {
		t.Fatal(err)
	}
	got := decodeSettings(t, do(t, s.Handler(), "GET", PublicPrefix+"/api/settings", "Bearer test-token"))
	if got.LastScanAt == nil || *got.LastScanAt != at.Unix() {
		t.Errorf("lastScanAt = %v, want %d", got.LastScanAt, at.Unix())
	}
}

// TestSettingsRequireAuth: the settings of an owner are not public, and the
// route must not be reachable without the prefix either (SPEC §4.3).
func TestSettingsRequireAuth(t *testing.T) {
	s, _, _ := newTestServer(t)
	h := s.Handler()
	if rr := do(t, h, "GET", PublicPrefix+"/api/settings", ""); rr.Code != 401 {
		t.Errorf("GET without auth = %d, want 401", rr.Code)
	}
	if rr := do(t, h, "GET", "/api/settings", "Bearer test-token"); rr.Code != 404 {
		t.Errorf("GET without the public prefix = %d, want 404", rr.Code)
	}
}

// TestPutSettingsRootsAndIgnored (#187): the multi-root list and the ignore
// list are stored together, reported back, and queue a scan.
func TestPutSettingsRootsAndIgnored(t *testing.T) {
	s, st, fp := newTestServer(t)
	s.cfg.DefaultScanRoot = "Fotos"

	rr := putSettingsBody(t, s.Handler(), `{"scanRoots":["/Fotos/","Familia","Fotos"],"ignoredFolders":["Fotos/Tapiz"]}`)
	if rr.Code != 200 {
		t.Fatalf("PUT = %d: %s", rr.Code, rr.Body.String())
	}
	got := decodeSettings(t, rr)
	if len(got.ScanRoots) != 2 || got.ScanRoots[0] != "Fotos" || got.ScanRoots[1] != "Familia" {
		t.Errorf("scanRoots = %v, want [Fotos Familia]", got.ScanRoots)
	}
	if len(got.EffectiveScanRoots) != 2 || got.EffectiveScanRoot != "Fotos" {
		t.Errorf("effective = %v / %q", got.EffectiveScanRoots, got.EffectiveScanRoot)
	}
	if len(got.IgnoredFolders) != 1 || got.IgnoredFolders[0] != "Fotos/Tapiz" {
		t.Errorf("ignoredFolders = %v, want [Fotos/Tapiz]", got.IgnoredFolders)
	}
	stored, err := st.OwnerSettings(context.Background(), "legacy-owner")
	if err != nil || len(stored.ScanRoots) != 2 || len(stored.IgnoredFolders) != 1 {
		t.Errorf("stored %+v (%v)", stored, err)
	}
	fp.mu.Lock()
	scans := append([]string(nil), fp.scans...)
	fp.mu.Unlock()
	if len(scans) != 1 {
		t.Errorf("scans = %v, want one", scans)
	}

	// Saving the same thing again queues nothing.
	if rr := putSettingsBody(t, s.Handler(), `{"scanRoots":["Fotos","Familia"],"ignoredFolders":["Fotos/Tapiz"]}`); rr.Code != 200 {
		t.Fatalf("second PUT = %d: %s", rr.Code, rr.Body.String())
	}
	fp.mu.Lock()
	n := len(fp.scans)
	fp.mu.Unlock()
	if n != 1 {
		t.Errorf("scans = %d after an unchanged save, want 1", n)
	}

	// GET reports the same lists.
	rr = do(t, s.Handler(), "GET", PublicPrefix+"/api/settings", "Bearer test-token")
	got = decodeSettings(t, rr)
	if len(got.ScanRoots) != 2 || len(got.IgnoredFolders) != 1 {
		t.Errorf("GET = %+v, want both lists", got)
	}

	// An empty list goes back to the deployment default.
	rr = putSettingsBody(t, s.Handler(), `{"scanRoots":[]}`)
	if rr.Code != 200 {
		t.Fatalf("clearing roots = %d: %s", rr.Code, rr.Body.String())
	}
	got = decodeSettings(t, rr)
	if len(got.ScanRoots) != 0 || got.EffectiveScanRoot != "Fotos" || len(got.EffectiveScanRoots) != 1 || got.EffectiveScanRoots[0] != "Fotos" {
		t.Errorf("after clearing = %+v, want the deployment default", got)
	}
}

func TestPutSettingsValidatesRootsAndIgnored(t *testing.T) {
	s, st, fp := newTestServer(t)
	s.cfg.DefaultScanRoot = "Fotos"
	s.SetRootChecker(func(_ context.Context, _, root string) (bool, error) {
		return root == "Fotos" || root == "Familia", nil
	})

	// An ignored folder outside every scanned root.
	rr := putSettingsBody(t, s.Handler(), `{"scanRoots":["Fotos"],"ignoredFolders":["Camera/Tapiz"]}`)
	if rr.Code != 400 || !strings.Contains(rr.Body.String(), "Camera/Tapiz") {
		t.Fatalf("ignored outside roots = %d %q, want 400 naming it", rr.Code, rr.Body.String())
	}
	if stored, _ := st.OwnerSettings(context.Background(), "legacy-owner"); len(stored.ScanRoots) != 0 || len(stored.IgnoredFolders) != 0 {
		t.Errorf("a rejected PUT stored something: %+v", stored)
	}

	// Ignoring a root itself is refused: that is expressed by removing it.
	if rr := putSettingsBody(t, s.Handler(), `{"scanRoots":["Fotos"],"ignoredFolders":["Fotos"]}`); rr.Code != 400 {
		t.Fatalf("ignoring a root = %d %q, want 400", rr.Code, rr.Body.String())
	}

	// Every root in the list is checked; one missing rejects the whole list.
	rr = putSettingsBody(t, s.Handler(), `{"scanRoots":["Fotos","NoExiste"]}`)
	if rr.Code != 400 || !strings.Contains(rr.Body.String(), "NoExiste") {
		t.Fatalf("missing root in list = %d %q, want 400 naming it", rr.Code, rr.Body.String())
	}
	if stored, _ := st.OwnerSettings(context.Background(), "legacy-owner"); len(stored.ScanRoots) != 0 {
		t.Errorf("a list with a missing root was stored: %v", stored.ScanRoots)
	}

	// The two ways of naming the roots cannot be mixed.
	if rr := putSettingsBody(t, s.Handler(), `{"scanRoot":"Fotos","scanRoots":["Fotos"]}`); rr.Code != 400 {
		t.Fatalf("both root fields = %d, want 400", rr.Code)
	}

	// Clearing the roots makes the default apply, so an ignored folder under
	// the default is accepted even though the list is empty.
	if rr := putSettingsBody(t, s.Handler(), `{"ignoredFolders":[]}`); rr.Code != 200 {
		t.Fatalf("empty ignored list = %d: %s", rr.Code, rr.Body.String())
	}
	fp.mu.Lock()
	scans := len(fp.scans)
	fp.mu.Unlock()
	if scans != 0 {
		t.Errorf("rejected PUTs queued %d scans", scans)
	}
}

func TestSettingsFoldersEndpoint(t *testing.T) {
	s, _, fp := newTestServer(t)
	fp.subfolders = []string{"2024", "Tapiz"}

	rr := do(t, s.Handler(), "GET", PublicPrefix+"/api/settings/folders?path=Fotos", "Bearer test-token")
	if rr.Code != 200 {
		t.Fatalf("GET folders = %d: %s", rr.Code, rr.Body.String())
	}
	var body struct {
		Path    string   `json:"path"`
		Space   string   `json:"space"`
		Folders []string `json:"folders"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Path != "Fotos" || len(body.Folders) != 2 || body.Folders[0] != "Fotos/2024" {
		t.Errorf("body = %+v", body)
	}
	if body.Space != "personal" {
		t.Errorf("space = %q, want personal", body.Space)
	}

	// The root of the space is an empty path and "/" is the same thing.
	rr = do(t, s.Handler(), "GET", PublicPrefix+"/api/settings/folders?path=/", "Bearer test-token")
	if rr.Code != 200 {
		t.Fatalf("GET folders at / = %d: %s", rr.Code, rr.Body.String())
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &body)
	if body.Path != "" || len(body.Folders) != 2 || body.Folders[0] != "2024" {
		t.Errorf("body at / = %+v, want the folders at the space root", body)
	}

	// Path traversal is refused before reaching the DAV.
	if rr := do(t, s.Handler(), "GET", PublicPrefix+"/api/settings/folders?path=../etc", "Bearer test-token"); rr.Code != 400 {
		t.Fatalf("traversal = %d, want 400", rr.Code)
	}

	// A DAV failure is a 503, not an empty listing that looks like "no folders".
	fp.subfoldersErr = errors.New("boom")
	if rr := do(t, s.Handler(), "GET", PublicPrefix+"/api/settings/folders?path=Fotos", "Bearer test-token"); rr.Code != 503 {
		t.Fatalf("failing listing = %d, want 503: %s", rr.Code, rr.Body.String())
	}
}
