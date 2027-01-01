-- 009: videos get their position from the MP4/QuickTime container (#219).
--
-- The EXIF worker only read images, so no video ever got a position, even
-- though phones record one (udta/©xyz on Android, the ISO6709 key of
-- moov/meta on iPhone). Queue every live video without a position for a pass
-- of the worker, which now reads those boxes with range requests. Videos
-- indexed by this build were never marked as processed, but databases adopted
-- from the legacy schema can carry exif_done=1 on them.
--
-- 008 is taken by the null island fix (#218), hence 009.
UPDATE assets SET exif_done = 0
 WHERE deleted_at IS NULL AND media_type = 'video' AND lat IS NULL;
