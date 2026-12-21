---
type: planning
entity: implementation-plan
plan: "notes-as-files"
phase: 2
status: draft
created: "2026-12-21"
updated: "2026-12-21"
---

# Implementation Plan: Phase 2 - Migration + CT 4125 cutover

> Implements [Phase 2](../phases/phase-2.md) of [notes-as-files](../plan.md)

## Approach

Three existing structures are reused as-is: the Phase-1 `internal/notes/store`
session machinery (`noteSession`/`ensureDir`/`notePath`/`indexForPath`, all
already per-user), the shared `GraphValidator`/registry pair every
authenticated Notes API request already goes through (`Validate` then
`registry.Touch`), and `ocapps`'s own config-driven mode-switch convention
(`internal/common/config`, `l.boolVar`/comma-list env vars like
`OCAPPS_PHOTOS_USERS`). The one concrete precedent for an operator one-off
migration inside this binary is `ocnotes-git`'s own Phase 2
(`OCNOTES_MIGRATE_AUTH`/`OCNOTES_MIGRATE_DRY_RUN`: an env var makes
`main.go` run the migration once and exit instead of starting the HTTP
server, no new flag parsing, no new `cmd/` binary). `cmd/ocapps` has no other
CLI/admin-mode precedent beyond the HTTP-triggered, always-on extensions
panel (`OCAPPS_ADMIN_TOKEN`), which is a different shape (a standing service,
not a one-off exit-after-run tool) and not a better fit here.

The port adapts that single-user precedent to `ocapps`'s multi-tenant
`notes` table (`user` column holding the real oc_id) three ways: (1) the
migration method takes an explicit `user` parameter and is scoped by it
(`WHERE user=?`), so it is driven per real user instead of a single global
credential; (2) the operator supplies one raw `Authorization` header value
**per real user** in a comma-separated `OCAPPS_NOTES_MIGRATE_AUTH`, the same
list shape `OCAPPS_PHOTOS_USERS` already uses for "one entry per real user";
(3) each entry is resolved to its owner's oc_id through the **same Graph
validation and registry `Touch`** every authenticated request already
performs, rather than requiring the operator to already know the internal
UUID.

