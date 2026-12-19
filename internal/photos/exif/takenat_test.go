package exif

import (
	"bytes"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/photos/store"
	"github.com/rwcarlsen/goexif/exif"
)

// exifWithTimes builds a synthetic EXIF carrying the timestamps and offsets
// given, omitting any field passed empty. DateTime lives in IFD0 and the other
// four in the Exif sub-IFD, which is where a real camera writes them.
func exifWithTimes(t *testing.T, dateTime, dateTimeOriginal, offsetTime, offsetOriginal string) *exif.Exif {
	t.Helper()
	ifd0 := []tifTag{{0x8769, 4, nil, 1}}
	if dateTime != "" {
		ifd0 = append(ifd0, tifTag{0x0132, 2, ascii20(dateTime), -1})
	}
	var sub []tifTag
	if dateTimeOriginal != "" {
		sub = append(sub, tifTag{0x9003, 2, ascii20(dateTimeOriginal), -1})
	}
	if offsetTime != "" {
		sub = append(sub, tifTag{0x9010, 2, ascii(offsetTime), -1})
	}
	if offsetOriginal != "" {
		sub = append(sub, tifTag{0x9011, 2, ascii(offsetOriginal), -1})
	}
	if len(sub) == 0 {
		// An empty sub-IFD still has to exist, the pointer in IFD0 names it.
		sub = []tifTag{{0xA002, 3, u16(1), -1}}
	}
	x, err := exif.Decode(bytes.NewReader(buildTiff(ifd0, sub, nil)))
	if err != nil {
		t.Fatalf("exif.Decode: %v", err)
	}
	return x
}

// TestTakenAtUsesTheOffsetTheCameraRecorded is the issue itself (#113): a photo
// shot abroad must land on the instant its own camera says, not on the instant
// the indexing server's timezone implies.
func TestTakenAtUsesTheOffsetTheCameraRecorded(t *testing.T) {
	x := exifWithTimes(t, "", "2026:08:14 11:22:33", "", "+09:00")

	// Two servers in different zones index the same file. Before this, each
	// one stored a different instant for it.
	for _, fallback := range []*time.Location{time.UTC, time.FixedZone("CET", 3600), time.FixedZone("far", -11*3600)} {
		when, offset, ok := takenAt(x, fallback)
		if !ok {
			t.Fatalf("fallback %v: no timestamp read", fallback)
		}
		if got := when.UTC().Format(time.RFC3339); got != "2026-08-14T02:22:33Z" {
			t.Errorf("fallback %v: instant = %s, want 2026-08-14T02:22:33Z", fallback, got)
		}
		if offset == nil || *offset != 9*3600 {
			t.Errorf("fallback %v: offset = %v, want 32400", fallback, offset)
		}
		// And the wall clock the photographer saw survives the round trip,
		// which is what a date-based view groups by.
		if got := when.Format("2006-01-02 15:04:05"); got != "2026-08-14 11:22:33" {
			t.Errorf("fallback %v: wall clock = %s, want 2026-08-14 11:22:33", fallback, got)
		}
	}
}

// TestTakenAtWithoutOffsetFallsBackAndSaysSo pins the honest half: an EXIF 2.2
// photo has no zone, so the instant is a guess and the nil offset is how the
// rest of the system knows not to trust it.
func TestTakenAtWithoutOffsetFallsBackAndSaysSo(t *testing.T) {
	x := exifWithTimes(t, "", "2026:08:14 11:22:33", "", "")

	when, offset, ok := takenAt(x, time.FixedZone("CET", 3600))
	if !ok {
		t.Fatal("no timestamp read")
	}
	if offset != nil {
		t.Errorf("offset = %v, want nil: the camera recorded none and guessing one is the bug", *offset)
	}
	if got := when.UTC().Format(time.RFC3339); got != "2026-08-14T10:22:33Z" {
		t.Errorf("instant = %s, want 2026-08-14T10:22:33Z (the fallback applied)", got)
	}

	// A nil fallback must not panic nor silently become the process timezone,
	// which is the dependency this whole change removes.
	when, _, ok = takenAt(x, nil)
	if !ok || when.UTC().Format(time.RFC3339) != "2026-08-14T11:22:33Z" {
		t.Errorf("nil fallback = %v (ok=%v), want UTC", when, ok)
	}
}

func TestTakenAtPrefersTheShutterOverTheFile(t *testing.T) {
	// DateTime is when the file was written and can be a later edit;
	// DateTimeOriginal is when the shutter fired, and that is the photo's date.
	x := exifWithTimes(t, "2026:12:31 23:59:59", "2026:08:14 11:22:33", "", "")
	when, _, ok := takenAt(x, time.UTC)
	if !ok || when.Format("2006-01-02") != "2026-08-14" {
		t.Errorf("date = %v, want the DateTimeOriginal one", when)
	}

	// With only DateTime there is still a usable date, which is what keeps
	// scanned and exported images on the timeline at all.
	x = exifWithTimes(t, "2026:12:31 23:59:59", "", "", "")
	when, _, ok = takenAt(x, time.UTC)
	if !ok || when.Format("2006-01-02") != "2026-12-31" {
		t.Errorf("date = %v, want the DateTime one", when)
	}

	// And with neither, no date at all rather than the zero time pretending
	// to be the year 1.
	if _, _, ok := takenAt(exifWithTimes(t, "", "", "", ""), time.UTC); ok {
		t.Error("ok = true with no timestamp in the EXIF, want false")
	}
}

