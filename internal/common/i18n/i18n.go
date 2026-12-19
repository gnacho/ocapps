// Package i18n holds what every module needs to answer "in which language",
// and nothing else.
//
// The message catalogs stay in their modules: news speaks about feeds and
// folders, prm about reminders, and a shared catalog would be a dumping ground
// that every module imports and none owns. What is shared is the part that
// must not be decided twice - which language a user gets, and how a date reads
// in it - because two implementations of that would differ exactly once, on the
// one request nobody tested.
//
// This exists because of issue #138: push notifications were English-only
// while the web APIs negotiated a language per user. Notifications are built
// off-request, by a timer with no Accept-Language header, so the language has
// to come from something stored. Resolving it is the same job in both modules,
// so it is one function here instead of a switch in each delivery path.
package i18n

import (
	"fmt"
	"strings"
	"time"
)

// Lang is a resolved language. There are two, and a value outside them is not
// representable: a caller that wants to be careful calls Negotiate, which
// always returns one of these.
type Lang string

const (
	ES Lang = "es"
	EN Lang = "en"
)

// Negotiate resolves the language from a stored preference and, when that
// preference is "auto" or missing, from an Accept-Language header.
//
// Off-request callers pass an empty header, which is why the fallback chain
// ends in English rather than in "undecided": a reminder has to be worded in
// something, and a wrong guess that reads naturally is worse than the default
// everybody can read.
func Negotiate(userLang, acceptLanguage string) Lang {
	switch strings.ToLower(strings.TrimSpace(userLang)) {
	case "es":
		return ES
	case "en":
		return EN
	}
	for _, part := range strings.Split(acceptLanguage, ",") {
		tag := strings.ToLower(strings.TrimSpace(strings.SplitN(part, ";", 2)[0]))
		switch {
		case strings.HasPrefix(tag, "es"):
			return ES
		case strings.HasPrefix(tag, "en"):
			return EN
		}
	}
	return EN
}

// Valid reports whether a stored language preference is one this code accepts.
// "auto" is valid: it is the absence of a choice, not a bad value.
func Valid(userLang string) bool {
	switch strings.ToLower(strings.TrimSpace(userLang)) {
	case "", "auto", "es", "en":
		return true
	}
	return false
}

// months in Spanish, lowercase as the language writes them. Go's time package
// formats month names in English only, so translating the sentence around a
// date and leaving time.Format to render it produces "19 December 2026" inside
// a Spanish message - which is the half-translated result issue #138 warned
// about.
var monthsES = [...]string{
	"enero", "febrero", "marzo", "abril", "mayo", "junio",
	"julio", "agosto", "septiembre", "octubre", "noviembre", "diciembre",
}

// Date writes a day the way the language writes it: "19 de diciembre de 2026"
// or "19 December 2026". The English form is the one the reminders already
// used ("2 January 2006"), so an English reader sees no change.
//
// Only the date, never the time: the instant a notification is delivered is
// not information the reader needs, and a time would raise the question of
// whose zone it is in, which is a separate open decision (issue #113).
func Date(lang Lang, t time.Time) string {
	if lang == ES {
		return fmt.Sprintf("%d de %s de %d", t.Day(), monthsES[int(t.Month())-1], t.Year())
	}
	return t.Format("2 January 2006")
}
