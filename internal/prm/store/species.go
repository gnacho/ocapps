package store

import (
	"fmt"
	"sort"
	"strings"
)

// PetSpecies is one entry of the pet species catalogue: the slug stored in the
// `species` column of `pets`.
//
// It follows the relationship type catalogue of phase 2: a slug validated in Go
// rather than a foreign key, so a new species is a new entry here with no
// migration and no row pointing at an id that was edited away. What the
// catalogue buys is a translated label and an icon in the client; what it costs
// is that the list is closed, which is why `other` exists and why the exact
// animal goes in the free text `breed`. An axolotl is `other` plus its name,
// not a pull request.
type PetSpecies struct {
	Slug string `json:"slug"`
}

// Pet species slugs. `SpeciesOther` is deliberately part of the catalogue
// rather than a fallback for an empty value: "a pet whose species I did not
// record" and "a pet that is none of the listed species" are different
// answers, and only the second one is a species.
const (
	SpeciesDog     = "dog"
	SpeciesCat     = "cat"
	SpeciesBird    = "bird"
	SpeciesFish    = "fish"
	SpeciesReptile = "reptile"
	SpeciesRabbit  = "rabbit"
	SpeciesRodent  = "rodent"
	SpeciesHorse   = "horse"
	SpeciesOther   = "other"
)

// petSpecies is the built-in catalogue, keyed by slug.
//
// The list is short on purpose. A catalogue that tries to name every animal
// someone might keep is a worse version of free text: it is never complete, and
// every gap looks like a bug to whoever hits it. These are the groups worth an
// icon; the rest is `other` with a breed.
var petSpecies = map[string]PetSpecies{
	SpeciesDog:     {Slug: SpeciesDog},
	SpeciesCat:     {Slug: SpeciesCat},
	SpeciesBird:    {Slug: SpeciesBird},
	SpeciesFish:    {Slug: SpeciesFish},
	SpeciesReptile: {Slug: SpeciesReptile},
	SpeciesRabbit:  {Slug: SpeciesRabbit},
	SpeciesRodent:  {Slug: SpeciesRodent},
	SpeciesHorse:   {Slug: SpeciesHorse},
	SpeciesOther:   {Slug: SpeciesOther},
}

// speciesOrder keeps `other` last in the served catalogue. The rest is
// alphabetical by slug, which the client relabels and reorders in its own
// language anyway; what matters here is that the order is stable.
var speciesOrder = map[string]int{SpeciesOther: 1}

// PetSpeciesCatalogue returns the catalogue, with `other` last.
func PetSpeciesCatalogue() []PetSpecies {
	out := make([]PetSpecies, 0, len(petSpecies))
	for _, s := range petSpecies {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if oi, oj := speciesOrder[out[i].Slug], speciesOrder[out[j].Slug]; oi != oj {
			return oi < oj
		}
		return out[i].Slug < out[j].Slug
	})
	return out
}

// LookupPetSpecies resolves a slug, reporting whether it is known.
func LookupPetSpecies(slug string) (PetSpecies, bool) {
	s, ok := petSpecies[strings.TrimSpace(strings.ToLower(slug))]
	return s, ok
}

// validatePetSpecies normalises and refuses a slug outside the catalogue.
//
// Unlike a relationship type, an unknown species costs nothing to store: there
// is no inverse to compute and nothing disappears. It is still rejected, so
// that the client cannot quietly invent a vocabulary the catalogue endpoint
// does not serve and that no other client can label.
func validatePetSpecies(slug string) (string, error) {
	s, ok := LookupPetSpecies(slug)
	if !ok {
		return "", fmt.Errorf("%w: unknown pet species %q", ErrInvalid, slug)
	}
	return s.Slug, nil
}
