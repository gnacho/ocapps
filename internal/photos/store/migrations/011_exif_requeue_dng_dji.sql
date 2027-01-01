-- 011: read again raw TIFF/DNG files whose IFD0 points past the first range,
-- and camera names padded with NUL bytes by DJI (#220). Same filter as 010 for
-- the unread ones, plus any camera holding a NUL.
UPDATE assets SET exif_done = 0
 WHERE deleted_at IS NULL AND media_type = 'image' AND exif_done = 1
   AND (((camera IS NULL OR camera = '') AND lat IS NULL)
        OR instr(camera, char(0)) > 0);
