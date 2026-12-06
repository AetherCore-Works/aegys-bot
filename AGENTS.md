# AGENTS.md — Aegys Bot

Pure Go (`go 1.24`, zero CGO, single external dependency `github.com/coder/websocket`) multi-channel personal operations and AI assistant unifying Discord, Telegram, WhatsApp, and a zero-token Mock CLI.

## Canonical Commands

```bash
# Run full test suite with race detector
go test -race ./...

# Static analysis
go vet ./...

# Zero-token interactive CLI sandbox (no API keys required; accepts --env <path>, default .env)
go run ./cmd/aegys --dev-cli

# Run daemon with a custom .env path
go run ./cmd/aegys --env .env

# Hardened local container sandbox (AI_BACKEND=mock, internal network)
docker compose -f compose.sandbox.yaml up --build
```

## Repository Map

- `cmd/aegys/` — Binary entrypoint (`--dev-cli` interactive sandbox and HTTP/channel daemon).
- `config/` — Example declarative commands (`commands.example.json`) and UTCP manuals (`utcp-*.json`).
- `internal/config/` — Environment configuration loader and validation.
- `internal/rbac/` — Platform-scoped Role-Based Access Control (`RoleAdmin`, `RoleUser`, `RoleDenied`) and `dmOnly` guard.
- `internal/router/` — Hybrid router (`Fast-Path` deterministic commands vs `AI-Path` prompts), custom JSON commands, and atomic `SessionStore`.
- `internal/backend/` — Pluggable AI/ops backends (`agygateway`, `ollama`, `openai`, `mock`).
- `internal/channels/` — Channel adapters (`discord`, `telegram`, `whatsapp`, `mock`).
- `internal/format/` — Per-channel Markdown formatting and line-aware message chunking.
- `internal/server/` — HTTP server (`/healthz`, `/dashboard`, `/reader`, `/api/v1/notify`, `/api/v1/scraper/*`, `/webhooks/*`, `/api/v1/dev/simulate`).
- `internal/utcp/` — Generic UTCP runtime (`manual.go`, `executor.go`, `agent.go`) with 2-stage progressive discovery.
- `internal/devhub/` — GitHub webhook handler and `/gh` Fast-Path integration.
- `internal/disbox/` — Disbox REST client for Fast-Path media/queue commands.
- `internal/ollama/` — Shared local Ollama HTTP worker client for zero-cloud-cost background inference.
- `internal/sentinel/` — Optional scheduled monitoring engine (`price`, `jobs`, `github`, `briefing`), SSRF-guarded collectors, and passive multi-channel Watchlist radar.
- `internal/evolution/` — Optional self-improving evolution loop (telemetry capture, off-peak consolidation via `internal/ollama` + MCP `ai-memory`, and 1-click chat proposals).
- `packages/scraper/` — Optional standalone pure-Go web scraper & link reader (quote-aware Readability HTML-to-Markdown + image extractor, mandatory SSRF/timeout/payload/rate-limit guardrails, and opt-in Node/Playwright SPA fallback).
- `scripts/` — Deployment helpers (`deploy-rpi.sh`) and host-side optional Playwright helper (`sentinel-playwright.mjs`).
- `docs/` — Documentation index (`docs/INDEX.md`) and Architecture Decision Records (`docs/adr/`).

## Hard Invariants

1. **Privacy & No Secrets:** Never commit `.env` files, API tokens, real phone numbers, real Discord/Telegram IDs, personal hostnames, or real LAN/MAC addresses. Use RFC 5737 IPs (`192.0.2.x`), placeholder phones (`5500999990000`), and dummy IDs (`111111111111111111`). CI runs `gitleaks`.
2. **Pure Go / Zero CGO:** Do not introduce CGO or external dependencies beyond `go.mod` without a strong justification recorded in `docs/adr/`.
3. **RBAC Before Routing:** Every inbound message must pass `rbac.Guard` evaluation before reaching `Fast-Path` or `AI-Path` handlers.
4. **Fast-Path Determinism:** Keep built-in operational commands (`/ping`, `/status`, `/tasks`, `/wol`, `/gh`, `/fila`, `/historico`, `/dl`, `/buscar`) deterministic at zero LLM token cost.
5. **Atomic Session Persistence:** Preserve temp-file + `os.Rename` atomic writes in `internal/router/session_store.go`; never introduce non-atomic partial writes.
6. **UTCP Decoupling & Scope:** Keep `internal/utcp` decoupled from `internal/backend` via `utcp.AskFunc`, preserve 2-stage progressive discovery (`CompactCatalog` -> `describe` -> `call`), and restrict `RunProgressiveLoop` in `AI-Path` to `RoleAdmin`.
7. **Deployment Port Convention:** Default host port in `scripts/deploy-rpi.sh` is `8091` (host port `8090` is reserved for monitoring); container internal port remains `8090`.

## Documentation & PR Workflow

- Read `docs/INDEX.md` first before opening multiple documentation files.
- Record non-trivial architectural choices, trade-offs, or invariant changes as an ADR in `docs/adr/` using `docs/adr/0000-template.md`, and register new files in `docs/INDEX.md`.
- Use English **Conventional Commits** (`feat(scope): ...`, `fix(scope): ...`, `docs: ...`); add a short body explaining *why* / circumstances when non-obvious.
- Fill all sections of `.github/PULL_REQUEST_TEMPLATE.md`, especially **Context & Circumstances** and **Trade-offs & Decisions**.
- Update `.env.example` and `README.md` whenever configuration variables or HTTP endpoints change.
