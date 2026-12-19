-- 005_settings: per-user module settings (phase 5 of the prm module).
--
-- The reminder delivery engine needs somewhere to learn where to deliver, and
-- the answer cannot be an env variable.
--
-- News resolves an ntfy topic per user out of `user_settings`, falling back to
-- a global one from the environment. prm cannot reuse that table: it lives in
-- ocnews.db and each module owns its own database, so reading it would make
-- reminders stop working whenever news is disabled.
--
-- The global fallback is the part that must not be copied either. prm rows are
-- scoped by `user` and the module is multi-tenant by design, so one topic for
-- the whole instance means user A's phone announcing a birthday out of user B's
-- address book. News gets away with it because an article is public; a reminder
-- is the contents of a private contact list.
--
-- So the topic is per user and there is no fallback. A user with nothing set
-- here receives nothing, which is also what keeps the engine quiet on upgrade:
-- nobody's phone starts buzzing because they installed a patch release.
--
-- Deliberately a key/value table and not a column per setting: the alternative
-- is a migration for every preference the phase grows, and the keys are
-- validated in Go against an allow-list, so an unknown one is a 400 rather than
-- a row nobody reads.
CREATE TABLE IF NOT EXISTS prm_settings (
    user       TEXT    NOT NULL,
    key        TEXT    NOT NULL,
    value      TEXT    NOT NULL,
    updated_at INTEGER NOT NULL,

    PRIMARY KEY (user, key),
    CHECK (user <> ''),
    CHECK (key <> '')
);
