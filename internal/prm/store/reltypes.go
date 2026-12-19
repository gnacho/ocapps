package store

import (
	"fmt"
	"sort"
	"strings"
)

// RelationshipType is one entry of the relationship catalogue: the slug stored
// in the `type` column, the slug the same row reads as from the other end, and
// the group the UI uses to order the picker.
//
// The catalogue lives in Go rather than in a table because the `type` column
// holds a slug, not a foreign key: a new type is a new entry here, with no
// migration and no risk of a row pointing at a type id that was edited away.
// The price is that user-defined types, which Monica does support, are not
// possible yet; that needs a types table and a merge story for the built-ins.
type RelationshipType struct {
	Slug    string `json:"slug"`
	Inverse string `json:"inverse"`
	Group   string `json:"group"`
}

// Symmetric reports whether the type reads the same from both ends, which is
// what lets the UI say "sibling of" in either direction without asking which
// row it is looking at.
func (t RelationshipType) Symmetric() bool { return t.Slug == t.Inverse }

// Relationship type groups.
const (
	GroupFamily     = "family"
	GroupRomantic   = "romantic"
	GroupFriendship = "friendship"
	GroupWork       = "work"
	GroupOther      = "other"
)

// relationshipTypes is the built-in catalogue, keyed by slug. Every entry's
// inverse is also an entry, and inverting twice returns the original: both are
// asserted by the tests, since a one-way inverse would make a relationship
// invisible from one of its ends.
var relationshipTypes = map[string]RelationshipType{
	// Family.
	"parent":       {Slug: "parent", Inverse: "child", Group: GroupFamily},
	"child":        {Slug: "child", Inverse: "parent", Group: GroupFamily},
	"sibling":      {Slug: "sibling", Inverse: "sibling", Group: GroupFamily},
	"grandparent":  {Slug: "grandparent", Inverse: "grandchild", Group: GroupFamily},
	"grandchild":   {Slug: "grandchild", Inverse: "grandparent", Group: GroupFamily},
	"uncle_aunt":   {Slug: "uncle_aunt", Inverse: "nephew_niece", Group: GroupFamily},
	"nephew_niece": {Slug: "nephew_niece", Inverse: "uncle_aunt", Group: GroupFamily},
	"cousin":       {Slug: "cousin", Inverse: "cousin", Group: GroupFamily},
	"godparent":    {Slug: "godparent", Inverse: "godchild", Group: GroupFamily},
	"godchild":     {Slug: "godchild", Inverse: "godparent", Group: GroupFamily},

	// Romantic.
	"spouse":    {Slug: "spouse", Inverse: "spouse", Group: GroupRomantic},
	"partner":   {Slug: "partner", Inverse: "partner", Group: GroupRomantic},
	"ex_spouse": {Slug: "ex_spouse", Inverse: "ex_spouse", Group: GroupRomantic},

	// Friendship.
	"friend":      {Slug: "friend", Inverse: "friend", Group: GroupFriendship},
	"best_friend": {Slug: "best_friend", Inverse: "best_friend", Group: GroupFriendship},

	// Work.
	"boss":        {Slug: "boss", Inverse: "subordinate", Group: GroupWork},
	"subordinate": {Slug: "subordinate", Inverse: "boss", Group: GroupWork},
	"colleague":   {Slug: "colleague", Inverse: "colleague", Group: GroupWork},
	"mentor":      {Slug: "mentor", Inverse: "mentee", Group: GroupWork},
	"mentee":      {Slug: "mentee", Inverse: "mentor", Group: GroupWork},

	// Other.
	"neighbour": {Slug: "neighbour", Inverse: "neighbour", Group: GroupOther},
	"teacher":   {Slug: "teacher", Inverse: "student", Group: GroupOther},
	"student":   {Slug: "student", Inverse: "teacher", Group: GroupOther},
}

// familyGroups are the groups walked by the relationship graph: a family tree
// follows blood and marriage, not the people you work with.
var familyGroups = map[string]bool{GroupFamily: true, GroupRomantic: true}

// RelationshipTypes returns the catalogue sorted by group and slug, so the API
// answer is stable and the UI does not have to invent an order.
func RelationshipTypes() []RelationshipType {
	groupOrder := map[string]int{
		GroupFamily: 0, GroupRomantic: 1, GroupFriendship: 2, GroupWork: 3, GroupOther: 4,
	}
	out := make([]RelationshipType, 0, len(relationshipTypes))
	for _, t := range relationshipTypes {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool {
		if gi, gj := groupOrder[out[i].Group], groupOrder[out[j].Group]; gi != gj {
			return gi < gj
		}
		return out[i].Slug < out[j].Slug
	})
	return out
}

// LookupRelationshipType resolves a slug, reporting whether it is known.
func LookupRelationshipType(slug string) (RelationshipType, bool) {
	t, ok := relationshipTypes[strings.TrimSpace(slug)]
	return t, ok
}

// validateRelationshipType refuses a slug that is not in the catalogue. An
// unknown slug is rejected rather than stored, because a row nobody can invert
// is a relationship that disappears from one of its two ends.
func validateRelationshipType(slug string) (RelationshipType, error) {
	t, ok := LookupRelationshipType(slug)
	if !ok {
		return RelationshipType{}, fmt.Errorf("%w: unknown relationship type %q", ErrInvalid, slug)
	}
	return t, nil
}

// inverseOf returns the slug a relationship reads as from the other end. An
// unknown slug is returned unchanged: it can only come from a row written by
// an older version, and showing it as-is beats hiding the relationship.
func inverseOf(slug string) string {
	if t, ok := relationshipTypes[slug]; ok {
		return t.Inverse
	}
	return slug
}
