-- Rebuild the article index without the second copy of the text (#118).
--
-- 020 created items_fts as a plain standalone FTS5 table, which makes SQLite
-- keep every indexed title, body and URL verbatim in its own %_content shadow
-- table. Nothing ever reads that copy: SearchItems joins items_fts to items
-- and selects from items, and the backfill reads the bodies from items too.
-- Measured on the production library (9,670 items, 92.4 MB of body), same data
-- and same query returning the same 1,116 hits:
--
--   standalone, detail=full (what 020 created)          88.3 MB
--   detail=none                                         64.9 MB
--   content='', contentless_delete=1                    30.2 MB
--   content='', contentless_delete=1, detail=none        6.9 MB
--
-- 88 MB of index on a 109 MB database, on a volume that is 75% full, to store
-- what the items table already stores. Hence the cheap shape.
--
-- What it gives up: snippet() and highlight() need the stored content, so a
-- search view that wants a matching excerpt has to build it from items.body.
-- detail=none also drops phrase and NEAR queries, which costs nothing here
-- because the query translator only emits single-token phrases with a prefix
-- (see ftsQuery). contentless_delete=1 needs SQLite 3.43+, and the driver is
-- on 3.53.4.
--
-- The table is recreated empty on purpose. The backfill is missing-driven, so
-- the next startup refills it from items, measured at 3.7 s for the whole
-- library, and searches fall back to the LIKE path meanwhile instead of
-- answering zero. Dropping the old table frees its pages into the freelist
-- without shrinking the file, so an instance that already applied 020 needs a
-- VACUUM to hand the space back to the filesystem.
DROP TRIGGER IF EXISTS items_fts_delete;
DROP TABLE IF EXISTS items_fts;

CREATE VIRTUAL TABLE items_fts USING fts5(
  title, body_text, url,
  tokenize = 'unicode61 remove_diacritics 2',
  content = '',
  contentless_delete = 1,
  detail = none
);

CREATE TRIGGER items_fts_delete AFTER DELETE ON items BEGIN
  DELETE FROM items_fts WHERE rowid = old.id;
END;
