package exif

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/common/webdav"
	"github.com/gnacho/ocapps/internal/photos/store"
)

// --- synthetic MP4 construction (no binary fixtures) ---

func box(typ string, payload ...[]byte) []byte {
	body := bytes.Join(payload, nil)
	out := make([]byte, 8, 8+len(body))
	binary.BigEndian.PutUint32(out, uint32(8+len(body)))
	copy(out[4:], typ)
	return append(out, body...)
}

// xyzBox is the Android udta/©xyz: uint16 length, uint16 language, text.
func xyzBox(s string) []byte {
	p := make([]byte, 4, 4+len(s))
	binary.BigEndian.PutUint16(p, uint16(len(s)))
	binary.BigEndian.PutUint16(p[2:], 0x15c7)
	return box("\xa9xyz", append(p, s...))
}

// appleMeta is the iPhone moov/meta: hdlr, keys and ilst (QuickTime form,
// not a full box).
func appleMeta(loc string) []byte {
	key := func(name string) []byte {
		b := make([]byte, 8)
		binary.BigEndian.PutUint32(b, uint32(8+len(name)))
		copy(b[4:], "mdta")
		return append(b, name...)
	}
	keys := []byte{0, 0, 0, 0, 0, 0, 0, 2}
	keys = append(keys, key("com.apple.quicktime.make")...)
	keys = append(keys, key(appleLocationKey)...)
	item := func(idx uint32, val string) []byte {
		data := box("data", []byte{0, 0, 0, 1, 0, 0, 0, 0}, []byte(val))
		var t [4]byte
		binary.BigEndian.PutUint32(t[:], idx)
		return box(string(t[:]), data)
	}
	hdlr := box("hdlr", make([]byte, 8), []byte("mdta"), make([]byte, 13))
	return box("meta", hdlr, box("keys", keys), box("ilst", item(1, "Apple"), item(2, loc)))
}

func mvhd() []byte { return box("mvhd", make([]byte, 100)) }

// trak stands in for a track with a big sample table.
func trak(n int) []byte {
	return box("trak", box("tkhd", make([]byte, 84)), box("mdia", make([]byte, n)))
}

func ftyp() []byte { return box("ftyp", []byte("isom\x00\x00\x02\x00isomiso2mp41")) }

// androidMP4 lays the file out like the phone recordings of the issue: a
// reserved free box, mdat, and moov at the end with the udta after the tracks
// and its ©xyz followed by ~600 KB of free padding.
func androidMP4(mdat int, udta ...[]byte) []byte {
	udta = append(udta, box("free", make([]byte, 600<<10)))
	return bytes.Join([][]byte{
		ftyp(),
		box("free", make([]byte, 400<<10)),
		box("mdat", make([]byte, mdat)),
		box("moov", mvhd(), trak(2000), trak(2000), box("udta", udta...)),
	}, nil)
}

func memRange(data []byte, reads *[][2]int64) rangeFunc {
	return func(off, n int64) ([]byte, error) {
		if reads != nil {
			*reads = append(*reads, [2]int64{off, n})
		}
		if off >= int64(len(data)) {
			return nil, fmt.Errorf("416")
		}
		end := off + n
		if end > int64(len(data)) {
			end = int64(len(data))
		}
		return data[off:end], nil
	}
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestVideoLocation(t *testing.T) {
	const valencia = "+39.5086-000.4058/"
	cases := []struct {
		name     string
		file     []byte
		ok       bool
		lat, lon float64
	}{
		{"android moov at the end", androidMP4(3<<20, xyzBox(valencia)), true, 39.5086, -0.4058},
		{"fast start moov first", bytes.Join([][]byte{
			ftyp(), box("moov", mvhd(), box("udta", xyzBox(valencia))), box("mdat", make([]byte, 1<<20)),
		}, nil), true, 39.5086, -0.4058},
		{"iphone moov/meta key", bytes.Join([][]byte{
			ftyp(), box("wide"), box("mdat", make([]byte, 200<<10)),
			box("moov", mvhd(), trak(500), appleMeta("-33.8568+151.2153+012.345/")),
		}, nil), true, -33.8568, 151.2153},
		{"southern and western hemisphere", androidMP4(1000, xyzBox("-22.9519-043.2105/")), true, -22.9519, -43.2105},
		{"no xyz", androidMP4(1000, box("\xa9too", []byte("x"))), false, 0, 0},
		{"no udta at all", bytes.Join([][]byte{ftyp(), box("mdat", make([]byte, 1000)), box("moov", mvhd(), trak(10))}, nil), false, 0, 0},
		{"null island placeholder", androidMP4(1000, xyzBox("+00.0000+000.0000/")), false, 0, 0},
		{"not an mp4", []byte("GIF89a not a video at all"), false, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lat, lon, ok, err := videoLocation(memRange(tc.file, nil), int64(len(tc.file)))
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if ok != tc.ok || !near(lat, tc.lat) || !near(lon, tc.lon) {
				t.Errorf("got (%v, %v, %v), want (%v, %v, %v)", lat, lon, ok, tc.lat, tc.lon, tc.ok)
			}
		})
	}
}

