package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Relationship is a link between two contacts, always presented from the point
// of view of one of its two ends.
//
// `Type` answers "what is Other to Contact": the row behind {Contact: "B",
// Other: "A", Type: "parent"} means "A is B's parent", which is what a contact
// sheet wants to print next to A's name. Read from A, the same row is returned
// as {Contact: "A", Other: "B", Type: "child"} with Reverse set, because the
// stored direction was the other one.
type Relationship struct {
	ID        int64  `json:"id"`
	Book      string `json:"book"`
	Contact   string `json:"contact"`
	Other     string `json:"other,omitempty"`
	OtherName string `json:"other_name,omitempty"`
	Type      string `json:"type"`
	Group     string `json:"group"`
	Note      string `json:"note,omitempty"`
	// Reverse marks a row stored the other way round. An update that carries a
	// type has to know which end it is editing from, so the client echoes the
	// contact it is looking at instead of guessing.
	Reverse   bool  `json:"reverse"`
	CreatedAt int64 `json:"created_at"`
	UpdatedAt int64 `json:"updated_at"`
}

// RelationshipInput is the writable part of a relationship. Exactly one of
// Other (a vCard UID in the same address book) and OtherName (a free text name
// for someone with no contact sheet) is expected.
type RelationshipInput struct {
	Other     string `json:"other"`
	OtherName string `json:"other_name"`
	Type      string `json:"type"`
	Note      string `json:"note"`
	// Perspective is the contact the client is editing from, used to interpret
	// Type on update. Empty means the stored direction.
	Perspective string `json:"perspective"`
}

