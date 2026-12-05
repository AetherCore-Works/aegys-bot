---
last_mapped_commit: 23c7e4b6374c02edfdfd35128e13645064c29aa5
last_mapped_at: 2026-12-04
---
# Codebase Structure

**Analysis Date:** 2026-12-04

## Directory Layout

```
aegys-bot/
├── cmd/
│   └── aegys/                  # Binary entry point (main.go)
├── internal/                   # All application packages (not importable externally)
│   ├── backend/                # AI backend interface + agy-gateway, ollama, openai, mock
│   ├── channels/               # Channel interfaces and Registry (channel.go)
│   │   ├── discord/            # Discord gateway + REST adapter
│   │   ├── mock/               # Dev CLI and simulate adapter
│   │   ├── telegram/           # Telegram polling/webhook adapter
│   │   └── whatsapp/           # WhatsApp provider abstraction (evolution, generic webhook)
│   ├── config/                 # Settings struct and env/.env loading
│   ├── devhub/                 # GitHub API client and webhook signature check
│   ├── disbox/                 # Disbox download-service HTTP client
│   ├── format/                 # Shared text formatting helpers
│   ├── homeassistant/          # HA REST client, entity catalog, intent parsing
│   ├── rbac/                   # Roles and Guard
│   ├── router/                 # Command router, session store, custom commands
│   ├── server/                 # HTTP routes (health, notify, webhooks, simulate)
│   └── utcp/                   # UTCP manual loader, executor, progressive agent loop
├── config/                     # Example and tracked runtime config JSON
├── scripts/                    # Deployment script (deploy-rpi.sh)
├── assets/aegys/               # Bot avatar images (Discord, Telegram)
├── .github/
│   ├── workflows/ci.yml        # Vet, race tests, build, gitleaks scan
│   ├── ISSUE_TEMPLATE/         # Bug and feature templates
│   └── PULL_REQUEST_TEMPLATE.md
├── Dockerfile                  # Multi-stage build (golang:1.24-alpine -> alpine:3.21)
├── compose.yaml                # Main compose stack
├── compose.sandbox.yaml        # Sandbox compose variant
├── .ai-jail.example            # Example ai-jail sandbox config
├── .env.example                # Environment variable template (tracked)
├── go.mod / go.sum             # Module `github.com/AetherCore-Works/aegys-bot`
├── README.md, CONTRIBUTING.md, LICENSE
```

Directories excluded from analysis per request: `pasta_do_Jon/` (untracked) and `.planning/`.

## Directory Purposes

**`cmd/aegys/`:**
- Purpose: The only `main` package. Wires all components.
- Contains: `main.go` (158 lines).
- Key files: `cmd/aegys/main.go`.

**`internal/router/`:**
- Purpose: Core command dispatch and conversation state.
- Contains: `router.go` (the dispatcher and all `handle*` methods), `custom_commands.go`, `session_store.go`, `router_test.go`.
- Key files: `internal/router/router.go` (`Handle` at line ~163, `handleAI` at ~583, `handleHomeAssistant` at ~995, `handleUTCP` at ~935).

**`internal/channels/`:**
- Purpose: Outbound abstraction and platform adapters.
- Contains: `channel.go` (interfaces `Sender`, `FileSender`, `FileAttachment`, and `Registry`). Platform adapters are in subdirectories.
- Key files: `internal/channels/channel.go`.

**`internal/channels/discord/`:**
- Purpose: Discord gateway v10 websocket client, REST delivery, slash command registration, interaction handling.
- Key files: `discord.go` (669 lines), `discord_test.go`.

**`internal/channels/telegram/`:**
- Purpose: Telegram Bot API polling and webhook update handling, inline keyboards.
- Key files: `telegram.go`, `telegram_test.go`.

**`internal/channels/whatsapp/`:**
- Purpose: WhatsApp transport behind a `Provider` interface.
- Key files: `provider.go` (Adapter and `Provider` interface, `NewProviderFromConfig`), `evolution.go` (Evolution API v2), `generic_webhook.go` (generic HTTP send/receive), `whatsapp_test.go`.

