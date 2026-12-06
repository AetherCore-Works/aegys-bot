---
phase: 01-build-baseline
plan: 04
subsystem: infra
tags: [docker, compose, go-test, race-detector, contributing]

requires:
  - phase: 01-build-baseline
    provides: "Go 1.26 toolchain baseline (plan 01-01)"
provides:
  - "compose.test.yaml: service test on golang:1.26 running go test -race -cover ./..."
  - "CONTRIBUTING.md section documenting the one container command, the go vet and go build overrides, cache reuse and cleanup"
affects: [01-03]

actuals:
  tokens: 1100
  tasks: 2
  commits: 2
plan_head_before: 54676a1b74dc7b3fc25889eecc981c22198c3b7b
plan_head_after: 1dcdcd25184f860ab73e1858527faf936ebe2d29

tech-stack:
  added: []
  patterns:
    - "Test runner as a Compose service with relative paths and named cache volumes, so one command works from every shell"

key-files:
  created:
    - compose.test.yaml
  modified:
    - CONTRIBUTING.md

key-decisions:
  - "Image golang:1.26 (Debian) rather than the Alpine variant: the race detector needs cgo and a C toolchain, so CI parity is kept instead of dropping -race locally"
  - "Test-only CGO exception, owner-approved 2026-12-05: CGO_ENABLED=1 in compose.test.yaml exists only for the race detector; the release binary stays CGO_ENABLED=0 (Dockerfile and the CI build step)"
  - "Separate Compose project name aegys-bot-test; no env_file, ports, privileged or Docker socket in the service"

requirements-completed: []

coverage:
  - id: D1
    description: "compose.test.yaml defines service test on golang:1.26 with the CI test command, named caches and no env_file, ports, privileged or docker.sock"
    requirement: FND-02
    verification:
      - kind: other
        ref: "Task 1 grep gates (image, command, 5 volume/environment entries, name, working_dir, forbidden keys 0, no tabs)"
        status: pass
    human_judgment: true
    rationale: "No YAML parser and no Docker on the dev host. File validity and the actual run are proven only by docker compose config -q and docker compose run --rm test (pending merge precondition)"
  - id: D2
    description: "CONTRIBUTING.md documents the single command, go vet and go build overrides, cache volumes, down -v cleanup, test-only CGO and the PR checklist container path"
    requirement: FND-02
    verification:
      - kind: other
        ref: "Task 1 and Task 2 grep gates; grep -c gofmt CONTRIBUTING.md prints 0"
        status: pass
    human_judgment: false
  - id: D3
    description: "The container command runs the suite and passes with the race detector on the PR head"
    requirement: FND-02
    verification:
      - kind: other
        ref: "docker compose -f compose.test.yaml config -q; docker compose -f compose.test.yaml run --rm test"
        status: pending
    human_judgment: true
    rationale: "Docker is not available on the dev host; the run is the Delivery merge precondition"

duration: 3min
completed: 2026-12-05
status: complete
---

# Phase 1 Plan 04: Container test runner Summary

**`compose.test.yaml` runs `go test -race -cover ./...` in the official `golang:1.26` image with named module and build caches, and CONTRIBUTING.md documents the single command plus `go vet` and `go build` overrides.**

## Performance

- **Duration:** about 3 min
- **Completed:** 2026-12-05T14:03Z
- **Tasks:** 2
- **Files modified:** 2 (1 created, 1 modified)

## Accomplishments

- Task 1 (tracer): created `compose.test.yaml` (project `aegys-bot-test`, service `test`, image `golang:1.26`, `working_dir: /src`, bind mount `.:/src`, named volumes `go-mod-cache` and `go-build-cache`, environment `CGO_ENABLED=1` and `GOFLAGS=-buildvcs=false`, command `go test -race -cover ./...`). Added the "Running the tests without a local Go install" section to CONTRIBUTING.md with the one command.
- Task 2: documented the `go vet ./...` and `go build ./...` overrides, cache reuse, `docker compose -f compose.test.yaml down -v` cleanup, and that `CGO_ENABLED=1` is test-only while the release binary stays `CGO_ENABLED=0`. Pull Request Workflow item 3 now names the container path. No formatting tool is documented here (plan 01-03 owns that).

## Task Commits

1. **Task 1: compose.test.yaml and the documented one command** - `4c81369` (build)
2. **Task 2: go vet and go build overrides, PR checklist** - `1dcdcd2` (build)

