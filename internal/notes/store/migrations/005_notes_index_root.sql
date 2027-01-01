-- 005_notes_index_root: paths are relative to the notes folder, which the user
-- can change, so each row records the folder it belongs to. Rows from before
-- this migration keep NULL: the folder they were written for is not known.
CREATE TABLE notes_index_new (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user TEXT NOT NULL,
    root TEXT,
    path TEXT NOT NULL,
    favorite INTEGER NOT NULL DEFAULT 0,
    deleted_at INTEGER NOT NULL DEFAULT 0,
    UNIQUE(user, root, path)
);

INSERT INTO notes_index_new (id, user, path, favorite, deleted_at)
    SELECT id, user, path, favorite, deleted_at FROM notes_index;

-- Ids of purged notes must not be given out again.
DELETE FROM sqlite_sequence WHERE name = 'notes_index_new';
INSERT INTO sqlite_sequence (name, seq)
    SELECT 'notes_index_new', seq FROM sqlite_sequence WHERE name = 'notes_index';

DROP TABLE notes_index;

ALTER TABLE notes_index_new RENAME TO notes_index;

CREATE INDEX IF NOT EXISTS idx_notes_index_user ON notes_index(user);
CREATE INDEX IF NOT EXISTS idx_notes_index_user_deleted ON notes_index(user, deleted_at);
