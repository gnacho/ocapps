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