**Code commits (Delivery step 2 picks exactly these, oldest first):** `4c81369`, `1dcdcd2`

**Plan metadata:** the `docs(01-04)` commit that adds this SUMMARY and the planning state files.

## Files Created/Modified

- `compose.test.yaml` - test runner service
- `CONTRIBUTING.md` - new level-3 section under Development Setup; Pull Request Workflow item 3 reworded

## What ran locally

Plain-shell gates on the dev host (Git Bash), all passed:

- `grep -cE 'image: golang:1\.26([[:space:]]|$)' compose.test.yaml` prints 1; the command gate prints 1; the volume and environment gate prints 5; tab count 0; `name: aegys-bot-test` 1; `working_dir: /src` 1; forbidden keys (`env_file|privileged|docker\.sock|ports:`) 0.
- CONTRIBUTING.md: section heading 1, one-command line 1, `run --rm test go vet ./...` 1, `run --rm test go build ./...` 1, `go-build-cache` 1, `down -v` 1, `with the container commands above` 1, `CGO_ENABLED=0` 1, `gofmt` 0.
- Verified the CGO_ENABLED=0 claim against the repo: `Dockerfile` line 8 and `.github/workflows/ci.yml` line 28 both build with `CGO_ENABLED=0`.
- The two code commits touch only `compose.test.yaml` and `CONTRIBUTING.md` and carry no `Co-Authored-By` trailer.

## NOT run / pending

- **The runner was NOT executed.** There is no Docker or Go on the dev host. `docker compose -f compose.test.yaml config -q` and `docker compose -f compose.test.yaml run --rm test` have not run, the YAML was not parsed by any tool, and the existence of the `golang:1.26` tag for linux/amd64 and linux/arm64 is unconfirmed.
- **Merge precondition (blocking, pending):** Task 2 human-check steps 1 and 2 must be observed on the PR's current head through route (a), a Docker host, or route (b), a GitHub-hosted runner job, before the 01-04 PR merges. Evidence (head SHA, output tail or run URL) goes in a PR comment.
- **End-of-phase checks, pending:** step 3 (PowerShell run on Windows), step 4 (second run reuses caches), step 5 (`go vet ./...` override), step 6 (`go build ./...` override, no VCS or dubious-ownership error).
- **FND-02 is not complete.** Its proof (the container command running the suite) is pending, so `requirements-completed` is empty and REQUIREMENTS.md is not ticked.

## Delivery status

Delivery is PENDING. No PR branch was created, nothing was pushed and no PR, draft PR or temporary CI job was opened, per owner instruction. The orchestrator performs Delivery later with the owner's approval: build the PR branch from `origin/main` (suggested `feat/container-test-runner`) after the 01-01 PR merged, cherry-pick `4c81369` and `1dcdcd2` oldest first, copy 01-04-PLAN.md and 01-04-SUMMARY.md, run the four PR-branch gates, then push. The PR body must state the owner-approved test-only CGO exception. The four PR-branch gates and the merge precondition have not been run.

## Decisions Made

- Image `golang:1.26` (Debian) so the race detector works and the run matches CI's `go test -race -cover ./...`.
- Test-only CGO exception (owner-approved 2026-12-05): `CGO_ENABLED=1` in `compose.test.yaml` is only for the race detector; the release build stays `CGO_ENABLED=0`.

## Deviations from Plan

None - plan executed exactly as written. Process note: the Task 2 commit was first created with a `docs(01-04)` subject and amended before any push to `build(01-04)`, so that `docs(01-04)` stays reserved for planning-file commits as the plan requires.

## Issues Encountered

None.

## User Setup Required

None - no external service configuration required. Running the command requires Docker with Compose v2.

## Next Phase Readiness

Plan 01-03 can document the gofmt override of this runner (`docker compose -f compose.test.yaml run --rm test gofmt -l .`). The 01-04 PR must not merge until FND-02 is observed working on its head.

## Self-Check: PASSED

- `compose.test.yaml` and the CONTRIBUTING.md section exist.
- Commits `4c81369` and `1dcdcd2` exist on `docs/gsd-onboarding`; both subjects match `^[a-z]*\(01-04\):` and touch only this plan's two paths.

---
*Phase: 01-build-baseline*
*Completed: 2026-12-05*