// TestTakenAtFallsBackToOffsetTime covers the camera that writes OffsetTime but
// not OffsetTimeOriginal: both describe the same shot, so the second is better
// than nothing - but the first one wins when both are there.
func TestTakenAtFallsBackToOffsetTime(t *testing.T) {
	x := exifWithTimes(t, "", "2026:08:14 11:22:33", "+05:00", "")
	if _, offset, _ := takenAt(x, time.UTC); offset == nil || *offset != 5*3600 {
		t.Errorf("offset = %v, want 18000 read from OffsetTime", offset)
	}

	x = exifWithTimes(t, "", "2026:08:14 11:22:33", "+05:00", "+09:00")
	if _, offset, _ := takenAt(x, time.UTC); offset == nil || *offset != 9*3600 {
		t.Errorf("offset = %v, want 32400: OffsetTimeOriginal belongs to DateTimeOriginal", offset)
	}
}

func TestParseOffset(t *testing.T) {
	cases := []struct {
		in   string
		want int
		ok   bool
		why  string
	}{
		{"+02:00", 2 * 3600, true, "the spec's own format"},
		{"-04:30", -(4*3600 + 30*60), true, "negative, and with minutes that are not zero"},
		{"+00:00", 0, true, "UTC is a real answer, distinct from having no offset"},
		{"-00:00", 0, true, "some cameras write UTC with a minus"},
		{"+09", 9 * 3600, true, "cameras that drop the minutes"},
		{"+05:45", 5*3600 + 45*60, true, "Nepal, the 45-minute offset nobody tests"},
		{"+14:00", 14 * 3600, true, "Kiribati, the largest real offset"},
		{"+02:00\x00", 2 * 3600, true, "EXIF strings arrive NUL-padded"},
		{" +02:00 ", 2 * 3600, true, "and sometimes space-padded"},
		{"   :  ", 0, false, "all spaces is what a camera writes for 'tag present, value unknown'; reading it as UTC would pin the photo to Greenwich"},
		{"", 0, false, "empty"},
		{"02:00", 0, false, "no sign: not an offset, and assuming + guesses the hemisphere"},
		{"+15:00", 0, false, "beyond any real zone: a corrupt field would move the photo a whole day"},
		{"+99:99", 0, false, "garbage digits"},
		{"+02:60", 0, false, "60 minutes is not a minute field; accepting it would shift the photo an hour"},
		{"+02:99", 0, false, "digits in range for the parser but not for a clock"},
		{"+ab:cd", 0, false, "not digits at all"},
		{"+2:00", 0, false, "one-digit hour is not the format, and parsing it loosely invites +1:0"},
		{"+02:5", 0, false, "truncated minutes"},
	}
	for _, c := range cases {
		got, ok := parseOffset(c.in)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("parseOffset(%q) = (%d, %v), want (%d, %v) - %s", c.in, got, ok, c.want, c.ok, c.why)
		}
	}
}

func TestFixedZoneNameIsReadable(t *testing.T) {
	// A time.Time with an unnamed zone prints as a bare offset, which makes a
	// log line about the wrong date unreadable just when it is needed.
	cases := map[int]string{
		0:                  "UTC+00:00",
		2 * 3600:           "UTC+02:00",
		-(4*3600 + 30*60):  "UTC-04:30",
		5*3600 + 45*60:     "UTC+05:45",
		-(11 * 3600):       "UTC-11:00",
		14 * 3600:          "UTC+14:00",
		-(3*3600 + 30*60):  "UTC-03:30",
		9*3600 + 30*60:     "UTC+09:30",
		-(9*3600 + 30*60):  "UTC-09:30",
		12*3600 + 45*60:    "UTC+12:45",
		-(12*3600 + 45*60): "UTC-12:45",
	}
	for secs, want := range cases {
		if got := fixedZoneName(secs); got != want {
			t.Errorf("fixedZoneName(%d) = %q, want %q", secs, got, want)
		}
	}
}

// TestParseExifWiresTheOffsetThrough: takenAt is only useful if the worker
// actually calls it, and the regression this guards is the one-line revert to
// x.DateTime(), which compiles, passes everything else, and quietly brings the
// server's timezone back.
func TestParseExifWiresTheOffsetThrough(t *testing.T) {
	var res store.ExifResult
	parseExif(exifWithTimes(t, "", "2026:08:14 11:22:33", "", "+09:00"), &res)
	if res.TakenAt == nil {
		t.Fatal("TakenAt not filled")
	}
	if got := res.TakenAt.UTC().Format(time.RFC3339); got != "2026-08-14T02:22:33Z" {
		t.Errorf("TakenAt = %s, want 2026-08-14T02:22:33Z", got)
	}
	if res.TakenOffset == nil || *res.TakenOffset != 9*3600 {
		t.Fatalf("TakenOffset = %v, want 32400", res.TakenOffset)
	}

	res = store.ExifResult{}
	parseExif(exifWithTimes(t, "", "2026:08:14 11:22:33", "", ""), &res)
	if res.TakenAt == nil {
		t.Fatal("TakenAt not filled without an offset")
	}
	if res.TakenOffset != nil {
		t.Errorf("TakenOffset = %v, want nil when the camera recorded none", *res.TakenOffset)
	}
}
