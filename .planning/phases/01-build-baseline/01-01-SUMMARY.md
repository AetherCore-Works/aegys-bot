---
phase: 01-build-baseline
plan: 01
subsystem: infra
tags: [go, go-1.26, github-actions, docker, alpine]

requires: []
provides:
  - "go.mod, CI and the Dockerfile builder all select Go 1.26"
  - "CI on actions/checkout@v7 and actions/setup-go@v7"
  - "Container runtime on alpine:3.24"
  - "CONTRIBUTING.md documents Go 1.26+ as the local toolchain requirement"
affects: [01-02, 01-03, 01-04, phase-03-linters]

actuals:
  tokens: 150
  tasks: 2
  commits: 2
plan_head_before: 2152927112553835fd9d03cc8152319db83056c5
plan_head_after: 3bea8998798a16c17ae9d78af5e2835632812128

tech-stack:
  added: []
  patterns:
    - "go.mod, CI go-version and Dockerfile builder image must always agree on the Go minor version"

key-files:
  created: []
  modified:
    - go.mod
    - .github/workflows/ci.yml
    - Dockerfile
    - CONTRIBUTING.md

key-decisions:
  - "CI uses the floating go-version \"1.26\" selector (not go-version-file) so every run gets the newest 1.26.x patch"
  - "go.mod gets no toolchain line"
  - "Alpine stays the runtime base (not distroless) because the compose healthcheck uses busybox wget"

requirements-completed: [FND-01]

coverage:
  - id: D1
    description: "go.mod, CI setup-go and the Docker builder stage all select Go 1.26"
    requirement: FND-01
    verification:
      - kind: other
        ref: "grep gates in Task 1 acceptance criteria (go.mod, ci.yml, Dockerfile)"
        status: pass
    human_judgment: true
    rationale: "Static greps prove the three choice points agree; only a CI run and a docker build prove the toolchain actually builds, and neither can run on the dev host"
  - id: D2
    description: "CI actions on v7, runtime image alpine:3.24, CONTRIBUTING.md says Go 1.26+"
    requirement: FND-01
    verification:
      - kind: other
        ref: "grep gates in Task 2 acceptance criteria"
        status: pass
    human_judgment: true
    rationale: "Pipeline green on Go 1.26 and the image build are observed only in CI and on a Docker host (human-check)"
  - id: D3
    description: "Go 1.26 behavior-change audit recorded"
    verification:
      - kind: other
        ref: "three audit greps, output below"
        status: pass
    human_judgment: false

duration: 5min
completed: 2026-12-05
status: complete
---

# Phase 1 Plan 01: Go 1.26 toolchain and Alpine 3.24 Summary

**go.mod, CI (setup-go and checkout v7, `go-version: "1.26"`) and the Docker builder (`golang:1.26-alpine3.24`) now agree on Go 1.26, the runtime image is `alpine:3.24`, and CONTRIBUTING.md requires Go 1.26+.**

## Performance

- **Duration:** about 5 min
- **Completed:** 2026-12-05T13:58Z
- **Tasks:** 2
- **Files modified:** 4

## Accomplishments

- Task 1 (tracer): the three places that choose the Go toolchain (go.mod directive `go 1.26.0`, CI `go-version: "1.26"`, Dockerfile builder `golang:1.26-alpine3.24`) were changed together. No `toolchain` line was added, `go.sum` and the `coder/websocket v1.8.13` requirement are untouched.
- Task 2: both `actions/checkout` references moved to `@v7`, `actions/setup-go` to `@v7`, the runtime stage to `alpine:3.24`, and CONTRIBUTING.md now reads `Requirements: **Go 1.26+**.` The gitleaks version (8.24.2), the `permissions: contents: read` block, triggers, step names and build flags are unchanged.
- The Go 1.26 behavior-change audit was run and is recorded below. No Go source change was needed.

## Task Commits

1. **Task 1: Select Go 1.26 at every toolchain choice point** - `6609af2` (build)
2. **Task 2: Current official actions, supported Alpine runtime, documented requirement, audit** - `3bea899` (build)

**Code commits (Delivery step 2 picks exactly these, oldest first):** `6609af2`, `3bea899`

**Plan metadata:** the `docs(01-01)` commit that adds this SUMMARY and the planning state files.

## Files Created/Modified

