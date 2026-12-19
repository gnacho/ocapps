-- 005 - per-owner photo settings, starting with the scan root (issue #37).
--
-- The scan root was a single process-wide value from OCAPPS_PHOTOS_SCAN_ROOT,
-- which is wrong for two reasons measured on drive.domatix.cloud rather than
-- imagined:
--
--   - It is a property of a person's library, not of a deployment. One user
--     keeps photos in "Fotos", another in "Camera", and a project space holds
--     none at all.
--   - It is invisible. Setting it to a folder that no space actually contains
--     makes every scan log "space skipped: root folder not reachable" and
--     stop, with an intact index and a gallery that silently shows nothing.
--     Finding that out required reading the journal of the server.
--
-- scan_root = '' means "not configured", exactly as the environment variable
-- does (see config.scanRootOrDefault, which is the fix for issue #36): an
-- empty value falls back to the deployment default and never means "walk the
-- whole space", because that mistake cost a week of indexing.
--
-- last_scan_at lives here, in the same row, for a reason the scheduler cannot
-- solve on its own: it keeps the last scan time in a map in memory, so the
-- answer to "when did this last run" is lost on every restart - which is also
-- every deploy. A per-owner row survives, and that is what the app needs to
-- make "no new photos" diagnosable without server access. It is NULL until the
-- first scan completes; a scan that fails does not write it, so a stale value
-- plus a recent failure are distinguishable from a scan that never happened.
CREATE TABLE IF NOT EXISTS owner_settings (
    owner        TEXT PRIMARY KEY,
    scan_root    TEXT    NOT NULL DEFAULT '',
    last_scan_at INTEGER,
    updated_at   INTEGER NOT NULL DEFAULT (unixepoch())
);
