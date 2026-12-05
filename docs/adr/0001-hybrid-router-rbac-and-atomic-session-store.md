# ADR-0001: Hybrid Router, Pre-Routing RBAC, and Atomic JSON SessionStore

- **Status:** Accepted
- **Date:** 2026-11-29 (retroactive baseline from initial architecture)
- **Deciders:** AetherCore-Works maintainers
- **Related PRs / Issues:** `d1e9904`, `23f1465` (#3, #AGYGATEWAY-17), `01cc15a` (#4, #AGYGATEWAY-19)

## Context and Problem Statement

Aegys Bot handles both high-frequency homelab/ops commands (`/ping`, `/status`, `/tasks`, `/wol`, `/gh`, `/disbox`) and open-ended AI prompts across Discord, Telegram, and WhatsApp. Sending every command through an LLM adds latency, burns tokens unnecessarily, and risks non-deterministic behavior for sensitive system actions. At the same time, conversation state (`platform:chatID -> conversationID`) must survive restarts without pulling in CGO-heavy databases.

## Decision

1. **Pre-Routing RBAC (`internal/rbac`):** Every `router.InboundMessage` is evaluated by `rbac.Guard` (`RoleAdmin`, `RoleUser`, `RoleDenied`, plus optional `dmOnly`) before any command or AI handler runs.
2. **Hybrid Router (`internal/router/router.go`):** Split execution into:
   - **Fast-Path:** Deterministic slash commands and interactive HITL action buttons executed directly in Go with zero LLM tokens.
   - **AI-Path:** Free-text prompts, `/ask`, and declarative custom commands (`config/commands.example.json`) routed to `backend.AIBackend` (and optionally `utcp.Registry`).
3. **Atomic JSON `SessionStore` (`internal/router/session_store.go`):** Persist session mappings as JSON using `os.WriteFile` to `<path>.tmp` (`0600`) followed by `os.Rename(tmp, s.path)`.

## Options Considered

- **Pure LLM tool-calling for all commands:** Rejected due to latency, token cost, and non-determinism on simple status/admin commands.
- **SQLite / BoltDB for session state:** Rejected to avoid CGO dependencies (SQLite) or extra binary/schema overhead for a small key-value map.

## Consequences

- **Positive:** Zero-token millisecond execution for operational commands; strict authorization boundary before backend invocation; crash-safe session persistence with zero external dependencies.
- **Negative / Trade-offs:** `SessionStore` loads and rewrites the whole JSON map on save, which assumes a modest number of active chat sessions (single-user / small-team scale) rather than high-concurrency multi-tenant traffic.

## References

- `internal/rbac/rbac.go`
- `internal/router/router.go`
- `internal/router/session_store.go`
