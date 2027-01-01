package store

import (
	"context"
	"testing"
)

// TestMigration011RequeuesDNGAndNULCameras: unread rows and NUL-padded camera
// names go back to the queue (#220); a clean camera stays read.
func TestMigration011RequeuesDNGAndNULCameras(t *testing.T) {
	path := t.TempDir() + "/memories.db"
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.ExecContext(context.Background(), `
		INSERT INTO assets (owner, path, etag, filename, media_type, taken_at, exif_done, camera) VALUES
			('u','/dav/x/a.dng','e1','a.dng','image',1700000000,1,NULL),
			('u','/dav/x/dji.jpg','e2','dji.jpg','image',1700000000,1,'DJI'||char(0)||char(0)||' FC3582'),
			('u','/dav/x/ok.jpg','e3','ok.jpg','image',1700000000,1,'Canon EOS');
		PRAGMA user_version = 10;`); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	for p, want := range map[string]int{"/dav/x/a.dng": 0, "/dav/x/dji.jpg": 0, "/dav/x/ok.jpg": 1} {
		var v int
		if err := st.db.QueryRowContext(context.Background(), `SELECT exif_done FROM assets WHERE path = ?`, p).Scan(&v); err != nil {
			t.Fatal(err)
		}
		if v != want {
			t.Errorf("%s exif_done = %d, want %d", p, v, want)
		}
	}
}