// TestVideoLocationSkipsTheMediaData: the 50 MB of mdat are never requested,
// nor the padding inside udta: the prefix, two box headers and the start of
// the moov at the end.
func TestVideoLocationSkipsTheMediaData(t *testing.T) {
	file := androidMP4(50<<20, xyzBox("+39.5086-000.4058/"))
	var reads [][2]int64
	_, _, ok, err := videoLocation(memRange(file, &reads), int64(len(file)))
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	var total int64
	for _, r := range reads {
		total += r[1]
	}
	if len(reads) > 4 || total > 130<<10 {
		t.Errorf("%d reads, %d bytes: %v", len(reads), total, reads)
	}
}

// TestVideoLocationBigMoov: a moov with big sample tables before the udta is
// walked child by child, the tables are not downloaded.
func TestVideoLocationBigMoov(t *testing.T) {
	file := bytes.Join([][]byte{
		ftyp(), box("mdat", make([]byte, 1<<20)),
		box("moov", mvhd(), trak(6<<20), box("udta", xyzBox("+40.4168-003.7038/"))),
	}, nil)
	var reads [][2]int64
	lat, lon, ok, err := videoLocation(memRange(file, &reads), int64(len(file)))
	if err != nil || !ok || !near(lat, 40.4168) || !near(lon, -3.7038) {
		t.Fatalf("got (%v, %v, %v) err=%v", lat, lon, ok, err)
	}
	for _, r := range reads {
		if r[1] > videoPrefix {
			t.Errorf("read of %d bytes at %d: the big moov was downloaded", r[1], r[0])
		}
	}
}

// TestVideoLocationLargeSize: mdat with a 64-bit size (videos over 4 GB).
func TestVideoLocationLargeSize(t *testing.T) {
	mdat := make([]byte, 16+1000)
	binary.BigEndian.PutUint32(mdat, 1)
	copy(mdat[4:], "mdat")
	binary.BigEndian.PutUint64(mdat[8:], uint64(len(mdat)))
	file := bytes.Join([][]byte{ftyp(), mdat, box("moov", box("udta", xyzBox("+39.5086-000.4058/")))}, nil)
	if _, _, ok, err := videoLocation(memRange(file, nil), int64(len(file))); err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}

// TestVideoLocationTruncated: a file cut in the middle of the box headers or
// of the ©xyz string (an upload in progress) is not a location and not a
// panic: a cut ISO 6709 string still parses, so the box has to be complete.
func TestVideoLocationTruncated(t *testing.T) {
	file := androidMP4(1000, xyzBox("+39.5086-000.4058/"))
	xyz := bytes.Index(file, []byte("\xa9xyz"))
	for _, cut := range []int{10, 40, 400 << 10, xyz + 2, xyz + 20, xyz + 24} {
		f := file[:cut]
		if _, _, ok, _ := videoLocation(memRange(f, nil), int64(len(f))); ok {
			t.Errorf("cut at %d: found a location in a truncated file", cut)
		}
	}
}

