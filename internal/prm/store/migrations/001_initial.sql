-- 001_initial: baseline schema of the prm module (personal relationship
-- management state that has no vCard representation).
--
-- Every row is scoped by three columns:
--   user    - graph id of the owner (multi-tenant scoping, never the username)
--   book    - CardDAV address book the contact lives in (Monica's "vault")
--   contact - vCard UID of the contact
--
-- Contact identity itself is NOT stored here: it stays in CardDAV. A row whose
-- contact UID no longer exists in the address book is an orphan, listed and
-- purged explicitly (there is no foreign key to a table we do not own).
--
-- Timestamps are unix seconds (UTC). Dates with a civil meaning (an
-- anniversary, a due date) are stored as their components or as a unix day so
-- they do not drift with the reader's timezone.

CREATE TABLE IF NOT EXISTS notes (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user       TEXT    NOT NULL,
    book       TEXT    NOT NULL,
    contact    TEXT    NOT NULL,
    title      TEXT    NOT NULL DEFAULT '',
    body       TEXT    NOT NULL DEFAULT '',
    emotion    TEXT    NOT NULL DEFAULT '',
    pinned     INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_notes_contact ON notes(user, book, contact, created_at DESC);

-- important_dates: birthdays, anniversaries and custom dates. `year` is
-- nullable on purpose: "her birthday is 4 March, year unknown" is a first
-- class case in a personal CRM, and an age must not be invented for it.
CREATE TABLE IF NOT EXISTS important_dates (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user       TEXT    NOT NULL,
    book       TEXT    NOT NULL,
    contact    TEXT    NOT NULL,
    label      TEXT    NOT NULL DEFAULT '',
    kind       TEXT    NOT NULL DEFAULT 'custom',
    year       INTEGER,
    month      INTEGER NOT NULL,
    day        INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    CHECK (month BETWEEN 1 AND 12),
    CHECK (day BETWEEN 1 AND 31),
    CHECK (kind IN ('birthday', 'anniversary', 'deceased', 'custom'))
);

CREATE INDEX IF NOT EXISTS idx_dates_contact ON important_dates(user, book, contact, month, day);
CREATE INDEX IF NOT EXISTS idx_dates_book ON important_dates(user, book, month, day);

-- reminders: one-off or recurring. next_at is the precomputed next occurrence
-- (unix seconds) so "what is coming up" is a single indexed range scan instead
-- of expanding recurrences at read time. A one-off reminder that has already
-- fired keeps next_at NULL.
CREATE TABLE IF NOT EXISTS reminders (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    user         TEXT    NOT NULL,
    book         TEXT    NOT NULL,
    contact      TEXT    NOT NULL,
    label        TEXT    NOT NULL DEFAULT '',
    frequency    TEXT    NOT NULL DEFAULT 'once',
    recur_every  INTEGER NOT NULL DEFAULT 1,
    year         INTEGER,
    month        INTEGER NOT NULL,
    day          INTEGER NOT NULL,
    next_at      INTEGER,
    last_fired_at INTEGER,
    date_id      INTEGER REFERENCES important_dates(id) ON DELETE CASCADE,
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL,
    CHECK (month BETWEEN 1 AND 12),
    CHECK (day BETWEEN 1 AND 31),
    CHECK (recur_every >= 1),
    CHECK (frequency IN ('once', 'daily', 'weekly', 'monthly', 'yearly'))
);

CREATE INDEX IF NOT EXISTS idx_reminders_contact ON reminders(user, book, contact);
CREATE INDEX IF NOT EXISTS idx_reminders_due ON reminders(user, next_at);
CREATE INDEX IF NOT EXISTS idx_reminders_date ON reminders(date_id);

-- activities: logged encounters. They are what makes "you have not talked to
-- X in five months" possible, so happened_at is indexed descending per contact.
CREATE TABLE IF NOT EXISTS activities (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    user        TEXT    NOT NULL,
    book        TEXT    NOT NULL,
    contact     TEXT    NOT NULL,
    kind        TEXT    NOT NULL DEFAULT 'other',
    summary     TEXT    NOT NULL DEFAULT '',
    description TEXT    NOT NULL DEFAULT '',
    happened_at INTEGER NOT NULL,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,
    CHECK (kind IN ('call', 'meeting', 'message', 'email', 'letter', 'other'))
);

CREATE INDEX IF NOT EXISTS idx_activities_contact ON activities(user, book, contact, happened_at DESC);
CREATE INDEX IF NOT EXISTS idx_activities_book ON activities(user, book, happened_at DESC);

CREATE TABLE IF NOT EXISTS tasks (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    user         TEXT    NOT NULL,
    book         TEXT    NOT NULL,
    contact      TEXT    NOT NULL,
    title        TEXT    NOT NULL DEFAULT '',
    description  TEXT    NOT NULL DEFAULT '',
    due_at       INTEGER,
    completed_at INTEGER,
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_tasks_contact ON tasks(user, book, contact, completed_at, due_at);
CREATE INDEX IF NOT EXISTS idx_tasks_open ON tasks(user, book, completed_at, due_at);
