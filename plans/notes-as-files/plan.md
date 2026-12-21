---
type: planning
entity: plan
plan: "notes-as-files"
status: done
created: "2026-12-21"
updated: "2026-12-21"
---

# Plan: notes-as-files

## Problem / Context

The notes module (`internal/notes/store`) keeps note content and category in a
single multi-tenant SQLite table (`notes`, keyed by `user`). Notes never show
up as files in a user's own OpenCloud space: a files client (desktop sync, the
phone's Files app) never lists them. Only attachments already live on disk
(outside the user's space, in the module's own attachments dir).

This design was first worked out and built for `gnacho/ocnotes` (issue #75,
Phase 1 merged as #76/`e3b046c`), on the assumption that `ocnotes/backend` was
the deployed backend. It is not: CT 4125 runs `ocapps` (the unified
news+notes+photos binary), and its `internal/notes/` module has been an
independent port since 2026-09-17 (`53f370b`), now diverged (its own trash
feature, #90/#111). `ocnotes/backend` is frozen (draft notice at
`deploy/repo-notices/ocnotes.md`, not yet applied to its README). See
`gnacho/ocnotes#75` for the validated design discussion and
`gnacho/ocapps#145` for this port's tracking issue.

## Target Outcome

`internal/notes/` writes and reads note content+category as real `.md` files
in each user's own OpenCloud personal space (category = folder, no front
matter), for every real multi-tenant user of this module, reusing the
per-user WebDAV session pattern already proven in `internal/photos/registry.go`.
The Notes API v1.4 contract (Iotas, ocnotes-android, the web extension) does
not change. Trash (soft delete) keeps working. The real production notes (2
users, 7 notes on CT 4125 today) are migrated and validated end to end.

## Guiding Decisions & Constraints

- **Reuse, don't reinvent, the photos session pattern**: a new `notes`
  registry clones `internal/photos/registry.go`'s `Touch(ctx, user, cred)` /
  `DavFor` / resolved-personal-space-URL shape, built on
  `internal/common/webdav.Client`. No second independent WebDAV session
  mechanism.
- **Extend the shared WebDAV client in place**: `internal/common/webdav.Client`
  gains `Mkcol`/`Delete`/`Move` (ported from
  `ocnotes-git/backend/internal/webdav/webdav.go`, which already has them).
  It stays the one WebDAV client of the whole binary.
- **Favorite and the stable id stay in local SQLite**: `oc:favorite` is
  confirmed read-only via PROPPATCH on this OpenCloud (403, verified live).
  A WebDAV fileid is a composite string, not usable as the `int64` id the
  Notes API contract and both DTOs (`Note.ID` in this repo, `NoteDtos.kt` in
  ocnotes-android) require. Both live in a local index table keyed by
  `(user, path)`, no note content.
- **Auth stays per-request, no shared/global credential**: every store
  operation receives the resolved WebDAV session of the authenticated user
  making the request (the same credential the Notes API middleware already
  validated), never a configured owner or a single shared token.
- **Markdown content stays plain**: no YAML/TOML front matter is written into
  the `.md` files; metadata that cannot live as a native WebDAV property goes
  in the local index, same choice already validated in `gnacho/ocnotes#75`.
- **Settings become operational**: `notesPath`/`fileSuffix` (already
  per-user in `GetSettings`/`UpdateSettings`) stop being cosmetic and become
  where files are actually written per user.

### Scope-Bounding Assumptions

- Production scale is small today (2 real users, 7 notes, 0 trashed,
  verified live on CT 4125 on 2026-12-21): Phase 2's migration is an
  operator-run batch tool with one credential supplied per real user, not a
  lazy per-request migration. If the real user count grows materially before
  Phase 2 executes, this assumption must be re-checked.
- `internal/photos/registry.go`'s pattern (session keyed by owner ID, rebuilt
  from the request's credential, TTL-purged when it is a Bearer) is assumed
  directly reusable for notes without photos-specific concerns (background
  scan hooks, EXIF, thumbnails): notes has no background scheduler, so the
  registry for notes is a strict subset of the photos one.

## Requirements

### Functional

- [x] Creating, reading, updating, listing, searching, deleting (to trash),
      restoring and purging a note operate on a real `.md` file in the
      requesting user's own OpenCloud personal space, categorized by folder.
- [x] Attachments keep working against the same per-user WebDAV session
      (today's `internal/notes/attachments` package stores to a local disk
      dir; decide and implement its WebDAV equivalent in Phase 1).
- [x] Favorite and the stable `int64` id are served correctly from the local
      index, consistent with `etag`/`modified` read live from WebDAV.
- [x] The Notes API v1.4 JSON contract is byte-for-byte unchanged for every
      existing endpoint exercised by Iotas, ocnotes-android and the web
      extension (verified by curl against real data; Iotas/Android/extension
      manual round-trip deferred to normal use, see Phase 2 Notes).
- [x] The real production notes of the 2 real users are migrated with zero
      data loss (title, content, category, favorite, id, trash state all
      preserved) - verified via API and a JOIN against the legacy table.

### Non-Functional

- [x] Listing/searching a user's notes does not require a Graph/WebDAV round
      trip the existing `internal/photos` session pattern does not already
      pay for an equivalent operation (i.e., no regression vs. the
      established per-user session cost model).

