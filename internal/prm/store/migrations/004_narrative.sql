-- 004_narrative: life events and a journal (phase 4 of the prm module).
--
-- This is the first phase whose rows are NOT keyed by a single contact, and
-- that is the whole point of it, so it is worth saying why before the tables.
--
-- A life event is something that happened, and the people it happened to are
-- part of the event rather than owners of a copy of it. A wedding has a date,
-- a place and five people at it. Stored as one row per guest, correcting the
-- date means five updates, deleting it means five deletes, and the one that
-- fails leaves a wedding that half the address book still remembers.
--
-- A journal entry belongs to a day, not to a person. It may mention nobody at
-- all, and that is its normal state; a diary that demands a contact is a note.
--
-- So both are scoped by (user, book) and reach contacts through a child table.
-- `activities` is deliberately untouched: an activity is the record of my own
-- contact with one person, and the recall features count it per contact. Giving
-- it participants would make "you have not talked to X in five months" answer
-- for encounters I was not part of.
--
-- SUPERSEDED BY 007 (#144). The paragraph above is kept because it is what the
-- schema did for six migrations, but it was wrong about the table: the thing it
-- guards against is an event that happened to *other people*, which is what the
-- life events below are for. My own lunch with two friends is my contact with
-- both of them, and filing it under one of them made the recall feature wrong
-- in the other direction. See 007_activity_participants.sql.

-- Life events: one row, N participants.
--
-- The date is held as civil parts, like a pet's birthday, but with the rule
-- inverted: the year is REQUIRED and the month and day are optional. A pet can
-- have an unknown birth year because the birthday is what matters; a life event
-- is the opposite, because the timeline groups by year and "they moved, month
-- unknown, in 2011" is a normal thing to record.
--
-- `at` is a sort key, not a date. It is unix midnight UTC of the civil parts,
-- with an absent month or day read as the first, and it exists because the
-- timeline merges six sources by a single integer. Nothing displays it: the
-- parts are the truth, and rendering `at` in a timezone behind UTC is what
-- moves an event to the day before.
CREATE TABLE IF NOT EXISTS life_events (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    user        TEXT    NOT NULL,
    book        TEXT    NOT NULL,
    type        TEXT    NOT NULL,
    title       TEXT    NOT NULL DEFAULT '',
    description TEXT    NOT NULL DEFAULT '',
    place       TEXT    NOT NULL DEFAULT '',
    year        INTEGER NOT NULL,
    month       INTEGER,
    day         INTEGER,
    at          INTEGER NOT NULL,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,

    CHECK (type <> ''),
    CHECK (year BETWEEN 1 AND 9999),
    CHECK (month IS NULL OR month BETWEEN 1 AND 12),
    CHECK (day IS NULL OR day BETWEEN 1 AND 31),
    -- A day with no month is not a date. A month with no day is, and is the
    -- reason the pair is not tied together the way a pet's is.
    CHECK (day IS NULL OR month IS NOT NULL)
);

CREATE INDEX IF NOT EXISTS idx_life_events_book ON life_events(user, book, at DESC);

-- Who was there.
--
-- `contact` is a vCard UID, or NULL with a `name` for somebody who is not in
-- the address book, the same compromise relationships already make and for the
-- same reason: the module cannot create a vCard, and refusing the entry loses
-- the fact. `role` is free text ("best man", "surgeon"), because a catalogue of
-- parts people play at events is not a thing anyone can enumerate.
--
-- ON DELETE CASCADE is the schema half of "deleting a life event deletes it for
-- everybody". The runtime opens SQLite with foreign_keys ON.
CREATE TABLE IF NOT EXISTS life_event_participants (
    id       INTEGER PRIMARY KEY AUTOINCREMENT,
    event_id INTEGER NOT NULL REFERENCES life_events(id) ON DELETE CASCADE,
    contact  TEXT,
    name     TEXT    NOT NULL DEFAULT '',
    role     TEXT    NOT NULL DEFAULT '',

    -- Exactly one of the two ways of naming somebody.
    CHECK ((contact IS NOT NULL AND contact <> '' AND name = '')
        OR (contact IS NULL AND name <> ''))
);

CREATE INDEX IF NOT EXISTS idx_life_event_participants_event
    ON life_event_participants(event_id);
-- The lookup the per-contact timeline makes: every event this UID was at.
CREATE INDEX IF NOT EXISTS idx_life_event_participants_contact
    ON life_event_participants(contact) WHERE contact IS NOT NULL;
-- The same person cannot be at the same event twice.
CREATE UNIQUE INDEX IF NOT EXISTS idx_life_event_participants_unique
    ON life_event_participants(event_id, contact) WHERE contact IS NOT NULL;

-- Journal entries.
--
-- Scoped by (user, book) with no contact column at all: the entry is about a
-- day. All three date parts are required, unlike a life event, because an entry
-- written about "some month in 2011" is a note and the module already has
-- notes. `at` is the same derived sort key.
--
-- `mood` is one column and it is the one thing a diary gives that a note does
-- not: a year of entries with a mood is readable as a trend. Monica's five
-- values are used as they are rather than a number from one to ten, which
-- invites a precision nobody has. It is nullable because an entry written
-- without one should not be filed as "ok".
CREATE TABLE IF NOT EXISTS journal_entries (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user       TEXT    NOT NULL,
    book       TEXT    NOT NULL,
    year       INTEGER NOT NULL,
    month      INTEGER NOT NULL,
    day        INTEGER NOT NULL,
    at         INTEGER NOT NULL,
    title      TEXT    NOT NULL DEFAULT '',
    body       TEXT    NOT NULL DEFAULT '',
    mood       TEXT,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,

    CHECK (year BETWEEN 1 AND 9999),
    CHECK (month BETWEEN 1 AND 12),
    CHECK (day BETWEEN 1 AND 31),
    -- An entry with neither a title nor a body is an accident, not a record.
    CHECK (title <> '' OR body <> ''),
    CHECK (mood IS NULL OR mood IN ('great', 'good', 'ok', 'down', 'awful'))
);

CREATE INDEX IF NOT EXISTS idx_journal_entries_book ON journal_entries(user, book, at DESC);

-- Who an entry mentions.
--
-- UIDs only, unlike a life event's participants: a mention exists to put the
-- entry on somebody's timeline, and a name that is not in the book has no
-- timeline to appear on. Write the name in the body.
CREATE TABLE IF NOT EXISTS journal_entry_contacts (
    entry_id INTEGER NOT NULL REFERENCES journal_entries(id) ON DELETE CASCADE,
    contact  TEXT    NOT NULL,

    PRIMARY KEY (entry_id, contact),
    CHECK (contact <> '')
);

CREATE INDEX IF NOT EXISTS idx_journal_entry_contacts_contact
    ON journal_entry_contacts(contact);
