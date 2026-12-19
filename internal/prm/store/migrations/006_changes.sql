-- 006_changes: the per address book change log an offline client reads to
-- find out what moved since its last sync.
--
-- Shape of the log
-- ----------------
-- One entry per (user, book, kind, id), not one per edit: editing the same row
-- twenty times leaves one entry carrying a fresh `seq`, so the log is bounded
-- by the amount of state and not by the amount of activity. A client reads
-- `seq > cursor` in order, which still sees every row it has not caught up
-- with: a row that changes again only moves further ahead of the cursor.
--
-- `book` is part of the key because a contact can be moved between address
-- books (see MoveContact). The row then leaves one book and appears in
-- another, which is a delete for the first client and an upsert for the
-- second, so the two entries have to coexist.
--
-- No payload is stored. An entry says what changed, and `GET changes` renders
-- the current row with the same Go structs the collection endpoints use. A
-- JSON copy here would be a second definition of every entity, free to drift
-- from the first one and impossible to migrate.
--
-- Why triggers
-- ------------
-- The module mutates its tables from around forty places, counting orphan
-- purges and contact moves, and the one call site that forgets to log is a row
-- the phone never hears about again. A trigger cannot be forgotten by new code
-- and it fires inside the caller's transaction, so a change entry is committed
-- with the row it describes or not at all.

CREATE TABLE IF NOT EXISTS changes (
    user TEXT    NOT NULL,
    book TEXT    NOT NULL,
    kind TEXT    NOT NULL,
    id   INTEGER NOT NULL,
    op   TEXT    NOT NULL,
    seq  INTEGER NOT NULL,
    at   INTEGER NOT NULL,

    PRIMARY KEY (user, book, kind, id),
    CHECK (op IN ('upsert', 'delete'))
);

-- The read of every sync: one book of one owner, everything past a cursor.
CREATE INDEX IF NOT EXISTS idx_changes_cursor ON changes(user, book, seq);

-- The sequence generator.
--
-- A single monotonic counter for the whole file rather than `max(seq) + 1` of
-- the log itself: the day entries are pruned the maximum would go backwards,
-- and a client whose cursor is past that point would then be handed new rows
-- with a seq below it and skip them for good. Cursors are therefore sparse per
-- book, which costs nothing, and never repeat.
CREATE TABLE IF NOT EXISTS change_seq (
    id    INTEGER PRIMARY KEY CHECK (id = 1),
    value INTEGER NOT NULL
);

INSERT OR IGNORE INTO change_seq (id, value) VALUES (1, 0);

----------------------------------------------------------------------------
-- Backfill.
--
-- An entry per row that already exists, so a client starting at cursor 0
-- receives the current state through the change log itself. Without it the
-- module would need a second bootstrap path listing every contact of every
-- book, which is exactly what this log exists to avoid.
--
-- Ordering is by (updated_at, kind, id) so the backfilled sequence is
-- deterministic and roughly chronological.
----------------------------------------------------------------------------

INSERT INTO changes (user, book, kind, id, op, seq, at)
SELECT user, book, kind, id, 'upsert',
       row_number() OVER (ORDER BY at, kind, id),
       at
  FROM (
        SELECT user, book, 'note'          AS kind, id, updated_at AS at FROM notes
  UNION ALL SELECT user, book, 'date',          id, updated_at FROM important_dates
  UNION ALL SELECT user, book, 'reminder',      id, updated_at FROM reminders
  UNION ALL SELECT user, book, 'activity',      id, updated_at FROM activities
  UNION ALL SELECT user, book, 'task',          id, updated_at FROM tasks
  UNION ALL SELECT user, book, 'relationship',  id, updated_at FROM relationships
  UNION ALL SELECT user, book, 'gift',          id, updated_at FROM gifts
  UNION ALL SELECT user, book, 'debt',          id, updated_at FROM debts
  UNION ALL SELECT user, book, 'pet',           id, updated_at FROM pets
  UNION ALL SELECT user, book, 'life_event',    id, updated_at FROM life_events
  UNION ALL SELECT user, book, 'journal_entry', id, updated_at FROM journal_entries
       );

