package photos

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/common/auth"
	"github.com/gnacho/ocapps/internal/common/config"
)

// moduleWithLog is newSpacesModule with the logs captured, so a test can
// assert on what an operator would actually see.
func moduleWithLog(t *testing.T, url string, pcfg config.PhotosConfig) (*Module, *bytes.Buffer) {
	t.Helper()
	if pcfg.ScanEvery == 0 {
		pcfg.ScanEvery = time.Hour
	}
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	m, err := New(testConfig(config.Common{OpenCloudURL: url, PhotosDataDir: t.TempDir()}, pcfg), logger, nil)
	if err != nil {
		t.Fatal(err)
	}
	return m, &logs
}

// retirementLine is the log line about retiring rows, or "" when the scan did
// not emit one. Matching the whole buffer would be a looser test than it
// looks: the fake server cannot serve byte ranges, so every scan also logs an
// unrelated "exif failed" warning.
func retirementLine(logs string) string {
	for _, l := range strings.Split(logs, "\n") {
		if strings.Contains(l, "rows outside the scan root retired") {
			return l
		}
	}
	return ""
}

// #157: narrowing the scan root retires everything indexed under the previous
// one. That is deliberate (see SoftDeleteOutsideRoot), but on
// drive.domatix.cloud it quietly took 11.472 of 11.486 rows with it, and the
// only trace was an INFO line among the per-space INFO lines of a normal scan.
// The library looked broken for three days and the search started in the
// Android client.
//
// The event has to be findable with `journalctl -p warning`.
func TestRetiringTheOldLibraryWarns(t *testing.T) {
	srv := fakeTwoFolderOpenCloud(t)
	m, logs := moduleWithLog(t, srv.URL, config.PhotosConfig{ScanRoot: "Fotos"})
	ctx := context.Background()
	m.reg.Touch(ctx, &auth.User{ID: "user-1"}, auth.Credential{Bearer: "tok"})

	// A healthy scan retires nothing and must stay quiet: a warning on every
	// scan is a warning nobody reads.
	m.sched.scanOne(ctx, "user-1")
	if l := retirementLine(logs.String()); l != "" {
		t.Fatalf("an ordinary scan reported a retirement: %s", l)
	}

	logs.Reset()
	if _, err := m.st.SetScanRoot(ctx, "user-1", "Camera"); err != nil {
		t.Fatal(err)
	}
	m.sched.scanOne(ctx, "user-1")

	out := retirementLine(logs.String())
	if out == "" {
		t.Fatalf("no retirement line at all: %s", logs.String())
	}
	if !strings.Contains(out, "level=WARN") {
		t.Errorf("the library going dark is logged below WARN, so -p warning misses it: %s", out)
	}
	// The three facts that turn the line into a diagnosis: which setting did
	// it, how much went, and how much is left.
	for _, want := range []string{"roots=[Camera]", "removed=1", "remaining=1"} {
		if !strings.Contains(out, want) {
			t.Errorf("the warning does not state %q: %s", want, out)
		}
	}
}

// Widening the root back brings the rows back, so the warning must not fire on
// the way back: nothing is being lost there.
func TestWideningTheRootDoesNotWarn(t *testing.T) {
	srv := fakeTwoFolderOpenCloud(t)
	m, logs := moduleWithLog(t, srv.URL, config.PhotosConfig{ScanRoot: "Fotos"})
	ctx := context.Background()
	m.reg.Touch(ctx, &auth.User{ID: "user-1"}, auth.Credential{Bearer: "tok"})
	m.sched.scanOne(ctx, "user-1")

	if _, err := m.st.SetScanRoot(ctx, "user-1", "/"); err != nil {
		t.Fatal(err)
	}
	logs.Reset()
	m.sched.scanOne(ctx, "user-1")

	if l := retirementLine(logs.String()); l != "" {
		t.Errorf("widening the root retired rows, which would be a wipe: %s", l)
	}
}
