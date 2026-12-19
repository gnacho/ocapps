package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// DebtInput is the writable part of a debt.
//
// Amount is a plain int64 in minor units, not a pointer: a debt whose amount is
// unknown is not a debt worth recording, unlike a gift whose price nobody knows.
type DebtInput struct {
	Direction string `json:"direction"`
	Amount    int64  `json:"amount"`
	Currency  string `json:"currency"`
	Reason    string `json:"reason"`
	Status    string `json:"status"`
}

// DebtBalance is the outstanding total of one currency for one contact.
//
// TheyOwe and IOwe are kept apart and Net is their difference. A net alone
// would report zero for "they owe me 50 and I owe them 50", which is two open
// debts and two conversations, not a settled account.
type DebtBalance struct {
	Currency string `json:"currency"`
	TheyOwe  int64  `json:"they_owe"`
	IOwe     int64  `json:"i_owe"`
	Net      int64  `json:"net"`
}

const debtColumns = `id, book, contact, direction, amount, currency, reason, status, settled_at, created_at, updated_at`

// normaliseDebt validates the input of a debt.
func normaliseDebt(in DebtInput) (DebtInput, error) {
	out := in
	direction, err := normaliseDebtDirection(in.Direction)
	if err != nil {
		return DebtInput{}, err
	}
	out.Direction = direction
	status, err := normaliseDebtStatus(in.Status)
	if err != nil {
		return DebtInput{}, err
	}
	out.Status = status
	if in.Amount <= 0 {
		// A negative amount is the other direction, which Direction already
		// says, and zero is not a debt. Allowing either would mean every
		// balance had to decide what a signed amount means on top of the
		// direction.
		return DebtInput{}, fmt.Errorf("%w: a debt amount must be positive", ErrInvalid)
	}
	currency, err := normaliseCurrency(in.Currency)
	if err != nil {
		return DebtInput{}, err
	}
	out.Currency = currency
	return out, nil
}