**`internal/channels/mock/`:**
- Purpose: Local CLI for `-dev-cli` and the simulate endpoint for tests without tokens.
- Key files: `mock.go` (`NewAdapter`, `RunCLI`).

**`internal/backend/`:**
- Purpose: AI engine implementations.
- Key files: `backend.go` (interfaces and `NewFromConfig`), `agygateway.go` (451 lines, the largest backend), `ollama.go`, `openai.go`, `mock.go`, `backend_test.go`.

**`internal/config/`:**
- Purpose: Config struct and loader.
- Key files: `config.go` (`Settings`, `Load`, `loadDotEnv`), `config_test.go`.

**`internal/rbac/`:**
- Purpose: Identity roles.
- Key files: `rbac.go`, `rbac_test.go`.

**`internal/server/`:**
- Purpose: HTTP routes.
- Key files: `server.go` (`Server`, `Routes`), `server_test.go`.

**`internal/devhub/`:**
- Purpose: GitHub integration.
- Key files: `github.go` (client and `VerifySignature`), `github_test.go`.

**`internal/disbox/`:**
- Purpose: Disbox service client.
- Key files: `client.go`, `client_test.go`.

**`internal/homeassistant/`:**
- Purpose: Home Assistant integration.
- Key files: `client.go`, `catalog.go`, `intent.go`, `homeassistant_test.go`.

**`internal/utcp/`:**
- Purpose: UTCP tool manuals and runtime.
- Key files: `manual.go` (loader and `Registry`), `executor.go` (HTTP calls), `agent.go` (progressive loop), `utcp_test.go`.

**`internal/format/`:**
- Purpose: Shared formatting utilities used by the mock channel and others.
- Key files: `format.go`, `format_test.go`.

**`config/`:**
- Purpose: JSON configuration consumed at runtime.
- Contains: `commands.example.json` (custom commands, copied into the image), `homeassistant.entities.example.json`, `utcp-disbox.json`, `utcp-github.json`, `utcp-homeassistant.json`, `utcp-plane.json`.
- Committed: Yes. `config/commands.local.json` is git-ignored and is the expected local override.

**`scripts/`:**
- Purpose: Operational scripts.
- Key files: `scripts/deploy-rpi.sh` (Raspberry Pi deployment).

**`assets/aegys/`:**
- Purpose: Bot profile images used for Discord and Telegram.
- Generated: No. Committed: Yes.

## Key File Locations

**Entry Points:**
- `cmd/aegys/main.go`: Binary entry point, `-dev-cli` and server modes.

**Configuration:**
- `internal/config/config.go`: All environment variable names and defaults.
- `.env.example`: Documented template for env vars (tracked; the real `.env` is git-ignored).
- `config/commands.example.json`: Format reference for custom commands.
- `Dockerfile`, `compose.yaml`, `compose.sandbox.yaml`: Container runtime.

**Core Logic:**
- `internal/router/router.go`: Command dispatch.
- `internal/backend/backend.go`: AI abstraction.
- `internal/rbac/rbac.go`: Authorization.
- `internal/server/server.go`: HTTP surface.

**Testing:**
- Co-located `*_test.go` files in every package that has logic. Examples: `internal/router/router_test.go`, `internal/backend/backend_test.go`, `internal/channels/discord/discord_test.go`.
- CI runs `go test -race -cover ./...` (`.github/workflows/ci.yml`).

## Naming Conventions

**Files:**
- Lowercase, single-word or underscore-separated Go source files: `router.go`, `session_store.go`, `custom_commands.go`, `generic_webhook.go`.
- Tests: `<package>_test.go` or `<file>_test.go`, co-located with source.
- Config JSON: `kebab-case` prefixed by purpose, e.g. `utcp-homeassistant.json`, `homeassistant.entities.example.json`.
- Docs: `UPPERCASE.md` at root (`README.md`, `CONTRIBUTING.md`).

