---
type: planning
entity: implementation-plan
plan: "notes-as-files"
phase: 1
status: draft
created: "2026-12-21"
updated: "2026-12-21"
---

# Implementation Plan: Phase 1 - Store port (WebDAV-backed, multi-tenant)

> Implements [Phase 1](../phases/phase-1.md) of [notes-as-files](../plan.md)

## Approach

Port the already-validated `ocnotes-git` design (favorite/id in a local SQLite
index, content/category as real WebDAV files, no front matter) onto
`internal/notes/`, reusing `internal/photos/registry.go`'s per-user WebDAV
session pattern instead of `ocnotes-git`'s own per-request `Session`
discovery. Four existing structures are reused as-is: the shared
`internal/common/webdav.Client` (extended, not replaced), the
`api.SessionProvider`-style interface shape already proven by
`internal/photos/api.go`, the existing migration runner/backup/backfill in
`internal/notes/store/migrate.go` (untouched - Excludes), and the existing
`settings` table (`notesPath`/`fileSuffix`, already per-user, just newly
consumed instead of cosmetic).

New structures are limited to what the reused ones cannot provide: three
`webdav.Client` methods (`Mkcol`/`Delete`/`Move`, ported from
`ocnotes-git/backend/internal/webdav/webdav.go`, which already has them
tested - no simpler existing primitive covers directory creation, deletion or
rename over WebDAV), a `notes` package-level session registry (subset of
`internal/photos/registry.go`: no scan/drive-selection, since notes only ever
reads/writes its personal space), and a new local index table (migration
`004_webdav_index.sql`) holding exactly what WebDAV cannot give for free: the
stable `int64` id, `favorite` (confirmed read-only via PROPPATCH), and the
soft-delete marker for the trash.

Key decisions resolved during this authoring pass (grounded, not deferred):

- **etag/modified: live-read, never cached.** Settled by `plan.md`'s own
  Requirements ("consistent with `etag`/`modified` read live from WebDAV")
  and by `ocnotes-git`'s shipped schema (`003_webdav_index.sql` has no
  etag/modified columns). A folder `Propfind(ctx, dir, 1)` already returns
  every child's `ETag`/`LastModified` in one round trip, so caching would
  save nothing a real PROPFIND does not already give at folder-listing cost.
- **Attachments: wired to WebDAV via explicit per-call parameters, no new
  session machinery of their own.** `handleAttachment` (server.go:275-293)
  already calls `s.store.GetNote` before touching attachments, which resolves
  the note's current category; threading the already-resolved
  `(*webdav.Client, notesRoot, category)` into `attachments.Store.Save/Open/
  DeleteNote` avoids a second `SessionProvider` implementation or an import
  cycle between `attachments` and the registry.
- **Trash: soft-delete flag in the local index only, no WebDAV move.** The
  trashed file is left at its existing WebDAV path; `ListNotes`/`GetNote`
  filter it out via the index, `PurgeNote`/`PurgeTrash`/`PurgeExpired` delete
  the real file only when actually purged. This avoids a second WebDAV
  round-trip (and a second category/attachments-folder move) on every delete,
  at the cost of a trashed note staying visible to a direct Files-app browse
  of the user's own space until it is purged (non-blocking, see Reality
  Check).
- **`PurgeExpired` becomes per-user, not global.** The current SQL sweep
  purges every user's expired trash in one query with no credential
  involved. A WebDAV purge needs that user's own session, which only exists
  for the user making the current request. The sweep call site
  (`s.purgeExpiredTrash()`, server.go:671/687) already runs inside a
  per-request, per-user handler, so scoping it to `currentUser(r)` is a
  one-parameter change with no HTTP/JSON contract impact (see Reality Check).
- **`SetFavorite` is dropped as a standalone store method.** It is not in
  phase-1.md's explicit rewrite method list (`CreateNote`, `GetNote`,
  `ListNotes`, `UpdateNote`, `DeleteNote`/`ListTrash`/`RestoreNote`/
  `PurgeNote`/`PurgeTrash`/`PurgeExpired`, `SearchNotes`), and
  `internal/notes/api/server.go` never calls it today (favorite only reaches
  the store through `UpdateNote`'s `favorite *bool` parameter, confirmed by
  grep). Porting it forward would be unauthorized, untested-from-the-API
  surface.

