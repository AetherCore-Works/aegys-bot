# ADR-0004: Async SSE Streaming, Safe Outbox Delivery, and In-Memory HITL

- **Status:** Accepted
- **Date:** 2026-11-29 (retroactive baseline)
- **Deciders:** AetherCore-Works maintainers
- **Related PRs / Issues:** `2eff7a0`, `23f1465` (#3, #AGYGATEWAY-17), `01cc15a` (#4, #AGYGATEWAY-19)

## Context and Problem Statement

Long-running AI tasks dispatched to `agy-gateway` can exceed typical HTTP request timeouts, requiring asynchronous progress streaming. At the same time, generated artifacts (`outbox_files`) must be safely fetched and delivered across Discord, Telegram, and WhatsApp without path-traversal risks, and destructive/hardware actions (such as `/wol`) need an explicit Human-in-the-Loop (HITL) confirmation step.

## Decision

1. **Async 202 + SSE (`internal/backend/agygateway.go`):** `POST /api/webhook/prompt` handles both immediate JSON responses and HTTP `202` (`Pending: true`, `JobID`), falling back to SSE streaming on `/api/jobs/{id}/events?after=0`.
2. **Safe `outbox_files` Delivery (`internal/router/router.go`, `internal/server/server.go`):** Filenames returned by `AskResponse.OutboxFiles` (including across UTCP `askOnce` turns) or `/api/v1/notify` are downloaded via `DownloadOutboxFile` and sent as channel attachments (`FileSender`), subject to path sanitization and size limits in the backend/outbox client.
3. **In-Memory HITL (`pendingAction` in `internal/router/router.go`):** Sensitive commands like `/wol` create a `pendingAction` with a 5-minute TTL and interactive `/confirm <id>` / `/cancel <id>` buttons. `popPendingAction` enforces strict `Platform` + `UserID` ownership before execution.

## Options Considered

- **Blocking synchronous HTTP calls only:** Rejected because multi-step agent runs time out behind proxies and chat adapters (Discord requires fast deferred ACKs).
- **Persisting HITL tokens in disk storage:** Rejected as unnecessary complexity for short-lived (5-minute) interactive confirmations.

## Consequences

- **Positive:** Reliable long-running AI replies without gateway timeouts; safe attachment delivery across channels; requester-bound HITL protection for sensitive actions.
- **Negative / Trade-offs:** Pending HITL confirmations live in memory and are lost on process restart (acceptable given the 5-minute TTL).

## References

- `internal/backend/agygateway.go`
- `internal/router/router.go` (`createPendingAction`, `popPendingAction`, `handleAI`)
- `internal/server/server.go`
