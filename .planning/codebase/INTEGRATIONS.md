---
last_mapped_commit: 23c7e4b6374c02edfdfd35128e13645064c29aa5
last_mapped_at: 2026-12-04
---
# External Integrations

**Analysis Date:** 2026-12-04

## APIs & External Services

**Chat platforms (inbound and outbound):**
- Discord - Bot via REST API `https://discord.com/api/v10` and Gateway WebSocket `wss://gateway.discord.gg/?v=10&encoding=json`
  - Implementation: `internal/channels/discord/discord.go` (uses `github.com/coder/websocket` and `net/http`)
  - Auth: `DISCORD_BOT_TOKEN` (Bot authorization header), `DISCORD_APP_ID`, optional `DISCORD_DEV_GUILD_ID` for guild-scoped slash command registration
  - Enabled by: `ENABLE_DISCORD`
- Telegram - Bot API `https://api.telegram.org` (`/bot<token>/getUpdates` long polling)
  - Implementation: `internal/channels/telegram/telegram.go`; `StartPolling` runs a getUpdates loop with `timeout=25`
  - Auth: `TELEGRAM_BOT_TOKEN` (embedded in the request path, so never log the URL)
  - Modes: `TELEGRAM_MODE=polling` (default) or `webhook`; webhook inbound verified with `TELEGRAM_WEBHOOK_SECRET`
  - Enabled by: `ENABLE_TELEGRAM`
- WhatsApp - Pluggable provider, selected by `WHATSAPP_PROVIDER` (`internal/channels/whatsapp/provider.go`)
  - Evolution API (default, `evolution`): `internal/channels/whatsapp/evolution.go`. Base URL `EVOLUTION_API_URL`, instance `EVOLUTION_INSTANCE`, auth header `apikey` from `EVOLUTION_API_KEY`
  - Generic webhook (`generic-webhook`): `internal/channels/whatsapp/generic_webhook.go`. Outbound to `WHATSAPP_GENERIC_SEND_URL` with `Authorization` from `WHATSAPP_GENERIC_AUTH_TOKEN`
  - Inbound webhook verified with `WHATSAPP_WEBHOOK_SECRET`
  - Enabled by: `ENABLE_WHATSAPP`

**AI / LLM backends (selected by `AI_BACKEND`, wired in `internal/backend/`):**
- OpenAI - Chat completions via `OPENAI_BASE_URL` (default `https://api.openai.com/v1`), `internal/backend/openai.go`
  - Auth: `OPENAI_API_KEY` (Bearer). Model: `OPENAI_MODEL`
- Ollama - Local LLM server, default `http://127.0.0.1:11434`, `internal/backend/ollama.go`
  - Config: `OLLAMA_URL`, `OLLAMA_MODEL` (default `qwen3:8b`). No auth.
- AGY Gateway - Internal HTTP gateway, default `http://127.0.0.1:8088` (compose default for the Pi is `http://host.docker.internal:8088`), `internal/backend/agygateway.go`
  - Config: `AGY_GATEWAY_URL`; auth via `AGY_GATEWAY_SECRET` in the `Authorization` header
- Mock - In-process responder `internal/backend/mock.go`, used when `AI_BACKEND=mock` (default), `ENABLE_MOCK` gates it

**Source control (DevHub module):**
- GitHub REST API `https://api.github.com` - used by `internal/devhub/github.go` for issue/PR/workflow data and by the UTCP manual `config/utcp-github.json`
  - Auth: `DEVHUB_GITHUB_TOKEN` (Authorization header)
  - Enabled by: `ENABLE_DEVHUB`
- Inbound GitHub webhooks: `POST /webhooks/github`, HMAC-SHA256 signature verified with `X-Hub-Signature-256` against `DEVHUB_GITHUB_WEBHOOK_SECRET` (`internal/devhub/github.go`)
- Outbound notifications for GitHub events go to chat targets listed in `DEVHUB_NOTIFY_TARGETS`

**Project management:**
- Plane (REST API v1) - Issue and project tracker, accessed through UTCP manual `config/utcp-plane.json`
  - Base URL: `PLANE_URL`; workspace: `PLANE_WORKSPACE_SLUG`
  - Auth: header `x-api-key` from `PLANE_API_KEY`
  - Runtime: `internal/utcp/` (`executor.go`, `manual.go`, `agent.go`); manuals directory `UTCP_MANUALS_DIR`; enabled by `ENABLE_UTCP`

**Home automation:**
- Home Assistant REST API - `internal/homeassistant/client.go`
  - Base URL: `HOMEASSISTANT_URL`; auth: Bearer token from `HOMEASSISTANT_TOKEN`
  - Entity and alias catalog: `HOMEASSISTANT_ENTITIES_FILE` (example `config/homeassistant.entities.example.json`); intent parsing in `internal/homeassistant/intent.go`
  - UTCP manual: `config/utcp-homeassistant.json` (base URL `${HOMEASSISTANT_URL}`)

**Disbox (external service):**
- Client in `internal/disbox/client.go`; base URL `DISBOX_URL`, token `DISBOX_API_TOKEN`
- UTCP manual: `config/utcp-disbox.json`

**Other HTTP targets:**
- `http://127.0.0.1:8085` appears in code/tests as a local example endpoint. Not a required integration.

## Data Storage

**Databases:**
- None. No SQL, NoSQL, or ORM client is present in `go.mod` or source.

