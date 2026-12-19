package store

// The timezone a photo was taken in belongs to the photo, not to the server
// that indexed it nor to the device looking at it (issue #113).

import (
	"context"
	"testing"
	"time"
)

func ptr[T any](v T) *T { return &v }

// TestSaveExifStoresTheOffsetWithTheInstant pins that the offset is persisted
// and read back as the tri-state it is: a value, or absent, never zero
// standing in for unknown.
func TestSaveExifStoresTheOffsetWithTheInstant(t *testing.T) {
	st, ctx := openStore(t), context.Background()
	owner := "user-a"

	id, _, err := st.UpsertByETag(ctx, owner, "/dav/spaces/x/Fotos/a.jpg", "e1", "a.jpg", "image", time.Unix(1_700_000_000, 0), 100)
	if err != nil {
		t.Fatal(err)
	}

	taken := time.Date(2026, 8, 14, 11, 22, 33, 0, time.FixedZone("UTC+09:00", 9*3600))
	if err := st.SaveExif(ctx, id, ExifResult{TakenAt: &taken, TakenOffset: ptr(9 * 3600)}); err != nil {
		t.Fatal(err)
	}

	a, err := st.AssetByID(ctx, owner, id)
	if err != nil {
		t.Fatal(err)
	}
	if a.TakenAt != taken.Unix() {
		t.Errorf("takenAt = %d, want %d", a.TakenAt, taken.Unix())
	}
	if a.TakenOffset == nil || *a.TakenOffset != 9*3600 {
		t.Fatalf("takenOffset = %v, want 32400", a.TakenOffset)
	}

	// UTC is a real offset and has to survive as one: storing it as NULL would
	// turn "taken in Greenwich" into "nobody knows".
	if err := st.SaveExif(ctx, id, ExifResult{TakenAt: &taken, TakenOffset: ptr(0)}); err != nil {
		t.Fatal(err)
	}
	if a, _ = st.AssetByID(ctx, owner, id); a.TakenOffset == nil || *a.TakenOffset != 0 {
		t.Errorf("takenOffset = %v, want 0 kept as a value", a.TakenOffset)
	}

	// And a re-read that finds no offset clears the old one, so a photo whose
	// EXIF was repaired stops claiming a zone it no longer has.
	if err := st.SaveExif(ctx, id, ExifResult{TakenAt: &taken}); err != nil {
		t.Fatal(err)
	}
	if a, _ = st.AssetByID(ctx, owner, id); a.TakenOffset != nil {
		t.Errorf("takenOffset = %v, want nil after a re-read without one", *a.TakenOffset)
	}
}

