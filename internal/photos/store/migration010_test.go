package store

import (
	"context"
	"testing"
)

// TestMigration010RequeuesOnlyUnreadPhotos: the rows the old worker could not
// parse (no camera, no location) go back to the queue; photos that were read,
// deleted rows and videos stay as they are.
func TestMigration010RequeuesOnlyUnreadPhotos(t *testing.T) {
	path := t.TempDir() + "/memories.db"
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.ExecContext(context.Background(), `
		INSERT INTO assets (owner, path, etag, filename, media_type, taken_at, exif_done, camera, lat, lon) VALUES
			('u','/dav/x/huawei.jpg','e1','huawei.jpg','image',1700000000,1,NULL,NULL,NULL),
			('u','/dav/x/empty.jpg','e2','empty.jpg','image',1700000000,1,'',NULL,NULL),
			('u','/dav/x/cam.jpg','e3','cam.jpg','image',1700000000,1,'Canon EOS',NULL,NULL),
			('u','/dav/x/geo.jpg','e4','geo.jpg','image',1700000000,1,NULL,39.5,-0.4),
			('u','/dav/x/gone.jpg','e5','gone.jpg','image',1700000000,1,NULL,NULL,NULL),
			('u','/dav/x/clip.mp4','e6','clip.mp4','video',1700000000,1,NULL,NULL,NULL);
		UPDATE assets SET deleted_at = 1700000000 WHERE path = '/dav/x/gone.jpg';
		PRAGMA user_version = 9;`); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	// Reopening runs 010 alone, on a database that was at 009.
	st, err = Open(path)
	if err != nil {
		t.Fatalf("migrating: %v", err)
	}
	defer func() { _ = st.Close() }()
	want := map[string]int{
		"/dav/x/huawei.jpg": 0, "/dav/x/empty.jpg": 0,
		"/dav/x/cam.jpg": 1, "/dav/x/geo.jpg": 1, "/dav/x/gone.jpg": 1, "/dav/x/clip.mp4": 1,
	}
	for p, w := range want {
		var v int
		if err := st.db.QueryRowContext(context.Background(), `SELECT exif_done FROM assets WHERE path = ?`, p).Scan(&v); err != nil {
			t.Fatal(err)
		}
		if v != w {
			t.Errorf("%s exif_done = %d, want %d", p, v, w)
		}
	}
}
