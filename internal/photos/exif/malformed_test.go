package exif

import (
	"bytes"
	"context"
	"encoding/binary"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	"github.com/rwcarlsen/goexif/exif"

	"github.com/gnacho/ocapps/internal/common/webdav"
	"github.com/gnacho/ocapps/internal/photos/store"
)

// malformedTIFF builds a TIFF with one IFD of n equal entries, padded to size bytes.
func malformedTIFF(n int, typ uint16, count, offset, next uint32, size int) []byte {
	b := []byte("II*\x00\x08\x00\x00\x00")
	b = binary.LittleEndian.AppendUint16(b, uint16(n))
	for range n {
		b = binary.LittleEndian.AppendUint16(b, 0x829A)
		b = binary.LittleEndian.AppendUint16(b, typ)
		b = binary.LittleEndian.AppendUint32(b, count)
		b = binary.LittleEndian.AppendUint32(b, offset)
	}
	b = binary.LittleEndian.AppendUint32(b, next)
	return append(b, make([]byte, max(0, size-len(b)))...)
}

// twoDirs is a TIFF whose two empty IFDs point at each other.
func twoDirs() []byte {
	b := []byte("II*\x00\x08\x00\x00\x00")
	b = append(b, 0, 0, 14, 0, 0, 0)
	return append(b, 0, 0, 8, 0, 0, 0)
}

// TestWorkerSurvivesMalformedMetadata: a photo with broken metadata is skipped
// and the next one is still processed, with memory in proportion to the file.
func TestWorkerSurvivesMalformedMetadata(t *testing.T) {
	cases := map[string][]byte{
		"length that overflows 32 bits": malformedTIFF(1, 5, 1<<29+1, 8, 0, 64),
		"entries sharing their value":   malformedTIFF(300, 1, 200000, 0, 0, rangeBytes),
		"directories in a loop":         twoDirs(),
		"no directory":                  []byte("II*\x00\x00\x00\x00\x00"),
		"segment shorter than its size": {0xFF, 0xE1, 0x00, 0x01},
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write(body)
			}))
			defer srv.Close()
			st, err := store.Open(t.TempDir() + "/photos.db")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = st.Close() }()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if _, _, err := st.UpsertByETag(ctx, "alice", "/a.jpg", "e1", "a.jpg", "image", time.Now(), int64(len(body))); err != nil {
				t.Fatal(err)
			}

			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			if err := NewWorker(st, slog.New(slog.DiscardHandler)).Run(ctx, "alice", webdav.NewBearer(srv.URL, "t")); err != nil {
				t.Fatal(err)
			}
			runtime.ReadMemStats(&after)
			if mb := (after.TotalAlloc - before.TotalAlloc) >> 20; mb > 64 {
				t.Errorf("allocated %d MB for a file of %d bytes", mb, len(body))
			}
			if left, err := st.PendingExif(ctx, "alice", 10); err != nil || len(left) != 0 {
				t.Errorf("pending = %d, err = %v: the photo would be retried forever", len(left), err)
			}
		})
	}
}

// FuzzDecode: whatever the file says, reading its metadata must not panic.
func FuzzDecode(f *testing.F) {
	f.Add(malformedTIFF(3, 2, 8, 8, 0, 0))
	f.Add(twoDirs())
	f.Add([]byte("II*\x00\x00\x00\x00\x00"))
	f.Add([]byte{0xFF, 0xE1, 0x00, 0x01})
	f.Fuzz(func(t *testing.T, b []byte) {
		if x, err := exif.Decode(bytes.NewReader(b)); err == nil {
			parseExif(x, &store.ExifResult{})
		}
	})
}
