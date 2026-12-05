# ADR-0007: Self-Improving Evolution Loop with Shared Ollama Worker and MCP ai-memory

- **Status:** Accepted
- **Date:** 2026-12-05
- **Deciders:** AetherCore-Works maintainers
- **Related PRs / Issues:** `#10`, `#AGYGATEWAY-23`

## Context and Problem Statement

Users repeat similar AI prompts, encounter recurring command errors, and correct assistant behavior over time. Aegys needs an opt-in continuous improvement loop that captures usage/feedback telemetry, runs off-peak synthesis without incurring cloud LLM costs, integrates cleanly with an external `ai-memory` MCP server, and requires explicit human approval before changing runtime behavior.

## Decision

1. **Opt-In Local Evolution Engine (`internal/evolution/`):** Activated via `ENABLE_EVOLUTION=true` with atomic JSON persistence (`EVOLUTION_STATE_FILE`) preserving ADR-0001's atomic rename invariant.
2. **Shared Local Ollama Worker (`internal/ollama/`):** Off-peak synthesis delegates HTTP `/api/chat` and `/api/tags` calls to the shared `internal/ollama` worker package (avoiding duplicated Ollama clients across background subsystems), backed by a deterministic analyzer when Ollama is offline.
3. **Strict `ai-memory` MCP Contract (`internal/evolution/aimemory.go`):** Communicates over Streamable HTTP (JSON-RPC 2.0 + SSE response support) matching the real `ai-memory` tool schemas:
   - `memory_consolidate` (`session_id`, `multi_page`, `instructions`)
   - `memory_auto_improve` (`session_id`, `min_confidence`)
   - `memory_write_page` (`path`, `body`, optional `workspace`, `project`, `kind`, `expires_at`) for persisting approved rules/preferences as Markdown wiki pages (`_rules/aegys-<id>.md`).
4. **Human-in-the-Loop 1-Click Approval (`channels.ButtonSender`):** Proposals remain `pending` until approved via Discord/Telegram interactive buttons, `/evolution approve <id>`, or `POST /api/v1/evolution/proposals/{id}/approve`. Approved shortcuts register live in the Hybrid Router without restart.

## Options Considered

- **Option A (Chosen):** Local atomic JSON telemetry + shared `internal/ollama` off-peak worker + schema-compliant MCP `ai-memory` client + explicit 1-click HITL approval. Preserves pure-Go/zero-CGO operation and keeps human control over prompt/command mutations.
- **Option B:** Auto-applying synthesized rules and slash commands without confirmation. Rejected because erroneous LLM suggestions could silently degrade prompts or shadow built-in Fast-Path commands.
- **Option C:** Embedding a dedicated vector database or Python MCP runtime inside Aegys. Rejected to preserve ADR-0003 (pure Go, minimal dependencies, lightweight footprint).

## Consequences

- **Positive:** Zero cloud token cost for nightly analysis, live activation of repetitive workflows as Fast-Path shortcuts, strict MCP `ai-memory` compatibility, and full offline fallback when Ollama or `ai-memory` is unavailable.
- **Negative / Trade-offs:** Learned rules are injected as a bounded prompt prefix (up to 12 active rules) rather than fine-tuning weights; telemetry clustering uses normalized token fingerprinting rather than semantic embeddings.

## References

- `docs/evolution.md`
- `internal/ollama/worker.go`
- `internal/evolution/engine.go`, `internal/evolution/aimemory.go`, `internal/evolution/ollama_worker.go`, `internal/evolution/state.go`
- `internal/channels/channels.go` (`ButtonSender`)
- `internal/router/evolution.go`
