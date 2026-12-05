# ADR-0006: Sentinel Scheduled Monitoring, Passive Watchlist & Shared Ollama Worker

- **Status:** Accepted
- **Date:** 2026-12-05
- **Deciders:** AetherCore-Works maintainers
- **Related PRs / Issues:** `#9`, `#AGYGATEWAY-22`

## Context and Problem Statement

Users need automated tracking for product prices, job boards, GitHub releases/CVEs, and morning briefings — as well as passive keyword/price monitoring across noisy WhatsApp groups, Discord servers, and Telegram channels — without spending cloud LLM tokens on background polling, leaking private LAN/metadata endpoints via SSRF, or breaking the pure-Go minimal Docker runtime.

## Decision

1. **In-Process Optional Sentinel Engine (`internal/sentinel/`):** Activated via `ENABLE_SENTINEL=true`. Runs a lightweight 5-field cron/macro scheduler (`price`, `jobs`, `github`, `briefing`) plus a passive multi-channel Watchlist radar (`/watch`, natural-language parser, and embedded `/dashboard` Web UI) backed by atomic JSON persistence (`SENTINEL_STATE_FILE`).
2. **Shared Local Ollama Worker (`internal/ollama/`):** Background summarization defaults to a shared, reusable local Ollama HTTP worker client (`internal/ollama/worker.go`) for zero cloud token cost, with deterministic (`none`) and primary backend (`backend`) fallbacks.
3. **Secure-by-Default Guardrails:**
   - `ALLOW_GROUP_MENTIONS` defaults to `false` when `DM_ONLY=true` (`internal/rbac/rbac.go`, `internal/config/config.go`).
   - Sentinel's HTTP and Playwright collectors enforce SSRF protection (`internal/sentinel/ssrf.go`) by default (`SENTINEL_ALLOW_PRIVATE_URLS=false`).
   - `script` and `playwright` collectors are disabled by default (`SENTINEL_ALLOW_SCRIPTS=false`); when enabled, they block shell binaries by default, support an executable allowlist (`SENTINEL_ALLOWED_SCRIPT_COMMANDS`), enforce timeouts/output caps, and strip Aegys secrets from subprocess environments.
4. **Minimal Pure-Go Docker Image:** The official `Dockerfile` remains pure Go + `alpine:3.24` without bundling Node.js/Playwright; Playwright collection is documented as host-only or custom-image opt-in (`docs/sentinel.md`).

## Options Considered

- **Option A (Chosen):** Optional in-process Go scheduler + SSRF-hardened HTTP collector + shared `internal/ollama` worker + embedded HTML dashboard. Keeps deployment single-binary and zero-CGO while isolating dangerous opt-ins behind explicit flags.
- **Option B:** Bundling Chromium/Playwright inside the default Docker image. Rejected because it inflates image size by hundreds of megabytes, increases CVE surface, and conflicts with ADR-0003 (pure Go / minimal Alpine runtime).
- **Option C:** Routing every background scrape through the primary cloud AI backend. Rejected due to recurring token cost and latency for high-frequency polling.

## Consequences

- **Positive:** Zero-cloud-cost local alert filtering, silent group/channel monitoring without spamming chats, SSRF and secret-leak defenses enabled by default, and a reusable `internal/ollama` client ready for other background loops.
- **Negative / Trade-offs:** JS-heavy SPAs requiring Playwright cannot use the default Alpine container without a host runtime or custom image; Watchlist state and dynamic jobs live in a single local JSON file (`SENTINEL_STATE_FILE`).

## References

- `docs/sentinel.md`
- `internal/ollama/worker.go`
- `internal/sentinel/engine.go`, `internal/sentinel/collector.go`, `internal/sentinel/ssrf.go`, `internal/sentinel/watch.go`
- `internal/rbac/rbac.go` (`SetAllowGroupMentions`, `RoleForMessage`)
- `internal/server/dashboard.html`, `internal/server/server.go`
