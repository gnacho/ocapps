-- Full-text search over articles (#95): a standalone FTS5 table (not external
-- content) because the indexed body is the item body with the HTML stripped,
-- which only Go can produce, so the rowid is kept in sync with items.id by
-- hand. The unicode61 tokenizer with remove_diacritics 2 folds case and
-- accents, fixing the ASCII-only LOWER() that left "CAMIÓN" as "camiÓn".
--
-- Maintenance is deliberately asymmetric:
--   * inserts (the common path) are done from Go inside the same transaction
--     that inserts the item, because building the plain-text body needs Go;
--   * deletes are handled by an AFTER DELETE trigger, because retention
--     (PurgeOldItems / PurgeOldItemsByFeed) deletes in plain SQL from two
--     places and a forgotten sync would leave garbage rows in the index
--     forever.
--
-- The table is created empty: the backfill of the pre-existing items runs in
-- Go at module startup (see store.BackfillFTS) because stripping the HTML
-- needs Go and the thousands of existing bodies cannot be done in a migration.
CREATE VIRTUAL TABLE items_fts USING fts5(
  title, body_text, url,
  tokenize = 'unicode61 remove_diacritics 2'
);

CREATE TRIGGER items_fts_delete AFTER DELETE ON items BEGIN
  DELETE FROM items_fts WHERE rowid = old.id;
END;
