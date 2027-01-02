package exif

import (
	"encoding/binary"
	"errors"
)

// errNoExifItem: the meta box was parsed and it lists no Exif item.
var errNoExifItem = errors.New("heif: no Exif item")

// heifExifExtent finds the file range of the Exif item of a HEIC/HEIF from the
// meta box, which phones write at the start of the file. heic.RawExif needs the
// whole file to be present, so a 256 KB prefix of a 7 MB photo fails although the
// Exif item sits a few KB in; reading the item table directly avoids that.
//
// It returns the offset and length of the first extent of the Exif item. ok is
// false when the meta box is not fully inside the prefix or its layout is not the
// simple one this handles (construction method 0, one data reference).
func heifExifExtent(b []byte) (off, length int64, ok bool, err error) {
	meta, found := findBox(b, 0, len(b), "meta")
	if !found {
		return 0, 0, false, nil
	}
	// meta is a full box: 4 bytes of version and flags before the children.
	start, end := meta[0]+4, meta[1]
	iinf, okI := findBox(b, start, end, "iinf")
	iloc, okL := findBox(b, start, end, "iloc")
	if !okI || !okL {
		return 0, 0, false, nil
	}
	id, okE, err := exifItemID(b[iinf[0]:iinf[1]])
	if err != nil || !okE {
		return 0, 0, false, err
	}
	return itemExtent(b[iloc[0]:iloc[1]], id)
}

// findBox returns the [payloadStart, end) span of the first box of the given
// type between from and to. A box that runs past the buffer is not found.
func findBox(b []byte, from, to int, typ string) ([2]int, bool) {
	for i := from; i+8 <= to; {
		size := int64(binary.BigEndian.Uint32(b[i:]))
		hdr := 8
		switch size {
		case 1:
			if i+16 > to {
				return [2]int{}, false
			}
			size = int64(binary.BigEndian.Uint64(b[i+8:]))
			hdr = 16
		case 0:
			size = int64(to - i)
		}
		if size < int64(hdr) || int64(i)+size > int64(to) {
			return [2]int{}, false
		}
		if string(b[i+4:i+8]) == typ {
			return [2]int{i + hdr, i + int(size)}, true
		}
		i += int(size)
	}
	return [2]int{}, false
}

// exifItemID reads the item info box and returns the id of the item of type Exif.
func exifItemID(p []byte) (uint32, bool, error) {
	if len(p) < 6 {
		return 0, false, errors.New("heif: short iinf")
	}
	pos := 6
	if p[0] != 0 {
		pos = 8
	}
	for pos+8 <= len(p) {
		size := int(binary.BigEndian.Uint32(p[pos:]))
		if size < 8 || pos+size > len(p) {
			return 0, false, errors.New("heif: bad infe")
		}
		if string(p[pos+4:pos+8]) == "infe" && size >= 12 {
			e := p[pos+8 : pos+size]
			switch v := e[0]; {
			case v == 2 && len(e) >= 12:
				if string(e[8:12]) == "Exif" {
					return uint32(binary.BigEndian.Uint16(e[4:])), true, nil
				}
			case v == 3 && len(e) >= 14:
				if string(e[10:14]) == "Exif" {
					return binary.BigEndian.Uint32(e[4:]), true, nil
				}
			}
		}
		pos += size
	}
	return 0, false, errNoExifItem
}

// itemExtent reads the item location box and returns the first extent of id.
func itemExtent(p []byte, id uint32) (int64, int64, bool, error) {
	if len(p) < 8 {
		return 0, 0, false, errors.New("heif: short iloc")
	}
	v := p[0]
	offSize, lenSize := int(p[4]>>4), int(p[4]&0x0f)
	baseSize, idxSize := int(p[5]>>4), 0
	if v == 1 || v == 2 {
		idxSize = int(p[5] & 0x0f)
	}
	pos := 6
	r := func(n int) (uint64, bool) {
		if n == 0 {
			return 0, true
		}
		if pos+n > len(p) {
			return 0, false
		}
		var x uint64
		for _, c := range p[pos : pos+n] {
			x = x<<8 | uint64(c)
		}
		pos += n
		return x, true
	}
	idBytes, countBytes := 2, 2
	if v == 2 {
		idBytes, countBytes = 4, 4
	}
	count, okC := r(countBytes)
	if !okC {
		return 0, 0, false, errors.New("heif: short iloc")
	}
	for range count {
		itemID, ok1 := r(idBytes)
		method := uint64(0)
		ok2 := true
		if v == 1 || v == 2 {
			method, ok2 = r(2)
			method &= 0x0f
		}
		_, ok3 := r(2) // data reference index
		base, ok4 := r(baseSize)
		extents, ok5 := r(2)
		if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
			return 0, 0, false, errors.New("heif: short iloc")
		}
		var firstOff, firstLen uint64
		for e := range extents {
			_, okX := r(idxSize)
			o, okO := r(offSize)
			l, okN := r(lenSize)
			if !okX || !okO || !okN {
				return 0, 0, false, errors.New("heif: short iloc")
			}
			if e == 0 {
				firstOff, firstLen = o, l
			}
		}
		if uint32(itemID) != id {
			continue
		}
		if method != 0 || extents != 1 || firstLen == 0 {
			return 0, 0, false, nil
		}
		return int64(base + firstOff), int64(firstLen), true, nil
	}
	return 0, 0, false, nil
}

// exifItemTIFF strips the Exif item header (a 4-byte offset to the TIFF header,
// usually pointing past "Exif\0\0") and returns the TIFF stream.
func exifItemTIFF(item []byte) ([]byte, bool) {
	if len(item) < 4 {
		return nil, false
	}
	skip := 4 + int64(binary.BigEndian.Uint32(item))
	if skip+8 > int64(len(item)) {
		return nil, false
	}
	t := item[skip:]
	if string(t[:4]) != "II*\x00" && string(t[:4]) != "MM\x00*" {
		return nil, false
	}
	return t, true
}
