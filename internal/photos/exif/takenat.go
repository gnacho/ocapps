package exif

import (
	"strings"
	"time"

	"github.com/rwcarlsen/goexif/exif"
)

// exifTimeLayout is how EXIF writes a timestamp: a wall clock with no zone.
const exifTimeLayout = "2006:01:02 15:04:05"

// takenAt resolves when a photo was taken, and in whose timezone.
//
// This exists because the question "when was this taken" has two answers that
// a photo library has to keep apart (issue #113):
//
//   - the instant, which is what a timeline sorts by;
//   - the wall clock the photographer saw, which is what decides the *day* a
//     photo belongs to.
//
// EXIF 2.2 only stored the second one: "2026:08:14 11:22:33", with no zone.
// Upstream goexif resolves that with time.Local, so the instant a photo gets
// depends on the timezone of whichever machine indexed it - the service here
// runs in CET, which silently turned every 11:22:33 into 10:22:33Z. EXIF 2.31
// added OffsetTimeOriginal, and a phone from the last few years writes it.
//
// So: when the camera recorded an offset, the instant is exact and the offset
// is returned with it, which is what lets a date-based view put a photo taken
// abroad on the day it was taken rather than on the day it was back home. When
// the camera recorded nothing, there is no honest way to produce an instant,
// and this returns the wall clock read in fallback with a nil offset - saying
// "this is a guess" rather than pretending the zone is known.
//
// The returned offset is in seconds east of UTC, matching time.Time.Zone.
func takenAt(x *exif.Exif, fallback *time.Location) (when time.Time, offset *int, ok bool) {
	raw, ok := timestampString(x)
	if !ok {
		return time.Time{}, nil, false
	}

	// The offset that belongs to DateTimeOriginal is OffsetTimeOriginal.
	// OffsetTime belongs to DateTime, which is the file's own timestamp and can
	// legitimately differ, so it is only read as a second choice - a camera
	// that writes one and not the other is describing the same shot.
	if secs, ok := offsetSeconds(x, exif.OffsetTimeOriginal, exif.OffsetTime); ok {
		zone := time.FixedZone(fixedZoneName(secs), secs)
		t, err := time.ParseInLocation(exifTimeLayout, raw, zone)
		if err != nil {
			return time.Time{}, nil, false
		}
		return t, &secs, true
	}

	if fallback == nil {
		fallback = time.UTC
	}
	t, err := time.ParseInLocation(exifTimeLayout, raw, fallback)
	if err != nil {
		return time.Time{}, nil, false
	}
	return t, nil, true
}

// timestampString reads the wall clock out of the EXIF, preferring the moment
// the shutter fired over the moment the file was written.
func timestampString(x *exif.Exif) (string, bool) {
	for _, name := range []exif.FieldName{exif.DateTimeOriginal, exif.DateTime} {
		tag, err := x.Get(name)
		if err != nil {
			continue
		}
		s, err := tag.StringVal()
		if err != nil {
			continue
		}
		// Cameras pad these fields with NULs, and a trailing NUL makes the
		// layout fail to parse rather than fail loudly.
		s = strings.TrimSpace(strings.TrimRight(s, "\x00"))
		if s != "" {
			return s, true
		}
	}
	return "", false
}

// offsetSeconds reads the first of the given tags that carries a usable
// "+HH:MM" and returns it in seconds east of UTC.
func offsetSeconds(x *exif.Exif, names ...exif.FieldName) (int, bool) {
	for _, name := range names {
		tag, err := x.Get(name)
		if err != nil {
			continue
		}
		s, err := tag.StringVal()
		if err != nil {
			continue
		}
		if secs, ok := parseOffset(s); ok {
			return secs, true
		}
	}
	return 0, false
}

// parseOffset reads an EXIF offset field, which the spec writes as "+09:00" or
// "-04:30", and which cameras also write as "+09" or with the NUL padding of
// every other EXIF string.
//
// A field of only spaces is what a camera writes when it has the tag but no
// value - the spec says so - and it has to read as absent rather than as UTC,
// or a photo with an empty offset gets pinned to Greenwich.
func parseOffset(s string) (int, bool) {
	s = strings.TrimSpace(strings.TrimRight(s, "\x00"))
	if len(s) < 3 {
		return 0, false
	}
	sign := 1
	switch s[0] {
	case '+':
	case '-':
		sign = -1
	default:
		return 0, false
	}

	hhmm := strings.SplitN(s[1:], ":", 2)
	hours, ok := twoDigits(hhmm[0])
	if !ok || hours > 14 {
		// 14 hours is the largest real offset (Kiribati). Anything beyond it is
		// a corrupt field, and trusting it would move a photo by days.
		return 0, false
	}
	minutes := 0
	if len(hhmm) == 2 {
		if minutes, ok = twoDigits(hhmm[1]); !ok || minutes > 59 {
			return 0, false
		}
	}
	return sign * (hours*3600 + minutes*60), true
}

func twoDigits(s string) (int, bool) {
	if len(s) != 2 || s[0] < '0' || s[0] > '9' || s[1] < '0' || s[1] > '9' {
		return 0, false
	}
	return int(s[0]-'0')*10 + int(s[1]-'0'), true
}

// fixedZoneName labels the zone as "UTC+02:00", because a time.Time carrying an
// unnamed zone prints as a bare offset and makes a log line unreadable.
func fixedZoneName(secs int) string {
	sign := "+"
	if secs < 0 {
		sign = "-"
		secs = -secs
	}
	h, m := secs/3600, (secs%3600)/60
	return "UTC" + sign + twoDigitString(h) + ":" + twoDigitString(m)
}

func twoDigitString(n int) string {
	if n < 10 {
		return "0" + string(rune('0'+n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}
