package store

import (
	"fmt"
	"sort"
	"strings"
)

// LifeEventType is one entry of the life event catalogue: the slug stored in
// the `type` column of `life_events`, plus the group it belongs to.
//
// Same contract as relationship types and pet species: a slug validated in Go
// rather than a foreign key, so adding one needs no migration and no row ends
// up pointing at an id that was edited away. The group is what lets the client
// offer the list as sections instead of a flat menu of twenty items, and what
// gives a move and a wedding a different icon at a glance.
type LifeEventType struct {
	Slug  string `json:"slug"`
	Group string `json:"group"`
}

// Life event groups, in the order they are served. Work comes first because it
// is the most frequently recorded of them, and `other` is last for the same
// reason it is last everywhere else in this module.
const (
	EventGroupWork      = "work"
	EventGroupHome      = "home"
	EventGroupFamily    = "family"
	EventGroupHealth    = "health"
	EventGroupEducation = "education"
	EventGroupTravel    = "travel"
	EventGroupOther     = "other"
)

// eventGroupOrder is the served order of the groups. It is fixed rather than
// alphabetical: the client relabels every group into its own language, where
// alphabetical order is a different order, and a catalogue that reshuffles
// itself per language is one the user cannot learn.
var eventGroupOrder = map[string]int{
	EventGroupWork:      0,
	EventGroupHome:      1,
	EventGroupFamily:    2,
	EventGroupHealth:    3,
	EventGroupEducation: 4,
	EventGroupTravel:    5,
	EventGroupOther:     6,
}

// lifeEventTypes is the built-in catalogue, keyed by slug.
//
// It is deliberately short. A guessed taxonomy of fifty entries is fifty
// strings to translate and a list nobody can scan, and the gaps in it look like
// bugs to whoever hits one. These are the events that earn an icon; anything
// else is `other` with a title, which is why `other` has a group of its own
// rather than being a member of one.
var lifeEventTypes = map[string]LifeEventType{
	"new_job":         {Slug: "new_job", Group: EventGroupWork},
	"left_job":        {Slug: "left_job", Group: EventGroupWork},
	"promotion":       {Slug: "promotion", Group: EventGroupWork},
	"retired":         {Slug: "retired", Group: EventGroupWork},
	"moved":           {Slug: "moved", Group: EventGroupHome},
	"bought_home":     {Slug: "bought_home", Group: EventGroupHome},
	"married":         {Slug: "married", Group: EventGroupFamily},
	"engaged":         {Slug: "engaged", Group: EventGroupFamily},
	"separated":       {Slug: "separated", Group: EventGroupFamily},
	"child_born":      {Slug: "child_born", Group: EventGroupFamily},
	"bereavement":     {Slug: "bereavement", Group: EventGroupFamily},
	"surgery":         {Slug: "surgery", Group: EventGroupHealth},
	"diagnosis":       {Slug: "diagnosis", Group: EventGroupHealth},
	"recovered":       {Slug: "recovered", Group: EventGroupHealth},
	"started_studies": {Slug: "started_studies", Group: EventGroupEducation},
	"graduated":       {Slug: "graduated", Group: EventGroupEducation},
	"trip":            {Slug: "trip", Group: EventGroupTravel},
	EventTypeOther:    {Slug: EventTypeOther, Group: EventGroupOther},
}

// EventTypeOther is the catalogue entry for an event that is none of the
// others. It is part of the catalogue rather than a fallback for an empty
// type, the same distinction pet species makes: "something happened that I have
// no word for" is an answer, and "I forgot to say what happened" is not.
const EventTypeOther = "other"

// LifeEventTypeCatalogue returns the catalogue, grouped in the served order and
// alphabetical by slug inside each group. The client relabels and reorders the
// slugs in its own language; what matters here is that the order is stable.
func LifeEventTypeCatalogue() []LifeEventType {
	out := make([]LifeEventType, 0, len(lifeEventTypes))
	for _, t := range lifeEventTypes {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool {
		if gi, gj := eventGroupOrder[out[i].Group], eventGroupOrder[out[j].Group]; gi != gj {
			return gi < gj
		}
		return out[i].Slug < out[j].Slug
	})
	return out
}

// LookupLifeEventType resolves a slug, reporting whether it is known.
func LookupLifeEventType(slug string) (LifeEventType, bool) {
	t, ok := lifeEventTypes[strings.TrimSpace(strings.ToLower(slug))]
	return t, ok
}

// validateLifeEventType normalises a slug and refuses one outside the
// catalogue.
//
// Refused rather than stored as-is, like a pet species and unlike a note's
// emotion: a client that invents its own vocabulary writes events that no
// other client can label, and this module is read by a web app, and will be
// read by the API of phase 5. The clients still render an unknown slug rather
// than hiding the row, because a catalogue that shrinks in a later version must
// not make data disappear.
func validateLifeEventType(slug string) (LifeEventType, error) {
	t, ok := LookupLifeEventType(slug)
	if !ok {
		return LifeEventType{}, fmt.Errorf("%w: unknown life event type %q", ErrInvalid, slug)
	}
	return t, nil
}
