package exif

import (
	"context"
	"encoding/binary"
	"log/slog"
	"testing"
)

// TestDNGWithTagsPastThePrefix: an IFD0 value (Artist) that lives at the end of a
// 35 MB DNG made goexif fail the whole decode on the 256 KB prefix (#220).
func TestDNGWithTagsPastThePrefix(t *testing.T) {
	tiff := buildTiff([]tifTag{
		{0x010F, 2, ascii("Canon"), -1},
		{0x0110, 2, ascii("Canon EOS 6D Mark II"), -1},
		{0x013B, 2, ascii("Someone Long Name"), -1},
	})
	// Point the Artist value 35 MB away, past anything downloaded.
	n := int(binary.LittleEndian.Uint16(tiff[8:]))
	for i := range n {
		e := 10 + 12*i
		if binary.LittleEndian.Uint16(tiff[e:]) == 0x013B {
			binary.LittleEndian.PutUint32(tiff[e+8:], 35<<20)
		}
	}
	dav, _ := rangeServer(t, tiff)
	st, id := storeWithAsset(t, "/fotos/a.dng", int64(len(tiff)))
	w := NewWorker(st, slog.New(slog.DiscardHandler))
	if err := w.processOne(context.Background(), dav, id, "/fotos/a.dng"); err != nil {
		t.Fatalf("processOne: %v", err)
	}
	a, err := st.AssetByID(context.Background(), "u", id)
	if err != nil {
		t.Fatal(err)
	}
	if a.Camera != "Canon Canon EOS 6D Mark II" {
		t.Errorf("camera = %q, want the model read from the first bytes", a.Camera)
	}
}

func TestClampTIFFLeavesOtherDataAlone(t *testing.T) {
	if _, ok := clampTIFF([]byte("\xff\xd8\xff\xe1 not a tiff")); ok {
		t.Error("a JPEG must not be rewritten")
	}
	tiff := buildTiff([]tifTag{{0x0110, 2, ascii("TestCam"), -1}})
	if _, ok := clampTIFF(tiff); ok {
		t.Error("a TIFF with every value in range must not be rewritten")
	}
}

// TestCameraNameDropsNULPadding: DJI pads Make and Model with NUL bytes (#220).
func TestCameraNameDropsNULPadding(t *testing.T) {
	if got := trimJoin("DJI\x00\x00\x00", "FC3582\x00\x00"); got != "DJI FC3582" {
		t.Errorf("trimJoin = %q, want %q", got, "DJI FC3582")
	}
}

// TestCameraNameCutAtNUL: the GoPro HD2 writes "GoPro\x00" followed by binary
// garbage in Make.
func TestCameraNameCutAtNUL(t *testing.T) {
	if got := trimJoin("GoPro\x00\x00 \x00\x13 d~\xc0 HD2\x00\x04", "HD2"); got != "GoPro HD2" {
		t.Errorf("trimJoin = %q, want %q", got, "GoPro HD2")
	}
}
