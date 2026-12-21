-- 004_webdav_index: local id/favorite/deleted-at index for the WebDAV-backed
-- store. It maps a stable int64 id to a WebDAV path (relative to the notes
-- folder root, e.g. "work/todo.md") plus the favorite flag and the soft-delete
-- marker, scoped by user. It holds no note content (content and etag/modified
-- live in the WebDAV file).
CREATE TABLE notes_index (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user TEXT NOT NULL,
    path TEXT NOT NULL,
    favorite INTEGER NOT NULL DEFAULT 0,
    deleted_at INTEGER NOT NULL DEFAULT 0,
    UNIQUE(user, path)
);

CREATE INDEX IF NOT EXISTS idx_notes_index_user ON notes_index(user);
CREATE INDEX IF NOT EXISTS idx_notes_index_user_deleted ON notes_index(user, deleted_at);
