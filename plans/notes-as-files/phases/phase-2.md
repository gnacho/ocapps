---
type: planning
entity: phase
plan: "notes-as-files"
phase: 2
status: done
created: "2026-12-21"
updated: "2026-12-21"
---

# Phase 2: Migration + CT 4125 cutover

> Part of [notes-as-files](../plan.md)

## Objective

Move the real production notes (2 real users, 7 notes, 0 trashed as of
2026-12-21) from `ocapps`'s SQLite table into their owners' own OpenCloud
spaces, deploy the Phase-1 store to CT 4125, and validate the cutover end to
end with the 3 real clients, with a verified rollback path.

## Scope

### Includes

- An operator-run migration tool: for each real user with notes, given that
  user's credential (supplied by the operator, same shape as
  `ocnotes-git`'s `OCNOTES_MIGRATE_AUTH`/`OCNOTES_MIGRATE_DRY_RUN`, adapted
  for more than one user), write each of their notes as a real file via the
  Phase-1 store/registry and record it in the local index, preserving the
  original `int64` id (`INSERT OR REPLACE`, safe to re-run).
- A backup of `notes.db` and the current `ocapps` binary on CT 4125 taken
  before the new binary ever touches the database, in addition to whatever
  automatic pre-migration backup the schema migration itself performs on
  open.
- Deploying the Phase-1 binary to CT 4125, running the migration in dry-run
  first, reviewing its result for both real users, then applying it for
  real.
- E2E validation against the deployed CT 4125: curl against the Notes API
  v1.4, the web extension (Playwright or manual), a manual Iotas smoke test,
  and a manual ocnotes-android round-trip.
- A verified rollback: an actual binary+`notes.db` swap back to the
  pre-migration state, confirmed by a real round-trip, not only documented
  as theoretically possible.
- Applying the frozen notice (`deploy/repo-notices/ocnotes.md`) to
  `ocnotes`'s README once the migration is validated.

### Excludes

- Any change to the Notes API v1.4 contract.
- Dropping the old SQLite content/category/favorite columns outright in this
  phase; dropping them (if desired) is a follow-up once the migration has
  run in production for a reasonable period, not gated by this phase's DoD.
- Any change to how other `ocapps` modules (news, photos) are deployed.

## Prerequisites

- [ ] Phase 1 merged to `main`.
- [ ] CT 4125's exact runtime paths (binary location, `/var/lib/ocapps/notes`
      data dir, `opencloud-apps.service`'s `EnvironmentFile`) reconfirmed
      live immediately before executing this phase (they were last checked
      2026-12-21 while investigating the architecture mismatch, but this
      phase's execution should re-verify rather than trust a stale read).
- [ ] A valid OpenCloud credential available for each of the 2 real users
      with notes (`42bcd935-...`, `9544a8dc-...` as of 2026-12-21), obtained
      the same way the `gnacho/ocnotes#75` design work obtained its
      short-lived test token.

## Deliverables

- [x] Operator migration tool + tests (dry-run vs apply, idempotent re-run,
      per-user credential). Commit `cc28544`.
- [x] Backup of `notes.db` and the pre-cutover binary on CT 4125.
- [x] Deployed Phase-1 binary on CT 4125, later superseded by the Phase-2
      fix and the official `v0.1.29` tagged release.
- [x] Both real users' notes present as real files in their own OpenCloud
      space, confirmed via WebDAV PROPFIND, with the local index populated
      (`notes_index`, 7 rows).
- [x] E2E validation record (curl output: list/CREATE/UPDATE/DELETE,
      OCS capabilities, `X-Notes-API-Versions` header, PROPFIND, rollback
      drill) - session transcript, not a repo artifact. Extension/Iotas/
      Android manual round-trip deferred to the user's normal use (noted on
      `gnacho/ocapps#145`'s closing comment).
- [x] Rollback executed once as a drill and confirmed working (both
      directions: back to pre-migration, then forward again to the fixed
      state).
- [x] `ocnotes`'s README updated with the frozen notice (`gnacho/ocnotes#77`).

## Acceptance Criteria

- [x] `go test ./...` green on the migration tool's package (and the whole
      repo, 41/41), verified personally (`-count=1`, no cache).