UPDATE change_seq SET value = (SELECT coalesce(max(seq), 0) FROM changes) WHERE id = 1;

----------------------------------------------------------------------------
-- Triggers.
--
-- Three per entity table. The UPDATE one logs a delete for the old (user,
-- book) as well, and only when it actually changed, which is how a moved
-- contact disappears from the book it left instead of silently staying in the
-- client's copy of it.
----------------------------------------------------------------------------

-- notes

CREATE TRIGGER IF NOT EXISTS notes_log_insert AFTER INSERT ON notes
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'note', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS notes_log_update AFTER UPDATE ON notes
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    SELECT OLD.user, OLD.book, 'note', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch()
     WHERE OLD.user <> NEW.user OR OLD.book <> NEW.book
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;

    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'note', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS notes_log_delete AFTER DELETE ON notes
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (OLD.user, OLD.book, 'note', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;
END;

-- important_dates

CREATE TRIGGER IF NOT EXISTS important_dates_log_insert AFTER INSERT ON important_dates
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'date', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS important_dates_log_update AFTER UPDATE ON important_dates
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    SELECT OLD.user, OLD.book, 'date', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch()
     WHERE OLD.user <> NEW.user OR OLD.book <> NEW.book
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;

    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'date', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS important_dates_log_delete AFTER DELETE ON important_dates
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (OLD.user, OLD.book, 'date', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;
END;

-- reminders

CREATE TRIGGER IF NOT EXISTS reminders_log_insert AFTER INSERT ON reminders
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'reminder', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS reminders_log_update AFTER UPDATE ON reminders
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    SELECT OLD.user, OLD.book, 'reminder', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch()
     WHERE OLD.user <> NEW.user OR OLD.book <> NEW.book
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;

    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'reminder', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS reminders_log_delete AFTER DELETE ON reminders
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (OLD.user, OLD.book, 'reminder', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;
END;

-- activities

CREATE TRIGGER IF NOT EXISTS activities_log_insert AFTER INSERT ON activities
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'activity', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS activities_log_update AFTER UPDATE ON activities
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    SELECT OLD.user, OLD.book, 'activity', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch()
     WHERE OLD.user <> NEW.user OR OLD.book <> NEW.book
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;

    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'activity', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS activities_log_delete AFTER DELETE ON activities
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (OLD.user, OLD.book, 'activity', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;
END;

-- tasks

CREATE TRIGGER IF NOT EXISTS tasks_log_insert AFTER INSERT ON tasks
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'task', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS tasks_log_update AFTER UPDATE ON tasks
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    SELECT OLD.user, OLD.book, 'task', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch()
     WHERE OLD.user <> NEW.user OR OLD.book <> NEW.book
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;

    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'task', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS tasks_log_delete AFTER DELETE ON tasks
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (OLD.user, OLD.book, 'task', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;
END;

-- relationships

CREATE TRIGGER IF NOT EXISTS relationships_log_insert AFTER INSERT ON relationships
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'relationship', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS relationships_log_update AFTER UPDATE ON relationships
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    SELECT OLD.user, OLD.book, 'relationship', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch()
     WHERE OLD.user <> NEW.user OR OLD.book <> NEW.book
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;

    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'relationship', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS relationships_log_delete AFTER DELETE ON relationships
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (OLD.user, OLD.book, 'relationship', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;
END;

-- gifts

CREATE TRIGGER IF NOT EXISTS gifts_log_insert AFTER INSERT ON gifts
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'gift', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS gifts_log_update AFTER UPDATE ON gifts
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    SELECT OLD.user, OLD.book, 'gift', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch()
     WHERE OLD.user <> NEW.user OR OLD.book <> NEW.book
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;

    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'gift', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS gifts_log_delete AFTER DELETE ON gifts
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (OLD.user, OLD.book, 'gift', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;
END;

-- debts

CREATE TRIGGER IF NOT EXISTS debts_log_insert AFTER INSERT ON debts
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'debt', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS debts_log_update AFTER UPDATE ON debts
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    SELECT OLD.user, OLD.book, 'debt', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch()
     WHERE OLD.user <> NEW.user OR OLD.book <> NEW.book
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;

    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'debt', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS debts_log_delete AFTER DELETE ON debts
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (OLD.user, OLD.book, 'debt', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;
END;

-- pets

CREATE TRIGGER IF NOT EXISTS pets_log_insert AFTER INSERT ON pets
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'pet', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS pets_log_update AFTER UPDATE ON pets
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    SELECT OLD.user, OLD.book, 'pet', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch()
     WHERE OLD.user <> NEW.user OR OLD.book <> NEW.book
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;

    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'pet', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS pets_log_delete AFTER DELETE ON pets
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (OLD.user, OLD.book, 'pet', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;
END;

-- life_events (scoped by book, not by contact)

CREATE TRIGGER IF NOT EXISTS life_events_log_insert AFTER INSERT ON life_events
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'life_event', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS life_events_log_update AFTER UPDATE ON life_events
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    SELECT OLD.user, OLD.book, 'life_event', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch()
     WHERE OLD.user <> NEW.user OR OLD.book <> NEW.book
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;

    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'life_event', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS life_events_log_delete AFTER DELETE ON life_events
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (OLD.user, OLD.book, 'life_event', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;
END;

-- journal_entries (scoped by book, not by contact)

CREATE TRIGGER IF NOT EXISTS journal_entries_log_insert AFTER INSERT ON journal_entries
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'journal_entry', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS journal_entries_log_update AFTER UPDATE ON journal_entries
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    SELECT OLD.user, OLD.book, 'journal_entry', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch()
     WHERE OLD.user <> NEW.user OR OLD.book <> NEW.book
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;

    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (NEW.user, NEW.book, 'journal_entry', NEW.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS journal_entries_log_delete AFTER DELETE ON journal_entries
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    VALUES (OLD.user, OLD.book, 'journal_entry', OLD.id, 'delete', (SELECT value FROM change_seq WHERE id = 1), unixepoch())
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'delete', seq = excluded.seq, at = excluded.at;
END;

----------------------------------------------------------------------------
-- Child tables.
--
-- Participants and mentions are part of the parent's JSON, so a change to one
-- of them is a change to the parent and nothing else. They read the scope from
-- the parent row with INSERT ... SELECT rather than VALUES, which is also what
-- makes an ON DELETE CASCADE safe: when the parent is already gone the SELECT
-- matches nothing and the statement inserts nothing, instead of trying to log
-- an entry with no owner and failing the whole delete.
----------------------------------------------------------------------------

CREATE TRIGGER IF NOT EXISTS life_event_participants_log_insert AFTER INSERT ON life_event_participants
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    SELECT e.user, e.book, 'life_event', e.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch()
      FROM life_events e WHERE e.id = NEW.event_id
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS life_event_participants_log_update AFTER UPDATE ON life_event_participants
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    SELECT e.user, e.book, 'life_event', e.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch()
      FROM life_events e WHERE e.id = NEW.event_id
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS life_event_participants_log_delete AFTER DELETE ON life_event_participants
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    SELECT e.user, e.book, 'life_event', e.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch()
      FROM life_events e WHERE e.id = OLD.event_id
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS journal_entry_contacts_log_insert AFTER INSERT ON journal_entry_contacts
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    SELECT j.user, j.book, 'journal_entry', j.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch()
      FROM journal_entries j WHERE j.id = NEW.entry_id
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS journal_entry_contacts_log_update AFTER UPDATE ON journal_entry_contacts
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    SELECT j.user, j.book, 'journal_entry', j.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch()
      FROM journal_entries j WHERE j.id = NEW.entry_id
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS journal_entry_contacts_log_delete AFTER DELETE ON journal_entry_contacts
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    SELECT j.user, j.book, 'journal_entry', j.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch()
      FROM journal_entries j WHERE j.id = OLD.entry_id
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;
