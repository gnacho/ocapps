package exif

// Position of MP4/QuickTime videos (issue #219). Phones record it inside the
// moov box, which Android writes at the END of the file (after the media
// data), so the file is walked box by box with range requests: only box
// headers, and the udta/meta boxes that carry the location, are downloaded.

import (
	"encoding/binary"
	"errors"
	"io"
	"regexp"
	"strconv"
)

const (
	// videoPrefix is the first read: ftyp plus, on a "fast start" file, the
	// whole moov.
	videoPrefix = 64 << 10
	// videoWindow is what is read at the start of moov, and at most what is
	// read of a udta/meta box. The location sits in a small box near the
	// start of either, before the padding (Android follows ©xyz with a
	// ~600 KB free box inside udta) and the track sample tables, so a moov is
	// never downloaded whole.
	videoWindow = 64 << 10
	// videoBudget caps the bytes downloaded per video, whatever the layout.
	videoBudget = 1 << 20
	// videoMaxBoxes bounds the walk of a malformed file.
	videoMaxBoxes = 256
)

var errVideoBudget = errors.New("video: read budget exhausted")

// appleLocationKey is the moov/meta key iPhones write the position under.
const appleLocationKey = "com.apple.quicktime.location.ISO6709"

// rangeFunc downloads n bytes at offset off. It may return fewer at the end
// of the file.
type rangeFunc func(off, n int64) ([]byte, error)

type segment struct {
	off  int64
	data []byte
	eof  bool // the read came back short: the file ends with this segment
}

// boxReader serves reads from the cached segments (the prefix, a prefetched
// moov) and falls back to a range request, within the byte budget.
type boxReader struct {
	read  rangeFunc
	size  int64 // 0 when unknown
	segs  []segment
	spent int64
}

func (r *boxReader) fetch(off, n int64) ([]byte, error) {
	if r.size > 0 {
		if off >= r.size {
			return nil, io.EOF
		}
		if off+n > r.size {
			n = r.size - off
		}
	}
	if r.spent+n > videoBudget {
		return nil, errVideoBudget
	}
	b, err := r.read(off, n)
	r.spent += int64(len(b))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > n {
		b = b[:n]
	}
	return b, nil
}

// at returns up to n bytes at off, possibly fewer at the end of the file.
func (r *boxReader) at(off, n int64) ([]byte, error) {
	for _, s := range r.segs {
		end := s.off + int64(len(s.data))
		if off >= s.off && off+n <= end {
			return s.data[off-s.off : off-s.off+n], nil
		}
		if s.eof && off >= s.off {
			if off >= end {
				return nil, io.EOF
			}
			return s.data[off-s.off:], nil
		}
	}
	return r.fetch(off, n)
}

// cachedPrefix returns up to n cached bytes at off, fewer (or none) when the
// cached segment ends before.
func (r *boxReader) cachedPrefix(off, n int64) []byte {
	for _, s := range r.segs {
		end := s.off + int64(len(s.data))
		if off >= s.off && off < end {
			return s.data[off-s.off : min(end, off+n)-s.off]
		}
	}
	return nil
}

func (r *boxReader) cached(off, n int64) bool {
	for _, s := range r.segs {
		if off >= s.off && off+n <= s.off+int64(len(s.data)) {
			return true
		}
	}
	return false
}

// cache fetches [off, off+n) in one request and keeps it for later reads.
func (r *boxReader) cache(off, n int64) error {
	b, err := r.fetch(off, n)
	if err != nil {
		return err
	}
	r.segs = append(r.segs, segment{off: off, data: b, eof: int64(len(b)) < n})
	return nil
}

type boxHeader struct {
	typ  string
	off  int64 // start of the box
	hdr  int64 // header length (8 or 16)
	size int64 // whole box, 0 = runs to the end of the file
}

func (r *boxReader) header(off int64) (boxHeader, bool, error) {
	b, err := r.at(off, 16)
	if errors.Is(err, io.EOF) {
		return boxHeader{}, false, nil
	}
	if err != nil {
		return boxHeader{}, false, err
	}
	h, ok := parseHeader(b)
	h.off = off
	return h, ok, nil
}

