---
type: planning
entity: todo
plan: "notes-as-files"
updated: "2026-12-21"
---

# Todo: notes-as-files

> Tracking [notes-as-files](plan.md)

## Status: DONE (both phases shipped, CT 4125 in production on v0.1.29)

### Phase Context

- **Scope**: [Phase 2](phases/phase-2.md)
- **Implementation**: [phase-2-impl.md](implementation/phase-2-impl.md)
- **Latest Handover**: Phase 2 closed out, 2026-12-21.
- **Relevant Docs**: `internal/notes/store/notes.go`, `internal/notes/registry.go`,
  `internal/notes/webdavtest/fake.go`, `internal/common/webdav/client.go`.

### Pending

(none - both phases complete)

### In Progress

(none)

### Completed

- [x] Phase 1: store port, registry, local index, attachments, API/module
      wiring - committed `becdc39` on `feat/notes-webdav-store`, `go test
      ./... -count=1` exit 0 verified personally, `gofmt -l .` clean.
      Merged `main`@`83f6409` (PR #146). <!-- completed: 2026-12-21 -->
- [x] Author and verify Phase 2's implementation plan against Phase 1's
      actual merged code and the live CT 4125 facts <!-- completed: 2026-12-21 -->
- [x] Operator migration tool (per-user credential, dry-run + apply,
      idempotent re-run) - commit `cc28544` on `feat/notes-webdav-migration`
      <!-- completed: 2026-12-21 -->
- [x] CT 4125 runtime paths reconfirmed live (binary, `/var/lib/ocapps/notes`,
      `opencloud-apps.service` EnvironmentFile, real listen port 8077)
      <!-- completed: 2026-12-21 -->
- [x] Backup `notes.db` + binary on CT 4125 before touching anything
      (`notes.db.pre-phase2.bak`, `ocapps.pre-phase2-20261221T141823`)
      <!-- completed: 2026-12-21 -->
- [x] Deploy the Phase-2 binary, dry-run migration (5 uitest + 2 nacho notes
      logged, `applied:false`, 0 rows in `notes_index`), review both real
      users' results <!-- completed: 2026-12-21 -->
- [x] Apply the real migration: 7/7 notes migrated (`applied:true`),
      `notes_index` 7 rows, 0 orphans verified by JOIN against the legacy
      `notes` table, `favorite` preserved <!-- completed: 2026-12-21 -->
- [x] **Production incident found and fixed during E2E validation**:
      `GET /notes` hung and 500'd for any user with a note inside a category
      folder. Root cause confirmed with a SIGQUIT goroutine dump off a
      throwaway instance pointed at the real backend (not a hypothesis):
      `webdav.Client.Propfind`'s self-entry exclusion compared the request
      href against the server's response hrefs without normalizing the
      trailing slash a collection's own entry always carries, so it slipped
      through as a "child" and `store.collectNoteFiles` recursed into the
      same folder forever, one real PROPFIND round trip per iteration.
      Two-layer fix + regression tests + fixed the shared test double
      (`webdavtest/fake.go`, which neither reproduced the server's
      self-entry nor its trailing slash, hence no existing test caught it)
      - commit `e27d90b` on `feat/notes-webdav-migration`.
      <!-- completed: 2026-12-21 -->
- [x] E2E: curl API v1.4 for both real users (list/CREATE/UPDATE/DELETE,
      favorite, category, OCS capabilities, `X-Notes-API-Versions` header),
      0 orphan WebDAV folders after DELETE <!-- completed: 2026-12-21 -->
- [x] Rollback drill: real binary+`notes.db` swap back to the pre-migration
      state, confirmed serving the 5 legacy `uitest` notes via the Notes
      API; then swapped forward again to the fixed/migrated state, confirmed
      again <!-- completed: 2026-12-21 -->
- [x] PR #147 merged (squash) into `main` as `b67b967`; tagged and released
      `v0.1.29`; CT 4125 redeployed on the official tagged binary (commit
      `b67b96729194`), replacing the ad-hoc "dev" build used for the fix
      validation <!-- completed: 2026-12-21 -->
- [x] Apply the frozen notice to `ocnotes`'s README - PR `gnacho/ocnotes#77`
      (merged, squash) <!-- completed: 2026-12-21 -->
- [x] Close `gnacho/ocapps#145` (comment with deployed commit/version);
      `gnacho/ocnotes#75` closed automatically by PR #77
      <!-- completed: 2026-12-21 -->

### Blocked

(none)

### Deferred (not blocking, normal follow-up)

- Manual round-trip with Iotas, ocnotes-android and the web extension
  against the migrated CT 4125: the curl-based API v1.4 validation is
  complete and thorough, but opening the actual client apps needs the user.
  Noted on `gnacho/ocapps#145`'s closing comment.
- Dropping the old SQLite content/category/favorite columns outright: out of
  scope for this phase by design (Phase 2's Excludes), revisit once the
  migration has run in production for a reasonable period.

## Changelog

### 2026-12-21

- Plan created after discovering `gnacho/ocnotes#75`'s Phase 1/2 work
  targets a frozen, undeployed backend; the real deployed module is
  `ocapps`'s `internal/notes/`. Tracking issue: `gnacho/ocapps#145`.
- Live production facts gathered before writing the plan: CT 4125 runs
  `opencloud-apps.service` → `/usr/local/bin/ocapps`; `notes.db` at
  `/var/lib/ocapps/notes/notes.db` has 7 notes, 2 distinct real users, 0
  trashed; `internal/common/webdav.Client` lacked `Mkcol`/`Delete`/`Move`;
  `internal/photos/registry.go` already implements the exact per-user
  WebDAV session pattern needed.
- Phase 1 implementation plan authored (delegate), reviewed, approved (2
  non-blocking Reality Check items accepted as-is).
- Phase 1 executed via `execute-work-package` (implementer: BLUEPRINT →
  APPROVE-WP1 → EXECUTE), verified personally, committed `becdc39`.
- Phase 2 executed (migration tool, live cutover on CT 4125, production
  incident found and fixed live, rollback drill, frozen notice, issues
  closed). `v0.1.29` released and deployed. Plan DONE.
