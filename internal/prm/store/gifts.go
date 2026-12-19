package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// GiftInput is the writable part of a gift.
//
// Amount is a pointer because "I do not know what it cost" is a real answer and
// not a zero: a gift received rarely comes with a price, and storing 0 would
// make it look free.
type GiftInput struct {
	Name     string `json:"name"`
	Occasion string `json:"occasion"`
	Status   string `json:"status"`
	Amount   *int64 `json:"amount"`
	Currency string `json:"currency"`
	Note     string `json:"note"`
}

const giftColumns = `id, book, contact, name, occasion, status, amount, currency, note, created_at, updated_at`

// normaliseGift validates the input and resolves the amount and currency
// together, since neither means anything without the other.
func normaliseGift(in GiftInput) (GiftInput, error) {
	out := in
	out.Name = strings.TrimSpace(in.Name)
	if out.Name == "" {
		return GiftInput{}, fmt.Errorf("%w: a gift needs a name", ErrInvalid)
	}
	status, err := normaliseGiftStatus(in.Status)
	if err != nil {
		return GiftInput{}, err
	}
	out.Status = status
	switch {
	case in.Amount == nil:
		// No price, so no currency either. A currency on its own would be
		// stored and then displayed next to nothing.
		out.Currency = ""
	case *in.Amount < 0:
		// A negative gift is not a gift. Debts are the thing with a sign, and
		// they express it with a direction rather than a minus.
		return GiftInput{}, fmt.Errorf("%w: a gift amount cannot be negative", ErrInvalid)
	default:
		currency, err := normaliseCurrency(in.Currency)
		if err != nil {
			return GiftInput{}, err
		}
		out.Currency = currency
	}
	return out, nil
}

// CreateGift stores a gift for a contact.
func (s *Store) CreateGift(sc Scope, in GiftInput) (Gift, error) {
	if err := sc.Validate(); err != nil {
		return Gift{}, err
	}
	norm, err := normaliseGift(in)
	if err != nil {
		return Gift{}, err
	}
	now := s.nowUnix()
	res, err := s.db.Exec(
		`INSERT INTO gifts (user, book, contact, name, occasion, status, amount, currency, note, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sc.User, sc.Book, sc.Contact, norm.Name, norm.Occasion, norm.Status,
		nullInt64(norm.Amount), norm.Currency, norm.Note, now, now)
	if err != nil {
		return Gift{}, fmt.Errorf("prm: insert gift: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Gift{}, fmt.Errorf("prm: insert gift id: %w", err)
	}
	return s.GetGift(sc.User, id)
}

// ListGifts returns the gifts of a contact. Ideas come first, because the list
// is read when deciding what to give, and within a status the newest first.
func (s *Store) ListGifts(sc Scope) ([]Gift, error) {
	if err := sc.Validate(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(
		`SELECT `+giftColumns+` FROM gifts
		  WHERE user = ? AND book = ? AND contact = ?
		  ORDER BY status = 'idea' DESC, created_at DESC, id DESC`,
		sc.User, sc.Book, sc.Contact)
	if err != nil {
		return nil, fmt.Errorf("prm: list gifts: %w", err)
	}
	return collectGifts(rows)
}

// GetGift reads one gift of an owner.
func (s *Store) GetGift(user string, id int64) (Gift, error) {
	if strings.TrimSpace(user) == "" {
		return Gift{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	row := s.db.QueryRow(`SELECT `+giftColumns+` FROM gifts WHERE id = ? AND user = ?`, id, user)
	g, err := scanGift(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Gift{}, ErrNotFound
	}
	return g, err
}

// UpdateGift replaces the writable fields of a gift. An idea that becomes a
// given present is the same row with a new status, which is the whole reason
// the direction is not a column of its own.
func (s *Store) UpdateGift(user string, id int64, in GiftInput) (Gift, error) {
	if strings.TrimSpace(user) == "" {
		return Gift{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	norm, err := normaliseGift(in)
	if err != nil {
		return Gift{}, err
	}
	if _, err := s.GetGift(user, id); err != nil {
		return Gift{}, err
	}
	if _, err := s.db.Exec(
		`UPDATE gifts SET name = ?, occasion = ?, status = ?, amount = ?, currency = ?, note = ?, updated_at = ?
		  WHERE id = ? AND user = ?`,
		norm.Name, norm.Occasion, norm.Status, nullInt64(norm.Amount), norm.Currency,
		norm.Note, s.nowUnix(), id, user); err != nil {
		return Gift{}, fmt.Errorf("prm: update gift: %w", err)
	}
	return s.GetGift(user, id)
}

// DeleteGift removes a gift of an owner.
func (s *Store) DeleteGift(user string, id int64) error {
	return s.deleteByID("gifts", user, id)
}

func collectGifts(rows *sql.Rows) ([]Gift, error) {
	defer func() { _ = rows.Close() }()
	list := make([]Gift, 0, 8)
	for rows.Next() {
		g, err := scanGift(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("prm: read gifts: %w", err)
	}
	return list, nil
}

func scanGift(sc scanner) (Gift, error) {
	var g Gift
	var amount sql.NullInt64
	if err := sc.Scan(&g.ID, &g.Book, &g.Contact, &g.Name, &g.Occasion, &g.Status,
		&amount, &g.Currency, &g.Note, &g.CreatedAt, &g.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Gift{}, err
		}
		return Gift{}, fmt.Errorf("prm: scan gift: %w", err)
	}
	g.Amount = int64Ptr(amount)
	return g, nil
}
