package store

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestNormaliseScanRoot(t *testing.T) {
	for _, tc := range []struct {
		in, want, why string
	}{
		{"", "", "unset: the caller falls back to the deployment default"},
		{"   ", "", "blank is unset too, not a folder named with spaces"},
		{"/", "/", "the whole space, asked for explicitly"},
		{"//", "/", "still the whole space"},
		{"  /  ", "/", "whole space with the padding a text field adds"},
		{"Fotos", "Fotos", "the ordinary case"},
		{" Fotos ", "Fotos", "trimmed: a trailing space would be a different folder"},
		{"/Fotos/", "Fotos", "slashes stripped: the scanner joins this onto a space URL"},
		{"gestion/empresas/Wiletics/Fotos", "gestion/empresas/Wiletics/Fotos", "nested roots are legitimate"},
		{"Album de Ana", "Album de Ana", "spaces inside a folder name are fine"},
	} {
		got, err := NormaliseScanRoot(tc.in)
		if err != nil {
			t.Errorf("NormaliseScanRoot(%q) errored: %v (%s)", tc.in, err, tc.why)
			continue
		}
		if got != tc.want {
			t.Errorf("NormaliseScanRoot(%q) = %q, want %q (%s)", tc.in, got, tc.want, tc.why)
		}
	}
}

func TestNormaliseScanRootRejects(t *testing.T) {
	// Rejected rather than cleaned. Turning "Fotos/../../etc" into something
	// plausible is how a validator becomes a false sense of safety, so these
	// have to come back as errors the API can report as 400.
	for _, in := range []string{
		"..",
		".",
		"Fotos/../secret",
		"Fotos/./here",
		"a//b",
		"Fotos\\Ana",
		"Fotos\x00",
	} {
		got, err := NormaliseScanRoot(in)
		if err == nil {
			t.Errorf("NormaliseScanRoot(%q) = %q with no error, want a rejection", in, got)
			continue
		}
		if !errors.Is(err, ErrInvalidScanRoot) {
			t.Errorf("NormaliseScanRoot(%q) error %v, want it to wrap ErrInvalidScanRoot so the API can answer 400", in, err)
		}
		// The message has to carry the value the user typed, quoted - that is
		// what turns a 400 into something actionable. Compared against the
		// quoted form, because a backslash or a NUL is escaped in the message.
		if !strings.Contains(err.Error(), strconv.Quote(in)) {
			t.Errorf("NormaliseScanRoot(%q) error %q does not quote the offending value, which is what makes it actionable", in, err)
		}
	}
}

func TestOwnerSettingsWithoutARow(t *testing.T) {
	st := openStore(t)
	// An owner who has never configured anything is not an error: the first
	// visit of the settings screen must not have to special-case a missing row.
	got, err := st.OwnerSettings(context.Background(), "alice")
	if err != nil {
		t.Fatalf("a missing row must not be an error: %v", err)
	}
	if got.ScanRoot != "" || got.LastScanAt != nil {
		t.Errorf("got %+v, want the zero value", got)
	}
}