// CreateRelationship links a contact to another contact of the same address
// book, or to a free text name when the other end has no vCard.
//
// Both ends must live in the same book: a vault is a closed world, and a cross
// book edge would make orphan detection ambiguous about which book the pair
// belongs to.
func (s *Store) CreateRelationship(sc Scope, in RelationshipInput) (Relationship, error) {
	if err := sc.Validate(); err != nil {
		return Relationship{}, err
	}
	t, err := validateRelationshipType(in.Type)
	if err != nil {
		return Relationship{}, err
	}
	other := strings.TrimSpace(in.Other)
	name := strings.TrimSpace(in.OtherName)
	switch {
	case other == "" && name == "":
		return Relationship{}, fmt.Errorf("%w: a relationship needs the other contact or a name", ErrInvalid)
	case other != "" && name != "":
		return Relationship{}, fmt.Errorf("%w: give either the other contact or a name, not both", ErrInvalid)
	case other == sc.Contact:
		return Relationship{}, fmt.Errorf("%w: a contact cannot be related to itself", ErrInvalid)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return Relationship{}, fmt.Errorf("prm: create relationship: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// The unique index catches the same direction; the reverse pair is the
	// same row read the other way, and only Go knows the inverse of a slug.
	if other != "" {
		var n int
		err := tx.QueryRow(
			`SELECT COUNT(*) FROM relationships
			  WHERE user = ? AND book = ? AND contact = ? AND other_contact = ? AND type = ?`,
			sc.User, sc.Book, other, sc.Contact, t.Inverse).Scan(&n)
		if err != nil {
			return Relationship{}, fmt.Errorf("prm: create relationship: %w", err)
		}
		if n > 0 {
			return Relationship{}, fmt.Errorf("%w: that relationship is already recorded", ErrInvalid)
		}
	}

	var otherCol any
	if other != "" {
		otherCol = other
	}
	res, err := tx.Exec(
		`INSERT INTO relationships (user, book, contact, other_contact, other_name, type, note, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sc.User, sc.Book, sc.Contact, otherCol, name, t.Slug, in.Note, s.nowUnix(), s.nowUnix())
	if err != nil {
		if isUniqueViolation(err) {
			return Relationship{}, fmt.Errorf("%w: that relationship is already recorded", ErrInvalid)
		}
		return Relationship{}, fmt.Errorf("prm: insert relationship: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Relationship{}, fmt.Errorf("prm: insert relationship: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Relationship{}, fmt.Errorf("prm: create relationship: %w", err)
	}
	return s.GetRelationship(sc.User, id, sc.Contact)
}

const relColumns = `id, book, contact, other_contact, other_name, type, note, created_at, updated_at`

// ListRelationships returns every relationship a contact takes part in, from
// its own point of view: the rows it owns plus the rows that point at it,
// inverted. Both halves come from one query so the order is stable.
func (s *Store) ListRelationships(sc Scope) ([]Relationship, error) {
	if err := sc.Validate(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(
		`SELECT `+relColumns+`, 0 AS reverse FROM relationships
		  WHERE user = ? AND book = ? AND contact = ?
		 UNION ALL
		 SELECT `+relColumns+`, 1 FROM relationships
		  WHERE user = ? AND book = ? AND other_contact = ?
		 ORDER BY type, id`,
		sc.User, sc.Book, sc.Contact, sc.User, sc.Book, sc.Contact)
	if err != nil {
		return nil, fmt.Errorf("prm: list relationships: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]Relationship, 0, 8)
	for rows.Next() {
		r, err := scanRelationship(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("prm: list relationships: %w", err)
	}
	return out, nil
}

// GetRelationship reads one relationship of an owner, oriented from
// `perspective` when that is the end the caller is looking at.
func (s *Store) GetRelationship(user string, id int64, perspective string) (Relationship, error) {
	if strings.TrimSpace(user) == "" {
		return Relationship{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	row := s.db.QueryRow(
		`SELECT `+relColumns+`, 0 AS reverse FROM relationships WHERE id = ? AND user = ?`, id, user)
	r, err := scanRelationship(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Relationship{}, ErrNotFound
	}
	if err != nil {
		return Relationship{}, err
	}
	if p := strings.TrimSpace(perspective); p != "" && p == r.Other {
		r = r.flip()
	}
	return r, nil
}

// UpdateRelationship replaces the writable fields of a relationship. The type
// is interpreted from `Perspective`, so a client editing the row from the end
// it is displaying does not have to invert the slug itself.
func (s *Store) UpdateRelationship(user string, id int64, in RelationshipInput) (Relationship, error) {
	if strings.TrimSpace(user) == "" {
		return Relationship{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	t, err := validateRelationshipType(in.Type)
	if err != nil {
		return Relationship{}, err
	}
	current, err := s.GetRelationship(user, id, "")
	if err != nil {
		return Relationship{}, err
	}
	// Stored direction. Editing from the other end means the given slug
	// describes the row backwards.
	slug := t.Slug
	perspective := strings.TrimSpace(in.Perspective)
	if perspective != "" && perspective == current.Other {
		slug = t.Inverse
	}
	res, err := s.db.Exec(
		`UPDATE relationships SET type = ?, note = ?, updated_at = ? WHERE id = ? AND user = ?`,
		slug, in.Note, s.nowUnix(), id, user)
	if err != nil {
		if isUniqueViolation(err) {
			return Relationship{}, fmt.Errorf("%w: that relationship is already recorded", ErrInvalid)
		}
		return Relationship{}, fmt.Errorf("prm: update relationship: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return Relationship{}, fmt.Errorf("prm: update relationship: %w", err)
	} else if n == 0 {
		return Relationship{}, ErrNotFound
	}
	return s.GetRelationship(user, id, perspective)
}

// DeleteRelationship removes a relationship of an owner. It is deleted from
// both ends at once, because there is only one row.
func (s *Store) DeleteRelationship(user string, id int64) error {
	return s.deleteByID("relationships", user, id)
}

// flip returns the same row seen from its other end.
func (r Relationship) flip() Relationship {
	f := r
	f.Contact, f.Other = r.Other, r.Contact
	f.OtherName = ""
	f.Type = inverseOf(r.Type)
	f.Group = groupOf(f.Type)
	f.Reverse = !r.Reverse
	return f
}

func groupOf(slug string) string {
	if t, ok := LookupRelationshipType(slug); ok {
		return t.Group
	}
	return GroupOther
}

func scanRelationship(sc scanner) (Relationship, error) {
	var r Relationship
	var other sql.NullString
	var reverse int64
	if err := sc.Scan(&r.ID, &r.Book, &r.Contact, &other, &r.OtherName, &r.Type, &r.Note,
		&r.CreatedAt, &r.UpdatedAt, &reverse); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Relationship{}, err
		}
		return Relationship{}, fmt.Errorf("prm: scan relationship: %w", err)
	}
	r.Other = other.String
	r.Group = groupOf(r.Type)
	if reverse != 0 {
		// The query selected the row as stored; swapping it here keeps the
		// SQL readable and the inversion in one place. flip() sets Reverse.
		r = r.flip()
	}
	return r, nil
}

// isUniqueViolation reports whether an error is the unique index refusing a
// duplicate. The driver's message is matched rather than its code because the
// module is built against both modernc and mattn drivers.
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") || strings.Contains(msg, "constraint failed: relationships")
}

// GraphNode is one person in a relationship graph. Only the UID travels: names
// live in the vCards the client already holds. A node standing for a free text
// name has no UID, so it is given the synthetic id "rel:<row id>" and carries
// its Name.
type GraphNode struct {
	Contact string `json:"contact"`
	Name    string `json:"name,omitempty"`
	Depth   int    `json:"depth"`
}

// GraphEdge is a relationship between two nodes. Type answers "what is To to
// From", matching Relationship.
type GraphEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Type string `json:"type"`
	ID   int64  `json:"id"`
}

// Graph is the neighbourhood of a contact, for drawing a family tree. Layout
// is the client's job: this is the data, not a picture.
type Graph struct {
	Root      string      `json:"root"`
	Depth     int         `json:"depth"`
	Nodes     []GraphNode `json:"nodes"`
	Edges     []GraphEdge `json:"edges"`
	Truncated bool        `json:"truncated"`
}

// Graph limits. A tree is read, not mined: without a cap, one densely linked
// address book answers with itself on every page load.
const (
	defaultGraphDepth = 2
	maxGraphDepth     = 4
	maxGraphNodes     = 200
)

// RelationshipGraph walks the family and romantic links outwards from a
// contact, breadth first, up to `depth` hops. Work and friendship links are
// left out: a family tree follows blood and marriage.
//
// `Truncated` reports that the node cap was reached, so the client can say so
// instead of presenting a partial tree as the whole family.
func (s *Store) RelationshipGraph(sc Scope, depth int) (Graph, error) {
	if err := sc.Validate(); err != nil {
		return Graph{}, err
	}
	switch {
	case depth <= 0:
		depth = defaultGraphDepth
	case depth > maxGraphDepth:
		depth = maxGraphDepth
	}

	g := Graph{Root: sc.Contact, Depth: depth, Nodes: []GraphNode{}, Edges: []GraphEdge{}}
	seenNode := map[string]bool{sc.Contact: true}
	seenEdge := map[int64]bool{}
	g.Nodes = append(g.Nodes, GraphNode{Contact: sc.Contact, Depth: 0})

	frontier := []string{sc.Contact}
	for hop := 1; hop <= depth && len(frontier) > 0; hop++ {
		var next []string
		for _, uid := range frontier {
			rels, err := s.ListRelationships(Scope{User: sc.User, Book: sc.Book, Contact: uid})
			if err != nil {
				return Graph{}, err
			}
			for _, r := range rels {
				if !familyGroups[r.Group] {
					continue
				}
				// A free text end is a leaf: it has no row of its own to walk.
				target := r.Other
				if target == "" {
					target = "rel:" + strconv.FormatInt(r.ID, 10)
				}
				if !seenNode[target] {
					if len(g.Nodes) >= maxGraphNodes {
						g.Truncated = true
						continue
					}
					seenNode[target] = true
					g.Nodes = append(g.Nodes, GraphNode{Contact: target, Name: r.OtherName, Depth: hop})
					if r.Other != "" {
						next = append(next, r.Other)
					}
				}
				if !seenEdge[r.ID] && seenNode[target] {
					seenEdge[r.ID] = true
					g.Edges = append(g.Edges, GraphEdge{From: uid, To: target, Type: r.Type, ID: r.ID})
				}
			}
		}
		frontier = next
	}
	return g, nil
}