- `go.mod` - `go 1.26.0`
- `.github/workflows/ci.yml` - `go-version: "1.26"`, `actions/checkout@v7` (both jobs), `actions/setup-go@v7`
- `Dockerfile` - builder `golang:1.26-alpine3.24`, runtime `alpine:3.24`
- `CONTRIBUTING.md` - `Go 1.26+` requirement

## Breaking change

Minimum Go toolchain for building from source moves from 1.24 to 1.26. Container base images move to `golang:1.26-alpine3.24` (builder) and `alpine:3.24` (runtime). Runtime behavior, environment variables and defaults are unchanged.

## Go 1.26 behavior-change audit

Run on the working tree after both tasks (Git Bash on the dev host):

```
$ grep -rnE 'HandleFunc\("[A-Z]+ [^" ]*/"' --include='*.go' internal cmd | wc -l
0
$ grep -rnE 'StatusMovedPermanently|StatusTemporaryRedirect|StatusPermanentRedirect' --include='*.go' internal cmd | wc -l
0
$ grep -rln 'url\.Parse(' --include='*.go' internal cmd
internal/utcp/executor.go
```

Findings:

- **ServeMux redirects (301 to 307):** all six registered patterns in `internal/server/server.go` are exact method plus path patterns with no trailing slash (`GET /healthz`, `POST /api/v1/notify`, `POST /webhooks/whatsapp`, `POST /webhooks/telegram`, `POST /webhooks/github`, `POST /api/v1/dev/simulate`), so the redirect change cannot trigger. No test asserts a redirect status.
- **Stricter `net/url.Parse`:** the only call is `internal/utcp/executor.go:40`, which parses UTCP manual base URLs. The stricter host parsing in Go 1.26 can only reject malformed configs.
- **Go 1.25 vet analyzers:** the one `fmt.Sprintf("%s:%d", ...)` host:port in `cmd/aegys/main.go:139` feeds `http.Server.Addr`, not `net.Dial`, so the `hostport` analyzer does not apply. There are no `sync.WaitGroup` uses in `internal` or `cmd`, so the `waitgroup` analyzer does not apply.
- No code change was made as a result of the audit.

## What ran locally and what is pending

Ran locally (plain-shell gates, all passed): every grep acceptance criterion of Task 1 and Task 2, including `grep -c toolchain go.mod` = 0, no `1.24` or `alpine:3.21` string left in the four files, gitleaks version unchanged, `go.sum` unchanged against the branch base, and `git diff --stat` against the merge base listing exactly the four planned files.

NOT run (no Go toolchain and no Docker on the dev host), pending human-check:

- CI on the PR: "Go Vet & Race Tests" (go mod verify, go vet, go test -race -cover, CGO-free build) and "Secret & PII Guard (Gitleaks CLI)" green, with the "Set up Go" log showing go1.26.x.
- `docker build -t aegys-bot:go126 .` on a Docker host exits 0.

If CI reports a vet or test failure caused by the bump, Task 2 step 5 applies (minimal `fix(01-01): ...` commit on WORK, recorded here, cherry-picked onto the PR branch).

## Delivery status

Delivery is PENDING. No PR branch was created, nothing was pushed and no PR was opened, per owner instruction. The orchestrator performs the Delivery steps later with the owner's approval: build the PR branch from `origin/main` (suggested `fix/go-1.26-toolchain`), cherry-pick `6609af2` and `3bea899`, copy 01-01-PLAN.md and 01-01-SUMMARY.md, run the four PR-branch gates, then push. The four PR-branch gates have not been run.

## Decisions Made

None beyond the plan: floating `1.26` selector in CI, no `toolchain` line, Alpine kept as runtime base.

## Deviations from Plan

None - plan executed exactly as written.

## Issues Encountered

None.

## User Setup Required

None - no external service configuration required.

## Next Phase Readiness

Ready for 01-02. Phase 3 tooling (golangci-lint, gosec) can rely on the Go 1.26 baseline once this PR merges and CI is observed green.

## Self-Check: PASSED

- go.mod, .github/workflows/ci.yml, Dockerfile, CONTRIBUTING.md exist and carry the planned values.
- Commits `6609af2` and `3bea899` exist on `docs/gsd-onboarding`; both subjects match `^[a-z]*(01-01):` and touch only this plan's four paths.
- `go.sum` unchanged.

---
*Phase: 01-build-baseline*
*Completed: 2026-12-05*
