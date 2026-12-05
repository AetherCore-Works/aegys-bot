# ADR-0003: Pure Go (Zero CGO) and Zero-Token Local Sandbox

- **Status:** Accepted
- **Date:** 2026-11-29 (retroactive baseline)
- **Deciders:** AetherCore-Works maintainers
- **Related PRs / Issues:** `d1e9904`, `92e7ef1` (#5, #AGYGATEWAY-20)

## Context and Problem Statement

Aegys Bot targets resource-constrained homelab hosts (such as Raspberry Pi 5) as well as contributor machines running Linux/macOS. Requiring CGO toolchains, external databases, or live Discord/Telegram/LLM API credentials to build and test creates high friction for contributors and makes automated AI coding-agent testing unsafe around host secrets.

## Decision

1. **Pure Go 1.24+ with Zero CGO:** Keep the core binary pure Go (`go.mod` currently has only `github.com/coder/websocket`) so cross-compilation and static container builds remain fast and predictable.
2. **Pluggable Interfaces:** Isolate external integrations behind `backend.AIBackend` (`internal/backend/`) and `whatsapp.Provider` (`internal/channels/whatsapp/`).
3. **Zero-Token Sandbox (`--dev-cli` + `ai-jail` + `compose.sandbox.yaml`):**
   - `go run ./cmd/aegys --dev-cli` tests RBAC, routing, and formatting interactively with zero API keys.
   - `.ai-jail.example` isolates AI coding agents at the OS level (Bubblewrap / `sandbox-exec`), hiding `~/.ssh`, `~/.aws`, and `.env*`.
   - `compose.sandbox.yaml` runs Aegys with `AI_BACKEND=mock`, `read_only: true`, `cap_drop: [ALL]`, `no-new-privileges:true`, and an `internal: true` Docker network.

## Options Considered

- **Require Docker + live API keys for local dev:** Rejected because it blocks contributors without homelab services or paid tokens.
- **Heavy plugin SDK / CGO bindings:** Rejected to preserve single-binary portability and fast `go test -race ./...` cycles.

## Consequences

- **Positive:** Any human or AI agent can clone, run `go test -race ./...`, and test behavior via `--dev-cli` in seconds without touching credentials.
- **Negative / Trade-offs:** Standard-library-first design means some features (HTTP routing, JSON persistence, UTCP directive parsing) are maintained in-house instead of using larger third-party frameworks.

## References

- `go.mod`, `CONTRIBUTING.md`
- `.ai-jail.example`, `compose.sandbox.yaml`
- `internal/backend/mock.go`, `internal/channels/mock/`
