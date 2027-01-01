package exif

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gnacho/ocapps/internal/common/webdav"
)

// rangeServer serves data honouring the requested byte range, as OpenCloud does,
// and records every Range header.
func rangeServer(t *testing.T, data []byte) (*webdav.Client, *[]string) {
	t.Helper()
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := r.Header.Get("Range")
		seen = append(seen, rng)
		var a, b int64
		if _, err := fmt.Sscanf(rng, "bytes=%d-%d", &a, &b); err != nil || a >= int64(len(data)) {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		if b >= int64(len(data)) {
			b = int64(len(data)) - 1
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, len(data)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(data[a : b+1])
	}))
	t.Cleanup(srv.Close)
	return webdav.New(srv.URL, "u", "t"), &seen
}

// TestHuaweiZeroLengthTagKeepsGPS: Huawei phones write a zero-length tag in the
// Exif sub-IFD. goexif then returns IFD0 and GPS with a non-critical error, and
// the worker used to drop everything (about 6000 photos without location).
func TestHuaweiZeroLengthTagKeepsGPS(t *testing.T) {
	ifd0 := []tifTag{
		{0x010F, 2, ascii("HUAWEI"), -1},
		{0x0110, 2, ascii("ELE-L29"), -1},
		{0x8769, 4, nil, 1},
		{0x8825, 4, nil, 2},
	}
	exifIfd := []tifTag{
		{0x8827, 3, u16(100), -1},
		{0x9286, 2, []byte{}, -1}, // UserComment with count 0
	}
	gps := []tifTag{
		{0x0001, 2, ascii("N"), -1},
		{0x0002, 5, rat3(36, 25, 54), -1},
		{0x0003, 2, ascii("E"), -1},
		{0x0004, 5, rat3(25, 25, 29), -1},
	}
	jpeg := append([]byte{0xFF, 0xD8}, app1Exif(buildTiff(ifd0, exifIfd, gps))...)
	jpeg = append(jpeg, 0xFF, 0xD9)

	dav, _ := rangeServer(t, jpeg)
	st, id := storeWithAsset(t, "/fotos/huawei.jpg", int64(len(jpeg)))
	w := NewWorker(st, slog.New(slog.DiscardHandler))
	if err := w.processOne(context.Background(), dav, id, "/fotos/huawei.jpg"); err != nil {
		t.Fatalf("processOne: %v", err)
	}
	a, err := st.AssetByID(context.Background(), "u", id)
	if err != nil {
		t.Fatal(err)
	}
	if a.Lat == nil || a.Lon == nil {
		t.Fatal("GPS dropped because the Exif sub-IFD had a zero-length tag")
	}
	if *a.Lat < 36.4 || *a.Lat > 36.5 || *a.Lon < 25.4 || *a.Lon > 25.5 {
		t.Errorf("GPS = %v,%v, want about 36.43,25.42", *a.Lat, *a.Lon)
	}
	if a.Camera == "" {
		t.Error("camera dropped")
	}
}

// TestHEICExifFromItemTable: a HEIC followed by data heic.RawExif cannot walk
// (OnePlus appends a non-box trailer) and larger than the first range. The Exif
// item is located through iinf/iloc in the 256 KB prefix, with no escalation.
func TestHEICExifFromItemTable(t *testing.T) {
	data := append(buildHEIC(t), bytes.Repeat([]byte{0xCD, 0xCC, 0x8C, 0x3F}, 1<<19)...)
	dav, seen := rangeServer(t, data)
	st, id := storeWithAsset(t, "/fotos/op.heic", int64(len(data)))
	w := NewWorker(st, slog.New(slog.DiscardHandler))
	if err := w.processOne(context.Background(), dav, id, "/fotos/op.heic"); err != nil {
		t.Fatalf("processOne: %v", err)
	}
	a, err := st.AssetByID(context.Background(), "u", id)
	if err != nil {
		t.Fatal(err)
	}
	if a.Lat == nil || a.Lon == nil {
		t.Fatal("GPS missing from a HEIC with a trailer")
	}
	if len(*seen) != 1 {
		t.Errorf("ranges requested = %v, want only the first prefix", *seen)
	}
}

// TestHEIFExtentBeyondThePrefix: a version 1 iloc whose Exif item lies past the
// prefix still yields its offset and length.
func TestHEIFExtentBeyondThePrefix(t *testing.T) {
	box := func(typ string, payload []byte) []byte {
		b := make([]byte, 8, 8+len(payload))
		binary.BigEndian.PutUint32(b, uint32(8+len(payload)))
		copy(b[4:], typ)
		return append(b, payload...)
	}
	infe := box("infe", append([]byte{2, 0, 0, 0, 0, 7, 0, 0}, []byte("Exif\x00")...))
	iinf := box("iinf", append([]byte{0, 0, 0, 0, 0, 1}, infe...))
	// v1, offset_size 4, length_size 4, base 0, index 0; one item id 7, method 0,
	// dref 0, one extent at 5 MB, 900 bytes.
	iloc := box("iloc", []byte{1, 0, 0, 0, 0x44, 0x00, 0, 1, 0, 7, 0, 0, 0, 0, 0, 1,
		0x00, 0x50, 0x00, 0x00, 0, 0, 0x03, 0x84})
	meta := box("meta", append(append([]byte{0, 0, 0, 0}, iinf...), iloc...))
	file := append(box("ftyp", []byte("heic\x00\x00\x00\x00")), meta...)
	off, n, ok, err := heifExifExtent(file)
	if err != nil || !ok || off != 5<<20 || n != 900 {
		t.Fatalf("extent = %d,%d ok=%v err=%v, want 5242880,900", off, n, ok, err)
	}
}