Every store method gains a leading `ctx context.Context` parameter (none take
one today): WebDAV calls need it for cancellation, and every call site
(`internal/notes/api/server.go`'s handlers) already has `r.Context()`
available. This is an internal Go signature change only; it does not touch
the HTTP/JSON contract.

## Affected Modules

| Module | Change Type | Description |
|--------|-------------|-------------|
| internal/common/webdav | modify | Add `Mkcol`/`Delete`/`Move` to `Client`, ported from `ocnotes-git`. No existing method signature changes (`Put`/`Propfind`/`GetSmall` stay as-is, per `plan.md`'s own risk mitigation for the shared-with-photos client). |
| internal/notes | create | New per-user session registry (`registry.go`), subset of `internal/photos/registry.go`. |
| internal/notes/store | modify | Rewrite `CreateNote`/`GetNote`/`ListNotes`/`UpdateNote`/`DeleteNote`/`ListTrash`/`RestoreNote`/`PurgeNote`/`PurgeTrash`/`PurgeExpired`/`SearchNotes` against WebDAV + a new local index; new migration `004_webdav_index.sql`; `GetSettings`/`UpdateSettings`/`migrate.go` unchanged. |
| internal/notes/attachments | modify | `Save`/`Open`/`DeleteNote` take an explicit `(ctx, *webdav.Client, notesRoot, category)` instead of a local disk dir. |
| internal/notes/api | modify | `shadowUser` touches the registry; `handleAttachment*` resolve and pass the WebDAV client/root/category; `purgeExpiredTrash` scoped to the current user. No route, JSON shape or status-code change. |
| internal/notes | modify | `module.go`: build the registry, pass it into `store.Open`/the attachment wiring/the API server; `Run` gains the registry's session TTL purge loop. |
| internal/notes (test-only) | create | `webdavtest` package: in-memory WebDAV+Graph fake, ported/rebuilt from `ocnotes-git/backend/internal/webdavtest`, used only by `_test.go` files in `store`, `attachments`, `internal/notes` and `api`. |

## Required Context

| File | Why |
|------|-----|
| `plans/notes-as-files/plan.md` | Global scope, guiding decisions, requirements this phase must satisfy and must not re-litigate. |
| `plans/notes-as-files/phases/phase-1.md` | Gated scope/excludes/deliverables/acceptance criteria for this phase; authoritative, not to be altered. |
| `internal/notes/module.go` | Current wiring (`New`/`Register`/`Run`/`Healthy`/`Close`) to be adapted. |
| `internal/notes/store/store.go`, `store/notes.go`, `store/migrate.go`, `store/migrations/001..003*.sql` | Current SQLite-backed store, exact method signatures/behavior to preserve observably, and the migration/backup/backfill runner that stays untouched. |
| `internal/notes/store/store_test.go`, `notes_ops_test.go`, `migrate_test.go` | Existing fixtures/behavior the rewritten store's own tests must keep covering. |
| `internal/notes/api/server.go` | Exact store/attachments call sites, JSON contract (`noteMap`), auth wiring (`shadowUser`, `currentUser`), and the trash sweep (`purgeExpiredTrash`, `trashRetention`). |
| `internal/notes/api/router_test.go`, `server_test.go`, `trash_retention_test.go` | HTTP-level behavior that must not change observably. |
| `internal/notes/attachments/attachments.go`, `attachments_test.go` | Current on-disk attachment storage, `apiPath` format (`.attachments.<id>/<name>`) and dedup/sanitize behavior to preserve. |
| `internal/notes/module_test.go` | Route-registration/health contract the rewritten `module.go` must keep passing. |
| `internal/photos/registry.go` | Session pattern to clone (subset): `session`/`registry` structs, `Touch`, `get`, `DavFor`, `resolveSpace`, `purge`/`sessionTTL`. Not `listDrives`/`selectDrives`/`VisibleDrives`/`LegacyOwner`/`seed`/`RequestScan`/`activeBasicOwners`/`FolderExistsInAnySpace` (photos-specific, out of scope). |
| `internal/photos/api/api.go` (lines ~60-134, ~242-285) | `SessionProvider` interface shape and the `Touch`-on-auth-success call-site pattern to mirror in `shadowUser`. |
| `internal/common/webdav/client.go`, `client_test.go` | Existing `Client` methods/conventions (`ErrNotFound`/`ErrUnauthorized` sentinels, `statusErr`, `Entry`/`Drive` structs) the new methods must follow; existing test style (inline `httptest.NewServer` per test, no shared fake) for the new method tests. |
| `internal/common/auth/middleware.go`, `validator.go` | `auth.Middleware`/`FromContext` (what `shadowUser` already receives) and `Credential{Username,Password,Bearer}` (what `Touch` needs, re-derived from `Authorization` the same way `photos/api/api.go` does). |
| `internal/common/config/config.go` | `Common{NotesDataDir,NotesEnabled}`, `NotesConfig{Owner}`; confirms no new config value is needed (`notesPath`/`fileSuffix` are already per-user in `settings`). |
| `docs/SPEC.md` §4.5 (Module interface), §5.2-5.3 (unified open/migration/adoption) | Confirms the migration-runner/backfill pattern this phase must not disturb and the `Module` interface `module.go` implements. |
| `ocnotes-git/backend/internal/webdav/webdav.go` | Concrete source for `Mkcol`/`Delete`/`Move` semantics (idempotent delete on 404, idempotent mkcol on 405, move with `Destination`/`Overwrite`) - adapt to `ocapps`'s `Client` (no explicit `cred` param; auth is baked into the client). |
| `ocnotes-git/backend/internal/store/notes.go` | Concrete source for `notePath`/`noteTitleAndCategory`/`ensureDir`/`collectNoteFiles`/`indexForPath` helpers to port. |
| `ocnotes-git/backend/internal/store/migrations/003_webdav_index.sql` | Precedent for the local index shape (adapt key from `(space,path)` to `(user,path)` per `plan.md`). |
| `ocnotes-git/backend/internal/webdavtest/fake.go` | Concrete source to port/rebuild the in-memory WebDAV+Graph test double from. |

## Implementation Steps

### Step 1: Extend the shared WebDAV client with `Mkcol`/`Delete`/`Move`

- **What**: Add `func (c *Client) Mkcol(ctx, href string) error`, `func (c *Client) Delete(ctx, href string) error` (idempotent: a 404 is success, matching `ocnotes-git`'s documented behavior) and `func (c *Client) Move(ctx, from, to string) error` (always `Overwrite: T` - the only caller, a note rename/recategorize, always wants it; no boolean parameter since there is exactly one need). Use the existing `ErrNotFound`/`ErrUnauthorized` sentinels and `statusErr` helper already in the file, not a new error type.
- **Where**: `internal/common/webdav/client.go`, with tests in `client_test.go` following its existing per-test `httptest.NewServer` convention (no shared fake needed at this layer).
- **Authorized By**: Phase 1 Includes - "`internal/common/webdav.Client`: add `Mkcol`, `Delete`, `Move`, ported from `ocnotes-git/backend/internal/webdav/webdav.go`... with their own tests in this repo."
- **Why**: Every subsequent step (category folders, note rename/move, trash purge, attachments folder cleanup) needs these three primitives; nothing in the current `Client` provides them.
- **Considerations**: Do not change `Put`/`Propfind`/`GetSmall`/`Download`/`DownloadRange`/`GetRange` signatures - `plan.md`'s own risk mitigation requires the shared client's existing surface, used by `internal/photos`, to stay untouched.

### Step 2: In-memory WebDAV+Graph test double

- **What**: Port/rebuild `ocnotes-git/backend/internal/webdavtest/fake.go` as `internal/notes/webdavtest`: an `httptest.Server` serving `GET {base}/drive` (or the `/me/drives` shape `ListDrives` expects) keyed by the request's Authorization header, plus PROPFIND/PUT/GET/DELETE/MKCOL/MOVE over an in-memory tree per space.
- **Where**: New package `internal/notes/webdavtest` (test-only; imported only from `_test.go` files, matching the reference's own stated boundary).
- **Authorized By**: Phase 1 Includes - "Tests: an in-memory fake WebDAV+Graph test double (port or rebuild of `ocnotes-git/backend/internal/webdavtest`), full coverage of the rewritten store and the new registry."
- **Why**: Steps 3-7's tests all need a realistic, stateful WebDAV tree (folder creation, listing, rename) that a single ad-hoc `httptest.Server` handler cannot express as a shared fixture across four packages.
- **Considerations**: Must answer in the shape `webdav.Client.ListDrives` already parses (`internal/common/webdav/client.go`), not `ocnotes-git`'s own `DiscoverPersonalSpace`/Graph shape, since the registry (Step 4) reuses `ListDrives`, not a bespoke discovery call.

### Step 3: Local index migration

- **What**: Add `internal/notes/store/migrations/004_webdav_index.sql`: a `notes_index` table (`id INTEGER PRIMARY KEY AUTOINCREMENT`, `user TEXT NOT NULL`, `path TEXT NOT NULL`, `favorite INTEGER NOT NULL DEFAULT 0`, `deleted_at INTEGER NOT NULL DEFAULT 0`, `UNIQUE(user, path)`), plus indexes on `user` and `(user, deleted_at)`. Do not touch the existing `notes`/`settings` tables or `migrate.go`'s backup/backfill logic.
- **Where**: `internal/notes/store/migrations/004_webdav_index.sql`.
- **Authorized By**: Phase 1 Includes - "A new local index (new migration after `003_notes_trash`) keyed by `(user, path)` holding the stable `int64` id, `favorite`, and whatever bookkeeping is needed..."; `plan.md` Guiding Decisions - "Both live in a local index table keyed by `(user, path)`, no note content."
- **Why**: WebDAV cannot hold a stable `int64` id (its fileid is a composite string) or a writable favorite flag (confirmed read-only via PROPPATCH); this table is the minimum state needed to supply both, plus the soft-delete marker trash needs.
- **Considerations**: The existing `notes` table must survive unmodified - it is Phase 2's migration source for the 2 real production users' 7 notes (Phase 1 Excludes: "Migrating any real production data"). No etag/modified columns (see Approach: live-read decision).

### Step 4: Per-user session registry

- **What**: Add `registry` (package `notes`): a `sessions map[string]*session` keyed by owner id, each holding a `*webdav.Client`, the resolved personal-space `webdavURL` (lazy, cached after first resolution) and `lastSeen`. Implement `Touch(ctx, u *auth.User, cred auth.Credential)` (builds/refreshes the client, Basic durable / Bearer TTL'd, mirroring `photos/registry.go`'s `Touch` exactly), `DavFor(ctx, owner) *webdav.Client`, `PersonalSpace(ctx, owner) (string, error)` (calls the existing `Client.ListDrives`, picks the entry with `DriveType == "personal"`, caches it on the session - simpler than photos' `resolveSpaces`/`selectDrives` since notes never needs multi-drive selection), and `purge(now time.Time) int` (drops idle Bearer sessions past `sessionTTL`, same constant/semantics as photos).
- **Where**: `internal/notes/registry.go`, tests in `internal/notes/registry_test.go` using Step 2's fake.
- **Authorized By**: Phase 1 Includes - "A new per-user session registry for notes, cloning the relevant subset of `internal/photos/registry.go` (`Touch`/`DavFor`/resolved personal-space URL, TTL purge of Bearer sessions). No background scan hooks..."; `plan.md` Scope-Bounding Assumptions - "the registry for notes is a strict subset of the photos one."
- **Why**: Reuses the already-proven session-safety properties (copy-under-lock reads, Basic-vs-Bearer handling, TTL purge) instead of inventing a second mechanism; omits everything photos needs only for its background scanner (`listDrives`/`selectDrives`/`VisibleDrives`/`LegacyOwner`/`seed`/`RequestScan`/`activeBasicOwners`/`FolderExistsInAnySpace`), which notes has no use for.
- **Considerations**: Define the minimal `SessionProvider` interface the store (Step 5) needs - `DavFor`/`PersonalSpace` - in the `store` package itself (mirroring where `photos/api` defines its own `SessionProvider`), so `store` does not import the `notes` package and there is no import cycle.

### Step 5: Rewrite `internal/notes/store`'s domain methods against WebDAV + the local index

- **What**: Give every method a leading `ctx context.Context` and the already-authenticated `user` (unchanged as the second parameter). Port `notePath`/`noteTitleAndCategory`/`ensureDir`/`collectNoteFiles`/`indexForPath` from `ocnotes-git/backend/internal/store/notes.go`, adapted to key by `user` instead of `space` and to use the new `Mkcol`/`Delete`/`Move`/`Put`/`Propfind`/`GetSmall`. `CreateNote` Mkcol's the category path, `Put`s the file, `Propfind`s depth 0 for fresh etag/modified (Put does not return metadata in this client, unlike `ocnotes-git`'s). `GetNote`/`ListNotes` resolve `(path, favorite)` from `notes_index` (excluding `deleted_at>0`) and `GetSmall`/`Propfind` the content/metadata live. `UpdateNote` recomputes the path from the (possibly changed) title/category, `Move`s on a path change (updating `notes_index.path`), `Put`s new content when given, and updates `favorite`/`deleted_at` only in the index. `DeleteNote` sets `notes_index.deleted_at` (no WebDAV call - see Approach). `ListTrash`/`RestoreNote` read/clear that flag. `PurgeNote`/`PurgeTrash` resolve the trashed paths for the given user from the index, `Delete` each real file (and its `.attachments.<id>` WebDAV folder, if present) and remove the index rows. `PurgeExpired` takes a `user` parameter (see Approach) and does the same, scoped to that user's expired rows. `SearchNotes` lists the user's notes (Step 5's own `ListNotes` path) and filters title/content in memory (WebDAV has no server-side LIKE). `GetSettings`/`UpdateSettings` are unchanged. Drop `SetFavorite` (see Approach).
- **Where**: `internal/notes/store/store.go`, `notes.go`; `store.Open` gains a `provider SessionProvider` parameter.
- **Authorized By**: Phase 1 Includes - "Rewriting `internal/notes/store` (`CreateNote`, `GetNote`, `ListNotes`, `UpdateNote`, `DeleteNote`/`ListTrash`/`RestoreNote`/`PurgeNote`/`PurgeTrash`/`PurgeExpired`, `SearchNotes`) against the registry's WebDAV session instead of the `notes`/`settings` SQLite table's content columns."; Phase 1 Acceptance Criteria - "Trash... works end to end against the WebDAV-backed store" and "Favorite and the stable `int64` id survive a create -> list -> update -> delete -> restore cycle."
- **Why**: This is the actual port the phase exists to do; every behavior it must preserve (soft-delete semantics, favorite persistence, stable id, `If-Match`/etag-driven 412s the API layer already implements) is already pinned by the existing tests in `store_test.go`/`notes_ops_test.go`/`migrate_test.go`, which this rewrite's own tests must keep exercising (against the WebDAV fake, not SQLite content columns).
- **Considerations**: `Readonly` stays hardcoded `false` (unchanged from today - never set true anywhere in the current code, confirmed by grep; deriving it from WebDAV permissions is not requested by any requirement/acceptance criterion). `migrate.go`'s backup/backfill (SPEC §5.3, `OCAPPS_NOTES_OWNER`) is untouched (Excludes).

### Step 6: Wire `internal/notes/attachments` to the per-user WebDAV session

- **What**: Change `Save(noteID, filename, r)` / `Open(noteID, apiPath)` / `DeleteNote(noteID)` to `Save(ctx, dav *webdav.Client, notesRoot, category string, noteID int64, filename string, r io.Reader)` / `Open(ctx, dav, notesRoot, category string, noteID int64, apiPath string)` / `DeleteNote(ctx, dav, notesRoot, category string, noteID int64)`, each `Mkcol`-ing (or reusing) a `.attachments.<id>` WebDAV collection alongside the note's own file (same relative placement `ocnotes-git`'s `isAttachmentsFolder`/`collectNoteFiles` already assume: sibling to the note, inside its category folder) and `Put`/`GetSmall`/`Delete`-ing against it. Keep the exact `apiPath` format (`.attachments.<id>/<storedName>`), dedup (`name (1).ext`), sanitization and the `maxAttachmentBytes` cap unchanged (`attachments_test.go` pins all of this).
- **Where**: `internal/notes/attachments/attachments.go`. The `dataDir`-based `New(dataDir, log)` constructor is replaced by one that only needs a logger (no disk root).
- **Authorized By**: Phase 1 Includes - "Wiring `internal/notes/attachments` to the same per-user WebDAV session (decide and implement its storage layout under implementation)."; `plan.md` Requirements - "Attachments keep working against the same per-user WebDAV session... decide and implement its WebDAV equivalent in Phase 1."
- **Why**: Attachments are already keyed by note id only (category-independent in the API's `apiPath` contract), but a WebDAV placement needs *some* directory to live under; nesting under the note's own category folder reuses the exact skip-rule `collectNoteFiles` (Step 5) already needs for its own folder walk, instead of inventing a second attachments root with its own listing/cleanup rules.
- **Considerations**: `handleAttachment` (server.go:275-293) already calls `s.store.GetNote(ctx, user, id)` first, which now also resolves `category` - pass that straight through instead of re-resolving it inside `attachments`.

### Step 7: Wire the registry into `internal/notes/api`

- **What**: In `shadowUser` (server.go:231-238), after copying the validated `*auth.User` into `noteKeyType{}`, re-derive the `auth.Credential` from `r.Header.Get("Authorization")` (same two-branch Bearer/Basic extraction `internal/photos/api/api.go` already does at lines 243-253) and call the registry's `Touch`. `NewServer` gains the registry (as the minimal `SessionProvider` interface) as a parameter. `handleAttachment`/`handleAttachmentUpload`/`handleAttachmentDownload` (server.go:275-360) resolve `dav := provider.DavFor(ctx, user)` and `root, _ := provider.PersonalSpace(ctx, user)` (503 if `dav` is nil, mirroring `photos/api.go`'s `davFor` helper) and pass them into the Step 6 attachment calls. `s.purgeExpiredTrash()` (server.go:671, 687) and its call to `s.store.PurgeExpired` take `currentUser(r)` (see Approach).
- **Where**: `internal/notes/api/server.go`.
- **Authorized By**: Phase 1 Excludes - "Any change to `internal/notes/api`'s HTTP contract or JSON shapes" (none of this changes a route, a status code or a JSON field; it is the plumbing the Phase requires `store`/`attachments` to receive a live session from).
- **Why**: The store/attachments rewrites (Steps 5-6) need a real `*webdav.Client` and resolved root per request; the API layer is the only place that already has both the authenticated user and the raw credential in scope.
- **Considerations**: Keep using the shared `auth.Middleware` unmodified (it is common to news/notes/photos); only `shadowUser`, which is already notes-local, grows the `Touch` call. No duplicate credential-validation logic - the credential is only re-parsed for `Touch`, never re-validated.

### Step 8: Wire the registry into `internal/notes/module.go`

- **What**: `New` builds the registry (`cfg.OpenCloudURL` as its base, matching how `api.NewServer`'s `coreURL` is already derived) alongside the existing `commonstore.Open`, passes it into `store.Open(db, dbPath, cfg.Notes.Owner, registry)` and into `api.NewServer(...)`, and into the attachments wiring. `Run` keeps blocking on `<-ctx.Done()` but also runs the registry's `purge` on a ticker (the TTL-purge loop Phase 1 Includes calls for - not a new scheduler package, just the same inline-ticker shape, scoped to this one responsibility).
- **Where**: `internal/notes/module.go`.
- **Authorized By**: Phase 1 Includes - "`module.go` wiring: `New` builds the registry instead of/alongside the current `store.Open(db, dbPath, cfg.Notes.Owner)` SQLite-only path."; `plan.md` Scope-Bounding Assumptions - "notes has no background scheduler" (so no new `scheduler.go` file, just the TTL purge loop already implied by Step 4's `purge` method needing a caller).
- **Why**: Without a periodic caller, `registry.purge` (Step 4) is dead code; a single ticker inside the existing `Run` is the smallest addition that gives it one, consistent with "no background scheduler" (there is no scan/backfill work to schedule, only session cleanup).
- **Considerations**: `Healthy`/`Close`/`Register`/`Name`/`Enabled` are unchanged (`module_test.go`'s `TestModuleRouteRegistration`/`TestModuleDisabled` must keep passing unmodified).

## Testing Plan

**Primary Verify Command**: `go test ./... -count=1`

### Additional Checks (optional)

- `gofmt -l .` clean (Phase 1 Acceptance Criteria: "`gofmt -l` clean on every new/changed file").

## Rollback Strategy (optional)

N/A - Phase 1 is local/dev only (Phase 1 Excludes: "Deploying anything to CT 4125"; `plan.md`: "no production impact"). Reverting is a normal `git revert`/branch-discard before merge to `main`; no database, deployment or data-migration state exists yet to roll back (Phase 2 owns the real migration and its own rollback).

## Reality Check

- Non-blocking, documented in Approach: `PurgeExpired` narrows from a global
  cross-user SQL sweep to a per-user WebDAV purge (a user's expired trash can
  only be purged once they make an authenticated request again, since
  deleting their file needs their own session). No API/JSON contract change;
  acceptable given Phase 1 is local/dev-only and production scale is 2 users.
- Non-blocking, documented in Approach: a trashed note's file is left at its
  existing WebDAV path (soft-delete flag lives only in the local index), so
  it stays visible to a direct Files-app/WebDAV browse of the user's own
  space until it is actually purged, even though it is correctly hidden from
  the Notes API during that window. Not covered by any stated requirement or
  acceptance criterion; flagged in case the Maintainer wants the trash to
  also be invisible outside the Notes API.