// parseHeader decodes a box header from b (8 or 16 bytes available).
func parseHeader(b []byte) (boxHeader, bool) {
	if len(b) < 8 {
		return boxHeader{}, false
	}
	h := boxHeader{typ: string(b[4:8]), hdr: 8, size: int64(binary.BigEndian.Uint32(b))}
	switch {
	case h.size == 1:
		if len(b) < 16 {
			return boxHeader{}, false
		}
		h.hdr, h.size = 16, int64(binary.BigEndian.Uint64(b[8:16]))
		if h.size < 16 {
			return boxHeader{}, false
		}
	case h.size != 0 && h.size < 8:
		return boxHeader{}, false
	}
	return h, true
}

// videoLocation walks the top-level boxes of the file up to moov and returns
// the recorded position. ok is false when the file carries none (or only the
// 0,0 placeholder some devices write without a fix).
func videoLocation(read rangeFunc, size int64) (lat, lon float64, ok bool, err error) {
	r := &boxReader{read: read, size: size}
	if err := r.cache(0, videoPrefix); err != nil {
		return 0, 0, false, err
	}
	off := int64(0)
	for i := 0; i < videoMaxBoxes; i++ {
		h, found, err := r.header(off)
		if err != nil {
			return 0, 0, false, err
		}
		if !found {
			return 0, 0, false, nil
		}
		if h.typ == "moov" {
			return r.moovLocation(h)
		}
		if h.size == 0 {
			return 0, 0, false, nil
		}
		off += h.size
	}
	return 0, 0, false, nil
}

func (r *boxReader) moovLocation(moov boxHeader) (float64, float64, bool, error) {
	end := moov.off + moov.size
	if moov.size == 0 {
		if r.size == 0 {
			return 0, 0, false, nil
		}
		end = r.size
	}
	if n := min(end-moov.off, videoWindow); !r.cached(moov.off, n) {
		if err := r.cache(moov.off, n); err != nil {
			return 0, 0, false, err
		}
	}
	off := moov.off + moov.hdr
	for i := 0; i < videoMaxBoxes && off+8 <= end; i++ {
		h, found, err := r.header(off)
		if err != nil || !found || h.size == 0 {
			return 0, 0, false, err
		}
		if h.typ == "udta" || h.typ == "meta" {
			// only the complete boxes of the window are parsed
			n := min(h.size-h.hdr, videoWindow)
			p := r.cachedPrefix(h.off+h.hdr, n)
			if lat, lon, ok := parseLocationBox(h.typ, p); ok {
				return lat, lon, true, nil
			}
			if int64(len(p)) < n {
				// the window of moov ended inside the box: read it
				if p, err = r.at(h.off+h.hdr, n); err != nil {
					return 0, 0, false, err
				}
				if int64(len(p)) < n {
					return 0, 0, false, nil // truncated file
				}
				if lat, lon, ok := parseLocationBox(h.typ, p); ok {
					return lat, lon, true, nil
				}
			}
		}
		off += h.size
	}
	return 0, 0, false, nil
}

func parseLocationBox(typ string, p []byte) (float64, float64, bool) {
	if typ == "udta" {
		return parseUdta(p)
	}
	return parseMeta(p)
}

// children splits a byte slice into its boxes (type, payload).
func children(p []byte, fn func(typ string, payload []byte) bool) {
	for i := 0; i < videoMaxBoxes && len(p) >= 8; i++ {
		h, ok := parseHeader(p)
		if !ok {
			return
		}
		size := h.size
		if size == 0 {
			size = int64(len(p))
		}
		// a box that runs past its parent is a truncated file: nothing in
		// it is trusted (a cut ISO 6709 string still parses)
		if size > int64(len(p)) || size < h.hdr {
			return
		}
		if !fn(h.typ, p[h.hdr:size]) {
			return
		}
		p = p[size:]
	}
}

// parseUdta looks for ©xyz (QuickTime/Android) directly in udta, and for an
// iTunes-style meta box inside it.
func parseUdta(p []byte) (lat, lon float64, ok bool) {
	children(p, func(typ string, payload []byte) bool {
		switch typ {
		case "\xa9xyz":
			lat, lon, ok = parseISO6709(xyzString(payload))
		case "meta":
			lat, lon, ok = parseMeta(payload)
		}
		return !ok
	})
	return lat, lon, ok
}

