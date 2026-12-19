package store

import (
	"errors"
	"testing"
	"time"
)

func intp(n int) *int     { return &n }
func i64p(n int64) *int64 { return &n }

// TestGiftAmountAndCurrencyTravelTogether pins the invariant the schema and the
// validator both carry: a price with no currency is unreadable, and a currency
// with no price is not a price. Getting this wrong is cheap to do and shows up
// much later as "15 " next to a present.
func TestGiftAmountAndCurrencyTravelTogether(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.CreateGift(scopeA(), GiftInput{Name: "a book", Amount: i64p(1500)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an amount with no currency was accepted: %v", err)
	}
	if _, err := s.CreateGift(scopeA(), GiftInput{Name: "a book", Amount: i64p(1500), Currency: "euro"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a currency that is not a three letter code was accepted: %v", err)
	}
	if _, err := s.CreateGift(scopeA(), GiftInput{Name: "a book", Amount: i64p(-1), Currency: "EUR"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a negative gift amount was accepted: %v", err)
	}

	// A currency with no amount is not an error: it is a field the form left
	// behind. It is dropped rather than stored, so the row cannot come back as
	// a currency attached to nothing.
	g, err := s.CreateGift(scopeA(), GiftInput{Name: "a scarf", Currency: "EUR"})
	if err != nil {
		t.Fatalf("CreateGift: %v", err)
	}
	if g.Amount != nil || g.Currency != "" {
		t.Fatalf("a currency survived with no amount: amount=%v currency=%q", g.Amount, g.Currency)
	}

	// Lower case is what a client sends when it echoes the user's typing.
	priced, err := s.CreateGift(scopeA(), GiftInput{Name: "a record", Amount: i64p(2250), Currency: "eur"})
	if err != nil {
		t.Fatalf("CreateGift priced: %v", err)
	}
	if priced.Currency != "EUR" {
		t.Fatalf("currency = %q, want it upper-cased to EUR", priced.Currency)
	}
	if priced.Amount == nil || *priced.Amount != 2250 {
		t.Fatalf("amount = %v, want 2250 minor units", priced.Amount)
	}
}

// TestGiftStatusCarriesTheDirection is the reason there is no direction column:
// an idea becomes a given present by changing status, on the same row.
func TestGiftStatusCarriesTheDirection(t *testing.T) {
	s := openTestStore(t)

	idea, err := s.CreateGift(scopeA(), GiftInput{Name: "a plant"})
	if err != nil {
		t.Fatalf("CreateGift: %v", err)
	}
	if idea.Status != "idea" {
		t.Fatalf("status = %q, want the default idea", idea.Status)
	}

	given, err := s.UpdateGift(userA, idea.ID, GiftInput{Name: "a plant", Status: "given"})
	if err != nil {
		t.Fatalf("UpdateGift: %v", err)
	}
	if given.ID != idea.ID {
		t.Fatalf("giving the gift made a new row: %d -> %d", idea.ID, given.ID)
	}
	if given.Status != "given" {
		t.Fatalf("status = %q, want given", given.Status)
	}

	if _, err := s.CreateGift(scopeA(), GiftInput{Name: "a plant", Status: "bought"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an unknown gift status was accepted: %v", err)
	}
}

// TestDebtSettlementIsIdempotent checks the half of UpdateDebt that is easy to
// write wrong: re-saving a settled debt must not move the day it was paid, and
// reopening one must not leave a settlement date behind, which the schema
// refuses anyway.
func TestDebtSettlementIsIdempotent(t *testing.T) {
	s := openTestStore(t)

	d, err := s.CreateDebt(scopeA(), DebtInput{Direction: "they_owe", Amount: 5000, Currency: "EUR", Reason: "dinner"})
	if err != nil {
		t.Fatalf("CreateDebt: %v", err)
	}
	if d.Status != "outstanding" || d.SettledAt != nil {
		t.Fatalf("a new debt is not open: status=%q settled_at=%v", d.Status, d.SettledAt)
	}

	settled, err := s.UpdateDebt(userA, d.ID, DebtInput{Direction: "they_owe", Amount: 5000, Currency: "EUR", Status: "settled"})
	if err != nil {
		t.Fatalf("settle: %v", err)
	}
	if settled.SettledAt == nil {
		t.Fatal("a settled debt has no settlement date")
	}
	when := *settled.SettledAt

	// The clock moves; saving the row again must not.
	s.SetClock(func() time.Time { return fixedNow.Add(72 * time.Hour) })
	again, err := s.UpdateDebt(userA, d.ID, DebtInput{Direction: "they_owe", Amount: 5000, Currency: "EUR", Reason: "dinner out", Status: "settled"})
	if err != nil {
		t.Fatalf("re-save: %v", err)
	}
	if again.SettledAt == nil || *again.SettledAt != when {
		t.Fatalf("settled_at moved on a plain edit: %v -> %v", when, again.SettledAt)
	}

	reopened, err := s.UpdateDebt(userA, d.ID, DebtInput{Direction: "they_owe", Amount: 5000, Currency: "EUR", Status: "outstanding"})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if reopened.SettledAt != nil {
		t.Fatalf("an outstanding debt kept its settlement date: %v", reopened.SettledAt)
	}
}

// TestDebtRequiresADirectionAndAPositiveAmount covers the fields with no
// sensible default. A debt of zero and a debt with no stated direction are both
// rows that cannot be read back as a fact.
func TestDebtRequiresADirectionAndAPositiveAmount(t *testing.T) {
	s := openTestStore(t)

	cases := []struct {
		name string
		in   DebtInput
	}{
		{"no direction", DebtInput{Amount: 100, Currency: "EUR"}},
		{"unknown direction", DebtInput{Direction: "owes_me", Amount: 100, Currency: "EUR"}},
		{"zero amount", DebtInput{Direction: "i_owe", Amount: 0, Currency: "EUR"}},
		{"negative amount", DebtInput{Direction: "i_owe", Amount: -100, Currency: "EUR"}},
		{"no currency", DebtInput{Direction: "i_owe", Amount: 100}},
		{"unknown status", DebtInput{Direction: "i_owe", Amount: 100, Currency: "EUR", Status: "paid"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := s.CreateDebt(scopeA(), c.in); !errors.Is(err, ErrInvalid) {
				t.Fatalf("accepted %s: %v", c.name, err)
			}
		})
	}

	// Created as already settled: the date has to be filled in, because the
	// schema refuses a settled row without one.
	settled, err := s.CreateDebt(scopeA(), DebtInput{Direction: "i_owe", Amount: 100, Currency: "EUR", Status: "settled"})
	if err != nil {
		t.Fatalf("CreateDebt settled: %v", err)
	}
	if settled.SettledAt == nil {
		t.Fatal("a debt created as settled has no settlement date")
	}
}

// TestDebtBalancesNeverMixCurrencies is the test the whole money design exists
// for. Two currencies give two balances and no grand total, and a currency
// where both directions are open shows both halves rather than a net of zero
// that reads as "nothing owed".
func TestDebtBalancesNeverMixCurrencies(t *testing.T) {
	s := openTestStore(t)

	seed := []DebtInput{
		{Direction: "they_owe", Amount: 5000, Currency: "EUR"},
		{Direction: "i_owe", Amount: 5000, Currency: "EUR"},
		{Direction: "they_owe", Amount: 2000, Currency: "GBP"},
		// Settled debts are history, not a balance.
		{Direction: "they_owe", Amount: 999999, Currency: "EUR", Status: "settled"},
	}
	for i, in := range seed {
		if _, err := s.CreateDebt(scopeA(), in); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
	}

	balances, err := s.DebtBalances(scopeA())
	if err != nil {
		t.Fatalf("DebtBalances: %v", err)
	}
	if len(balances) != 2 {
		t.Fatalf("got %d balances, want one per currency: %+v", len(balances), balances)
	}
	eur, gbp := balances[0], balances[1]
	if eur.Currency != "EUR" || gbp.Currency != "GBP" {
		t.Fatalf("balances are not ordered by currency: %+v", balances)
	}
	if eur.TheyOwe != 5000 || eur.IOwe != 5000 {
		t.Fatalf("EUR halves = %d/%d, want 5000/5000 with the settled debt excluded", eur.TheyOwe, eur.IOwe)
	}
	if eur.Net != 0 {
		t.Fatalf("EUR net = %d, want 0", eur.Net)
	}
	if gbp.TheyOwe != 2000 || gbp.IOwe != 0 || gbp.Net != 2000 {
		t.Fatalf("GBP balance = %+v, want 2000 owed to me", gbp)
	}
}

// TestPetSpeciesIsValidatedAndNormalised keeps the catalogue the only source of
// species. A client inventing its own vocabulary would store slugs no other
// client can label.
func TestPetSpeciesIsValidatedAndNormalised(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.CreatePet(scopeA(), PetInput{Name: "Nemo", Species: "axolotl"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an unknown species was accepted: %v", err)
	}
	if _, err := s.CreatePet(scopeA(), PetInput{Name: "Nemo"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a pet with no species was accepted: %v", err)
	}
	if _, err := s.CreatePet(scopeA(), PetInput{Species: "dog"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a pet with no name was accepted: %v", err)
	}

	p, err := s.CreatePet(scopeA(), PetInput{Name: "Nemo", Species: " Fish ", Breed: "axolotl"})
	if err != nil {
		t.Fatalf("CreatePet: %v", err)
	}
	if p.Species != "fish" {
		t.Fatalf("species = %q, want it normalised to fish", p.Species)
	}
	if p.Breed != "axolotl" {
		t.Fatalf("breed = %q, want the free text kept", p.Breed)
	}
}

// TestPetDatesAreCivilAndOptional covers the dates that have no timezone: a
// year is optional, a month without a day is not a date, and death before birth
// is refused only when both years are known.
func TestPetDatesAreCivilAndOptional(t *testing.T) {
	s := openTestStore(t)

	// No year: an adopted animal whose birthday is known but not its age.
	p, err := s.CreatePet(scopeA(), PetInput{Name: "Lola", Species: "cat", Born: &CivilDate{Month: 3, Day: 14}})
	if err != nil {
		t.Fatalf("CreatePet with no year: %v", err)
	}
	if p.Born == nil || p.Born.Year != nil || p.Born.Month != 3 || p.Born.Day != 14 {
		t.Fatalf("born = %+v, want 14 March with an unknown year", p.Born)
	}
	if p.Died != nil {
		t.Fatalf("died = %+v, want nil", p.Died)
	}

	// Round trip through the database, since the parts are stored in six
	// nullable columns and rebuilt on read.
	read, err := s.GetPet(userA, p.ID)
	if err != nil {
		t.Fatalf("GetPet: %v", err)
	}
	if read.Born == nil || read.Born.Year != nil || read.Born.Month != 3 || read.Born.Day != 14 {
		t.Fatalf("born did not survive the round trip: %+v", read.Born)
	}

	if _, err := s.CreatePet(scopeA(), PetInput{Name: "Bad", Species: "dog", Born: &CivilDate{Month: 2, Day: 30}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("30 February was accepted: %v", err)
	}
	if _, err := s.CreatePet(scopeA(), PetInput{Name: "Bad", Species: "dog", Born: &CivilDate{Month: 6}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a month with no day was accepted: %v", err)
	}

	if _, err := s.CreatePet(scopeA(), PetInput{
		Name: "Bad", Species: "dog",
		Born: &CivilDate{Year: intp(2020), Month: 1, Day: 1},
		Died: &CivilDate{Year: intp(2019), Month: 1, Day: 1},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a pet that died before it was born was accepted: %v", err)
	}

	// The same pair with one year missing is accepted: their order is simply
	// not knowable, and refusing it would reject the common case of a death
	// recorded for an animal with no known birth year.
	if _, err := s.CreatePet(scopeA(), PetInput{
		Name: "Fine", Species: "dog",
		Born: &CivilDate{Month: 1, Day: 1},
		Died: &CivilDate{Year: intp(2019), Month: 1, Day: 1},
	}); err != nil {
		t.Fatalf("an unorderable pair was refused: %v", err)
	}
}

// TestUpdatePetClearsADateItNoLongerHas is the update that is easy to get
// wrong: a date removed in the form has to write NULL over the six columns, not
// leave the previous value in place. An UPDATE that only lists the fields it
// was given would keep showing a birthday the user deleted.
func TestUpdatePetClearsADateItNoLongerHas(t *testing.T) {
	s := openTestStore(t)

	p, err := s.CreatePet(scopeA(), PetInput{
		Name: "Lola", Species: "cat",
		Born: &CivilDate{Year: intp(2019), Month: 3, Day: 14},
		Died: &CivilDate{Year: intp(2026), Month: 1, Day: 2},
	})
	if err != nil {
		t.Fatalf("CreatePet: %v", err)
	}

	cleared, err := s.UpdatePet(userA, p.ID, PetInput{Name: "Lola", Species: "cat"})
	if err != nil {
		t.Fatalf("UpdatePet: %v", err)
	}
	if cleared.Born != nil || cleared.Died != nil {
		t.Fatalf("the dates survived being cleared: born=%+v died=%+v", cleared.Born, cleared.Died)
	}
	// Read it back, since the write and the read rebuild the date separately.
	read, err := s.GetPet(userA, p.ID)
	if err != nil {
		t.Fatalf("GetPet: %v", err)
	}
	if read.Born != nil || read.Died != nil {
		t.Fatalf("the cleared dates came back from the database: born=%+v died=%+v", read.Born, read.Died)
	}

	// And the other direction: adding a date to a pet that had none.
	added, err := s.UpdatePet(userA, p.ID, PetInput{
		Name: "Lola", Species: "cat", Born: &CivilDate{Month: 7, Day: 1},
	})
	if err != nil {
		t.Fatalf("UpdatePet adding a date: %v", err)
	}
	if added.Born == nil || added.Born.Month != 7 || added.Born.Day != 1 || added.Born.Year != nil {
		t.Fatalf("born = %+v, want 1 July with no year", added.Born)
	}
}

// TestPetDeathIsComparedBeyondTheYear covers the month and day branches of the
// comparison. A check that only looked at the year would accept a pet that died
// in March and was born in June of the same year.
func TestPetDeathIsComparedBeyondTheYear(t *testing.T) {
	s := openTestStore(t)

	cases := []struct {
		name       string
		born, died CivilDate
		wantErr    bool
	}{
		{"earlier month, same year", CivilDate{Year: intp(2020), Month: 6, Day: 1}, CivilDate{Year: intp(2020), Month: 3, Day: 1}, true},
		{"earlier day, same month", CivilDate{Year: intp(2020), Month: 6, Day: 10}, CivilDate{Year: intp(2020), Month: 6, Day: 2}, true},
		{"same day", CivilDate{Year: intp(2020), Month: 6, Day: 10}, CivilDate{Year: intp(2020), Month: 6, Day: 10}, false},
		{"later day", CivilDate{Year: intp(2020), Month: 6, Day: 10}, CivilDate{Year: intp(2020), Month: 6, Day: 11}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			born, died := c.born, c.died
			_, err := s.CreatePet(scopeA(), PetInput{Name: "Lola", Species: "cat", Born: &born, Died: &died})
			if c.wantErr && !errors.Is(err, ErrInvalid) {
				t.Fatalf("accepted a death before the birth: %v", err)
			}
			if !c.wantErr && err != nil {
				t.Fatalf("refused a valid pair: %v", err)
			}
		})
	}
}

// TestBelongingsAreCoveredByOrphansAndMove is the test that phase 2 taught to
// write: a new table that hangs off a contact has to be reached by the orphan
// scan, the purge and the move, or a deleted contact leaves rows nobody can
// see and a moved one loses them.
func TestBelongingsAreCoveredByOrphansAndMove(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.CreateGift(scopeA(), GiftInput{Name: "a kite"}); err != nil {
		t.Fatalf("CreateGift: %v", err)
	}
	if _, err := s.CreateDebt(scopeA(), DebtInput{Direction: "i_owe", Amount: 100, Currency: "EUR"}); err != nil {
		t.Fatalf("CreateDebt: %v", err)
	}
	if _, err := s.CreatePet(scopeA(), PetInput{Name: "Lola", Species: "cat"}); err != nil {
		t.Fatalf("CreatePet: %v", err)
	}

	contacts, err := s.Contacts(bookA())
	if err != nil {
		t.Fatalf("Contacts: %v", err)
	}
	if len(contacts) != 1 || contacts[0] != uid {
		t.Fatalf("contacts = %v, want the one with belongings", contacts)
	}

	counts, err := s.countsOf(bookA(), uid)
	if err != nil {
		t.Fatalf("countsOf: %v", err)
	}
	if counts.Gifts != 1 || counts.Debts != 1 || counts.Pets != 1 {
		t.Fatalf("counts = %+v, want one of each belonging", counts)
	}

	// Moving to another UID in the same book must carry all three.
	moved := Scope{User: userA, Book: book, Contact: uidB}
	if _, err := s.MoveContact(userA, scopeA(), moved); err != nil {
		t.Fatalf("MoveContact: %v", err)
	}
	after, err := s.countsOf(bookA(), moved.Contact)
	if err != nil {
		t.Fatalf("countsOf after move: %v", err)
	}
	if after.Gifts != 1 || after.Debts != 1 || after.Pets != 1 {
		t.Fatalf("after the move the new UID has %+v, want one of each", after)
	}
	before, err := s.countsOf(bookA(), uid)
	if err != nil {
		t.Fatalf("countsOf old uid: %v", err)
	}
	if before.Gifts != 0 || before.Debts != 0 || before.Pets != 0 {
		t.Fatalf("the old UID kept belongings: %+v", before)
	}

	n, err := s.PurgeContacts(bookA(), []string{moved.Contact})
	if err != nil {
		t.Fatalf("PurgeContacts: %v", err)
	}
	if n != 3 {
		t.Fatalf("purged %d rows, want the 3 belongings", n)
	}
}

// TestSummaryCountsBelongings pins what the contact list shows: pending ideas
// rather than every gift ever given, and open debts counted rather than
// totalled, since no single number can total two currencies.
func TestSummaryCountsBelongings(t *testing.T) {
	s := openTestStore(t)

	for _, in := range []GiftInput{
		{Name: "an idea"},
		{Name: "another idea"},
		{Name: "already given", Status: "given"},
		{Name: "received", Status: "received"},
	} {
		if _, err := s.CreateGift(scopeA(), in); err != nil {
			t.Fatalf("CreateGift %q: %v", in.Name, err)
		}
	}
	for _, in := range []DebtInput{
		{Direction: "they_owe", Amount: 100, Currency: "EUR"},
		{Direction: "i_owe", Amount: 200, Currency: "GBP"},
		{Direction: "i_owe", Amount: 300, Currency: "EUR", Status: "settled"},
	} {
		if _, err := s.CreateDebt(scopeA(), in); err != nil {
			t.Fatalf("CreateDebt: %v", err)
		}
	}
	if _, err := s.CreatePet(scopeA(), PetInput{Name: "Lola", Species: "cat"}); err != nil {
		t.Fatalf("CreatePet: %v", err)
	}

	sum, err := s.Summary(bookA())
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	c, ok := sum.Contacts[uid]
	if !ok {
		t.Fatalf("the contact is missing from the summary: %+v", sum.Contacts)
	}
	if c.GiftIdeas != 2 {
		t.Fatalf("gift_ideas = %d, want only the 2 pending ideas", c.GiftIdeas)
	}
	if c.OpenDebts != 2 {
		t.Fatalf("open_debts = %d, want the 2 outstanding ones", c.OpenDebts)
	}
	if c.Pets != 1 {
		t.Fatalf("pets = %d, want 1", c.Pets)
	}
}

// TestBelongingsAreScopedToTheirOwner keeps the module multi-tenant: another
// user with the same book and contact must not see or reach these rows.
func TestBelongingsAreScopedToTheirOwner(t *testing.T) {
	s := openTestStore(t)

	g, err := s.CreateGift(scopeA(), GiftInput{Name: "a kite"})
	if err != nil {
		t.Fatalf("CreateGift: %v", err)
	}
	d, err := s.CreateDebt(scopeA(), DebtInput{Direction: "i_owe", Amount: 100, Currency: "EUR"})
	if err != nil {
		t.Fatalf("CreateDebt: %v", err)
	}
	p, err := s.CreatePet(scopeA(), PetInput{Name: "Lola", Species: "cat"})
	if err != nil {
		t.Fatalf("CreatePet: %v", err)
	}

	other := Scope{User: userB, Book: book, Contact: uid}
	gifts, err := s.ListGifts(other)
	if err != nil {
		t.Fatalf("ListGifts: %v", err)
	}
	debts, err := s.ListDebts(other)
	if err != nil {
		t.Fatalf("ListDebts: %v", err)
	}
	pets, err := s.ListPets(other)
	if err != nil {
		t.Fatalf("ListPets: %v", err)
	}
	if len(gifts) != 0 || len(debts) != 0 || len(pets) != 0 {
		t.Fatalf("another owner sees %d gifts, %d debts, %d pets", len(gifts), len(debts), len(pets))
	}

	if _, err := s.GetGift(userB, g.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetGift as another owner: %v", err)
	}
	if _, err := s.GetDebt(userB, d.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetDebt as another owner: %v", err)
	}
	if _, err := s.GetPet(userB, p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetPet as another owner: %v", err)
	}
	if err := s.DeletePet(userB, p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeletePet as another owner: %v", err)
	}
}
