---
phase: 01-build-baseline
plan: 02
subsystem: infra
tags: [go, gofmt, gitattributes, line-endings]

requires:
  - phase: 01-build-baseline
    provides: "Go 1.26 toolchain baseline (plan 01-01)"
provides:
  - ".gitattributes pins *.go to LF"
  - "gofmt column alignment applied to the four drifted Go files (static scan, whitespace only)"
affects: [01-03, 01-04]

actuals:
  tokens: 1200
  tasks: 2
  commits: 2
plan_head_before: ac935a711a1ecabf049a3e7f8be473393baf328b
plan_head_after: 183761c99b6c2e02b1c0e7fbc519cdfb12d86cd9

tech-stack:
  added: []
  patterns:
    - "Go sources are LF in the index and in every checkout (*.go text eol=lf)"

key-files:
  created:
    - .gitattributes
  modified:
    - internal/rbac/rbac.go
    - internal/config/config.go
    - internal/backend/agygateway.go
    - internal/disbox/client.go

key-decisions:
  - "The .gitattributes rule is scoped to *.go only: no text=auto and no rules for other file types"

requirements-completed: []

coverage:
  - id: D1
    description: ".gitattributes pins Go files to LF; git check-attr eol reports lf and every tracked Go file is i/lf with attr/text eol=lf"
    requirement: FND-05
    verification:
      - kind: other
        ref: "grep -c '^\\*\\.go text eol=lf' .gitattributes; git check-attr eol -- internal/rbac/rbac.go; git ls-files --eol -- '*.go'"
        status: pass
    human_judgment: false
  - id: D2
    description: "Drifted struct blocks in four Go files use gofmt column alignment and the change is whitespace only"
    requirement: FND-05
    verification:
      - kind: other
        ref: "per-block grep gates of Tasks 1 and 2; git diff -w --exit-code <merge-base> -- '*.go' exits 0"
        status: pass
    human_judgment: true
    rationale: "Alignment was applied by hand from the plan's computed spacing. Only a real gofmt run (container or the CI format job from plan 01-03) proves gofmt -l . is empty, and neither could run on the dev host"

duration: 2min
completed: 2026-12-05
status: complete
---

# Phase 1 Plan 02: gofmt sweep and LF line endings Summary

**`.gitattributes` pins `*.go` to LF and the Guard, Settings, CreateTask-result, HistoryItem and SearchResult struct blocks are gofmt-aligned by a whitespace-only sweep of four Go files.**

## Performance

- **Duration:** about 2 min
- **Started:** 2026-12-05T13:59:49Z
- **Completed:** 2026-12-05T14:01Z
- **Tasks:** 2
- **Files modified:** 5 (1 created, 4 modified)

## Accomplishments

- Task 1 (tracer): created `.gitattributes` with a comment line and `*.go text eol=lf`, refreshed this checkout's Go working copies so they are LF (zero Go files with a carriage return under `internal/` and `cmd/`), and aligned the `Guard` struct in `internal/rbac/rbac.go`.
- Task 2: aligned the AI and WhatsApp field blocks of `Settings` in `internal/config/config.go`, the `CreateTask` result struct in `internal/backend/agygateway.go`, and `HistoryItem` and `SearchResult` in `internal/disbox/client.go`. `QueueItem` was already aligned and was left alone.
- The sweep is whitespace only: `git diff -w --exit-code <merge-base> -- '*.go'` exits 0 and the net diff is 40 lines in, 40 lines out across the four files.

## Task Commits

Each task was committed atomically:

1. **Task 1: Pin Go files to LF and make the first file gofmt-clean** - `80742de` (style)
2. **Task 2: Make the remaining drifted files gofmt-clean** - `183761c` (style)

**Code commits (Delivery step 2 picks exactly these, oldest first):** `80742de`, `183761c`, `106fe6a`, `61c440d`

**Plan metadata:** the `docs(01-02)` commit that adds this SUMMARY and the planning state files.

## Files Created/Modified

- `.gitattributes` - `*.go text eol=lf`
- `internal/rbac/rbac.go` - `Guard` struct field alignment
- `internal/config/config.go` - `Settings` AI block (17-character name column) and WhatsApp block (23-character name column)
- `internal/backend/agygateway.go` - `CreateTask` result struct alignment
- `internal/disbox/client.go` - `HistoryItem` and `SearchResult` alignment