**Directories:**
- Go packages are lowercase single words, one per concern: `rbac`, `devhub`, `disbox`, `homeassistant`.
- Channel adapters are nested under `internal/channels/<platform>/`.

**Go identifiers (observed):**
- Constructors: `New`, `NewAdapter`, `NewClient`, `NewFromConfig`, `NewProviderFromConfig`.
- Handlers in router: `handle<Thing>` (for example `handleDisboxQueue`, `handleToggleTask`).
- Optional capability interfaces: `<Thing>Backend` (`OpsBackend`, `OutboxBackend`).
- Environment variables: `UPPER_SNAKE_CASE` loaded in `config.Load`.

## Where to Add New Code

**New chat command (integration-backed):**
- Logic: new package `internal/<feature>/` with a client and handler functions.
- Wiring: add a field and `Set<Feature>` setter on `Router` in `internal/router/router.go`, add a `case` in the `switch` in `Handle`, and add a `handle<Feature>` method in the same file.
- Config: add fields to `Settings` in `internal/config/config.go` and wire them in `cmd/aegys/main.go` (follow the `DisboxURL` / `EnableDevHub` blocks).
- Tests: `internal/<feature>/<feature>_test.go` and a router-level test in `internal/router/router_test.go`.

**New chat platform:**
- Implementation: `internal/channels/<platform>/<platform>.go` with a type implementing `channels.Sender` (and `channels.FileSender` if it supports files). Convert inbound events to `router.InboundMessage` and call `router.Handle`.
- Registration: add `Enable<Platform>` and token settings to `config.Settings`, and in `cmd/aegys/main.go` construct the adapter and call `registry.Register`.
- Webhook: if needed, add a `mux.HandleFunc("POST /webhooks/<platform>", ...)` in `internal/server/server.go`.
- Tests: `internal/channels/<platform>/<platform>_test.go`.

**New AI backend:**
- Implementation: `internal/backend/<name>.go` implementing `AIBackend`. Optional capabilities go in their own extension interface only if they are needed.
- Registration: add a `case` in `NewFromConfig` (`internal/backend/backend.go`) and config fields in `internal/config/config.go`.

**New WhatsApp provider:**
- Implementation: `internal/channels/whatsapp/<provider>.go` implementing `Provider` (`DriverName`, `ParseWebhook`, `SendText`, `SendMedia`).
- Registration: add a case in `NewProviderFromConfig` in `internal/channels/whatsapp/provider.go`.

**New UTCP manual:**
- Config: `config/utcp-<name>.json` (loaded from `UTCPManualsDir`, see `internal/utcp/manual.go`). Use `${ENV_VAR}` placeholders for secrets.

**New custom command:**
- Add an entry to `config/commands.example.json` (or the local `config/commands.local.json`). Format defined in `internal/router/custom_commands.go`.

**Shared helpers:**
- Text formatting: `internal/format/format.go`.
- Cross-package interfaces: keep them in the package that consumes them, like `router.DisboxClient`. Put shared channel types in `internal/channels/channel.go`.

**New tests:**
- Co-locate as `*_test.go` in the same package. Use `httptest` for HTTP clients (see `internal/disbox/client_test.go`).

## Special Directories

**`config/`:**
- Purpose: Runtime JSON configuration templates and manuals.
- Generated: No.
- Committed: Yes. Local overrides (`commands.local.json`) and `.env` are git-ignored.

**`/data/` (runtime, git-ignored):**
- Purpose: Runtime data such as the session store file when configured.
- Generated: Yes.
- Committed: No (see `.gitignore`).

**`bin/` and `dist/` (git-ignored):**
- Purpose: Build output from `go build` in CI and local builds.
- Generated: Yes.
- Committed: No.

**`.planning/` (excluded from this analysis):**
- Purpose: GSD planning artifacts, including `.planning/codebase/`.

---

*Structure analysis: 2026-12-04*
