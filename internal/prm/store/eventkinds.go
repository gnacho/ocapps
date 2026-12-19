package store

import (
	"fmt"
	"sort"
	"strings"
)

// LifeEventKind is one entry of the life event catalogue: the slug stored in
// the `kind` column of `life_events`.
//
// It follows the relationship type and pet species catalogues: a slug
// validated in Go rather than a foreign key, so a new kind is a new entry here
// with no migration and no row pointing at an id that was edited away. The
// catalogue earns a translated label in the client, and the specifics of the
// event go in the free text title and description, which is what keeps the
// list short: `other` plus a title covers everything the list does not name.
type LifeEventKind struct {
	Slug string `json:"slug"`
}

// Life event slugs. `EventKindOther` is a real answer, not a fallback for an
// unrecorded value: "I did not say what kind of event this was" is not a kind,
// and making the client pick it keeps the vocabulary honest.
const (
	EventKindMet       = "met"
	EventKindMoved     = "moved"
	EventKindNewJob    = "new_job"
	EventKindGraduated = "graduated"
	EventKindEngaged   = "engaged"
	EventKindMarried   = "married"
	EventKindRetired   = "retired"
	EventKindOther     = "other"
)

// lifeEventKinds is the built-in catalogue, keyed by slug. The list is short on
// purpose: milestones worth an icon, not an attempt to name every thing that
// can happen to a person.
var lifeEventKinds = map[string]LifeEventKind{
	EventKindMet:       {Slug: EventKindMet},
	EventKindMoved:     {Slug: EventKindMoved},
	EventKindNewJob:    {Slug: EventKindNewJob},
	EventKindGraduated: {Slug: EventKindGraduated},
	EventKindEngaged:   {Slug: EventKindEngaged},
	EventKindMarried:   {Slug: EventKindMarried},
	EventKindRetired:   {Slug: EventKindRetired},
	EventKindOther:     {Slug: EventKindOther},
}

// lifeEventKindOrder keeps `other` last in the served catalogue, like the pet
// species. The rest is alphabetical by slug, which the client relabels in its
// own language anyway; what matters is that the order is stable.
var lifeEventKindOrder = map[string]int{EventKindOther: 1}

// LifeEventKindCatalogue returns the catalogue, with `other` last.
func LifeEventKindCatalogue() []LifeEventKind {
	out := make([]LifeEventKind, 0, len(lifeEventKinds))
	for _, k := range lifeEventKinds {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if oi, oj := lifeEventKindOrder[out[i].Slug], lifeEventKindOrder[out[j].Slug]; oi != oj {
			return oi < oj
		}
		return out[i].Slug < out[j].Slug
	})
	return out
}

// LookupLifeEventKind resolves a slug, reporting whether it is known.
func LookupLifeEventKind(slug string) (LifeEventKind, bool) {
	k, ok := lifeEventKinds[strings.TrimSpace(strings.ToLower(slug))]
	return k, ok
}

// validateLifeEventKind normalises and refuses a slug outside the catalogue.
//
// Like a pet species, an unknown kind costs nothing to store, but it is still
// rejected so the client cannot quietly invent a vocabulary the catalogue
// endpoint does not serve and that no other client can label.
func validateLifeEventKind(slug string) (string, error) {
	k, ok := LookupLifeEventKind(slug)
	if !ok {
		return "", fmt.Errorf("%w: unknown life event kind %q", ErrInvalid, slug)
	}
	return k.Slug, nil
}