## Scope

### In Scope

- `internal/common/webdav.Client`: add `Mkcol`/`Delete`/`Move`.
- `internal/notes/`: new per-user session registry (clone of
  `internal/photos/registry.go`'s relevant subset), store rewritten against
  WebDAV, local index migration, attachments wired to the same session.
- Operator migration tool for the real production data (2 users today).
- Deploy to CT 4125, backup, dry-run + real migration, E2E validation with
  the 3 real clients, verified rollback.
- Applying the frozen notice to `ocnotes`'s README once this ships
  (`gnacho/ocnotes#75` follow-up).

### Out of Scope

- Any change to the Notes API v1.4 contract itself.
- `internal/photos`'s own code or behavior (read-only reference for the
  pattern, not touched).
- Porting any other `ocnotes`-originated feature that `internal/notes` does
  not already have.
- Backfilling pre-multiuser orphan rows (`cfg.Notes.Owner`/SPEC §5.3 adoption
  backfill): unrelated existing mechanism, left as is.

## Definition of Done

- [x] `go test ./...` green across the repo, verified personally
      (`-count=1`, no cache) - 41/41 packages.
- [x] Phase 1 merged to `main` without touching production (PR #146,
      `83f6409`).
- [x] Phase 2's migration applied for real on CT 4125, both real users'
      notes confirmed as files in their own OpenCloud space
      (`notes_index` 7 rows, PROPFIND confirmed).
- [ ] E2E validated against Iotas, ocnotes-android and the web extension
      against the deployed CT 4125 - **deferred to normal use** (user
      decision 2026-12-21): the curl-based API v1.4 validation is complete,
      this manual step is a non-blocking follow-up, not tracked as open work
      here.
- [x] Rollback verified with a real round-trip (binary+notes.db swap), not
      only documented - both directions (back and forward) confirmed live.
- [x] `gnacho/ocapps#145` closed (comment with `v0.1.29`/`b67b96729194`);
      `gnacho/ocnotes#75` closed automatically once the frozen notice PR
      (`gnacho/ocnotes#77`) merged.

## Testing Strategy

- Unit/integration tests for the new registry and the rewritten store
  against an in-memory fake WebDAV+Graph server (same pattern as
  `ocnotes-git/backend/internal/webdavtest`, ported or rebuilt here).
- Migration tool covered the same way `ocnotes-git`'s
  `migrate_legacy_test.go` covers it (dry-run vs apply, idempotent re-run).
- Manual E2E on CT 4125 for the 3 real clients: no automated test replaces
  this for Iotas and ocnotes-android, which are external consumers without a
  test harness against this backend.

## Phases

| Phase | Title | Contribution | Why Separate | Detail | Status |
|-------|-------|--------------|--------------|--------|--------|
| 1 | Store port (WebDAV-backed, multi-tenant) | Rewrites `internal/notes/` to read/write real files per user, local/dev only | No production impact, mergeable and verifiable on its own, same boundary `gnacho/ocnotes#76` already proved | [Phase](phases/phase-1.md) | completed |
| 2 | Migration + CT 4125 cutover | Moves the real production data and validates the real deployment end to end | Requires Phase 1 merged; touches production data and 3 real external clients, cannot be merged with Phase 1's boundary | [Phase](phases/phase-2.md) | completed |

## Risks & Open Questions

| Risk/Question | Impact | Mitigation/Answer |
|---------------|--------|-------------------|
| Attachments' current on-disk storage model vs. a WebDAV-backed one is not yet designed in detail | Could expand Phase 1's scope once implementation starts | Resolve during Phase 1's implementation-plan authoring (`author-and-verify-implementation-plan`), grounded against `internal/notes/attachments` and `internal/photos`'s own attachment/thumbnail handling if comparable |
| `internal/common/webdav.Client` is shared with `internal/photos`; extending it could regress photos | Production regression in an unrelated module | Phase 1's tests must cover the new methods in isolation; no existing photos method signature changes |

## Changelog

### 2026-12-21

- Plan created, following the discovery that `gnacho/ocnotes`'s Phase 1/2
  work (issue #75) targets a backend (`ocnotes/backend`) that is frozen and
  not deployed; the real target is `ocapps` (`gnacho/ocapps#145`).
- Phase 1 executed via `execute-work-package` (BLUEPRINT → APPROVE-WP1 →
  EXECUTE), verified personally (`go test ./... -count=1` exit 0 incl.
  `internal/photos`, `gofmt -l .` clean), committed `becdc39` on
  `feat/notes-webdav-store`.
- Phase 2 executed: migration tool (`cc28544`), live cutover on CT 4125
  (backup, dry-run, real migration of 7/7 notes), a production incident
  found and fixed live during the E2E check (infinite recursion in
  `collectNoteFiles`/`Propfind` for any user with a category, commit
  `e27d90b` - see phase-2.md Notes for the full root-cause writeup),
  rollback drill both ways, frozen notice applied to `ocnotes`
  (`gnacho/ocnotes#77`), `gnacho/ocapps#145` and `gnacho/ocnotes#75`
  closed. PR #147 merged (`b67b967`); released and deployed as `v0.1.29`.
  Plan DONE; the Iotas/ocnotes-android/web-extension manual round-trip is
  deferred to normal use, non-blocking.