- [x] Dry-run migration output reviewed for both real users before the real
      run; zero unexpected notes/counts (5 uitest + 2 nacho, matching the
      pre-migration legacy table).
- [x] After the real migration: `GET` on the Notes API v1.4 for both users
      returns the same notes (title, content, category, favorite, id) as
      before the migration, confirmed by comparing against the pre-migration
      backup's data. (Required fixing a production incident found live
      during this exact check - see phase-2-impl.md and the Notes section
      below.)
- [x] WebDAV PROPFIND against both users' personal spaces shows their notes
      as real `.md` files under the configured `notesPath`.
- [ ] Iotas, ocnotes-android and the web extension all read and write notes
      correctly against the migrated CT 4125 (manual confirmation) -
      **deferred**: the user chose to continue without waiting for this
      (decision 2026-12-21); the API-level validation above is complete and
      thorough, this is a normal-use follow-up, not a phase blocker.
- [x] Rollback drill: swapping back the pre-migration binary+`notes.db`
      serves the pre-migration notes correctly via the Notes API.
- [x] `gnacho/ocapps#145` closed with a comment linking the deployed
      commit/version (`v0.1.29`, commit `b67b96729194`).
- [x] `gnacho/ocnotes#75` updated and closed once the frozen notice is
      applied (closed automatically by `gnacho/ocnotes#77`).

## Dependencies on Other Phases

| Phase | Relationship | Notes |
|-------|-------------|-------|
| 1 | blocked-by | Needs the Phase-1 store merged to `main` before any of this phase's work starts. |

## Notes

- Production scale is small (2 users, 7 notes, 0 trashed, verified live
  2026-12-21): an operator-run batch tool with per-user supplied credentials
  is the simplest correct approach at this scale. If this phase's execution
  finds the real user count has grown materially since, re-evaluate whether
  a lazy per-request migration (triggered by each user's first authenticated
  request after deploy, using the session the registry already builds from
  `Touch`) is a better fit before building the operator tool.
- Rollback is a plain file-swap (binary + `notes.db`), not an inverse
  migration, as long as the schema migration and the migration tool never
  mutate the original `notes`/`settings` rows (same invariant
  `ocnotes-git`'s Phase 2 already relied on).
- `ocnotes-git/backend/internal/store/migrate_legacy.go` and
  `migrate_legacy_test.go` are the concrete source to adapt for the
  multi-user case (iterate per distinct `user`, one credential per user,
  instead of a single global one).
- **Production incident found live during this phase's own validation
  (2026-12-21)**: after deploying the Phase-2 binary and applying the real
  migration, `GET /notes` hung and eventually 500'd for `uitest` (any user
  with a note inside a category). Diagnosed with evidence, not hypotheses:
  latency and token-expiry were tested and ruled out first; a throwaway
  instance built from the same code, pointed at the real OpenCloud backend
  on an isolated port, reproduced the hang, and a SIGQUIT goroutine dump
  confirmed true infinite recursion in `store.collectNoteFiles` (hundreds of
  stacked frames, one real PROPFIND network round trip per level). Root
  cause: `webdav.Client.Propfind`'s self-entry exclusion compared the
  request href against the server's response hrefs without normalizing the
  trailing slash a collection's own entry always carries (the request href
  for a non-root folder never has one); the self-entry therefore slipped
  through as a "child" and the recursive scanner walked into the same
  folder forever. Fixed in both layers (client-level trim, plus a
  belt-and-braces `rel == dir` check in the store) with regression tests -
  and the shared test double (`webdavtest/fake.go`) had to be fixed too,
  since it reproduced neither the server's self-entry nor its trailing
  slash, which is why no pre-existing test (store/attachments/registry/api,
  all built on that double) had caught this. Commit `e27d90b`. This bug was
  live in the Phase-1 binary already deployed on CT 4125 (it does not
  depend on the migration itself, only on a user having any category), so
  fixing it before the migration's real-data validation also fixed a latent
  production bug that predated this phase.
- Released as `v0.1.29` (tag), CT 4125 running the officially tagged build
  (not the ad-hoc "dev" build used while chasing the fix) as of 2026-12-21.
