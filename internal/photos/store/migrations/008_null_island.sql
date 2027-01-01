-- 008: an exact (0,0) GPS fix means "no fix" (issue #218).
--
-- Some cameras (DJI drones and gimbals) write the GPS IFD with zero latitude
-- and longitude when they have no fix. Those photos were counted as geotagged
-- and all of them became one place at Null Island, in the Gulf of Guinea. The
-- EXIF worker now drops that fix; this clears the rows it already stored.
UPDATE assets SET lat = NULL, lon = NULL WHERE lat = 0 AND lon = 0;