No Go file beyond the four planned ones was changed.

## What ran locally

Plain-shell gates, all passed on the dev host (Git Bash):

- `grep -c '^\*\.go text eol=lf' .gitattributes` prints 1; `grep -c 'text=auto' .gitattributes` prints 0.
- `git check-attr eol -- internal/rbac/rbac.go` prints `eol: lf`.
- No Go working copy under `internal/` or `cmd/` contains a carriage return; `git ls-files --eol -- '*.go'` shows `i/lf` and `attr/text eol=lf` on every line and no `i/crlf` entry.
- Per-block alignment gates: config AI block 9 (needs 9 or more), config WhatsApp block 8 (8), CreateTask result 5 (5), HistoryItem 9 (9), SearchResult 8 (8), Guard 3 (3); the `string // evolution | webhook` comment is kept (1).
- `git diff -w --exit-code "$(git merge-base main HEAD)" -- '*.go'` exits 0.
- `git diff --name-only` against the merge base lists exactly `internal/backend/agygateway.go`, `internal/config/config.go`, `internal/disbox/client.go` and `internal/rbac/rbac.go`.

## NOT run / pending

- **`gofmt -l .` was NOT run.** There is no Go toolchain and no Docker on the dev host. The alignment follows the plan's computed spacing from a static scan, so the whole-tree gofmt result is **pending the merge precondition in Delivery**. It must be observed empty on the PR head through route (a), a `golang:1.26-alpine3.24` container run, or route (b), a green "Go Format Check" job on a stacked draft PR once plan 01-03 Task 1 exists. The 01-02 PR does not merge before that observation.
- **FND-05 is not complete.** Its proof (`gofmt -l .` empty, CI format job) is pending, so `requirements-completed` is empty.

## Delivery status

Delivery is PENDING. No PR branch was created, nothing was pushed and no PR or draft PR was opened, per owner instruction. The orchestrator performs the Delivery steps later with the owner's approval: build the PR branch from `origin/main` (suggested `fix/gofmt-sweep`), cherry-pick `80742de` and `183761c` oldest first, copy 01-02-PLAN.md and 01-02-SUMMARY.md, run the four PR-branch gates, then push. The four PR-branch gates and the merge precondition have not been run.

## Decisions Made

None beyond the plan: the LF rule is scoped to `*.go` only.

## Deviations from Plan

1. **Router struct alignment (gofmt follow-up after main moved).** Later changes on `main` added fields to the `Router` struct in `internal/router/router.go`, leaving its second field block (`mu` through `disbox`) one column short of the `evolution` field. Commit `106fe6a` (`style(01-02): gofmt-align Router struct fields`) pads those six names to the block's column; `git diff -w` is empty. Like the rest of the sweep it was aligned by hand, so the `gofmt -l .` merge precondition still applies.

2. **Files from later `main` merges (gofmt run on CI).** A temporary CI job ran `gofmt -l .` with Go 1.26.11 on the PR head (`72a7589`) and listed seven files that arrived on `main` after the sweep was planned: `internal/channels/whatsapp/evolution.go`, `internal/evolution/types.go`, `internal/router/evolution_test.go`, `internal/sentinel/engine.go`, `internal/sentinel/state.go`, `internal/sentinel/types.go` and `internal/sentinel/watcher.go`. Commit `61c440d` (`style(01-02): gofmt-align fields and comments in Sentinel, evolution and WhatsApp code`) applies the exact `gofmt -d` output from that run: field, tag and comment alignment plus one missing blank line before `ObserveMessage`. `git diff -w --ignore-blank-lines` is empty. The `gofmt -l .` merge precondition is re-run on the new head.

## Issues Encountered

None.

## User Setup Required

None - no external service configuration required.

## Next Phase Readiness

Ready for 01-03 (CI format job) and 01-04 (container test command). Plan 01-03 must not open a PR until the 01-02 PR has merged, and the 01-02 PR must not merge until `gofmt -l .` is observed empty on its head.

## Self-Check: PASSED

- `.gitattributes` exists and carries `*.go text eol=lf`.
- Commits `80742de` and `183761c` exist on `docs/gsd-onboarding`; both subjects match `^[a-z]*\(01-02\):` and touch only this plan's five paths.
- The two commits carry no `Co-Authored-By` trailer.

---
*Phase: 01-build-baseline*
*Completed: 2026-12-05*