**File Storage:**
- Local filesystem only
  - Session store: JSON file at `AEGYS_SESSION_STORE_PATH` (compose uses `/app/data/sessions.json`), `internal/router/session_store.go`
  - Command catalog: `AEGYS_COMMANDS_FILE` (default source `config/commands.example.json`), loaded by `internal/router/custom_commands.go`
  - UTCP manuals: `UTCP_MANUALS_DIR` (`config/utcp-*.json`)
  - Compose mounts: `./config` (read-only) and `./data` (read-write) into the container

**Caching:**
- None detected (no Redis or memcached clients)

## Authentication & Identity

**Auth Provider:**
- Custom, no external identity provider
  - Platform user identity: Discord, Telegram, and WhatsApp user IDs are mapped by RBAC roles in `internal/rbac/rbac.go` using `ADMIN_USER_IDS` and `ALLOWED_USER_IDS` (format `<platform>:<id>`, e.g. `mock:admin`)
  - HTTP API: `POST /api/v1/notify` and related endpoints require `AEGYS_API_SECRET` as a token (constant-time compare via `crypto/subtle`, `internal/server/server.go`)
  - Webhook signatures: HMAC checks for GitHub (`crypto/hmac`, `crypto/sha256`) and shared-secret checks for Telegram and WhatsApp
  - Random values: `crypto/rand`, hex/base64 encoding for tokens and IDs

## Monitoring & Observability

**Error Tracking:**
- None detected (no Sentry or similar SDK)

**Logs:**
- Standard library `log` output to stdout/stderr, collected by Docker. No structured logging framework detected.

## CI/CD & Deployment

**Hosting:**
- Self-hosted Raspberry Pi (or similar Linux host) running Docker Compose, deployed by `scripts/deploy-rpi.sh` (rsync to `/opt/stacks/aegys-bot`, then `docker compose up -d --build`, health check `curl http://127.0.0.1:<AEGYS_PORT>/healthz`)
- Sandbox variant: `compose.sandbox.yaml` on an internal-only Docker network

**CI Pipeline:**
- GitHub Actions, `.github/workflows/ci.yml`
  - Job `test`: `go mod verify`, `go vet ./...`, `go test -race -cover ./...`, `CGO_ENABLED=0 go build`
  - Job `secrets-scan`: Gitleaks 8.24.2 CLI downloaded from GitHub releases, `gitleaks detect --source . --redact`

## Environment Configuration

**Required env vars (names only, by feature):**
- Core: `AEGYS_API_SECRET`, `AI_BACKEND`
- Per enabled channel: `DISCORD_BOT_TOKEN` + `DISCORD_APP_ID`; `TELEGRAM_BOT_TOKEN`; `EVOLUTION_API_URL` + `EVOLUTION_INSTANCE` + `EVOLUTION_API_KEY`
- Per AI backend: `AGY_GATEWAY_URL` + `AGY_GATEWAY_SECRET`; `OPENAI_API_KEY`; `OLLAMA_URL`
- Per feature module: `DEVHUB_GITHUB_WEBHOOK_SECRET`, `DEVHUB_GITHUB_TOKEN`, `DISBOX_URL`, `DISBOX_API_TOKEN`, `PLANE_URL` + `PLANE_API_KEY`, `HOMEASSISTANT_URL` + `HOMEASSISTANT_TOKEN`

**Secrets location:**
- Runtime: `.env` file at the project root (loaded by Docker Compose `env_file`), and on the Pi at `/opt/stacks/aegys-bot/.env` (created from `.env.example` by the deploy script if missing; excluded from rsync)
- CI: no repository secrets are referenced in `.github/workflows/ci.yml`
- `.env` is git-ignored (see `.gitignore`); `.env.example` is the committed template

## Webhooks & Callbacks

**Incoming (HTTP server on `AEGYS_HOST`:`AEGYS_PORT`, default 8090, `internal/server/server.go`):**
- `GET /healthz` - health check, no auth
- `POST /api/v1/notify` - outbound notification fan-out, requires `AEGYS_API_SECRET`
- `POST /api/v1/dev/simulate` - local hybrid-router simulation
- `POST /webhooks/whatsapp` - WhatsApp inbound (`WHATSAPP_WEBHOOK_SECRET`)
- `POST /webhooks/telegram` - Telegram inbound when `TELEGRAM_MODE=webhook` (`TELEGRAM_WEBHOOK_SECRET`)
- `POST /webhooks/github` - GitHub inbound (`DEVHUB_GITHUB_WEBHOOK_SECRET`, HMAC SHA-256)
- Discord inbound uses the Gateway WebSocket (outbound connection), not a webhook

**Outgoing:**
- Discord REST and Gateway (`discord.com/api/v10`, `gateway.discord.gg`)
- Telegram Bot API (`api.telegram.org`, polling or webhook registration)
- Evolution API (`EVOLUTION_API_URL`) and generic WhatsApp send URL (`WHATSAPP_GENERIC_SEND_URL`)
- OpenAI (`OPENAI_BASE_URL`), Ollama (`OLLAMA_URL`), AGY Gateway (`AGY_GATEWAY_URL`)
- GitHub API (`api.github.com`), Plane (`PLANE_URL`), Home Assistant (`HOMEASSISTANT_URL`), Disbox (`DISBOX_URL`)

---

*Integration audit: 2026-12-04*
