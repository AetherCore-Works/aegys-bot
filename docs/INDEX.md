# Aegys Bot Documentation Index

> Pure Go (zero CGO) multi-channel personal operations and AI assistant unifying Discord, Telegram, WhatsApp, and a zero-token Mock CLI.

## Core Guides

- [AGENTS.md](../AGENTS.md): Always-on agent instructions, canonical commands, repository map, and hard invariants.
- [README.md](../README.md): Project overview, architecture diagram, quickstart (`--dev-cli`), Docker Compose setup, and HTTP API table.
- [CONTRIBUTING.md](../CONTRIBUTING.md): Development setup, extension points, privacy/no-secrets rules, PR workflow, and local sandboxing (`ai-jail` + `compose.sandbox.yaml`).
- [sentinel.md](sentinel.md): Sentinel scheduled monitoring pipelines, passive Watchlist radar (`/watch`, natural language, `/dashboard`), REST API, security guardrails, and Docker/Playwright notes.
- [evolution.md](evolution.md): Self-Improving Evolution Loop operational guide (`/evolution`, `/feedback`, env vars, MCP `ai-memory` tools, REST API, and 1-click approval flow).
- [scraper.md](scraper.md): Optional `packages/scraper` Web Scraper & Link Reader guide (`/read <url>`, embedded `/reader` Web UI, REST API, SSRF/payload/rate-limit guardrails, and Docker/Playwright notes).
- [PULL_REQUEST_TEMPLATE.md](../.github/PULL_REQUEST_TEMPLATE.md): PR template capturing circumstances, changes, trade-offs, and verification commands.

## Architecture Decision Records (ADRs)

- [0000-template.md](adr/0000-template.md): Lean MADR template for recording architectural decisions and trade-offs.
- [0001-hybrid-router-rbac-and-atomic-session-store.md](adr/0001-hybrid-router-rbac-and-atomic-session-store.md): Why Aegys splits deterministic Fast-Path from AI-Path, enforces 2-tier RBAC pre-routing, and persists sessions via atomic JSON rename.
- [0002-utcp-2-stage-progressive-discovery.md](adr/0002-utcp-2-stage-progressive-discovery.md): Why `internal/utcp` uses a 2-stage progressive catalog (`describe` before `call`) decoupled via `AskFunc` instead of full-schema dumps or embedded MCP servers.
- [0003-pure-go-zero-cgo-and-zero-token-sandbox.md](adr/0003-pure-go-zero-cgo-and-zero-token-sandbox.md): Why Aegys targets pure Go 1.24+ with zero CGO, minimal dependencies, and a zero-token local sandbox (`--dev-cli`, `ai-jail`, `compose.sandbox.yaml`).
- [0004-async-sse-outbox-and-hitl-confirmations.md](adr/0004-async-sse-outbox-and-hitl-confirmations.md): Async 202 + SSE streaming, safe `outbox_files` attachment delivery, and 5-minute requester-bound HITL confirmations.
- [0005-outbound-notify-and-webhook-security.md](adr/0005-outbound-notify-and-webhook-security.md): Outbound-only `/api/v1/notify` separation, per-webhook secret/HMAC verification, and bounded request bodies.
- [0006-sentinel-monitoring-and-watchlist.md](adr/0006-sentinel-monitoring-and-watchlist.md): Optional in-process Sentinel scheduler, passive multi-channel Watchlist radar, shared `internal/ollama` worker, and SSRF/script/RBAC guardrails.
- [0007-self-improving-evolution-loop.md](adr/0007-self-improving-evolution-loop.md): Optional self-improving evolution loop with shared `internal/ollama` worker, schema-compliant MCP `ai-memory` client, and 1-click HITL approvals.
- [0008-modular-web-scraper-and-link-reader.md](adr/0008-modular-web-scraper-and-link-reader.md): Self-contained pure-Go `packages/scraper` module, quote-aware HTML-to-Markdown + image extraction, mandatory SSRF/rate-limit guardrails, two-phase async `/reader` UX, and minimal Alpine Docker trade-off.

## Configuration & Sandboxing

- [.env.example](../.env.example): Environment variables template for channels, RBAC, AI backends, and HTTP server.
- [config/commands.example.json](../config/commands.example.json): Declarative custom AI commands loaded without modifying Go code.
- [config/sentinel.example.json](../config/sentinel.example.json): Example scheduled Sentinel monitoring jobs (`price`, `jobs`, `github`, `briefing`).
- [config/utcp-disbox.json](../config/utcp-disbox.json): UTCP tool manual for Disbox queue/search/download operations.
- [config/utcp-github.json](../config/utcp-github.json): UTCP tool manual for GitHub repository/PR/issue operations.
- [config/utcp-plane.json](../config/utcp-plane.json): UTCP tool manual for Plane issue-tracking operations.
- [.ai-jail.example](../.ai-jail.example): OS-level Bubblewrap/sandbox-exec isolation profile hiding host secrets from AI coding agents.
- [compose.sandbox.yaml](../compose.sandbox.yaml): Hardened `AI_BACKEND=mock` container sandbox (`read_only`, `cap_drop: ALL`, `internal: true` network).
