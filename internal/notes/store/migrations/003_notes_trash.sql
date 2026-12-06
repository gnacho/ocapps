-- 003_notes_trash: soft delete. A note with deleted_at > 0 is in the trash:
-- it keeps its row and its attachments until it is restored or purged.
ALTER TABLE notes ADD COLUMN deleted_at INTEGER NOT NULL DEFAULT 0;

CREATE INDEX IF NOT EXISTS idx_notes_user_deleted ON notes(user, deleted_at);
