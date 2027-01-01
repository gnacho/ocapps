package xmp

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
)

const (
	nsXMP  = "http://ns.adobe.com/xap/1.0/"
	nsRDF  = "http://www.w3.org/1999/02/22-rdf-syntax-ns#"
	nsMeta = "adobe:ns:meta/"
)

// packet is what SetFavorite needs to know about a sidecar: who wrote it and
// where its rating is.
type packet struct {
	own        bool
	ratings    int
	rating     int // value of the last rating found
	start, end int // its position in the file
	insertAt   int // where a rating can be added, right inside a Description
}

// Own reports whether the sidecar was written by Build, so it can be replaced.
func Own(data []byte) bool {
	p, err := inspect(data)
	return err == nil && p.own
}

// SetFavorite returns the sidecar of another program with only its xmp:Rating
// changed, everything else byte by byte as it was. Removing the favourite only
// changes a rating that means favourite, so 3 stars stay 3 stars. ok is false
// when the file is not understood, then it must be left alone.
func SetFavorite(data []byte, favorite bool) (out []byte, ok bool) {
	p, err := inspect(data)
	if err != nil || p.ratings > 1 {
		return nil, false
	}
	if favorite == (p.ratings == 1 && p.rating >= RatingFavorite) {
		return data, true
	}
	value := "0"
	if favorite {
		value = strconv.Itoa(RatingFavorite)
	}
	if p.ratings == 1 {
		out = splice(data, p.start, p.end, value)
	} else {
		if p.insertAt == 0 {
			return nil, false
		}
		out = splice(data, p.insertAt, p.insertAt, `<xmp:Rating xmlns:xmp="`+nsXMP+`">`+value+`</xmp:Rating>`)
	}
	if p, err = inspect(out); err != nil || p.ratings != 1 || strconv.Itoa(p.rating) != value {
		return nil, false
	}
	return out, true
}

func splice(data []byte, start, end int, s string) []byte {
	return bytes.Join([][]byte{data[:start], []byte(s), data[end:]}, nil)
}

func inspect(data []byte) (packet, error) {
	var p packet
	d := xml.NewDecoder(bytes.NewReader(data))
	prefixes := map[string]bool{}
	var open []xml.Name
	for {
		from := int(d.InputOffset())
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return p, nil
		}
		if err != nil {
			return p, err
		}
		to := int(d.InputOffset())
		switch t := tok.(type) {
		case xml.StartElement:
			open = append(open, t.Name)
			for _, a := range t.Attr {
				if a.Name.Space == "xmlns" && a.Value == nsXMP {
					prefixes[a.Name.Local] = true
				}
				if a.Name.Space == nsMeta && a.Name.Local == "xmptk" {
					p.own = a.Value == "ocapps"
				}
			}
			if t.Name.Space != nsRDF || t.Name.Local != "Description" {
				continue
			}
			tag := data[from:to]
			if p.insertAt == 0 && !bytes.HasSuffix(tag, []byte("/>")) {
				p.insertAt = to
			}
			for _, a := range t.Attr {
				if a.Name.Space != nsXMP || a.Name.Local != "Rating" {
					continue
				}
				pos, err := ratingAttr(tag, prefixes)
				if err != nil {
					return p, err
				}
				if err := p.found(data, from+pos[0], from+pos[1]); err != nil {
					return p, err
				}
			}
		case xml.EndElement:
			open = open[:len(open)-1]
		case xml.CharData:
			if n := len(open); n > 0 && open[n-1] == (xml.Name{Space: nsXMP, Local: "Rating"}) {
				if err := p.found(data, from, to); err != nil {
					return p, err
				}
			}
		}
	}
}

func (p *packet) found(data []byte, start, end int) error {
	n, err := strconv.Atoi(strings.TrimSpace(string(data[start:end])))
	p.ratings, p.rating, p.start, p.end = p.ratings+1, n, start, end
	return err
}

// ratingAttr returns the position of the value of xmp:Rating in a start tag.
// Other ratings live next to it, like MicrosoftPhoto:Rating.
func ratingAttr(tag []byte, prefixes map[string]bool) ([2]int, error) {
	var pos [2]int
	n := 0
	for prefix := range prefixes {
		re := regexp.MustCompile(`\s` + regexp.QuoteMeta(prefix) + `:Rating\s*=\s*["']([^"']*)["']`)
		for _, m := range re.FindAllSubmatchIndex(tag, -1) {
			pos = [2]int{m[2], m[3]}
			n++
		}
	}
	if n != 1 {
		return pos, errors.New("xmp: rating attribute not located")
	}
	return pos, nil
}
