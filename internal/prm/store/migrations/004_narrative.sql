-- 004_narrative: life events and a journal with mentions (phase 4 of the prm
-- module).
--
-- Life events are points in a contact's history ("moved to Madrid in 2019",
-- "we met in 2005"), which is why they join the timeline, unlike
-- important_dates, which recur every year and stay in their own panel. The date
-- is partial: the year is required, the month and the day are optional, and a
-- day only exists alongside a month. SQLite normalises impossible dates
-- silently (2019-02-30 becomes 2 March), so the parts are validated in Go
-- against the real calendar; these CHECK constraints are only a backstop for
-- the ranges a plain range check can see.
--
-- The journal is scoped to an address book, not to a contact. It is not another
-- notes app: the point of it is `journal_mentions`, which names the contacts an
-- entry is about so that "lunch with Ana and Luis" written once shows up in two
-- histories. The join table carries no (user, book, contact) of its own - it
-- inherits the scope from the entry - which is why the orphan scan, the purge
-- and the contact move need a companion statement for it, exactly like
-- relationships.

-- Life events: one point in the history of a contact.
CREATE TABLE IF NOT EXISTS life_events (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    user        TEXT    NOT NULL,
    book        TEXT    NOT NULL,
    contact     TEXT    NOT NULL,
    kind        TEXT    NOT NULL,
    title       TEXT    NOT NULL,
    description TEXT    NOT NULL DEFAULT '',
    year        INTEGER NOT NULL,
    month       INTEGER,
    day         INTEGER,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,

    CHECK (kind <> ''),
    CHECK (title <> ''),
    CHECK (year BETWEEN 1 AND 9999),
    CHECK (month IS NULL OR month BETWEEN 1 AND 12),
    CHECK (day IS NULL OR day BETWEEN 1 AND 31),
    -- A day only exists alongside a month. Whether a given day exists in a
    -- given month is checked in Go, which is the only place that knows February
    -- has 29 days in a leap year; a range check here would still accept
    -- 2019-02-30 and let SQLite normalise it to 2 March.
    CHECK (day IS NULL OR month IS NOT NULL)
);

CREATE INDEX IF NOT EXISTS idx_life_events_contact ON life_events(user, book, contact, year);

-- Journal entries, scoped to a whole address book. An entry is a day, a title
-- and a body; there is no contact column because an entry is not about one
-- person, which is what makes it a journal and not a note.
CREATE TABLE IF NOT EXISTS journal_entries (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user       TEXT    NOT NULL,
    book       TEXT    NOT NULL,
    year       INTEGER NOT NULL,
    month      INTEGER NOT NULL,
    day        INTEGER NOT NULL,
    title      TEXT    NOT NULL DEFAULT '',
    body       TEXT    NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,

    CHECK (month BETWEEN 1 AND 12),
    CHECK (day BETWEEN 1 AND 31)
);

CREATE INDEX IF NOT EXISTS idx_journal_entries_book ON journal_entries(user, book, year DESC, month DESC, day DESC);

-- Journal mentions: the contacts an entry is about. The entry owns the
-- (user, book) scope, so this table has none of its own - which is precisely
-- the shape phase 2 flagged as the trap: every loop over prmTables needs a
-- companion statement for this table. A mention dies with its entry through the
-- cascade, and the primary key makes the same mention unrepeatable on one
-- entry.
CREATE TABLE IF NOT EXISTS journal_mentions (
    entry_id INTEGER NOT NULL REFERENCES journal_entries(id) ON DELETE CASCADE,
    contact  TEXT    NOT NULL,
    PRIMARY KEY (entry_id, contact)
);

CREATE INDEX IF NOT EXISTS idx_journal_mentions_contact ON journal_mentions(contact);
