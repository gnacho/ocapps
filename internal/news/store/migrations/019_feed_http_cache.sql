-- Conditional GET for feeds (#94): store the HTTP validators (ETag and
-- Last-Modified) of the last 200 response. The next refresh sends them back as
-- If-None-Match / If-Modified-Since, and a 304 Not Modified skips the download
-- and parse of an unchanged feed.

ALTER TABLE feeds ADD COLUMN http_etag TEXT NOT NULL DEFAULT '';
ALTER TABLE feeds ADD COLUMN http_last_modified TEXT NOT NULL DEFAULT '';