func TestParseISO6709(t *testing.T) {
	cases := []struct {
		in       string
		ok       bool
		lat, lon float64
	}{
		{"+39.5086-000.4058/", true, 39.5086, -0.4058},
		{"+39.5086-000.4058+012.300/", true, 39.5086, -0.4058},
		{"-33.8568+151.2153/", true, -33.8568, 151.2153},
		{"+3930.00-00024.00/", true, 39.5, -0.4}, // DDMM.MM
		{"+393000-0002400/", true, 39.5, -0.4},   // DDMMSS
		{"+00.0000+000.0000/", false, 0, 0},      // null island
		{"+91.0000+000.0000/", false, 0, 0},      // out of range
		{"+39.5-000.4061", true, 39.5, -0.4061},  // no trailing slash
		{"", false, 0, 0},
		{"garbage", false, 0, 0},
		{"+3.5-0.4/", false, 0, 0}, // wrong digit counts
	}
	for _, tc := range cases {
		lat, lon, ok := parseISO6709(tc.in)
		if ok != tc.ok || !near(lat, tc.lat) || !near(lon, tc.lon) {
			t.Errorf("parseISO6709(%q) = (%v, %v, %v), want (%v, %v, %v)", tc.in, lat, lon, ok, tc.lat, tc.lon, tc.ok)
		}
	}
}

// rangeDAV serves data honouring Range exactly and records every request.
func rangeDAV(t *testing.T, data []byte) (*webdav.Client, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var ranges []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := r.Header.Get("Range")
		mu.Lock()
		ranges = append(ranges, rng)
		mu.Unlock()
		var a, b int64
		if _, err := fmt.Sscanf(rng, "bytes=%d-%d", &a, &b); err != nil {
			// whole-file GET: the test fails on it below
			_, _ = w.Write(data)
			return
		}
		if a >= int64(len(data)) {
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
	return webdav.New(srv.URL, "u", "t"), func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), ranges...)
	}
}

// TestRunReadsVideoPosition: the worker picks the video from the queue, reads
// its moov with range requests (never the whole file) and stores the position.
func TestRunReadsVideoPosition(t *testing.T) {
	file := androidMP4(8<<20, xyzBox("+39.5086-000.4058/"))
	dav, ranges := rangeDAV(t, file)

	st, err := store.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	href := "/dav/spaces/s/Camera/VID_20250101_120000.mp4"
	id, _, err := st.UpsertByETag(ctx, "u", href, "e1", "VID_20250101_120000.mp4", "video", time.Unix(1_700_000_000, 0), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	if err := NewWorker(st, slog.New(slog.DiscardHandler)).Run(ctx, "u", dav); err != nil {
		t.Fatalf("Run: %v", err)
	}

	a, err := st.AssetByID(ctx, "u", id)
	if err != nil {
		t.Fatal(err)
	}
	if !a.ExifDone || a.Lat == nil || a.Lon == nil || !near(*a.Lat, 39.5086) || !near(*a.Lon, -0.4058) {
		t.Errorf("done=%v lat=%v lon=%v, want the position of the ©xyz box", a.ExifDone, a.Lat, a.Lon)
	}
	if a.TakenAt != 1_700_000_000 {
		t.Errorf("taken_at changed to %d: only the position is read from a video", a.TakenAt)
	}
	got := ranges()
	if len(got) == 0 || len(got) > 4 {
		t.Errorf("requests = %v, want 1-4 range requests", got)
	}
	for _, r := range got {
		if !strings.HasPrefix(r, "bytes=") {
			t.Errorf("a request without Range (%q) would download the whole video", r)
		}
	}
}

// TestRunVideoWithoutPositionIsDone: a video with no position is marked as
// processed so it is not read on every pass.
func TestRunVideoWithoutPositionIsDone(t *testing.T) {
	file := androidMP4(1000)
	dav, _ := rangeDAV(t, file)
	st, err := store.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	id, _, err := st.UpsertByETag(ctx, "u", "/dav/v.mp4", "e1", "v.mp4", "video", time.Now(), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	if err := NewWorker(st, slog.New(slog.DiscardHandler)).Run(ctx, "u", dav); err != nil {
		t.Fatalf("Run: %v", err)
	}
	a, err := st.AssetByID(ctx, "u", id)
	if err != nil {
		t.Fatal(err)
	}
	if !a.ExifDone || a.Lat != nil {
		t.Errorf("done=%v lat=%v, want processed without a position", a.ExifDone, a.Lat)
	}
}
