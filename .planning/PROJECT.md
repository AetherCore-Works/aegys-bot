# Aegys Bot

## What This Is

Aegys is an open-source personal operations and AI assistant written in pure Go. It puts Discord, Telegram and WhatsApp behind one hybrid router: deterministic Fast-Path commands run without an LLM, and free text, `/ask` and custom commands go to a pluggable AI backend (agy-gateway, Ollama, OpenAI-compatible, or mock). The owner runs it as admin, and a small set of trusted people use it as allowed users. It is deployed with Docker, including on a Raspberry Pi.

## Core Value

An allowed (non-admin) user can never reach admin power: not through commands, not through the AI agent, not through outbox files, tools, forged webhooks, or the HTTP API.

## Requirements

### Validated

<!-- Inferred from the existing codebase (see .planning/codebase/). -->

- ✓ Multi-channel adapters: Discord Gateway v10 with slash commands, Telegram polling/webhook with inline keyboards, WhatsApp via Evolution API v2 or a generic webhook provider — existing
- ✓ Two-tier RBAC (admin / user / denied) with platform-scoped IDs and `DM_ONLY` — existing
- ✓ Hybrid router: Fast-Path commands (`/ping`, `/status`, `/tasks`, `/run`, `/toggle`, `/newtask`, `/tasklog`, `/wol`, `/outbox`, `/cockpit`, `/feedback`, `/evolution`, `/gh`, `/fila`, `/historico`, `/dl`, `/buscar`, `/utcp`, `/casa`) and AI-Path for free text, `/ask` and JSON custom commands — existing
- ✓ Pluggable AI backends via `AIBackend`, with optional extensions (Ops, TaskManager, Evolution, Outbox, Cockpit) implemented by agy-gateway — existing
- ✓ Human-in-the-loop confirmation cards for `/wol` (requester-bound, 5-minute expiry) — existing
- ✓ Persistent per-chat sessions in an atomic JSON store (`0600`) — existing
- ✓ Generic UTCP runtime with 2-stage progressive tool discovery, admin-only, with manuals for Disbox, GitHub, Plane and Home Assistant — existing
- ✓ Home Assistant `/casa` with a hybrid fast/AI intent parser and entity alias catalog — existing
- ✓ GitHub DevHub webhook handler and `/gh` summaries — existing
- ✓ HTTP API: `/healthz`, bearer-authenticated `/api/v1/notify`, inbound webhooks, `/api/v1/dev/simulate` — existing
- ✓ Zero-token `--dev-cli` sandbox and locked-down `compose.sandbox.yaml` — existing
- ✓ CI: `go mod verify`, `go vet`, `go test -race -cover`, CGO-free build, gitleaks — existing

### Active

**Security hardening (threat model + CONCERNS.md):**
- [ ] R1 — The user's RBAC role travels with every AI request. The agy-gateway backend sends `permission_mode: readonly` for non-admins, so allowed users never get the admin agent mode.
- [ ] R2 — Outbox attachments from AI replies go only to admins. For non-admins they are dropped silently.
- [ ] H4 — A channel in webhook mode refuses to start (or rejects every request) when its webhook secret is empty.
- [ ] H7 — `/api/v1/dev/simulate` requires the API bearer secret and is refused when `AI_BACKEND` is not `mock`.
- [ ] H1 — Production compose binds the published port to loopback by default.
- [ ] H2/H3 — `/api/v1/notify` enforces a recipient allowlist, and `outbox_files` delivery is restricted.
- [ ] S2 — Production compose adds `cap_drop: [ALL]` and `no-new-privileges`.
- [ ] AI output can't trigger mass mentions (`@everyone`/`@here`, Discord `allowed_mentions`) or unsafe markdown injection.
- [ ] The UTCP loop no longer writes intermediate tool prompts into the persisted conversation, and outbox files are not lost on the UTCP path.
- [ ] Raw backend errors are not echoed to end users.
- [ ] RBAC on the AI path, webhook auth, simulator/notify auth and mention escaping are covered by tests.

**Maintainability:**
- [ ] `router.go` is split into per-domain handler files with RBAC checks that are easy to audit.
- [ ] README documents every command and every new security env var.
- [ ] Code hygiene: gofmt-clean with a format/lint check in CI, session store save under the lock with a unique temp file, and longer confirmation IDs.

### Out of Scope

- Changes inside agy-gateway itself — separate repo. Aegys only sends the role and `permission_mode`; the gateway enforces it.
- New features and integrations — this milestone is hardening and cleanup only.
- Group-chat support (R3 shared sessions) — `DM_ONLY=true` stays the supported mode. Revisit when groups are wanted.
- HITL confirmation for UTCP write calls — admin-only path, deferred to a later milestone.
- Replacing the hand-rolled Discord/Telegram clients — works today, high churn for low gain.

## Context

- Brownfield Go 1.24 codebase, about 8.2k lines, one external dependency (`coder/websocket`). Codebase map is in `.planning/codebase/` (stamped at `23c7e4b`).
- The threat model by Fernando Johansen (against `92e7ef1`) is the main input for the security work. It is kept outside the repo, in `pasta_do_Jon/`, and is not committed. `.planning/codebase/CONCERNS.md` re-checks each item against current code.
- Since that review, UTCP, Home Assistant and DevHub have landed and add surface the threat model did not cover.
- agy-gateway (AetherCore-Works/agy-mobile) is the primary production backend and exposes an agent with shell access on the owner's workstation. That is why R1/R2 come first.
- The Go toolchain is not on PATH in the current dev shell. CI (GitHub Actions) is the source of truth for `go vet` and `go test -race`.

## Constraints

- **Delivery**: Every change lands as its own small PR from a feature branch (`fix/...`, `feat/...`, `docs/...`). Never commit directly to `main`. The `.planning/` docs for a change ride in that change's PR.
- **Disclosure**: The repo is public. Planning docs that describe unfixed vulnerabilities must not reach `main` ahead of their fix.
- **Tech stack**: Pure Go, zero CGO, stdlib-first. No new dependencies without a strong reason.
- **Privacy**: No real IDs, phone numbers, hostnames or secrets in code, tests or docs (per CONTRIBUTING.md and gitleaks in CI).
- **Compatibility**: Existing env vars and default behavior keep working unless a change is required for security. Breaking changes are documented in the PR and README.
- **Language**: Commit messages and PR descriptions in English.

## Key Decisions

| Decision | Rationale | Outcome |
|----------|-----------|---------|
| Enforce non-admin AI limits by passing the role to agy-gateway (`permission_mode: readonly`) | Matches the threat model's recommendation, and keeps one backend | — Pending |
| Drop outbox files silently for non-admins | Simplest behavior, and doesn't advertise the admin-only capability | — Pending |
| One small PR per change, planning docs included | Owner's workflow, and keeps each fix reviewable and revertible | — Pending |
| Router split, README and hygiene are part of this milestone | The security fixes touch `router.go` heavily, so splitting it makes the RBAC checks auditable | — Pending |

## Evolution

This document evolves at phase transitions and milestone boundaries.

**After each phase transition** (via `/gsd-transition`):
1. Requirements invalidated? → Move to Out of Scope with reason
2. Requirements validated? → Move to Validated with phase reference
3. New requirements emerged? → Add to Active
4. Decisions to log? → Add to Key Decisions
5. "What This Is" still accurate? → Update if drifted

**After each milestone** (via `/gsd-complete-milestone`):
1. Full review of all sections
2. Core Value check — still the right priority?
3. Audit Out of Scope — reasons still valid?
4. Update Context with current state

---
*Last updated: 2026-12-04 after initialization*