// TestSaveExifKeepsTheOffsetOutOfUnrelatedWrites: the offset only means
// anything next to the instant it describes, so a SaveExif that carries no
// timestamp (the worker read the camera but not the date) must not touch it.
func TestSaveExifKeepsTheOffsetOutOfUnrelatedWrites(t *testing.T) {
	st, ctx := openStore(t), context.Background()
	owner := "user-a"
	id, _, err := st.UpsertByETag(ctx, owner, "/dav/spaces/x/Fotos/a.jpg", "e1", "a.jpg", "image", time.Unix(1_700_000_000, 0), 100)
	if err != nil {
		t.Fatal(err)
	}

	taken := time.Date(2026, 8, 14, 11, 22, 33, 0, time.FixedZone("UTC+09:00", 9*3600))
	if err := st.SaveExif(ctx, id, ExifResult{TakenAt: &taken, TakenOffset: ptr(9 * 3600)}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveExif(ctx, id, ExifResult{Camera: "Go TestCam"}); err != nil {
		t.Fatal(err)
	}

	a, err := st.AssetByID(ctx, owner, id)
	if err != nil {
		t.Fatal(err)
	}
	if a.TakenOffset == nil || *a.TakenOffset != 9*3600 {
		t.Errorf("takenOffset = %v, want 32400 untouched: the timestamp was not rewritten either", a.TakenOffset)
	}
	if a.TakenAt != taken.Unix() {
		t.Errorf("takenAt = %d, want %d untouched", a.TakenAt, taken.Unix())
	}
}

func TestWallClock(t *testing.T) {
	// 2026-08-14T02:22:33Z is 11:22:33 in Tokyo and 04:22:33 in Madrid.
	const instant = 1786674153
	madrid := time.FixedZone("CEST", 2*3600)

	t.Run("the camera's zone wins over the viewer's", func(t *testing.T) {
		got := wallClock(instant, ptr(9*3600), madrid)
		if want := "2026-08-14 11:22:33"; got.Format("2006-01-02 15:04:05") != want {
			t.Errorf("= %s, want %s", got.Format("2006-01-02 15:04:05"), want)
		}
	})

	t.Run("without an offset the viewer's zone is all there is", func(t *testing.T) {
		got := wallClock(instant, nil, madrid)
		if want := "2026-08-14 04:22:33"; got.Format("2006-01-02 15:04:05") != want {
			t.Errorf("= %s, want %s", got.Format("2006-01-02 15:04:05"), want)
		}
	})

	t.Run("a nil fallback is UTC, not the process timezone", func(t *testing.T) {
		got := wallClock(instant, nil, nil)
		if want := "2026-08-14 02:22:33"; got.Format("2006-01-02 15:04:05") != want {
			t.Errorf("= %s, want %s", got.Format("2006-01-02 15:04:05"), want)
		}
	})

	t.Run("an offset of zero is UTC and not 'unknown'", func(t *testing.T) {
		got := wallClock(instant, ptr(0), madrid)
		if want := "2026-08-14 02:22:33"; got.Format("2006-01-02 15:04:05") != want {
			t.Errorf("= %s, want %s", got.Format("2006-01-02 15:04:05"), want)
		}
	})
}

// TestCalendarCountsTheOffsetOfEachPhoto is the user-visible half: the
// scrubber has to agree with itself from any device for the photos that carry
// their own zone.
func TestCalendarCountsTheOffsetOfEachPhoto(t *testing.T) {
	st, ctx := openStore(t), context.Background()
	owner := "user-a"

	// 00:30 on 1 August in Tokyo (+09:00) is 15:30 on 31 July in UTC: counting
	// this one in anybody else's zone files it under July.
	taken := time.Date(2026, 8, 1, 0, 30, 0, 0, time.FixedZone("UTC+09:00", 9*3600))
	id, _, err := st.UpsertByETag(ctx, owner, "/dav/spaces/x/Fotos/tokyo.jpg", "e1", "tokyo.jpg", "image", taken, 100)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveExif(ctx, id, ExifResult{TakenAt: &taken, TakenOffset: ptr(9 * 3600)}); err != nil {
		t.Fatal(err)
	}

	// The same instant, from a camera that recorded no offset: this one is a
	// guess and therefore does follow the viewer.
	id2, _, err := st.UpsertByETag(ctx, owner, "/dav/spaces/x/Fotos/noidea.jpg", "e2", "noidea.jpg", "image", taken, 100)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveExif(ctx, id2, ExifResult{TakenAt: &taken}); err != nil {
		t.Fatal(err)
	}

	count := func(loc *time.Location, year, month int) int64 {
		t.Helper()
		years, err := st.Calendar(ctx, owner, loc)
		if err != nil {
			t.Fatal(err)
		}
		for _, y := range years {
			if y.Year != year {
				continue
			}
			for _, m := range y.Months {
				if m.Month == month {
					return m.Count
				}
			}
		}
		return 0
	}

	for _, loc := range []*time.Location{time.UTC, time.FixedZone("CEST", 2*3600), time.FixedZone("far", -11*3600)} {
		if got := count(loc, 2026, 8); got != 1 {
			t.Errorf("viewer %v: August 2026 has %d photos, want 1 (the Tokyo one, wherever it is read from)", loc, got)
		}
	}
	// And the undated one moves with the viewer, which is the old behaviour
	// and the only thing left to do for a photo with no zone.
	if got := count(time.UTC, 2026, 7); got != 1 {
		t.Errorf("UTC viewer: July 2026 has %d photos, want 1 (the one with no offset)", got)
	}
	if got := count(time.FixedZone("UTC+09:00", 9*3600), 2026, 8); got != 2 {
		t.Errorf("Tokyo viewer: August 2026 has %d photos, want 2 (both agree there)", got)
	}
}

// TestOnThisDayUsesTheOffsetOfEachPhoto: an anniversary is the day the
// photographer lived, and the SQL prefilter has to be wide enough to find it.
func TestOnThisDayUsesTheOffsetOfEachPhoto(t *testing.T) {
	st, ctx := openStore(t), context.Background()
	owner := "user-a"

	// Taken at 00:30 on 14 August 2024 in Kiritimati (+14:00), which in UTC is
	// 10:30 on 13 August: the prefilter searches around the 14th and this row
	// is stored under the 13th, so only the ±1 day widening finds it.
	taken := time.Date(2024, 8, 14, 0, 30, 0, 0, time.FixedZone("UTC+14:00", 14*3600))
	id, _, err := st.UpsertByETag(ctx, owner, "/dav/spaces/x/Fotos/far.jpg", "e1", "far.jpg", "image", taken, 100)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveExif(ctx, id, ExifResult{TakenAt: &taken, TakenOffset: ptr(14 * 3600)}); err != nil {
		t.Fatal(err)
	}

	// "Today" is 14 August 2026 for a viewer in Madrid, where that photo's UTC
	// timestamp reads as the 13th.
	now := time.Date(2026, 8, 14, 10, 0, 0, 0, time.FixedZone("CEST", 2*3600))
	list, err := st.OnThisDay(ctx, owner, now, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("got %d photos, want 1: the anniversary is the day the camera recorded, not the viewer's reading of the UTC instant", len(list))
	}
	if list[0].TakenOffset == nil || *list[0].TakenOffset != 14*3600 {
		t.Errorf("offset = %v, want 50400 carried through to the client", list[0].TakenOffset)
	}
}

// TestMigration006RequeuesPhotosAlreadyIndexed is the half that matters on an
// installation that is not empty: adding the column does nothing for the
// photos that are already there, they have to be read again for their offset
// to ever be filled in. Without this, #113 would only fix photos imported
// after the upgrade, which is nobody's library.
func TestMigration006RequeuesPhotosAlreadyIndexed(t *testing.T) {
	path := t.TempDir() + "/memories.db"
	execFixture(t, path, liveSchemaSQL)
	execFixture(t, path, `
		INSERT INTO assets (path, etag, filename, media_type, taken_at, exif_done) VALUES
			('/dav/x/done.jpg','e1','done.jpg','image',1700000000,1),
			('/dav/x/gone.jpg','e2','gone.jpg','image',1700000000,1),
			('/dav/x/clip.mp4','e3','clip.mp4','video',1700000000,1);
		UPDATE assets SET deleted_at = 1700000000 WHERE path = '/dav/x/gone.jpg';`)

	st, err := Open(path)
	if err != nil {
		t.Fatalf("migrating the old database: %v", err)
	}
	defer func() { _ = st.Close() }()

	pending := func(path string) int {
		t.Helper()
		var v int
		row := st.db.QueryRowContext(context.Background(), `SELECT exif_done FROM assets WHERE path = ?`, path)
		if err := row.Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if got := pending("/dav/x/done.jpg"); got != 0 {
		t.Errorf("a live photo has exif_done=%d, want 0: it needs another pass to get its offset", got)
	}
	// A deleted row and a video are not worth re-reading: the worker only
	// processes live images, so queueing them would be a backlog that never
	// drains and a stats figure that never reaches zero.
	if got := pending("/dav/x/gone.jpg"); got != 1 {
		t.Errorf("a deleted photo has exif_done=%d, want 1 left alone", got)
	}
	if got := pending("/dav/x/clip.mp4"); got != 1 {
		t.Errorf("a video has exif_done=%d, want 1 left alone", got)
	}
}

// TestMigration006QueuesTheBackfill: adding the column is useless on its own,
// every photo already indexed has to be read again to fill it in.
func TestMigration006QueuesTheBackfill(t *testing.T) {
	st, ctx := openStore(t), context.Background()
	owner := "user-a"
	id, _, err := st.UpsertByETag(ctx, owner, "/dav/spaces/x/Fotos/a.jpg", "e1", "a.jpg", "image", time.Unix(1_700_000_000, 0), 100)
	if err != nil {
		t.Fatal(err)
	}
	taken := time.Unix(1_700_000_000, 0)
	if err := st.SaveExif(ctx, id, ExifResult{TakenAt: &taken}); err != nil {
		t.Fatal(err)
	}

	// A fresh database is already at the last version, so what is checked here
	// is the statement itself: the column exists, is nullable, and defaults to
	// unknown rather than to UTC.
	a, err := st.AssetByID(ctx, owner, id)
	if err != nil {
		t.Fatal(err)
	}
	if a.TakenOffset != nil {
		t.Errorf("a row written without an offset reads as %v, want nil", *a.TakenOffset)
	}

	var nullable, dflt any
	row := st.db.QueryRowContext(ctx, `SELECT "notnull", dflt_value FROM pragma_table_info('assets') WHERE name = 'taken_offset'`)
	if err := row.Scan(&nullable, &dflt); err != nil {
		t.Fatalf("column taken_offset missing: %v", err)
	}
	if nullable != int64(0) || dflt != nil {
		t.Errorf("taken_offset is notnull=%v default=%v, want nullable with no default: unknown has to stay distinct from UTC", nullable, dflt)
	}
}
