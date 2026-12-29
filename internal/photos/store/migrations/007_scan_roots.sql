-- 007: several scan roots and ignored subfolders per owner (issue #187).
--
-- scan_root was a single folder, which fits one library and fails the very
-- common case: photos in "Fotos" and also in "Familia", or a shared space with
-- a folder that must stay out of the gallery (screenshots, WhatsApp, scans).
--
-- scan_roots is a JSON array of folder paths inside the spaces, normalised
-- like scan_root. '' means "not configured": the legacy scan_root column is
-- used if set, and the deployment default otherwise, so existing owners keep
-- scanning exactly what they scanned before this migration.
--
-- ignored_folders is a JSON array of folder paths (relative to the space) that
-- the scan does not walk. They are stored relative to the space rather than to
-- a root so that changing the root list does not silently unhide or hide
-- something different.
ALTER TABLE owner_settings ADD COLUMN scan_roots TEXT NOT NULL DEFAULT '';
ALTER TABLE owner_settings ADD COLUMN ignored_folders TEXT NOT NULL DEFAULT '';
