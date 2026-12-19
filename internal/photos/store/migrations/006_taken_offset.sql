-- 006: the UTC offset the camera recorded with the photo's timestamp (#113).
--
-- taken_at keeps meaning what it always meant: the instant, in UTC seconds.
-- This column says how that instant was arrived at, which is a different fact
-- and the one the date-based views were missing.
--
-- EXIF 2.2 stored a wall clock with no zone at all, so for those photos the
-- instant is a guess - until now, the timezone of whichever machine ran the
-- indexer, which is why a photo shot at 11:22:33 in CET was stored as
-- 10:22:33Z. NULL means exactly that: unknown, treat the instant as the
-- viewer's best guess. A value means the camera said so (EXIF 2.31
-- OffsetTimeOriginal), the instant is exact, and a view can put the photo on
-- the day the photographer saw rather than on the day of whoever is looking.
--
-- Seconds east of UTC rather than minutes, to match time.Time.Zone and avoid a
-- unit conversion nobody remembers at the one call site where it matters.
ALTER TABLE assets ADD COLUMN taken_offset INTEGER;

-- Queue every live image for another EXIF pass, so the offsets of photos that
-- are already indexed get filled in. Same backfill as issue #75 did for the
-- visible size of rotated photos: the extraction reads a range of the header,
-- not the whole file, and nothing is deleted or rewritten in the meantime.
UPDATE assets SET exif_done = 0 WHERE deleted_at IS NULL AND media_type = 'image';
