---
type: planning
entity: todo
plan: "notes-as-files"
updated: "2026-12-21"
---

# Todo: notes-as-files

> Tracking [notes-as-files](plan.md)

## Active Phase: 1 - Store port (WebDAV-backed, multi-tenant)

### Phase Context

- **Scope**: [Phase 1](phases/phase-1.md)
- **Implementation**: Not authored yet
- **Latest Handover**: None
- **Relevant Docs**: `docs/SPEC.md` (§4.5 Module interface, §5.3 adoption/
  backfill, §8 H2 notes module, Annex A's WebDAV client pointer); reference
  implementation in `ocnotes-git/backend/internal/store/notes.go`,
  `internal/webdav/webdav.go`, `internal/webdavtest/` (already built,
  tested and merged there as `gnacho/ocnotes#76`, wrong repo for deployment)

### Pending

- [ ] Author and verify Phase 1's implementation plan against the current
      `internal/notes/`, `internal/photos/registry.go` and
      `internal/common/webdav/client.go` <!-- added: 2026-12-21 -->
- [ ] Extend `internal/common/webdav.Client` with `Mkcol`/`Delete`/`Move` +
      tests <!-- added: 2026-12-21 -->
- [ ] Build the notes session registry (clone of the relevant subset of
      `internal/photos/registry.go`) + tests <!-- added: 2026-12-21 -->
- [ ] New local-index migration (id + favorite, keyed by user+path)
      <!-- added: 2026-12-21 -->
- [ ] Rewrite `internal/notes/store` against WebDAV + the local index,
      covering notes, trash, settings, search <!-- added: 2026-12-21 -->
- [ ] Decide and implement attachments' WebDAV wiring (or record the
      grounded decision to keep them local) <!-- added: 2026-12-21 -->
- [ ] Port/rebuild an in-memory fake WebDAV+Graph test double
      <!-- added: 2026-12-21 -->
- [ ] Wire the registry into `module.go` <!-- added: 2026-12-21 -->
- [ ] Verify `go test ./...` personally (`-count=1`, no cache) and `gofmt -l`
      clean <!-- added: 2026-12-21 -->
- [ ] Open PR, merge to `main` (no production deploy in this phase)
      <!-- added: 2026-12-21 -->

### In Progress

(none yet)

### Completed

(none yet)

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
  trashed; `internal/common/webdav.Client` lacks `Mkcol`/`Delete`/`Move`;
  `internal/photos/registry.go` already implements the exact per-user
  WebDAV session pattern needed.
