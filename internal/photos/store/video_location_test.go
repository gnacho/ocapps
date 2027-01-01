package store

import (
	"context"
	"testing"
	"time"
)

// TestMigration009RequeuesVideosWithoutPosition: the worker never read videos,
// so a database adopted from the legacy schema can have videos marked as
// processed with no position. 009 queues exactly those again (#219): live
// videos without a position, not the deleted ones, not the ones that already
// have a position, not the photos.
func TestMigration009RequeuesVideosWithoutPosition(t *testing.T) {
	path := t.TempDir() + "/memories.db"
	execFixture(t, path, liveSchemaSQL)
	execFixture(t, path, `
		INSERT INTO assets (path, etag, filename, media_type, taken_at, exif_done, lat, lon) VALUES
			('/dav/x/clip.mp4','e1','clip.mp4','video',1700000000,1,NULL,NULL),
			('/dav/x/gone.mp4','e2','gone.mp4','video',1700000000,1,NULL,NULL),
			('/dav/x/geo.mp4','e3','geo.mp4','video',1700000000,1,39.5,-0.4);
		UPDATE assets SET deleted_at = 1700000000 WHERE path = '/dav/x/gone.mp4';`)

	st, err := Open(path)
	if err != nil {
		t.Fatalf("migrating the old database: %v", err)
	}
	defer func() { _ = st.Close() }()

	for path, want := range map[string]int{
		"/dav/x/clip.mp4": 0,
		"/dav/x/gone.mp4": 1,
		"/dav/x/geo.mp4":  1,
	} {
		var got int
		if err := st.db.QueryRow(`SELECT exif_done FROM assets WHERE path = ?`, path).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s: exif_done=%d, want %d", path, got, want)
		}
	}
}

// TestPendingExifIncludesVideos: the worker queue carries the videos, with
// their size (the box walk needs it to find a moov at the end of the file).
func TestPendingExifIncludesVideos(t *testing.T) {
	st, ctx := openStore(t), context.Background()
	id, _, err := st.UpsertByETag(ctx, "u", "/dav/spaces/x/VID_1.mp4", "e1", "VID_1.mp4", "video", time.Unix(1_700_000_000, 0), 12345)
	if err != nil {
		t.Fatal(err)
	}
	batch, err := st.PendingExif(ctx, "u", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(batch) != 1 || batch[0].ID != id || batch[0].MediaType != "video" || batch[0].Size != 12345 {
		t.Fatalf("PendingExif = %+v, want the video with its size", batch)
	}

	lat, lon := 39.5086, -0.4058
	if err := st.SaveVideoLocation(ctx, id, &lat, &lon); err != nil {
		t.Fatal(err)
	}
	a, err := st.AssetByID(ctx, "u", id)
	if err != nil {
		t.Fatal(err)
	}
	if !a.ExifDone || a.Lat == nil || *a.Lat != lat || a.Lon == nil || *a.Lon != lon {
		t.Errorf("after SaveVideoLocation: done=%v lat=%v lon=%v", a.ExifDone, a.Lat, a.Lon)
	}
	if batch, _ := st.PendingExif(ctx, "u", 10); len(batch) != 0 {
		t.Errorf("the processed video is still pending: %+v", batch)
	}
}