// xyzString reads the value of a ©xyz box: the QuickTime international text
// form (uint16 length, uint16 language, text) or an iTunes data box.
func xyzString(p []byte) string {
	if len(p) >= 16 && string(p[4:8]) == "data" {
		return dataValue(p)
	}
	if len(p) < 4 {
		return ""
	}
	n := int(binary.BigEndian.Uint16(p))
	if n > len(p)-4 {
		return ""
	}
	return string(p[4 : 4+n])
}

// dataValue returns the value of the first data box in p (type and locale
// skipped).
func dataValue(p []byte) string {
	var v string
	children(p, func(typ string, payload []byte) bool {
		if typ == "data" && len(payload) >= 8 {
			v = string(payload[8:])
			return false
		}
		return true
	})
	return v
}

// parseMeta reads a meta box: the QuickTime keys/ilst pair (iPhone) or an
// ilst item named ©xyz. In MP4 meta is a full box (4 bytes of version and
// flags before the children), in QuickTime it is not: the first child header
// tells which.
func parseMeta(p []byte) (lat, lon float64, ok bool) {
	if len(p) >= 12 && string(p[4:8]) != "hdlr" && binary.BigEndian.Uint32(p) == 0 {
		p = p[4:]
	}
	var keys []string
	var ilst []byte
	children(p, func(typ string, payload []byte) bool {
		switch typ {
		case "keys":
			keys = parseKeys(payload)
		case "ilst":
			ilst = payload
		}
		return true
	})
	if ilst == nil {
		return 0, 0, false
	}
	children(ilst, func(typ string, payload []byte) bool {
		name := typ
		if idx := binary.BigEndian.Uint32([]byte(typ)); idx >= 1 && int(idx) <= len(keys) {
			name = keys[idx-1]
		}
		if name == appleLocationKey || name == "\xa9xyz" {
			lat, lon, ok = parseISO6709(dataValue(payload))
		}
		return !ok
	})
	return lat, lon, ok
}

func parseKeys(p []byte) []string {
	if len(p) < 8 {
		return nil
	}
	n := binary.BigEndian.Uint32(p[4:8])
	p = p[8:]
	var out []string
	for i := uint32(0); i < n && i < videoMaxBoxes && len(p) >= 8; i++ {
		size := int(binary.BigEndian.Uint32(p))
		if size < 8 || size > len(p) {
			break
		}
		out = append(out, string(p[8:size]))
		p = p[size:]
	}
	return out
}

// iso6709 matches the leading latitude and longitude of an ISO 6709 string,
// "+39.5086-000.4058/" or "+39.5086-000.4058+012.300/".
var iso6709 = regexp.MustCompile(`^([+-])(\d+)(\.\d+)?([+-])(\d+)(\.\d+)?`)

// parseISO6709 decodes the latitude/longitude of an ISO 6709 string in
// degrees (what phones write) or in the DDMM / DDMMSS forms the standard
// allows. The (0,0) placeholder is discarded.
func parseISO6709(s string) (lat, lon float64, ok bool) {
	m := iso6709.FindStringSubmatch(s)
	if m == nil {
		return 0, 0, false
	}
	lat, ok1 := sexagesimal(m[1], m[2], m[3], 2)
	lon, ok2 := sexagesimal(m[4], m[5], m[6], 3)
	if !ok1 || !ok2 || lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		return 0, 0, false
	}
	if lat == 0 && lon == 0 {
		return 0, 0, false
	}
	return lat, lon, true
}

// sexagesimal turns the integer digits (deg digits wide, plus optional
// minutes and seconds) and the fraction of the last unit into degrees.
func sexagesimal(sign, digits, frac string, deg int) (float64, bool) {
	fr := 0.0
	if frac != "" {
		f, err := strconv.ParseFloat("0"+frac, 64)
		if err != nil {
			return 0, false
		}
		fr = f
	}
	var parts []string
	switch len(digits) {
	case deg:
		parts = []string{digits}
	case deg + 2:
		parts = []string{digits[:deg], digits[deg:]}
	case deg + 4:
		parts = []string{digits[:deg], digits[deg : deg+2], digits[deg+2:]}
	default:
		return 0, false
	}
	v, div := 0.0, 1.0
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return 0, false
		}
		x := float64(n)
		if i == len(parts)-1 {
			x += fr
		}
		if i > 0 && x >= 60 {
			return 0, false
		}
		v += x / div
		div *= 60
	}
	if sign == "-" {
		v = -v
	}
	return v, true
}
