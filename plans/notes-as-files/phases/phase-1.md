---
type: planning
entity: phase
plan: "notes-as-files"
phase: 1
status: completed
created: "2026-12-21"
updated: "2026-12-21"
---

# Phase 1: Store port (WebDAV-backed, multi-tenant)

> Part of [notes-as-files](../plan.md)

## Objective

Rewrite `internal/notes/` so note content, category and attachments are real
files in each user's own OpenCloud personal space, served through a per-user
WebDAV session registry, with no change to the Notes API v1.4 contract and no
production impact (local/dev only, mergeable on its own).

## Scope

### Includes

- `internal/common/webdav.Client`: add `Mkcol`, `Delete`, `Move`, ported
  from `ocnotes-git/backend/internal/webdav/webdav.go` (already implemented
  and tested there), with their own tests in this repo.
- A new per-user session registry for notes, cloning the relevant subset of
  `internal/photos/registry.go` (`Touch`/`DavFor`/resolved personal-space
  URL, TTL purge of Bearer sessions). No background scan hooks: notes has no
  scheduler, unlike photos.
- Rewriting `internal/notes/store` (`CreateNote`, `GetNote`, `ListNotes`,
  `UpdateNote`, `DeleteNote`/`ListTrash`/`RestoreNote`/`PurgeNote`/
  `PurgeTrash`/`PurgeExpired`, `SearchNotes`) against the registry's WebDAV
  session instead of the `notes`/`settings` SQLite table's content columns.
- A new local index (new migration after `003_notes_trash`) keyed by
  `(user, path)` holding the stable `int64` id, `favorite`, and whatever
  bookkeeping is needed to reconstruct `etag`/`modified` without re-reading
  WebDAV on every list (to be decided during implementation-plan authoring:
  cached vs. live-read, grounded against real WebDAV PROPFIND cost).
- Wiring `internal/notes/attachments` to the same per-user WebDAV session
  (decide and implement its storage layout under implementation).
- `module.go` wiring: `New` builds the registry instead of/alongside the
  current `store.Open(db, dbPath, cfg.Notes.Owner)` SQLite-only path.
- Tests: an in-memory fake WebDAV+Graph test double (port or rebuild of
  `ocnotes-git/backend/internal/webdavtest`), full coverage of the rewritten
  store and the new registry.

### Excludes

- Any change to `internal/notes/api`'s HTTP contract or JSON shapes.
- Any change to `internal/photos`'s own files.
- The adoption/backfill mechanism (`cfg.Notes.Owner`, SPEC §5.3) for
  pre-multiuser orphan rows: left as is, it is a different, already-working
  concern.
- Migrating any real production data (Phase 2).
- Deploying anything to CT 4125 (Phase 2).

## Prerequisites

- [ ] `gnacho/ocapps#145` open (done).
- [ ] This plan's `plan.md` confirmed (done).

## Deliverables

- [ ] `internal/common/webdav.Client.Mkcol/Delete/Move` + tests.
- [ ] New notes session registry + tests.
- [ ] Rewritten `internal/notes/store` (notes + trash + settings +
      search) against WebDAV + local index, + tests.
- [ ] `internal/notes/attachments` wired to the per-user WebDAV session (or
      an explicit, grounded decision to keep them on local disk, recorded in
      the implementation plan with its rationale) + tests.
- [ ] New migration file for the local index, following the existing
      `NNN_description.sql` convention in `internal/notes/store/migrations`.
- [ ] `module.go` updated to build and inject the registry.
- [ ] Implementation plan authored and verified
      (`plans/notes-as-files/implementation/phase-1-impl.md`) before
      execution, per `author-and-verify-implementation-plan`.

## Acceptance Criteria

- [ ] `go test ./...` green, verified personally (`-count=1`, no cache).
- [ ] `gofmt -l` clean on every new/changed file.
- [ ] Every existing Notes API v1.4 endpoint's JSON response shape is
      unchanged (manually diffed or covered by the rewritten store's tests
      against the same fixtures the pre-existing SQLite-backed tests used).
- [ ] Trash (soft delete, restore, purge, expiry) works end to end against
      the WebDAV-backed store.
- [ ] Favorite and the stable `int64` id survive a create → list → update →
      delete → restore cycle in tests.
- [ ] PR merged to `main`, no production deploy as part of this phase.

## Dependencies on Other Phases

| Phase | Relationship | Notes |
|-------|-------------|-------|
| 2 | blocks | Phase 2's migration tool and CT 4125 cutover need this phase's store merged to `main` first. |

## Notes

- `oc:favorite` is confirmed read-only via PROPPATCH on this OpenCloud
  deployment (403, verified live against `drive.domatix.cloud` during the
  `gnacho/ocnotes#75` design work). Do not attempt to write it as a WebDAV
  property; it belongs in the local index.
- The WebDAV fileid is a composite string
  (`spaceid$rootid!itemid`), not usable as the contract's `int64` id.
- `ocnotes-git/backend/internal/webdav/webdav.go` and
  `ocnotes-git/backend/internal/webdavtest` are the concrete source to port
  the missing client methods and the test double from; they are already
  implemented, tested and merged there (`gnacho/ocnotes#76`), just in the
  wrong repo for deployment purposes.
