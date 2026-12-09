# Contributing to Fathom

Thank you for helping build Fathom. Read `AGENTS.md`, `CODE_OF_CONDUCT.md`, and `docs/ARCHITECTURE.md` before opening a pull request.

## Prerequisites & Local Setup

- **Go 1.27** (matching `go.mod`)
- **GNU Make** & `bash`
- **PostgreSQL 17** (optional during Phase 0; required once Phase 1 persistence lands)

Verify your environment with:

```bash
make check
```

## Verification Gate

Every change must pass `make check` locally and in CI before merge:

1. `make fmt-check` — `gofmt -s` clean across `cmd/` and `internal/`
2. `make lint` — `go vet ./...`
3. `make test` — `go test -race -count=1 ./...`
4. `make build` — compiles `./cmd/fathom`
5. `make repo-check` — baseline files, workflows, CODEOWNERS, secret scan, dependency budget
6. `make product-check` — `PRODUCT-CHECKLIST.md` integrity and zero-CDN asset checks

## Branching, Commits & Merge Strategy

- **Development forge:** All active work happens on Forgejo (`github.com/crueber/fathom`).
- **Branching:** Cut one branch per phase or vertical slice from `main`. Merge `main` into feature branches when syncing; do not rebase shared branches.
- **Merge strategy:** **Merge commits** on `main` (single strategy, preserving vertical-slice history as the changelog). Do not use squash merges.
- **Commit style:** Write clear, imperative changelog-ready subjects in plain English (no `WIP`, `fixup`, `feat:`/`fix:` prefixes, or tool attribution).
- **Scope:** Keep diffs strictly focused on the task. Add a test that fails without your change. Update `docs/` and ADRs in the same change when architecture or contracts shift.

## Decisions & Plans

- Record architectural choices in `docs/DECISIONS/NNNN-title.md` before writing code that relies on them.
- Keep `PRODUCT-CHECKLIST.md` current whenever adding or modifying browser routes, forms, or static assets.
- Never introduce npm runtime packages, external CDNs, or dependencies with copyleft/unknown licenses without explicit owner sign-off.
