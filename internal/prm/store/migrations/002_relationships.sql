-- 002_relationships: links between two contacts of the same address book
-- (phase 2 of the prm module).
--
-- A relationship is stored ONCE and read from both ends. Listing the
-- relationships of a contact unions the rows where it is `contact` (shown with
-- the type's name) with the rows where it is `other_contact` (shown with the
-- type's inverse). Monica stores the pair twice and keeps both rows in sync;
-- here symmetry is a property of the schema, so a half-written pair cannot
-- leave a one-way ghost relationship behind.
--
-- `type` is a slug validated in Go against a catalogue that carries its
-- inverse and its group (family, romantic, friendship, work, other). It is
-- deliberately not a foreign key: adding a type needs no migration.
--
-- `other_contact` is NULL when the other end has no vCard, in which case
-- `other_name` carries a free text name and the link is only visible from
-- `contact`. The module never writes to the address book, so it cannot
-- conjure the missing contact itself.

CREATE TABLE IF NOT EXISTS relationships (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    user          TEXT    NOT NULL,
    book          TEXT    NOT NULL,
    contact       TEXT    NOT NULL,
    other_contact TEXT,
    other_name    TEXT    NOT NULL DEFAULT '',
    type          TEXT    NOT NULL,
    note          TEXT    NOT NULL DEFAULT '',
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL,

    -- A contact is not related to itself, and an unnamed stranger is not a
    -- relationship at all.
    CHECK (other_contact IS NULL OR other_contact <> contact),
    CHECK (other_contact IS NOT NULL OR other_name <> '')
);

-- Reading from either end. Two indexes rather than one because the union reads
-- the table once per direction.
CREATE INDEX IF NOT EXISTS idx_rel_contact ON relationships(user, book, contact);
CREATE INDEX IF NOT EXISTS idx_rel_other ON relationships(user, book, other_contact);

-- The same link cannot be recorded twice in the same direction. The reverse
-- duplicate (B, A, inverse) is rejected in Go: expressing it in SQL would
-- require the type catalogue to live in the database.
--
-- NULLs do not collide in a SQLite unique index, so links to a free text name
-- are not deduplicated by this: `other_name` is not identity.
CREATE UNIQUE INDEX IF NOT EXISTS idx_rel_unique
    ON relationships(user, book, contact, other_contact, type);
