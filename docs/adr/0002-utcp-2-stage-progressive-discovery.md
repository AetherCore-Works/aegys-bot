# ADR-0002: UTCP Runtime with 2-Stage Progressive Discovery

- **Status:** Accepted
- **Date:** 2026-12-04 (retroactive baseline)
- **Deciders:** AetherCore-Works maintainers
- **Related PRs / Issues:** `92e7ef1` (#5, #AGYGATEWAY-20), `d8863fc` (#6, #AGYGATEWAY-14), `1f016b4` (#7, #AGYGATEWAY-30)

## Context and Problem Statement

As Aegys integrated external tools (Disbox, GitHub, Plane), injecting full JSON parameter schemas for every tool into every LLM prompt caused rapid prompt bloat, higher token cost, and context degradation—especially with local or smaller models. Additionally, `internal/utcp` needed to work across any configured `backend.AIBackend` without creating circular package dependencies.

## Decision

1. **2-Stage Progressive Discovery (`internal/utcp/agent.go`):** `Registry.RunProgressiveLoop` initially sends only `Registry.CompactCatalog()` (tool names and 1-line summaries). The model either answers directly or emits a JSON directive:
   - `{"utcp_action":"describe","tool":"<name>"}` to load that tool's full schema on demand (Stage 2).
   - `{"utcp_action":"call","tool":"<name>","args":{...}}` to execute the tool.
2. **Backend Decoupling via `AskFunc`:** `RunProgressiveLoop` accepts `type AskFunc func(ctx context.Context, prompt string) (string, error)` so `internal/utcp` never imports `internal/backend`.
3. **Declarative JSON Manuals (`config/utcp-*.json`):** Tool catalogs are defined declaratively (`utcp-disbox.json`, `utcp-github.json`, `utcp-plane.json`) rather than hardcoded per-tool Go loops.

## Options Considered

- **Inject all tool schemas upfront:** Rejected due to prompt bloat and wasted tokens when tools are unused or only one tool is needed.
- **Embed full MCP server processes inside Aegys:** Rejected to keep Aegys a single lightweight Go binary with minimal runtime footprint.

## Consequences

- **Positive:** Lower baseline token usage per AI turn; easy to add new tool integrations via JSON manuals; works uniformly across `agy-gateway`, `ollama`, `openai`, and `mock` backends.
- **Negative / Trade-offs:** Requires an extra LLM round-trip when the model chooses `describe` before `call`; relies on the model following the JSON directive contract cleanly.

## References

- `internal/utcp/agent.go`, `internal/utcp/manual.go`, `internal/utcp/executor.go`
- `config/utcp-disbox.json`, `config/utcp-github.json`, `config/utcp-plane.json`
