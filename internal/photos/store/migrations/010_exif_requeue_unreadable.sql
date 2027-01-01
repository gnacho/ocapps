-- 010: read again the photos whose EXIF the worker could not parse (#226).
--
-- Two readers failed on whole camera models: Huawei JPEGs carry a zero-length
-- tag in the Exif sub-IFD, which made goexif return an error next to data that
-- was fine, and the worker dropped it; HEIC files larger than the last range
-- (OnePlus, with a trailer after mdat) never decoded at all. Both ended with
-- exif_done = 1 and no camera and no location, so only those rows go back to the
-- queue: a photo with a camera or a position was read correctly.
--
-- Numbered 010 because 008 (#221) and 009 (#222) are taken: merge those first.
UPDATE assets SET exif_done = 0
 WHERE deleted_at IS NULL AND media_type = 'image' AND exif_done = 1
   AND (camera IS NULL OR camera = '') AND lat IS NULL;