func TestSetScanRootStoresNormalised(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()

	stored, err := st.SetScanRoot(ctx, "alice", "/Fotos/")
	if err != nil {
		t.Fatal(err)
	}
	if stored != "Fotos" {
		t.Errorf("SetScanRoot returned %q, want the normalised %q - the caller echoes this back to the user", stored, "Fotos")
	}
	got, err := st.OwnerSettings(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if got.ScanRoot != "Fotos" {
		t.Errorf("stored %q, want %q", got.ScanRoot, "Fotos")
	}

	// Per owner, not per deployment: that is the whole point of the issue.
	if _, err := st.SetScanRoot(ctx, "bob", "Camera"); err != nil {
		t.Fatal(err)
	}
	a, _ := st.OwnerSettings(ctx, "alice")
	b, _ := st.OwnerSettings(ctx, "bob")
	if a.ScanRoot != "Fotos" || b.ScanRoot != "Camera" {
		t.Errorf("alice=%q bob=%q, want Fotos and Camera: one owner's root must not move another's", a.ScanRoot, b.ScanRoot)
	}

	// Clearing it returns the owner to the default without losing the row.
	if _, err := st.SetScanRoot(ctx, "alice", "  "); err != nil {
		t.Fatal(err)
	}
	a, _ = st.OwnerSettings(ctx, "alice")
	if a.ScanRoot != "" {
		t.Errorf("after clearing, scan root is %q, want empty (unset)", a.ScanRoot)
	}
}

func TestSetScanRootRejectsInvalid(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	if _, err := st.SetScanRoot(ctx, "alice", "Fotos/../etc"); !errors.Is(err, ErrInvalidScanRoot) {
		t.Errorf("error = %v, want ErrInvalidScanRoot", err)
	}
	got, _ := st.OwnerSettings(ctx, "alice")
	if got.ScanRoot != "" {
		t.Errorf("a rejected value was stored anyway: %q", got.ScanRoot)
	}
	if _, err := st.SetScanRoot(ctx, "", "Fotos"); err == nil {
		t.Error("a scan root without an owner must fail: it would be a row nobody can read back")
	}
}

func TestMarkScannedAndScanRootAreIndependent(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	at := time.Unix(1766000000, 0)

	// Scan first, setting second: the row is created by whichever happens
	// first, and neither may wipe the other's column. Both write the same row
	// with an upsert, which is exactly where that mistake would live.
	if err := st.MarkScanned(ctx, "alice", at); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetScanRoot(ctx, "alice", "Fotos"); err != nil {
		t.Fatal(err)
	}
	got, err := st.OwnerSettings(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if got.ScanRoot != "Fotos" {
		t.Errorf("scan root = %q after a scan had created the row", got.ScanRoot)
	}
	if got.LastScanAt == nil || *got.LastScanAt != at.Unix() {
		t.Errorf("last scan = %v, want %d: saving a setting must not erase when the scan last ran", got.LastScanAt, at.Unix())
	}

	// And the other way round.
	later := at.Add(time.Hour)
	if err := st.MarkScanned(ctx, "alice", later); err != nil {
		t.Fatal(err)
	}
	got, _ = st.OwnerSettings(ctx, "alice")
	if got.ScanRoot != "Fotos" {
		t.Errorf("scan root = %q after a scan, want it untouched", got.ScanRoot)
	}
	if got.LastScanAt == nil || *got.LastScanAt != later.Unix() {
		t.Errorf("last scan = %v, want it advanced to %d", got.LastScanAt, later.Unix())
	}
	if err := st.MarkScanned(ctx, "", at); err == nil {
		t.Error("marking a scan without an owner must fail")
	}
}

func TestScanRootForFallsBackToTheDeployment(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()

	got, err := st.ScanRootFor(ctx, "alice", "Fotos")
	if err != nil {
		t.Fatal(err)
	}
	if got != "Fotos" {
		t.Errorf("unconfigured owner resolved to %q, want the deployment default %q", got, "Fotos")
	}

	if _, err := st.SetScanRoot(ctx, "alice", "Camera"); err != nil {
		t.Fatal(err)
	}
	if got, _ = st.ScanRootFor(ctx, "alice", "Fotos"); got != "Camera" {
		t.Errorf("configured owner resolved to %q, want their own %q", got, "Camera")
	}

	// The explicit whole-space value must survive the round trip: if it came
	// back as "" it would be read as unset and silently become the default,
	// which is the inverse of the bug in issue #36 and just as confusing.
	if _, err := st.SetScanRoot(ctx, "alice", WholeSpaceScanRoot); err != nil {
		t.Fatal(err)
	}
	if got, _ = st.ScanRootFor(ctx, "alice", "Fotos"); got != WholeSpaceScanRoot {
		t.Errorf("whole-space root resolved to %q, want %q", got, WholeSpaceScanRoot)
	}
}

func TestSoftDeleteOutsideRootGuards(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	now := time.Now()
	space := Space{ID: "p1", Name: "Personal", Type: "personal"}
	for i, path := range []string{
		"/dav/spaces/s$p1/Fotos/a.jpg",
		"/dav/spaces/s$p1/Camera/b.jpg",
		"/dav/spaces/s$p1/gestion/c.jpg",
	} {
		if _, _, err := st.UpsertInSpace(ctx, "alice", path, string(rune('a'+i)), path, "image", now, 100, space); err != nil {
			t.Fatal(err)
		}
	}

	// A root prefix that does not descend from the space prefix would make
	// every row "outside the root" and wipe the space. It has to be refused,
	// not executed: the caller derives both from one URL, so this can only
	// mean the caller is wrong.
	if _, err := st.SoftDeleteOutsideRoot(ctx, "alice", "/dav/spaces/s$p1/", "/dav/spaces/OTHER/Fotos/"); err == nil {
		t.Error("a root outside the space must be refused, it would retire the whole space")
	}
	if _, err := st.SoftDeleteOutsideRoot(ctx, "alice", "", "/dav/spaces/s$p1/Fotos/"); err == nil {
		t.Error("an empty space prefix must be refused")
	}
	if _, err := st.SoftDeleteOutsideRoot(ctx, "alice", "/dav/spaces/s$p1/", ""); err == nil {
		t.Error("an empty root prefix must be refused")
	}
	// None of the refusals may have touched anything.
	rows, err := st.AssetsPage(ctx, "alice", 1<<62-1, 1<<62-1, 10, false, false, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("live assets = %d after three refusals, want 3", len(rows))
	}

	// Whole space: nothing can be outside it.
	if n, err := st.SoftDeleteOutsideRoot(ctx, "alice", "/dav/spaces/s$p1/", "/dav/spaces/s$p1/"); err != nil || n != 0 {
		t.Errorf("whole-space root retired %d rows (%v), want none", n, err)
	}

	// The real job: with the root at Camera, the other two folders go.
	n, err := st.SoftDeleteOutsideRoot(ctx, "alice", "/dav/spaces/s$p1/", "/dav/spaces/s$p1/Camera/")
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("retired %d rows, want 2 (Fotos and gestion)", n)
	}
	rows, _ = st.AssetsPage(ctx, "alice", 1<<62-1, 1<<62-1, 10, false, false, "", "")
	if len(rows) != 1 || !strings.HasSuffix(rows[0].Path, "/Camera/b.jpg") {
		t.Errorf("live assets = %+v, want only the one under Camera", rows)
	}

	// Another owner's rows are not touched, even with identical paths.
	if _, _, err := st.UpsertInSpace(ctx, "bob", "/dav/spaces/s$p1/Fotos/a.jpg", "a", "/dav/spaces/s$p1/Fotos/a.jpg", "image", now, 100, space); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SoftDeleteOutsideRoot(ctx, "alice", "/dav/spaces/s$p1/", "/dav/spaces/s$p1/Camera/"); err != nil {
		t.Fatal(err)
	}
	rows, _ = st.AssetsPage(ctx, "bob", 1<<62-1, 1<<62-1, 10, false, false, "", "")
	if len(rows) != 1 {
		t.Errorf("bob has %d live assets, want 1: a purge is per owner", len(rows))
	}
}

func TestScanRootsAndIgnoredFoldersStore(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()

	roots, err := st.SetScanRoots(ctx, "alice", []string{"/Fotos/", "Familia", "Fotos"})
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 2 || roots[0] != "Fotos" || roots[1] != "Familia" {
		t.Errorf("SetScanRoots = %v, want [Fotos Familia] normalised and deduplicated", roots)
	}
	ignored, err := st.SetIgnoredFolders(ctx, "alice", []string{"Fotos/Tapiz", "/Fotos/Tapiz/", "Fotos/WhatsApp"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ignored) != 2 || ignored[0] != "Fotos/Tapiz" || ignored[1] != "Fotos/WhatsApp" {
		t.Errorf("SetIgnoredFolders = %v, want the two normalised folders", ignored)
	}

	got, err := st.OwnerSettings(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.ScanRoots) != 2 || len(got.IgnoredFolders) != 2 {
		t.Errorf("stored %+v, want both lists", got)
	}
	resolved, ign, err := st.ScanRootsFor(ctx, "alice", "Default")
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved) != 2 || resolved[0] != "Fotos" || len(ign) != 2 {
		t.Errorf("ScanRootsFor = %v / %v, want the stored lists", resolved, ign)
	}

	// The legacy single root wins when no list is configured, and storing a
	// list clears it so that the two can never disagree about what is scanned.
	if _, err := st.SetScanRoot(ctx, "alice", "Camera"); err != nil {
		t.Fatal(err)
	}
	got, _ = st.OwnerSettings(ctx, "alice")
	if got.ScanRoot != "Camera" || len(got.ScanRoots) != 0 {
		t.Errorf("after SetScanRoot: %+v, want scanRoot Camera and no list", got)
	}
	if resolved, _, _ = st.ScanRootsFor(ctx, "alice", "Default"); len(resolved) != 1 || resolved[0] != "Camera" {
		t.Errorf("ScanRootsFor = %v, want [Camera]", resolved)
	}

	// An empty list clears both and goes back to the deployment default.
	if _, err := st.SetScanRoots(ctx, "alice", nil); err != nil {
		t.Fatal(err)
	}
	got, _ = st.OwnerSettings(ctx, "alice")
	if got.ScanRoot != "" || len(got.ScanRoots) != 0 {
		t.Errorf("after clearing: %+v, want the default in charge", got)
	}
	if resolved, _, _ = st.ScanRootsFor(ctx, "alice", "Default"); len(resolved) != 1 || resolved[0] != "Default" {
		t.Errorf("ScanRootsFor = %v, want [Default]", resolved)
	}
}

func TestNormaliseFoldersListsReject(t *testing.T) {
	if _, err := NormaliseScanRoots([]string{"Fotos", ""}); !errors.Is(err, ErrInvalidScanRoot) {
		t.Errorf("an empty folder in the root list must be rejected, got %v", err)
	}
	if _, err := NormaliseScanRoots([]string{"Fotos/../etc"}); !errors.Is(err, ErrInvalidScanRoot) {
		t.Errorf("a climbing root must be rejected, got %v", err)
	}
	if _, err := NormaliseIgnoredFolders([]string{"/"}); !errors.Is(err, ErrInvalidScanRoot) {
		t.Errorf("ignoring the whole space must be rejected, got %v", err)
	}
	if _, err := NormaliseIgnoredFolders([]string{" "}); !errors.Is(err, ErrInvalidScanRoot) {
		t.Errorf("an empty ignored folder must be rejected, got %v", err)
	}
	if got, err := NormaliseScanRoots(nil); err != nil || got != nil {
		t.Errorf("NormaliseScanRoots(nil) = %v, %v, want nil", got, err)
	}
}

func TestFolderUnderAnyRoot(t *testing.T) {
	for _, tc := range []struct {
		folder string
		roots  []string
		want   bool
	}{
		{"Fotos/Tapiz", []string{"Fotos"}, true},
		{"Fotos/2024/Tapiz", []string{"Fotos", "Familia"}, true},
		{"Fotos2/Tapiz", []string{"Fotos"}, false},
		{"Fotos", []string{"Fotos"}, false},
		{"Familia/Sub", []string{"Fotos", "Familia"}, true},
		{"Camera/Sub", []string{"/"}, true},
		{"Camera/Sub", []string{""}, true},
		{"Camera/Sub", []string{"Fotos"}, false},
	} {
		if got := FolderUnderAnyRoot(tc.folder, tc.roots); got != tc.want {
			t.Errorf("FolderUnderAnyRoot(%q, %v) = %v, want %v", tc.folder, tc.roots, got, tc.want)
		}
	}
}

func TestSoftDeleteOutsideRootsKeepsAnyRoot(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	now := time.Now()
	space := Space{ID: "p1", Name: "Personal", Type: "personal"}
	for i, path := range []string{
		"/dav/spaces/s$p1/Fotos/a.jpg",
		"/dav/spaces/s$p1/Familia/b.jpg",
		"/dav/spaces/s$p1/gestion/c.jpg",
	} {
		if _, _, err := st.UpsertInSpace(ctx, "alice", path, string(rune('a'+i)), path, "image", now, 100, space); err != nil {
			t.Fatal(err)
		}
	}
	n, err := st.SoftDeleteOutsideRoots(ctx, "alice", "/dav/spaces/s$p1/", []string{
		"/dav/spaces/s$p1/Fotos/", "/dav/spaces/s$p1/Familia/",
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("retired %d rows, want 1 (gestion)", n)
	}
	rows, err := st.AssetsPage(ctx, "alice", 1<<62-1, 1<<62-1, 10, false, false, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Errorf("live assets = %d, want 2 (Fotos and Familia)", len(rows))
	}
	// A bad prefix in the list refuses the whole operation.
	if _, err := st.SoftDeleteOutsideRoots(ctx, "alice", "/dav/spaces/s$p1/", []string{"/dav/spaces/s$p1/Fotos/", "/other/X/"}); err == nil {
		t.Error("a root prefix outside the space must be refused")
	}
	if _, err := st.SoftDeleteOutsideRoots(ctx, "alice", "/dav/spaces/s$p1/", nil); err == nil {
		t.Error("an empty root list must be refused")
	}
}

func TestSoftDeleteExceptPrefixes(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	now := time.Now()
	space := Space{ID: "p1", Name: "Personal", Type: "personal"}
	for i, path := range []string{
		"/dav/spaces/s$p1/Fotos/a.jpg",
		"/dav/spaces/s$p1/Fotos/old.jpg",
		"/dav/spaces/s$p1/Familia/b.jpg",
		"/dav/spaces/s$p1/Camera/c.jpg",
	} {
		if _, _, err := st.UpsertInSpace(ctx, "alice", path, "e"+string(rune('0'+i)), path, "image", now, 100, space); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{"/dav/spaces/s$p1/Fotos/a.jpg": true, "/dav/spaces/s$p1/Familia/b.jpg": true}
	n, err := st.SoftDeleteExceptPrefixes(ctx, "alice", []string{"/dav/spaces/s$p1/Fotos/", "/dav/spaces/s$p1/Familia/"}, seen)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("retired %d rows, want 1 (Fotos/old.jpg)", n)
	}
	rows, _ := st.AssetsPage(ctx, "alice", 1<<62-1, 1<<62-1, 10, false, false, "", "")
	if len(rows) != 3 {
		t.Errorf("live assets = %d, want 3: Camera is outside every scanned prefix", len(rows))
	}
}
