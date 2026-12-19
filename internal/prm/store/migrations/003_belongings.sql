-- 003_belongings: gifts, debts and pets (phase 3 of the prm module).
--
-- All three hang off a single contact, so they follow phase 1 exactly:
-- scoped by (user, book, contact), one index per table on that triple, and no
-- reference to anything in the address book. The module still never reads or
-- writes a vCard.
--
-- The epic also listed "possessions" and "places". Neither is here on purpose:
-- a place is an address and an address is the vCard's ADR, already synced by
-- the contacts app, so storing it would give the same fact two homes and break
-- the rule that identity lives in CardDAV. Possessions are not a Monica entity
-- at all; what the README calls "the things you own" is modelled there with
-- user-defined sections, which is a much later phase than this one.

-- Gifts: an idea, something given, or something received.
--
-- The direction is folded into `status` rather than kept as its own column.
-- There is no idea for a gift that someone else will give you, so a direction
-- column would carry a forbidden combination from the first migration and
-- every read would have to pair two fields to say anything. `idea` and `given`
-- are for the contact, `received` came from them, and a gift that stops being
-- an idea changes status without changing row or direction.
--
-- `amount` is in integer minor units (cents), never a float: money in a float
-- is how a settled balance reads as 0.009999. It is NULL when the value is
-- unknown, which is the normal case for a gift received. `currency` is an ISO
-- 4217 code stored next to it, and amounts are never converted or added
-- across currencies anywhere in this module.
CREATE TABLE IF NOT EXISTS gifts (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user       TEXT    NOT NULL,
    book       TEXT    NOT NULL,
    contact    TEXT    NOT NULL,
    name       TEXT    NOT NULL,
    occasion   TEXT    NOT NULL DEFAULT '',
    status     TEXT    NOT NULL,
    amount     INTEGER,
    currency   TEXT    NOT NULL DEFAULT '',
    note       TEXT    NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,

    CHECK (name <> ''),
    CHECK (status IN ('idea', 'given', 'received')),
    -- A price needs to say what it is a price in, and a currency with no
    -- amount is not a price at all.
    CHECK (amount IS NULL OR (amount >= 0 AND currency <> '')),
    CHECK (amount IS NOT NULL OR currency = '')
);

CREATE INDEX IF NOT EXISTS idx_gifts_contact ON gifts(user, book, contact);

-- Debts: money owed in either direction.
--
-- Unlike gifts, the direction IS its own column. Who owes whom does not change
-- when a debt is settled, and "which way" and "still open?" are asked
-- independently, so folding them together would make every status change a
-- rewrite of the fact itself.
--
-- An amount is required and must be positive: a debt of nothing is not a debt,
-- and a negative amount is the other direction, which already has a value.
CREATE TABLE IF NOT EXISTS debts (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user       TEXT    NOT NULL,
    book       TEXT    NOT NULL,
    contact    TEXT    NOT NULL,
    direction  TEXT    NOT NULL,
    amount     INTEGER NOT NULL,
    currency   TEXT    NOT NULL,
    reason     TEXT    NOT NULL DEFAULT '',
    status     TEXT    NOT NULL,
    settled_at INTEGER,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,

    CHECK (direction IN ('they_owe', 'i_owe')),
    CHECK (status IN ('outstanding', 'settled')),
    CHECK (amount > 0),
    CHECK (currency <> ''),
    -- The two halves of being settled cannot disagree: a settled debt knows
    -- when, and an outstanding one has no settlement date to show.
    CHECK ((status = 'settled') = (settled_at IS NOT NULL))
);

CREATE INDEX IF NOT EXISTS idx_debts_contact ON debts(user, book, contact);

-- Pets.
--
-- `species` is a slug validated in Go against a catalogue, like relationship
-- types in 002 and for the same reason: it earns a translated label and an
-- icon without a foreign key, and adding one needs no migration. `breed`
-- stays free text, so an axolotl is `other` plus its name rather than a
-- request for a schema change.
--
-- Birth and death are civil dates with an optional year, stored as parts and
-- never as an instant: a pet born in 2019 was not born at a timestamp, and
-- putting that through a timezone is what moves a birthday by a day. The year
-- is nullable because an adopted animal often has none. These dates are not
-- wired into reminders in this phase.
CREATE TABLE IF NOT EXISTS pets (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user       TEXT    NOT NULL,
    book       TEXT    NOT NULL,
    contact    TEXT    NOT NULL,
    name       TEXT    NOT NULL,
    species    TEXT    NOT NULL,
    breed      TEXT    NOT NULL DEFAULT '',
    born_year  INTEGER,
    born_month INTEGER,
    born_day   INTEGER,
    died_year  INTEGER,
    died_month INTEGER,
    died_day   INTEGER,
    note       TEXT    NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,

    CHECK (name <> ''),
    CHECK (species <> ''),
    -- A date is either absent or has at least a month and a day. The year on
    -- its own is not enough to draw a birthday, and the parts are validated in
    -- Go, which is the only place that knows February has 29 days in a leap
    -- year.
    CHECK ((born_month IS NULL) = (born_day IS NULL)),
    CHECK ((died_month IS NULL) = (died_day IS NULL)),
    CHECK (born_year IS NULL OR born_month IS NOT NULL),
    CHECK (died_year IS NULL OR died_month IS NOT NULL)
);

CREATE INDEX IF NOT EXISTS idx_pets_contact ON pets(user, book, contact);
