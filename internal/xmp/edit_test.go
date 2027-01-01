package xmp

import (
	"strings"
	"testing"
)

// darktable keeps its editing history in the sidecar, with the rating as an
// attribute.
const darktable = `<?xml version="1.0" encoding="UTF-8"?>
<x:xmpmeta xmlns:x="adobe:ns:meta/" x:xmptk="XMP Core 4.4.0-Exiv2">
 <rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
  <rdf:Description rdf:about=""
    xmlns:xmp="http://ns.adobe.com/xap/1.0/"
    xmlns:MicrosoftPhoto="http://ns.microsoft.com/photo/1.0/"
    xmlns:darktable="http://darktable.sf.net/"
   MicrosoftPhoto:Rating="50"
   xmp:Rating="3"
   darktable:xmp_version="5">
   <darktable:history><rdf:Seq><rdf:li darktable:operation="exposure"/></rdf:Seq></darktable:history>
  </rdf:Description>
 </rdf:RDF>
</x:xmpmeta>
`

func TestSetFavoriteOnlyTouchesTheRating(t *testing.T) {
	attr := func(v string) string { return strings.Replace(darktable, `xmp:Rating="3"`, `xmp:Rating="`+v+`"`, 1) }
	elem := func(v string) string {
		return strings.Replace(strings.Replace(darktable, `   xmp:Rating="3"`+"\n", "", 1), `   <darktable:history>`, `   <xmp:Rating>`+v+`</xmp:Rating><darktable:history>`, 1)
	}
	none := strings.Replace(darktable, `   xmp:Rating="3"`+"\n", "", 1)
	added := strings.Replace(none, `darktable:xmp_version="5">`, `darktable:xmp_version="5"><xmp:Rating xmlns:xmp="http://ns.adobe.com/xap/1.0/">5</xmp:Rating>`, 1)
	cases := []struct {
		name, in string
		favorite bool
		want     string
	}{
		{"attribute, mark", attr("3"), true, attr("5")},
		{"attribute, unmark", attr("5"), false, attr("0")},
		{"three stars are not a favourite", attr("3"), false, attr("3")},
		{"already a favourite", attr("5"), true, attr("5")},
		{"element, mark", elem("1"), true, elem("5")},
		{"no rating, mark", none, true, added},
		{"no rating, unmark", none, false, none},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, ok := SetFavorite([]byte(c.in), c.favorite)
			if !ok || string(out) != c.want {
				t.Errorf("ok = %v, got:\n%s\nwant:\n%s", ok, out, c.want)
			}
		})
	}
}

func TestSetFavoriteLeavesAloneWhatItDoesNotUnderstand(t *testing.T) {
	for name, in := range map[string]string{
		"empty":             "",
		"cut file":          darktable[:len(darktable)-30],
		"not xml":           "rating=3",
		"rating not number": strings.Replace(darktable, `xmp:Rating="3"`, `xmp:Rating="x"`, 1),
		"two ratings":       strings.Replace(darktable, `   <darktable:history>`, `   <xmp:Rating>1</xmp:Rating><darktable:history>`, 1),
	} {
		if out, ok := SetFavorite([]byte(in), true); ok {
			t.Errorf("%s: edited to %q", name, out)
		}
	}
}

func TestOwn(t *testing.T) {
	if !Own(Build(Meta{Tags: []string{"sea"}})) || Own([]byte(darktable)) || Own(nil) {
		t.Error("Own does not tell our sidecars from the others")
	}
}
