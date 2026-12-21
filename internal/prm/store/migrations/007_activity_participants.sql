-- 007_activity_participants: an activity can name everybody who was there.
--
-- Why this overrides the comment in 004
-- -------------------------------------
-- 004_narrative left `activities` with its single `contact` column on purpose,
-- arguing that giving it participants would make "you have not talked to X in
-- five months" answer for encounters I was not part of.
--
-- That guard is right about the danger and wrong about the table. The thing it
-- protects against is an event that happened to *other people*, and that is
-- what `life_events` is for - it already has `life_event_participants`. The
-- distinction is not "one person or several", it is **mine or theirs**, and
-- `activities` is the mine table either way. My own lunch with two friends is
-- my contact with both of them, and recording it against one leaves the recall
-- feature wrong in the other direction: it claims I have not spoken to the
-- second person since before a lunch I had with them.
--
-- The module already accepted this shape for something mine: a journal entry
-- names any number of contacts through `journal_entry_contacts`, and the
-- summary counts it for each of them. This is that, for encounters.
--
-- Who is in the table
-- -------------------
-- **Everybody, including the owner.** `activities.contact` stays as the contact
-- the encounter was filed under, so every existing row, index and query keeps
-- working, but it is no longer the only name: the child table carries the whole
-- guest list, the owner included, so a query about "who was at this" has one
-- place to look instead of a UNION that each new call site could forget.
--
-- That redundancy is held by a trigger rather than by the Go code. The module
-- mutates its tables from around forty places; an invariant that depends on
-- every one of them remembering is an invariant that is already broken. The
-- trigger below files the owner on every insert, so a row cannot exist without
-- its own contact among the participants, whoever wrote it.

CREATE TABLE IF NOT EXISTS activity_participants (
    activity_id INTEGER NOT NULL REFERENCES activities(id) ON DELETE CASCADE,
    contact     TEXT    NOT NULL,

    PRIMARY KEY (activity_id, contact),
    CHECK (contact <> '')
);

-- The recall direction: everything an activity is asked about is "what did I
-- do with this contact", so the index is on the contact, as
-- `journal_entry_contacts` has it.
CREATE INDEX IF NOT EXISTS idx_activity_participants_contact
    ON activity_participants(contact);

-- The owner is a participant of its own activity, enforced here so that no
-- call site has to remember.
CREATE TRIGGER IF NOT EXISTS activities_own_participant AFTER INSERT ON activities
BEGIN
    INSERT OR IGNORE INTO activity_participants (activity_id, contact)
    VALUES (NEW.id, NEW.contact);
END;

-- Moving a contact between books rewrites `activities.contact` (MoveContact in
-- orphans.go). The participant row has to follow, or the guest list would keep
-- naming a UID that no longer exists in that book.
CREATE TRIGGER IF NOT EXISTS activities_own_participant_moved AFTER UPDATE OF contact ON activities
WHEN OLD.contact <> NEW.contact
BEGIN
    DELETE FROM activity_participants
     WHERE activity_id = NEW.id AND contact = OLD.contact;
    INSERT OR IGNORE INTO activity_participants (activity_id, contact)
    VALUES (NEW.id, NEW.contact);
END;

-- Backfill: every activity already recorded gets its own contact as the single
-- participant, so the new queries answer the same as the old ones for every row
-- written before this migration. Without it the recall views would read an
-- empty guest list and report a library with no encounters at all.
INSERT OR IGNORE INTO activity_participants (activity_id, contact)
SELECT id, contact FROM activities;

-- Change log (006): a guest list edit is a change *to the activity*, one row in
-- `changes` keyed by the parent, not one per participant. A three-person lunch
-- must not cost three entries every time somebody fixes a typo in its summary,
-- and a client reading `seq > cursor` wants one activity to re-sync, not three.
-- Same shape as life_event_participants: the scope is read from the parent with
-- INSERT ... SELECT, which also keeps an ON DELETE CASCADE from failing when
-- the parent is already gone.
CREATE TRIGGER IF NOT EXISTS activity_participants_log_insert AFTER INSERT ON activity_participants
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    SELECT a.user, a.book, 'activity', a.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch()
      FROM activities a WHERE a.id = NEW.activity_id
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS activity_participants_log_update AFTER UPDATE ON activity_participants
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    SELECT a.user, a.book, 'activity', a.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch()
      FROM activities a WHERE a.id = NEW.activity_id
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;

CREATE TRIGGER IF NOT EXISTS activity_participants_log_delete AFTER DELETE ON activity_participants
BEGIN
    UPDATE change_seq SET value = value + 1 WHERE id = 1;
    INSERT INTO changes (user, book, kind, id, op, seq, at)
    SELECT a.user, a.book, 'activity', a.id, 'upsert', (SELECT value FROM change_seq WHERE id = 1), unixepoch()
      FROM activities a WHERE a.id = OLD.activity_id
    ON CONFLICT (user, book, kind, id) DO UPDATE SET op = 'upsert', seq = excluded.seq, at = excluded.at;
END;
