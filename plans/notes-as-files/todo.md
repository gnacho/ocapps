---
type: planning
entity: todo
plan: "notes-as-files"
updated: "2026-12-21"
---

# Todo: notes-as-files

> Tracking [notes-as-files](plan.md)

## Active Phase: 2 - Migration + CT 4125 cutover

### Phase Context

- **Scope**: [Phase 2](phases/phase-2.md)
- **Implementation**: Not authored yet
- **Latest Handover**: None
- **Relevant Docs**: `internal/notes/store/notes.go`, `internal/notes/registry.go`,
  `internal/notes/webdavtest/fake.go` (Phase 1's own code, now the source of
  truth for how the migration tool must call the store); reference migration
  tool in `ocnotes-git/backend/internal/store/migrate_legacy.go` (single-user
  shape, to adapt for this phase's 2 real users)

### Pending

- [ ] Author and verify Phase 2's implementation plan against Phase 1's
      actual merged code and the live CT 4125 facts (binary path, data dir,
      `opencloud-apps.service` EnvironmentFile) <!-- added: 2026-12-21 -->
- [ ] Build the operator migration tool (per-user credential, dry-run +
      apply, idempotent re-run) <!-- added: 2026-12-21 -->
- [ ] Re-verify CT 4125's exact runtime paths live immediately before
      executing (do not trust the 2026-12-21 read) <!-- added: 2026-12-21 -->
- [ ] Backup `notes.db` + the current binary on CT 4125
      <!-- added: 2026-12-21 -->
- [ ] Deploy the Phase-1 binary, dry-run migration, review both real users'
      results <!-- added: 2026-12-21 -->
- [ ] Apply the real migration, confirm both users' notes as real WebDAV
      files <!-- added: 2026-12-21 -->
- [ ] E2E: curl API, web extension, Iotas smoke test, ocnotes-android
      round-trip <!-- added: 2026-12-21 -->
- [ ] Rollback drill (real binary+notes.db swap, not just documented)
      <!-- added: 2026-12-21 -->
- [ ] Apply the frozen notice to `ocnotes`'s README
      <!-- added: 2026-12-21 -->
- [ ] Close `gnacho/ocapps#145`; update/close `gnacho/ocnotes#75`
      <!-- added: 2026-12-21 -->

### In Progress

(none yet)

### Completed

- [x] Phase 1: store port, registry, local index, attachments, API/module
      wiring - committed `becdc39` on `feat/notes-webdav-store`, `go test
      ./... -count=1` exit 0 verified personally, `gofmt -l .` clean
      <!-- completed: 2026-12-21 -->

### Blocked

(none)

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
