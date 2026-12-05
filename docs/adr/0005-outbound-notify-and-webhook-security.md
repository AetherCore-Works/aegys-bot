# ADR-0005: Outbound Notify API and Constant-Time Webhook Security

- **Status:** Accepted
- **Date:** 2026-12-04 (retroactive baseline)
- **Deciders:** AetherCore-Works maintainers
- **Related PRs / Issues:** `d1e9904`, `d8863fc` (#6, #AGYGATEWAY-14)

## Context and Problem Statement

External homelab monitors, CI pipelines, and webhooks (GitHub, Telegram, WhatsApp) need to push alerts or events into Aegys without granting inbound command/AI execution privileges to notification recipients, and all HTTP endpoints must resist timing attacks and oversized payloads.

## Decision

1. **Outbound `NotifyOnly` Separation (`POST /api/v1/notify` in `internal/server/server.go`):** Authenticated via `Authorization: Bearer <AEGYS_API_SECRET>` (`verifyBearer` using `subtle.ConstantTimeCompare`). Recipients receive outbound text and optional `outbox_files` without being added to `ADMIN_USER_IDS` or `ALLOWED_USER_IDS`.
2. **Per-Webhook Verification:**
   - **GitHub (`/webhooks/github`):** Verifies `X-Hub-Signature-256` via `devhub.VerifySignature` (HMAC-SHA256).
   - **Telegram (`/webhooks/telegram`):** Verifies `X-Telegram-Bot-Api-Secret-Token` when configured.
   - **WhatsApp (`/webhooks/whatsapp`):** Accepts either `X-Webhook-Secret` or `Authorization: Bearer <secret>` when configured.
3. **Bounded Request Bodies:** All HTTP handlers wrap `r.Body` with `io.LimitReader` (`1 MiB` for JSON API calls, `2 MiB` for webhook payloads).

## Options Considered

- **Shared user allowlist for outbound alerts:** Rejected because alert recipients should not automatically gain inbound shell/AI access.
- **Unbounded `io.ReadAll` on webhooks:** Rejected to prevent memory exhaustion from malformed or malicious payloads.

## Consequences

- **Positive:** Clear separation between outbound notification delivery and inbound RBAC; constant-time secret comparison and bounded memory usage per request.
- **Negative / Trade-offs:** Each webhook integration uses its provider's native header/signature scheme rather than a single unified header.

## References

- `internal/server/server.go` (`verifyBearer`, `/api/v1/notify`, `/webhooks/*`)
- `internal/devhub/github.go` (`VerifySignature`)