// CreateDebt stores a debt for a contact.
func (s *Store) CreateDebt(sc Scope, in DebtInput) (Debt, error) {
	if err := sc.Validate(); err != nil {
		return Debt{}, err
	}
	norm, err := normaliseDebt(in)
	if err != nil {
		return Debt{}, err
	}
	now := s.nowUnix()
	// A debt created as already settled is settled now: the schema refuses a
	// settled row with no date, and the alternative is asking the client for a
	// timestamp it has no better guess for.
	var settled *int64
	if norm.Status == "settled" {
		settled = &now
	}
	res, err := s.db.Exec(
		`INSERT INTO debts (user, book, contact, direction, amount, currency, reason, status, settled_at, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sc.User, sc.Book, sc.Contact, norm.Direction, norm.Amount, norm.Currency,
		norm.Reason, norm.Status, nullInt64(settled), now, now)
	if err != nil {
		return Debt{}, fmt.Errorf("prm: insert debt: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Debt{}, fmt.Errorf("prm: insert debt id: %w", err)
	}
	return s.GetDebt(sc.User, id)
}

// ListDebts returns the debts of a contact, the open ones first and the newest
// of each before the older.
func (s *Store) ListDebts(sc Scope) ([]Debt, error) {
	if err := sc.Validate(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(
		`SELECT `+debtColumns+` FROM debts
		  WHERE user = ? AND book = ? AND contact = ?
		  ORDER BY status = 'outstanding' DESC, created_at DESC, id DESC`,
		sc.User, sc.Book, sc.Contact)
	if err != nil {
		return nil, fmt.Errorf("prm: list debts: %w", err)
	}
	return collectDebts(rows)
}

// DebtBalances totals the outstanding debts of a contact, one row per currency.
//
// Currencies are never added together and no rate is ever applied: this module
// has no exchange rates, and a total that mixed euros with pounds would be a
// number that looks authoritative and is wrong. Two currencies mean two
// balances, which is also what the user actually owes.
func (s *Store) DebtBalances(sc Scope) ([]DebtBalance, error) {
	if err := sc.Validate(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(
		`SELECT currency,
		        COALESCE(SUM(CASE WHEN direction = 'they_owe' THEN amount ELSE 0 END), 0),
		        COALESCE(SUM(CASE WHEN direction = 'i_owe'    THEN amount ELSE 0 END), 0)
		   FROM debts
		  WHERE user = ? AND book = ? AND contact = ? AND status = 'outstanding'
		  GROUP BY currency
		  ORDER BY currency`,
		sc.User, sc.Book, sc.Contact)
	if err != nil {
		return nil, fmt.Errorf("prm: debt balances: %w", err)
	}
	defer func() { _ = rows.Close() }()
	list := make([]DebtBalance, 0, 2)
	for rows.Next() {
		var b DebtBalance
		if err := rows.Scan(&b.Currency, &b.TheyOwe, &b.IOwe); err != nil {
			return nil, fmt.Errorf("prm: scan debt balance: %w", err)
		}
		b.Net = b.TheyOwe - b.IOwe
		list = append(list, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("prm: read debt balances: %w", err)
	}
	return list, nil
}

// GetDebt reads one debt of an owner.
func (s *Store) GetDebt(user string, id int64) (Debt, error) {
	if strings.TrimSpace(user) == "" {
		return Debt{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	row := s.db.QueryRow(`SELECT `+debtColumns+` FROM debts WHERE id = ? AND user = ?`, id, user)
	d, err := scanDebt(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Debt{}, ErrNotFound
	}
	return d, err
}

// UpdateDebt replaces the writable fields of a debt.
//
// Settling is idempotent, like completing a task: a debt that was already
// settled keeps its original settlement date, so re-saving the row does not
// move when it was paid. Reopening clears the date, because an outstanding
// debt with a settlement date is a contradiction the schema refuses anyway.
func (s *Store) UpdateDebt(user string, id int64, in DebtInput) (Debt, error) {
	if strings.TrimSpace(user) == "" {
		return Debt{}, fmt.Errorf("%w: missing owner", ErrInvalid)
	}
	norm, err := normaliseDebt(in)
	if err != nil {
		return Debt{}, err
	}
	current, err := s.GetDebt(user, id)
	if err != nil {
		return Debt{}, err
	}
	now := s.nowUnix()
	settled := current.SettledAt
	switch {
	case norm.Status == "settled" && settled == nil:
		settled = &now
	case norm.Status != "settled":
		settled = nil
	}
	if _, err := s.db.Exec(
		`UPDATE debts SET direction = ?, amount = ?, currency = ?, reason = ?, status = ?, settled_at = ?, updated_at = ?
		  WHERE id = ? AND user = ?`,
		norm.Direction, norm.Amount, norm.Currency, norm.Reason, norm.Status,
		nullInt64(settled), now, id, user); err != nil {
		return Debt{}, fmt.Errorf("prm: update debt: %w", err)
	}
	return s.GetDebt(user, id)
}

// DeleteDebt removes a debt of an owner.
func (s *Store) DeleteDebt(user string, id int64) error {
	return s.deleteByID("debts", user, id)
}

func collectDebts(rows *sql.Rows) ([]Debt, error) {
	defer func() { _ = rows.Close() }()
	list := make([]Debt, 0, 8)
	for rows.Next() {
		d, err := scanDebt(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("prm: read debts: %w", err)
	}
	return list, nil
}

func scanDebt(sc scanner) (Debt, error) {
	var d Debt
	var settled sql.NullInt64
	if err := sc.Scan(&d.ID, &d.Book, &d.Contact, &d.Direction, &d.Amount, &d.Currency,
		&d.Reason, &d.Status, &settled, &d.CreatedAt, &d.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Debt{}, err
		}
		return Debt{}, fmt.Errorf("prm: scan debt: %w", err)
	}
	d.SettledAt = int64Ptr(settled)
	return d, nil
}
