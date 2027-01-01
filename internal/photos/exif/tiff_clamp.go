package exif

import "encoding/binary"

// tiffElem is the size in bytes of one value of each TIFF field type.
var tiffElem = map[uint16]uint32{1: 1, 2: 1, 3: 2, 4: 4, 5: 8, 6: 1, 7: 1, 8: 2, 9: 4, 10: 8, 11: 4, 12: 8, 13: 4}

// clampTIFF returns a copy of a TIFF prefix (raw TIFF or DNG) where every entry
// of IFD0 and of the Exif and GPS sub-IFDs whose value lies past the prefix is
// turned into an empty inline value. goexif loads every value of IFD0 and fails
// the whole decode on the first one it cannot read; cameras such as the Canon
// EOS 6D Mark II write Artist and Copyright at the very end of a 35 MB DNG
// (#220), so the camera model and settings in the first kilobytes were lost.
// ok is false when the data is not TIFF or nothing had to change.
func clampTIFF(data []byte) ([]byte, bool) {
	if len(data) < 8 {
		return nil, false
	}
	var bo binary.ByteOrder
	switch string(data[:4]) {
	case "II*\x00":
		bo = binary.LittleEndian
	case "MM\x00*":
		bo = binary.BigEndian
	default:
		return nil, false
	}
	out := append([]byte(nil), data...)
	size := uint64(len(out))
	changed := false
	var sub []uint32
	patch := func(ifd uint32) {
		if uint64(ifd)+2 > size {
			return
		}
		n := uint64(bo.Uint16(out[ifd:]))
		for i := uint64(0); i < n; i++ {
			e := uint64(ifd) + 2 + 12*i
			if e+12 > size {
				return
			}
			tag, typ, cnt := bo.Uint16(out[e:]), bo.Uint16(out[e+2:]), bo.Uint32(out[e+4:])
			if tag == 0x8769 || tag == 0x8825 { // Exif and GPS sub-IFD pointers
				sub = append(sub, bo.Uint32(out[e+8:]))
				continue
			}
			l := uint64(cnt) * uint64(tiffElem[typ])
			if l <= 4 || uint64(bo.Uint32(out[e+8:]))+l <= size {
				continue
			}
			// An empty ASCII value, inline: nothing to read past the prefix.
			bo.PutUint16(out[e+2:], 2)
			bo.PutUint32(out[e+4:], 1)
			copy(out[e+8:e+12], []byte{0, 0, 0, 0})
			changed = true
		}
	}
	patch(bo.Uint32(out[4:]))
	for _, s := range sub {
		patch(s)
	}
	return out, changed
}