New structures are limited to what the reused ones cannot provide: a
`MigrateLegacyNotes` method on the existing `Store` (ported from
`ocnotes-git/backend/internal/store/migrate_legacy.go`, scoped by `user` and
extended to carry the legacy row's `deleted_at` so trash state survives the
move, which `plan.md`'s own "zero data loss" wording requires), and a small
`notesModule.Migrate`/`notes.RunMigration` pair that resolves each supplied
credential and drives the store method once per real user - the only glue
`main.go`'s one-off invocation needs that the module does not already expose
through its `Module` interface.

Everything else (deploy, backup, dry-run review, the real cutover, E2E
validation with the 3 real clients, the rollback drill, the frozen-notice
follow-up) is an operator action against the live CT 4125, explicitly gated
by this phase's own Deliverables/Acceptance Criteria; it is planned as
concrete operational steps below, not left to "deployment detail" scope
trimming.

## Affected Modules

| Module | Change Type | Description |
|--------|-------------|-------------|
| `internal/notes/store` | modify | New `migrate_legacy.go`: `LegacyNotes(user)` / `MigrateLegacyNotes(ctx, user, dryRun)` migrating one real user's legacy SQLite `notes` rows into real WebDAV files + `notes_index` rows, preserving id/favorite/trash state; `+ tests`. |
| `internal/common/config` | modify | `NotesConfig` gains `MigrateAuth []string` / `MigrateDryRun bool` (`OCAPPS_NOTES_MIGRATE_AUTH`/`OCAPPS_NOTES_MIGRATE_DRY_RUN`), the operator's per-user migration input. |
| `internal/notes` | modify/create | New `migrate.go`: `notesModule.Migrate` + exported `RunMigration`, resolving each credential via the shared Graph validator before calling the Phase-1 registry's `Touch` and the store's new migration method; `module.go`'s `notesModule` gains `st`/`validator` fields set in `New` so `Migrate` can reach them. |
| `cmd/ocapps` | modify | `main.go`'s `run()` gains the `OCAPPS_NOTES_MIGRATE_AUTH` mode switch: when set, it runs `notes.RunMigration` once, logs a per-user/per-note summary and returns instead of wiring/starting the HTTP server. |
| `deploy/env.example` | modify | Document the two new operator-only variables under the existing `--- notes ---` section, with the same "one-off manual invocation, do not leave set in `/etc/ocapps/env`" caveat `OCAPPS_ADMIN_TOKEN`'s own entry already models for a sensitive operator variable. |
| CT 4125 (operational) | n/a | Backup, deploy, dry-run + real migration, E2E validation with the 3 real clients, rollback drill - no further repo file changes beyond the above. |
| `ocnotes` README (operational, other repo) | n/a | Apply the already-drafted frozen notice (`deploy/repo-notices/ocnotes.md`) once the migration is validated. |

## Required Context

| File | Why |
|------|-----|
| `plans/notes-as-files/plan.md` | Global scope, Requirements wording ("zero data loss" lists exactly title/content/category/favorite/id/trash-state, not attachments - see Reality Check), Scope-Bounding Assumptions (2 users, operator-run batch tool is the right shape at this scale). |
| `plans/notes-as-files/phases/phase-2.md` | Gated scope/excludes/prerequisites/deliverables/acceptance criteria for this phase; authoritative. |
| `plans/notes-as-files/implementation/phase-1-impl.md` and the merged code it describes | Phase 1's actual shipped shapes this phase builds on: `noteSession`, `notePath`/`noteTitleAndCategory`/`ensureDir`/`indexForPath`, the registry's `Touch`/`DavFor`/`PersonalSpace`, `SessionProvider`. |
| `internal/notes/store/notes.go` | Exact private helpers `MigrateLegacyNotes` reuses: `notePath`, `ensureDir`, `noteSession`, `href`. |
| `internal/notes/store/store.go` | `Store`/`SessionProvider` shape; confirms no interface change is needed. |
| `internal/notes/store/migrate.go` | Confirms the schema-migration runner already takes a verified `VACUUM INTO` backup (`notes.db.<ts>.bak`) the first time it applies a pending migration - this fires automatically the first time the Phase-1 binary starts on CT 4125 (migration `004_webdav_index.sql` is still pending there), satisfying part of this phase's "backup before the new binary ever touches the database" deliverable for free. |
| `internal/notes/store/migrations/001_initial.sql`, `002_multiuser.sql`, `003_notes_trash.sql`, `004_webdav_index.sql` | Exact legacy `notes` table columns (`id,title,content,category,favorite,modified,etag,user,deleted_at`) `LegacyNotes` selects, and the `notes_index` columns (`id,user,path,favorite,deleted_at`, `UNIQUE(user,path)`) `MigrateLegacyNotes` writes. |
| `internal/notes/store/store_test.go` | Existing test infra (`openTestStore`, `openStoreAt`, `openTestStoreWithFake`, `testProvider`, `authFor`, `noteFile`) `migrate_legacy_test.go` reuses as-is; confirms store-package tests never go through the real registry (`testProvider.DavFor` builds a session directly per owner), so `MigrateLegacyNotes` tests need no `Touch` call. |
| `internal/notes/registry.go` | `Touch(ctx, u *auth.User, cred auth.Credential)` / `DavFor` / `PersonalSpace` signatures `notesModule.Migrate` calls. |
| `internal/notes/module.go` | Current `notesModule` fields/`New` wiring to extend (`st`, `validator`) and the `Module` interface it must keep satisfying. |
| `internal/notes/module_test.go`, `registry_test.go` | Existing test conventions in package `notes` (fake validator pointed at an unreachable host, `webdavtest.New()`) confirm there is no ready-made Graph `/me` stub in this package - `Migrate`'s Graph-resolution path is exercised by the thin `cmd/ocapps` wiring, not unit-tested in isolation here (see Testing Plan). |
| `internal/common/config/config.go` | Existing `NotesConfig`/`Load()`/`l.boolVar`/`l.get` patterns to extend; `parsePhotosUsers`/`parseScanSpaces` as the precedent for a comma-separated "one entry per real user" env var and its per-module (non-fatal) error handling via `c.moduleErrs["notes"]`. |
| `internal/common/auth/middleware.go` | The exact two-branch Basic/Bearer `Authorization` header parse (`credentials(r)`) `notes.credentialFromAuthHeader` adapts from an `*http.Request` header to a raw string (same parse already duplicated once in `internal/photos/api/api.go` and once in `internal/notes/api/server.go`'s `shadowUser` per Phase 1 Step 7 - a third small duplication, not a new abstraction). |
| `internal/common/auth/validator.go` | `GraphValidator.Validate(ctx, Credential) (*User, bool)` - exactly what resolves a supplied credential to its real oc_id before the store is ever touched. |
| `cmd/ocapps/main.go` | Exact `run()`/`wire()` structure: no existing flag parsing or subcommand dispatch, confirming the env-var mode-switch (not a new CLI) is the only available low-footprint hook; `commonauth`/`notes` are already imported. |
| `docs/SPEC.md` §5.3, §9 | Confirms the migration-runner/backup pattern already in place and the systemd/`EnvironmentFile=/etc/ocapps/env` deployment shape this phase's operational steps execute against. |
| `deploy/README.md` (systemd install section, "Simple rollback"/"beyond the window" rollback sections) | The already-documented `opencloud-apps.service` stop/start and binary+`notes.db` swap-back procedure this phase's rollback drill (Step 11) executes, not reinvents. |
| `deploy/env.example` (notes and photos sections) | Existing comment style/placement for a new `OCAPPS_NOTES_*` variable and the precedent (`OCAPPS_PHOTOS_USERS`) for documenting a comma-separated per-user list. |
| `deploy/repo-notices/ocnotes.md` | The already-drafted notice Step 12 applies verbatim (replacing `vX.Y.Z`) to the `ocnotes` README. |
| `ocnotes-git/backend/internal/store/migrate_legacy.go`, `migrate_legacy_test.go` | Concrete single-user source to adapt: `LegacyNote`/`MigrationResult` shapes, `INSERT OR REPLACE ... (id, ...)` to preserve the legacy id safely-re-runnable, and the dry-run/apply/idempotent test shape. |
| `ocnotes-git/backend/internal/config/config.go`, its own `plans/notes-as-files/implementation/phase-2-impl.md` | The exact `OCNOTES_MIGRATE_AUTH`/`OCNOTES_MIGRATE_DRY_RUN` env-var mode-switch this phase adapts for more than one user. |
| Known live facts (already verified, 2026-12-21): CT 4125's `opencloud-apps.service` → `/usr/local/bin/ocapps`, `EnvironmentFile=/etc/ocapps/env`, `/var/lib/ocapps/notes/notes.db`, user/group `ocapps`; 7 notes, 2 real users (`42bcd935-a570-4dbf-a90c-c7fd26ec6bc2` with 5 notes, `9544a8dc-b70b-41a1-a8bc-676d972d898d` with 2 notes), 0 trashed; SSH `ssh -p 2222 -i ~/.ssh/id_ed25519 root@135.125.3.124` then `pct exec 4125 -- ...` | Grounds the operational steps' exact commands/expected counts. Phase 2's own Prerequisites require re-confirming this live immediately before executing, not trusting this stale read. |

## Implementation Steps

### Step 1: Per-user legacy migration method on the Phase-1 store

- **What**: Add `internal/notes/store/migrate_legacy.go`. `LegacyNote{ID int64; Title, Content, Category string; Favorite bool; DeletedAt int64}` and `func (s *Store) LegacyNotes(user string) ([]LegacyNote, error)` (`SELECT id, title, content, category, favorite, deleted_at FROM notes WHERE user=? ORDER BY id`, no `deleted_at=0` filter - a trashed legacy row must migrate too, see Why). `MigrationResult{ID int64; Title, Category, Path string; Bytes int; Favorite bool; DeletedAt int64; Applied bool}` and `func (s *Store) MigrateLegacyNotes(ctx context.Context, user string, dryRun bool) ([]MigrationResult, error)`: reads `LegacyNotes(user)`, resolves `ns, err := s.noteSession(ctx, user)` (same precondition every other per-request store method already has: the caller must have called `registry.Touch` for that user first), computes `rel := notePath(n.Category, n.Title, ns.suffix)` per note, and when `!dryRun` calls `s.ensureDir(ctx, ns, n.Category)`, `ns.dav.Put(ctx, ns.href(rel), "text/markdown", []byte(n.Content))` and `INSERT OR REPLACE INTO notes_index (id, user, path, favorite, deleted_at) VALUES (?,?,?,?,?)` with the note's own `n.ID` (never a fresh `indexForPath`-assigned one) and its original `deleted_at`.
- **Where**: `internal/notes/store/migrate_legacy.go`; tests in `internal/notes/store/migrate_legacy_test.go` using the existing `openTestStore`/`openStoreAt`/`openTestStoreWithFake` helpers from `store_test.go` plus a new `seedLegacyNote(t, s, user, title, content, category string, favorite bool, deletedAt int64) int64` helper mirroring `store_test.go`'s own fixture style.
- **Authorized By**: Phase 2 Includes - "An operator-run migration tool: for each real user with notes, given that user's credential ..., write each of their notes as a real file via the Phase-1 store/registry and record it in the local index, preserving the original `int64` id (`INSERT OR REPLACE`, safe to re-run)." `plan.md` Requirements - "The real production notes of the 2 real users are migrated with zero data loss (title, content, category, favorite, id, trash state all preserved) ..."
- **Why**: Reuses every existing per-note primitive (`noteSession`, `notePath`, `ensureDir`, `Put`) instead of a second WebDAV-writing path; the only new state is "read from the legacy table instead of the request body" and "preserve the original id/trash-flag instead of minting a fresh one", exactly `ocnotes-git`'s already-proven `MigrateLegacyNotes` shape, extended with `user`-scoping (this table is multi-tenant, `ocnotes-git`'s was not) and `deleted_at` (this plan's own "trash state... preserved" wording, which `ocnotes-git`'s single-tenant precedent never needed to carry since its production data had no trashed rows either, but this plan's wording is explicit where `ocnotes-git`'s was not).
- **Considerations**: Does not touch `s.db.Exec` on the legacy `notes` table at all (no `UPDATE`/`DELETE`) - Phase 2 Excludes "Dropping the old SQLite content/category/favorite columns outright in this phase" and the rollback drill (Step 11) requires the legacy rows to still be the pre-cutover source of truth if the binary is swapped back. Test coverage must include: dry-run writes nothing, apply preserves id/favorite/trash-state, idempotent re-run, and two distinct `user` values migrated separately stay isolated (the "per-user credential" part of the Deliverable, exercised at the store layer without needing a second real credential).

### Step 2: Operator-supplied per-user migration config

- **What**: In `internal/common/config/config.go`, add `MigrateAuth []string` and `MigrateDryRun bool` to `NotesConfig`. In `Load()`, add `MigrateAuth: parseMigrateAuth(l.get("OCAPPS_NOTES_MIGRATE_AUTH", "", ""))` to the existing `c.Notes = NotesConfig{...}` literal, and `if c.Notes.MigrateDryRun, err = l.boolVar("OCAPPS_NOTES_MIGRATE_DRY_RUN", false); err != nil { c.moduleErrs["notes"] = err }` right after it (first non-fatal error this module has ever needed, following the exact `news`/`photos`/`prm` per-module error pattern already in `Load()`). Add `parseMigrateAuth(raw string) []string`, splitting on `,`, trimming, dropping empty entries - the same shape `parseScanSpaces` already uses for a comma list, no malformed-entry validation at load time (the raw value is itself free-form `Authorization` header text, validated later against Graph, exactly like `OCAPPS_PHOTOS_TOKEN`'s shape is never format-validated at load time either).
- **Where**: `internal/common/config/config.go`; document both new variables under the existing `--- notes (OCAPPS_NOTES_*) ---` section of `deploy/env.example`, modeled on `OCAPPS_ADMIN_TOKEN`'s own "sensitive, operator-supplied, do not leave configured" phrasing and `OCAPPS_PHOTOS_USERS`'s "one entry per real user, comma separated" phrasing.
- **Authorized By**: Phase 2 Includes - "given that user's credential (supplied by the operator, same shape as `ocnotes-git`'s `OCNOTES_MIGRATE_AUTH`/`OCNOTES_MIGRATE_DRY_RUN`, adapted for more than one user)."
- **Why**: `internal/common/config` is this repo's only place runtime-operator values are read from (`plan.md`'s own constraint); a comma list keeps the "one value per real user" shape in a single variable instead of inventing an index-numbered variable family (`OCAPPS_NOTES_MIGRATE_AUTH_1`, `_2`, ...) that nothing else in this config file does.
- **Considerations**: `MigrateDryRun` defaults to `false` (apply), matching `ocnotes-git`'s own default; the operator must pass `OCAPPS_NOTES_MIGRATE_DRY_RUN=1` explicitly for the dry run, never the other way round, so a bare `OCAPPS_NOTES_MIGRATE_AUTH` left behind by mistake does not silently no-op.

### Step 3: Migration entrypoint on the notes module

- **What**: Add `internal/notes/migrate.go` (package `notes`): `MigrationSummary{UserID, Username string; Results []store.MigrationResult}`, an unexported `credentialFromAuthHeader(h string) (auth.Credential, bool)` (the same two-branch `Basic `/`Bearer ` parse `internal/common/auth/middleware.go`'s `credentials(r)` and `internal/notes/api/server.go`'s `shadowUser` already each have, adapted to take the raw header string directly instead of an `*http.Request`), `func (m *notesModule) Migrate(ctx context.Context, rawAuth []string, dryRun bool) ([]MigrationSummary, error)` (guards `m.enabled && m.st != nil && m.reg != nil && m.validator != nil`, then per `raw` entry: parses the credential, `m.validator.Validate(ctx, cred)`, `m.reg.Touch(ctx, u, cred)`, `m.st.MigrateLegacyNotes(ctx, u.ID, dryRun)`, appending one `MigrationSummary`), and exported `func RunMigration(ctx context.Context, cfg *config.Config, log *slog.Logger, validator *auth.GraphValidator) ([]MigrationSummary, error)` that calls `New(cfg, log, validator)`, type-asserts the returned `*notesModule`, defers `Close()` and calls `Migrate(ctx, cfg.Notes.MigrateAuth, cfg.Notes.MigrateDryRun)`. In `internal/notes/module.go`, add `st *store.Store` and `validator *auth.GraphValidator` fields to `notesModule` and set `m.st = st` / `m.validator = validator` in `New` (both values already computed there, just not retained today).
- **Where**: `internal/notes/migrate.go` (new), `internal/notes/module.go` (modify).
- **Authorized By**: Phase 2 Includes - "An operator-run migration tool: for each real user with notes, given that user's credential ..."; `plan.md` Guiding Decisions - "Auth stays per-request, no shared/global credential: every store operation receives the resolved WebDAV session of the authenticated user making the request ... the same credential the Notes API middleware already validated" (the migration tool must resolve and `Touch` exactly that way, not invent a second credential path).
- **Why**: `New` already builds the registry and the store together and wires both into `api.NewServer`; retaining two more references (`st`, `validator`) on the already-constructed module is the smallest way to let a migration entrypoint reach them, instead of a second constructor duplicating `New`'s wiring.
- **Considerations**: `Migrate` never bypasses Graph validation - a rejected credential is a hard error, not a skip, since the migration tool must never write to a `user` id it has not actually authenticated, same invariant the live API enforces on every request. No change to `commonmodule.Module`'s interface; `Migrate`/`RunMigration` are notes-package-only additions, not part of the `Module` contract.

### Step 4: Wire the migration mode switch into `main.go`

- **What**: In `cmd/ocapps/main.go`'s `run()`, right after `log := oclog.New(cfg.LogLevel); slog.SetDefault(log)`, add: `if len(cfg.Notes.MigrateAuth) > 0 { return runNotesMigration(cfg, log) }`. Add `func runNotesMigration(cfg *config.Config, log *slog.Logger) error`: builds `gv := commonauth.NewGraphValidator(cfg.OpenCloudURL, commonauth.MultiTenant(), log)` (the same construction `wire()` already does for the normal server path), calls `notes.RunMigration(context.Background(), cfg, log, gv)`, wraps any error, and otherwise logs one `slog.Info` line per `MigrationSummary` (user id, username, note count, dry-run flag) and one per `store.MigrationResult` (id, title, category, path, bytes, favorite, deleted_at, applied).
- **Where**: `cmd/ocapps/main.go` (no new file - `commonauth`/`notes` are already imported, consistent with `ocnotes-git`'s own choice to add the switch directly into its existing `main.go` rather than a new file or binary).
- **Authorized By**: Phase 2 Includes - "same shape as `ocnotes-git`'s `OCNOTES_MIGRATE_AUTH`/`OCNOTES_MIGRATE_DRY_RUN` ..."; Phase 1 Excludes carried forward - "Deploying anything to CT 4125" was Phase 1's exclusion, this phase's own Includes reaches it.
- **Why**: This is the one missing piece between "the module can migrate" (Step 3) and "an operator can actually trigger it on the real binary" - `main.go` is the only place the unified process decides what to run, and it already has no subcommand/flag-parsing to extend instead.
- **Considerations**: `wire()`/the other 3 modules (`news`/`photos`/`prm`) and the HTTP listener are never started in the migration branch - matching `ocnotes-git`'s own "run the migration once and exit instead of starting the HTTP server." The `OCAPPS_NOTES_MIGRATE_*` variables must never be present in the persisted `/etc/ocapps/env` the systemd unit's `EnvironmentFile=` reads on every normal start (Step 7/9's operational commands pass them only on the one manual invocation).

### Step 5: Reconfirm CT 4125 facts live and check for pre-cutover attachment files

- **What**: Over the known SSH/`pct exec 4125` access, reconfirm: the exact binary path, `EnvironmentFile`, `notes.db` path and `opencloud-apps` service/user, and the live note/user/trash counts (expected: 7 notes, 2 users - `42bcd935-...` with 5, `9544a8dc-...` with 2 - 0 trashed, but re-read rather than trust the 2026-12-21 snapshot). Additionally check whether the current (pre-Phase-1) `internal/notes/attachments` on-disk store holds any files for these 7 notes (`find` the module's attachments directory under the notes data dir for non-empty content) - see Reality Check: this phase's gated scope does not migrate attachment files, only note content/category/favorite/id/trash-state, so any existing attachment file would become unreachable after cutover and the Maintainer should know before proceeding.
- **Where**: Operational, CT 4125 (`ssh -p 2222 -i ~/.ssh/id_ed25519 root@135.125.3.124` then `pct exec 4125 -- ...`); no repo file changes.
- **Authorized By**: Phase 2 Prerequisites - "CT 4125's exact runtime paths ... reconfirmed live immediately before executing this phase ..."; Phase 2 Prerequisites - "A valid OpenCloud credential available for each of the 2 real users with notes ..." (obtained in this same step, from the operator, not generated by this plan).
- **Why**: The phase's own Prerequisites explicitly require re-verification rather than trusting a stale read; the attachments check is a pure fact-check this plan can perform without altering scope, surfacing a real gap for the Maintainer instead of silently deciding it either way.
- **Considerations**: If the attachments check finds real files, record that as a decision point for the Maintainer (follow-up issue vs. accept the loss) before Step 8's real apply - do not invent migration code for them in this phase (not in Phase 2 Includes, not in `plan.md`'s own "zero data loss" field list).

### Step 6: Backup `notes.db` and the pre-cutover binary on CT 4125

- **What**: With `opencloud-apps.service` still running the current (pre-Phase-1) binary, take an explicit `cp -a /var/lib/ocapps/notes/notes.db /var/lib/ocapps/notes/notes.db.pre-phase2.bak` (or the reconfirmed real path from Step 5) and `cp -a` the current `/usr/local/bin/ocapps` binary to a timestamped sibling, in addition to the automatic `VACUUM INTO` backup `store/migrate.go`'s own `backup()` will take the first time the new binary applies migration `004_webdav_index.sql` (Step 7).
- **Where**: Operational, CT 4125; no repo file changes.
- **Authorized By**: Phase 2 Deliverables - "Backup of `notes.db` and the pre-cutover binary on CT 4125."; Phase 2 Includes - "A backup of `notes.db` and the current `ocapps` binary on CT 4125 taken before the new binary ever touches the database, in addition to whatever automatic pre-migration backup the schema migration itself performs on open."
- **Why**: The automatic `VACUUM INTO` backup only fires once the new binary has already started (i.e., after the swap); an explicit pre-swap copy is the only backup that exists before the new binary is even present on disk, which the rollback drill (Step 11) needs as its restore point.
- **Considerations**: Verify the explicit copy with `sqlite3 ... 'PRAGMA quick_check;'`, the same verification `backup()` already performs on its own automatic copy.

### Step 7: Deploy the Phase-1 binary to CT 4125

- **What**: Stop `opencloud-apps.service`, replace `/usr/local/bin/ocapps` with the build of this branch (merged to `main` per Phase 2's own blocked-by dependency on Phase 1), and start the binary once by hand (service still not re-enabled) with no `OCAPPS_NOTES_MIGRATE_*` variables set, confirming `/healthz`/`/readyz` report the `notes` module `ok` and the automatic pre-migration backup (`notes.db.<ts>.bak`, Step 6's "in addition to" backup) appears in the data dir, then stop it again before Step 8.
- **Where**: Operational, CT 4125; no repo file changes.
- **Authorized By**: Phase 2 Deliverables - "Deployed Phase-1 binary on CT 4125."
- **Why**: Confirms the new binary boots and migrates its own schema cleanly against the real database before any `MIGRATE_AUTH` is ever set, isolating a schema-migration failure from a legacy-data-migration failure.
- **Considerations**: Do not re-enable/start the systemd unit yet - the remaining steps run the binary by hand with `OCAPPS_NOTES_MIGRATE_*` set, which must never be in `/etc/ocapps/env`.

### Step 8: Dry-run the migration for both real users and review

- **What**: Run the deployed binary once by hand with the operator-obtained credentials for both real users set as `OCAPPS_NOTES_MIGRATE_AUTH="<user1 Authorization header>,<user2 Authorization header>"` and `OCAPPS_NOTES_MIGRATE_DRY_RUN=1` (plus the normal `/etc/ocapps/env` contents via `env $(cat /etc/ocapps/env | xargs) OCAPPS_NOTES_MIGRATE_AUTH=... OCAPPS_NOTES_MIGRATE_DRY_RUN=1 /usr/local/bin/ocapps`), review the logged summary against the expected 5 notes for `42bcd935-...` and 2 for `9544a8dc-...` (reconfirmed in Step 5), confirm zero WebDAV writes (no new files in either user's space) and zero `notes_index` rows.
- **Where**: Operational, CT 4125; no repo file changes.
- **Authorized By**: Phase 2 Includes - "running the migration in dry-run first, reviewing its result for both real users, then applying it for real."; Phase 2 Acceptance Criteria - "Dry-run migration output reviewed for both real users before the real run; zero unexpected notes/counts."
- **Why**: Catches a credential/path/count mismatch before any real WebDAV write happens, exactly the safety the dry-run mode (Step 1/2) exists to provide.
- **Considerations**: A rejected credential (Step 3's hard error on `Validate` failure) stops the whole run with no partial writes for either user - re-obtain the credential from the operator rather than retrying blindly.

### Step 9: Apply the migration for real and verify

- **What**: Re-run the same invocation without `OCAPPS_NOTES_MIGRATE_DRY_RUN`, confirm the per-user/per-note summary now reports `applied=true`, then verify: `curl` the Notes API v1.4 `GET` for both users and diff the returned notes (title/content/category/favorite/id) against the pre-migration backup's data (Step 6's explicit copy, queried directly with `sqlite3`); `PROPFIND` (or a WebDAV client) against both users' personal spaces to confirm the `.md` files exist under their configured `notesPath`; spot-check `notes_index` holds the same ids the legacy `notes` table had for both users. Then start/enable `opencloud-apps.service` normally, without any `OCAPPS_NOTES_MIGRATE_*` variable set.
- **Where**: Operational, CT 4125; no repo file changes.
- **Authorized By**: Phase 2 Includes - "... then applying it for real."; Phase 2 Acceptance Criteria - "After the real migration: `GET` on the Notes API v1.4 for both users returns the same notes ... as before the migration ..."; "WebDAV PROPFIND against both users' personal spaces shows their notes as real `.md` files under the configured `notesPath`."
- **Why**: This is the actual cutover the whole phase exists to perform; verifying against the pre-migration backup (not against the now-migrated live database) is the only way to confirm zero data loss rather than merely "the tool ran without error."
- **Considerations**: If any check fails, do not proceed to Step 10 - run the rollback (Step 11) instead and re-diagnose before retrying, since `opencloud-apps.service` is about to start serving real clients against this state.

### Step 10: E2E validation with the 3 real clients

- **What**: With `opencloud-apps.service` serving the migrated data, validate end to end: a direct `curl` smoke test against the Notes API v1.4 (list/get/create/update/delete/restore), a manual check of the web extension (same backend, already same-origin per the existing deploy), a manual Iotas smoke test and a manual `ocnotes-android` round-trip (create/edit/delete a note from each client and confirm it round-trips through the others).
- **Where**: Operational, CT 4125 + the 3 real clients; no repo file changes.
- **Authorized By**: Phase 2 Includes/Deliverables - "E2E validation against the deployed CT 4125: curl against the Notes API v1.4, the web extension ..., a manual Iotas smoke test, and a manual ocnotes-android round-trip."; Phase 2 Acceptance Criteria - "Iotas, ocnotes-android and the web extension all read and write notes correctly against the migrated CT 4125 (manual confirmation)."
- **Why**: `plan.md`'s Testing Strategy is explicit that no automated test replaces this for Iotas/ocnotes-android, external consumers without a test harness against this backend.
- **Considerations**: Record the result as a session note (per Phase 2 Deliverables, "can be a session note, does not need to be a permanent repo artifact") - not a new repo file.

### Step 11: Rollback drill

- **What**: Stop `opencloud-apps.service`, restore the Step 6 pre-cutover `notes.db` backup and binary (the already-documented `deploy/README.md` swap-back procedure: binary + database file swap, no inverse migration), start the restored binary/service and confirm the Notes API v1.4 serves the pre-migration notes correctly for both users, then re-apply the Phase-1 binary + the already-migrated `notes.db` (not a second migration run) to return to the validated post-cutover state.
- **Where**: Operational, CT 4125; no repo file changes.
- **Authorized By**: Phase 2 Includes/Deliverables - "A verified rollback: an actual binary+`notes.db` swap back to the pre-migration state, confirmed by a real round-trip, not only documented as theoretically possible."; Phase 2 Acceptance Criteria - "Rollback drill: swapping back the pre-migration binary+`notes.db` serves the pre-migration notes correctly via the Notes API."
- **Why**: `plan.md`'s Definition of Done explicitly requires this executed, not merely documented; `deploy/README.md` already documents the mechanism this phase exercises rather than invents.
- **Considerations**: This drill's final state must be the validated post-migration one (re-apply the Phase-1 binary + the migrated `notes.db`), not left on the rolled-back pre-migration state, since Step 10's E2E validation already confirmed that state is the one to keep serving.

### Step 12: Close out: frozen notice and issues

- **What**: Prepend the already-drafted notice (`deploy/repo-notices/ocnotes.md`), with `vX.Y.Z` replaced by the published `ocapps` version, to the `ocnotes` repo's README (a different repo). Comment and close `gnacho/ocapps#145` linking the deployed commit/version; update and close `gnacho/ocnotes#75` once the notice is applied.
- **Where**: Operational/doc, `ocnotes` repo + both tracker issues; no `ocapps` repo file changes.
- **Authorized By**: Phase 2 Includes/Deliverables - "Applying the frozen notice ... to `ocnotes`'s README once the migration is validated."; Phase 2 Acceptance Criteria - "`gnacho/ocapps#145` closed with a comment linking the deployed commit/version." / "`gnacho/ocnotes#75` updated and closed once the frozen notice is applied."; `plan.md` Definition of Done - same two closures.
- **Why**: This is the explicit last gated deliverable of the whole `notes-as-files` plan, not an optional cleanup.
- **Considerations**: Only after Step 10/11 both succeed - the notice says the migration is "validated", which must be true before it is published.

## Testing Plan

**Primary Verify Command**: `go test ./... -count=1`

## Rollback Strategy

Reuses the already-documented procedure in `deploy/README.md` ("Simple rollback" / the window-dependent full rollback sections): stop `opencloud-apps.service`, restore the pre-cutover `notes.db` and binary from Step 6's explicit backup, start the restored service. This phase's own Step 11 is that exact procedure executed once as a drill (not merely documented), per Phase 2's own Deliverables/Acceptance Criteria.

## Reality Check

- **Resolved, verified live 2026-12-21** (Primary, before approving this plan): `find /var/lib/ocapps/notes/attachments -mindepth 1` on CT 4125 returns nothing - the directory is empty (`drwx------ 2 ocapps ocapps`, 2 entries = `.`/`..` only). Zero attachment files exist for either real user's notes today, so the data-loss risk this item originally flagged does not materialize in practice. Step 5's live re-check stays in the plan as a sanity re-confirmation (belt-and-braces immediately before the real apply), but this is no longer an open question blocking anything.
- Non-blocking, carried forward from the phase file itself (not a new finding): Phase 2's own Prerequisites already require CT 4125's exact runtime paths and both real users' credentials to be re-confirmed live immediately before execution rather than trusted from the 2026-12-21 snapshot repeated in this plan's Required Context; Step 5 is that re-confirmation.
