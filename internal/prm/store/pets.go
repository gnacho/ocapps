package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// PetInput is the writable part of a pet. Born and Died are optional civil
// dates: a pet adopted as an adult often has no known birthday at all, and one
// known as "March 2019" is still worth storing.
type PetInput struct {
	Name    string     `json:"name"`
	Species string     `json:"species"`
	Breed   string     `json:"breed"`
	Born    *CivilDate `json:"born"`
	Died    *CivilDate `json:"died"`
	Note    string     `json:"note"`
}

const petColumns = `id, book, contact, name, species, breed, born_year, born_month, born_day, ` +
	`died_year, died_month, died_day, note, created_at, updated_at`

// normalisePet validates the input of a pet.
func normalisePet(in PetInput) (PetInput, error) {
	out := in
	out.Name = strings.TrimSpace(in.Name)
	if out.Name == "" {
		return PetInput{}, fmt.Errorf("%w: a pet needs a name", ErrInvalid)
	}
	species, err := validatePetSpecies(in.Species)
	if err != nil {
		return PetInput{}, err
	}
	out.Species = species
	born, err := validateCivil(in.Born)
	if err != nil {
		return PetInput{}, fmt.Errorf("%w (born)", err)
	}
	out.Born = born
	died, err := validateCivil(in.Died)
	if err != nil {
		return PetInput{}, fmt.Errorf("%w (died)", err)
	}
	out.Died = died
	// Only compared when both years are known. Without them the order of two
	// civil dates is unknowable, and refusing the pair would reject the common
	// case of a death date recorded for an animal whose birth year was never
	// known.
	if born != nil && died != nil && born.Year != nil && died.Year != nil {
		if civilBefore(*died, *born) {
			return PetInput{}, fmt.Errorf("%w: a pet cannot have died before it was born", ErrInvalid)
		}
	}
	return out, nil
}

// civilBefore reports whether a comes strictly before b. Both years must be
// known; the caller checks that.
func civilBefore(a, b CivilDate) bool {
	if *a.Year != *b.Year {
		return *a.Year < *b.Year
	}
	if a.Month != b.Month {
		return a.Month < b.Month
	}
	return a.Day < b.Day
}

// civilParts splits an optional civil date into its three SQL arguments.
func civilParts(d *CivilDate) (any, any, any) {
	if d == nil {
		return nil, nil, nil
	}
	return nullInt(d.Year), d.Month, d.Day
}

// CreatePet stores a pet for a contact.
func (s *Store) CreatePet(sc Scope, in PetInput) (Pet, error) {
	if err := sc.Validate(); err != nil {
		return Pet{}, err
	}
	norm, err := normalisePet(in)
	if err != nil {
		return Pet{}, err
	}
	bornYear, bornMonth, bornDay := civilParts(norm.Born)
	diedYear, diedMonth, diedDay := civilParts(norm.Died)
	now := s.nowUnix()
	res, err := s.db.Exec(
		`INSERT INTO pets (user, book, contact, name, species, breed,
		                   born_year, born_month, born_day, died_year, died_month, died_day,
		                   note, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sc.User, sc.Book, sc.Contact, norm.Name, norm.Species, norm.Breed,
		bornYear, bornMonth, bornDay, diedYear, diedMonth, diedDay,
		norm.Note, now, now)
	if err != nil {
		return Pet{}, fmt.Errorf("prm: insert pet: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Pet{}, fmt.Errorf("prm: insert pet id: %w", err)
	}
	return s.GetPet(sc.User, id)
}

// ListPets returns the pets of a contact, the living ones first and then by
// name. A pet that has died stays in the list on purpose: it is part of the
// history of the person, and deleting it is the user's call, not the app's.
func (s *Store) ListPets(sc Scope) ([]Pet, error) {
	if err := sc.Validate(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(
		`SELECT `+petColumns+` FROM pets
		  WHERE user = ? AND book = ? AND contact = ?
		  ORDER BY died_month IS NOT NULL, name COLLATE NOCASE, id`,
		sc.User, sc.Book, sc.Contact)
	if err != nil {
		return nil, fmt.Errorf("prm: list pets: %w", err)
	}
	return collectPets(rows)
}

// GetPet reads one pet of an owner.
func (s *Store) GetPet(user string, id int64) (Pet, error) {
	if strings.TrimSpace(user) == "" {
		return Pet{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	row := s.db.QueryRow(`SELECT `+petColumns+` FROM pets WHERE id = ? AND user = ?`, id, user)
	p, err := scanPet(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Pet{}, ErrNotFound
	}
	return p, err
}

// UpdatePet replaces the writable fields of a pet.
func (s *Store) UpdatePet(user string, id int64, in PetInput) (Pet, error) {
	if strings.TrimSpace(user) == "" {
		return Pet{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	norm, err := normalisePet(in)
	if err != nil {
		return Pet{}, err
	}
	if _, err := s.GetPet(user, id); err != nil {
		return Pet{}, err
	}
	bornYear, bornMonth, bornDay := civilParts(norm.Born)
	diedYear, diedMonth, diedDay := civilParts(norm.Died)
	if _, err := s.db.Exec(
		`UPDATE pets SET name = ?, species = ?, breed = ?,
		                 born_year = ?, born_month = ?, born_day = ?,
		                 died_year = ?, died_month = ?, died_day = ?,
		                 note = ?, updated_at = ?
		  WHERE id = ? AND user = ?`,
		norm.Name, norm.Species, norm.Breed,
		bornYear, bornMonth, bornDay, diedYear, diedMonth, diedDay,
		norm.Note, s.nowUnix(), id, user); err != nil {
		return Pet{}, fmt.Errorf("prm: update pet: %w", err)
	}
	return s.GetPet(user, id)
}

// DeletePet removes a pet of an owner.
func (s *Store) DeletePet(user string, id int64) error {
	return s.deleteByID("pets", user, id)
}

func collectPets(rows *sql.Rows) ([]Pet, error) {
	defer func() { _ = rows.Close() }()
	list := make([]Pet, 0, 8)
	for rows.Next() {
		p, err := scanPet(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("prm: read pets: %w", err)
	}
	return list, nil
}

func scanPet(sc scanner) (Pet, error) {
	var p Pet
	var bornYear, bornMonth, bornDay sql.NullInt64
	var diedYear, diedMonth, diedDay sql.NullInt64
	if err := sc.Scan(&p.ID, &p.Book, &p.Contact, &p.Name, &p.Species, &p.Breed,
		&bornYear, &bornMonth, &bornDay, &diedYear, &diedMonth, &diedDay,
		&p.Note, &p.CreatedAt, &p.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Pet{}, err
		}
		return Pet{}, fmt.Errorf("prm: scan pet: %w", err)
	}
	p.Born = civilFrom(bornYear, bornMonth, bornDay)
	p.Died = civilFrom(diedYear, diedMonth, diedDay)
	return p, nil
}

// civilFrom rebuilds an optional civil date from its columns. The month decides
// whether the date exists: the schema ties month and day together and allows a
// year only alongside them, so a year on its own cannot be stored.
func civilFrom(year, month, day sql.NullInt64) *CivilDate {
	if !month.Valid {
		return nil
	}
	return &CivilDate{Year: intPtr(year), Month: int(month.Int64), Day: int(day.Int64)}
}
