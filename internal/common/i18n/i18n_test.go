package i18n

import (
	"testing"
	"time"
)

func TestNegotiate(t *testing.T) {
	cases := []struct {
		name   string
		user   string
		accept string
		want   Lang
	}{
		{"a stored choice wins over the browser", "es", "en-GB,en;q=0.9", ES},
		{"and the other way round too", "en", "es-ES,es;q=0.9", EN},
		{"auto falls through to the header", "auto", "es-ES,es;q=0.9", ES},
		{"so does an empty preference", "", "es", ES},
		{"case and padding do not matter", "  ES  ", "", ES},
		{"the first understood tag wins", "auto", "fr-FR,fr;q=0.9,es;q=0.8", ES},
		{"a header of unknown languages ends in English", "auto", "fr-FR,de;q=0.9", EN},
		// This is the off-request case: a timer has no header at all. It must
		// answer a language rather than an empty string, or the caller ends up
		// inventing a fallback of its own.
		{"no preference and no header is English", "", "", EN},
		{"an unknown stored value is not trusted", "pt", "", EN},
	}
	for _, c := range cases {
		if got := Negotiate(c.user, c.accept); got != c.want {
			t.Errorf("%s: Negotiate(%q, %q) = %q, want %q", c.name, c.user, c.accept, got, c.want)
		}
	}
}

func TestValid(t *testing.T) {
	for _, v := range []string{"", "auto", "es", "en", " ES ", "AUTO"} {
		if !Valid(v) {
			t.Errorf("Valid(%q) = false, want true", v)
		}
	}
	for _, v := range []string{"pt", "es-ES", "english", "e s"} {
		if Valid(v) {
			t.Errorf("Valid(%q) = true, want false", v)
		}
	}
}

func TestDate(t *testing.T) {
	when := time.Date(2026, time.December, 19, 22, 30, 0, 0, time.UTC)

	if got, want := Date(EN, when), "19 December 2026"; got != want {
		t.Errorf("Date(EN) = %q, want %q (the wording the reminders already used)", got, want)
	}
	if got, want := Date(ES, when), "19 de diciembre de 2026"; got != want {
		t.Errorf("Date(ES) = %q, want %q", got, want)
	}

	// Every month has to be reachable and in Spanish: an off-by-one in the
	// table would only show up in one twelfth of the year.
	seen := map[string]bool{}
	for m := time.January; m <= time.December; m++ {
		got := Date(ES, time.Date(2026, m, 1, 0, 0, 0, 0, time.UTC))
		name := got[len("1 de ") : len(got)-len(" de 2026")]
		if name == "" || seen[name] {
			t.Errorf("month %d gives %q, which is empty or repeated", int(m), got)
		}
		seen[name] = true
	}
	if len(seen) != 12 {
		t.Errorf("got %d distinct month names, want 12", len(seen))
	}
	if got := Date(ES, time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)); got != "1 de enero de 2026" {
		t.Errorf("first day of the year = %q", got)
	}
	if got := Date(ES, time.Date(2026, time.December, 31, 0, 0, 0, 0, time.UTC)); got != "31 de diciembre de 2026" {
		t.Errorf("last day of the year = %q", got)
	}

	// An unresolved language is not a third language: anything that is not
	// Spanish reads as English rather than as a blank.
	if got := Date(Lang("pt"), when); got != "19 December 2026" {
		t.Errorf("Date(unknown) = %q, want the English form", got)
	}
}
