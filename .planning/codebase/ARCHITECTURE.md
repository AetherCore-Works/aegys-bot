---
last_mapped_commit: 23c7e4b6374c02edfdfd35128e13645064c29aa5
last_mapped_at: 2026-12-04
---
<!-- refreshed: 2026-12-04 -->
# Architecture

**Analysis Date:** 2026-12-04

## System Overview

```text
┌──────────────────────────────────────────────────────────────────────────┐
│                     Inbound Channels (adapters)                          │
│  Discord gateway  `internal/channels/discord/discord.go`                 │
│  Telegram polling/webhook  `internal/channels/telegram/telegram.go`      │
│  WhatsApp (Evolution / generic)  `internal/channels/whatsapp/*.go`       │
│  Mock/CLI  `internal/channels/mock/mock.go`                              │
└───────────────┬──────────────────────────────────────┬───────────────────┘
                │ InboundMessage                       │ Outbound Send / SendFile
                ▼                                      ▲
┌──────────────────────────────────────────┐           │
│  HTTP Server  `internal/server/server.go`│           │
│  /healthz, /api/v1/notify,               │           │
│  /api/v1/dev/simulate, /webhooks/*       │           │
└───────────────┬──────────────────────────┘           │
                ▼                                      │
┌──────────────────────────────────────────────────────┴───────────────────┐
│  Router / Dispatcher  `internal/router/router.go`                        │
│  RBAC gate → slash-command switch (FAST path) → free text (AI path)      │
│  Pending confirmations, per-chat session map, custom commands            │
└───┬───────────────┬──────────────┬──────────────┬──────────────┬─────────┘
    ▼               ▼              ▼              ▼              ▼
┌────────┐   ┌────────────┐  ┌──────────┐  ┌──────────────┐ ┌──────────────┐
│ backend│   │ devhub     │  │ disbox   │  │ homeassistant│ │ utcp         │
│ (AI)   │   │ GitHub API │  │ HTTP svc │  │ REST + catlg │ │ manual tools │
└────────┘   └────────────┘  └──────────┘  └──────────────┘ └──────────────┘
```

Entry point is `cmd/aegys/main.go`. It builds every component from `config.Load`, wires them into one `router.Router`, registers enabled channel adapters into a `channels.Registry`, then serves one `http.ServeMux` via `http.Server`.

## Pattern Overview

**Overall:** Modular monolith (single Go binary) with a central command router and pluggable adapters. Adapters are thin transport shells; all business decisions live in `internal/router`.

**Key Characteristics:**
- Single process, single module `github.com/AetherCore-Works/aegys-bot` (`go.mod`), Go 1.24.
- Every platform adapter converts its native event into `router.InboundMessage` and calls `router.Handle`, then renders the returned `router.Response`. Adapters never call backends directly.
- Optional integrations are enabled by config flags and attached to the router via setter methods (`SetDisbox`, `SetDevHub`, `SetUTCP`, `SetHomeAssistant`, `SetSessionStore`). A nil client means the feature is off.
- Dependencies are defined as interfaces in the consuming package (e.g. `router.DisboxClient`, `router.DevHubClient`, `backend.AIBackend`) and satisfied by concrete clients in sibling packages.
- Optional capabilities use Go interface extension: `backend.OpsBackend`, `TaskManagerBackend`, `EvolutionBackend`, `OutboxBackend`, `CockpitBackend` in `internal/backend/backend.go`; `channels.FileSender` in `internal/channels/channel.go`. Callers use type assertions to detect support.
- Standard library HTTP only (`net/http` ServeMux with method patterns such as `"POST /webhooks/github"`). The one third-party runtime dependency in `go.mod` is `github.com/coder/websocket` (Discord gateway).

## Layers

**Entry / Composition:**
- Purpose: Load config, construct clients, wire router, start channels and HTTP server, handle shutdown.
- Location: `cmd/aegys/main.go`
- Contains: flag parsing (`-dev-cli`, `-env`), signal handling, `http.Server` with `ReadHeaderTimeout` 10s, 5s graceful shutdown.
- Depends on: every `internal/*` package.
- Used by: nothing (top of the graph).

**Configuration:**
- Purpose: Single `Settings` struct populated from environment variables and an optional `.env` file.
- Location: `internal/config/config.go`
- Contains: `Settings` struct, `Load(dotenvPath)`, `loadDotEnv`, `envOr`, `boolEnv`, `splitCSV`.
- Depends on: stdlib only.
- Used by: `main`, `backend.NewFromConfig`, `whatsapp.NewProviderFromConfig`, `server`.

**Transport / Channel Adapters:**
- Purpose: Convert platform events to `InboundMessage`, deliver `Response` text, buttons, and files back to the platform.
- Location: `internal/channels/` (`channel.go` defines interfaces and `Registry`; subpackages per platform).
- Contains: `discord/`, `telegram/`, `whatsapp/` (provider abstraction with `evolution.go` and `generic_webhook.go` implementing `Provider`), `mock/` (local CLI and simulate endpoint).
- Depends on: `internal/router` (for `InboundMessage`, `Response`, `ActionButton`), `internal/channels`, `internal/format`, `internal/config`.
- Used by: `cmd/aegys/main.go` and `internal/server/server.go` (webhook handlers).

**HTTP Surface:**
- Purpose: Health, outbound notifications, inbound webhooks, dev simulation.
- Location: `internal/server/server.go`
- Contains: `Server` struct (`Cfg`, `Router`, `Registry`, `WhatsApp`, `Telegram`), `Routes()`, `verifyBearer`, `secureEquals`, `writeJSON`.
- Depends on: `router`, `channels`, `config`, `whatsapp`, `telegram`.
- Used by: `main` only.

**Routing / Application Core:**
- Purpose: RBAC check, command parsing, dispatch to FAST-path handlers or AI-path, session and pending-action state.
- Location: `internal/router/`
  - `router.go` (≈1250 lines): `Router`, `Handle`, all `handle*` methods, help text, session helpers.
  - `custom_commands.go`: JSON-defined custom commands (`config/commands.example.json`).
  - `session_store.go`: atomic JSON persistence of `platform:chatID -> conversationID`.
- Depends on: `backend`, `rbac`, `disbox`, `homeassistant`, `utcp`, `devhub` (through the local `DevHubClient` interface).
- Used by: all channel adapters, `server`, and the dev CLI.

**Authorization:**
- Purpose: Map `(platform, userID, isDM)` to a role.
- Location: `internal/rbac/rbac.go`
- Contains: `Role` enum (denied, user, admin in ascending order), `Guard`, `RoleFor`, `CanExecute`, ID normalization per platform.
- Depends on: stdlib.
- Used by: `router.Router.Handle`, `router.IsAllowed`.

**AI Backends:**
- Purpose: Execute free-text prompts and optional ops actions.
- Location: `internal/backend/`
  - `backend.go`: `AIBackend`, optional extension interfaces, DTOs (`AskRequest`, `AskResponse`, `TaskInfo`, `EvolutionReportSummary`, `OutboxFileInfo`), `NewFromConfig` factory.
  - `agygateway.go` (AGY Gateway, the richest implementation including ops/outbox/evolution/cockpit), `ollama.go`, `openai.go`, `mock.go`.
- Depends on: `config`.
- Used by: `router` (AI path and ops commands through type assertions).

**External Service Clients:**
- `internal/devhub/github.go`: GitHub API client and webhook handling used by `/gh` and `/webhooks/github`.
- `internal/disbox/client.go`: HTTP client for the Disbox download service (`/fila`, `/historico`, `/dl`, `/buscar`).
- `internal/homeassistant/`: `client.go` (REST), `catalog.go` (entity/alias catalog loaded from `config/homeassistant.entities.example.json`), `intent.go` (`ParseFast` deterministic parser, `ParseWithAI` fallback via an `AskFunc`, `ExecuteIntent`).
- `internal/utcp/`: UTCP tool runtime. `manual.go` loads JSON manuals from a directory with `${ENV}` expansion and provides a `Registry`; `executor.go` performs HTTP tool calls with auth and a 16 KiB response cap; `agent.go` runs a progressive-discovery loop (`RunProgressiveLoop`) driven by an `AskFunc`.
- `internal/format/format.go`: shared output formatting helpers.

## Data Flow

### Primary Request Path (channel message to reply)

1. Platform event enters an adapter, e.g. Discord `handleMessageCreate` (`internal/channels/discord/discord.go`), Telegram `HandleUpdate` (`internal/channels/telegram/telegram.go`), or WhatsApp provider `ParseWebhook` (`internal/channels/whatsapp/provider.go`) fed by `POST /webhooks/whatsapp` (`internal/server/server.go`).
2. Adapter builds `router.InboundMessage{Platform, UserID, ChatID, IsDM, Text, ...}` and calls `(*router.Router).Handle(ctx, msg)` (`internal/router/router.go:163`).
3. `Handle` calls `guard.RoleFor`. Denied users get an immediate `Response{Allowed:false, Path:"denied"}`.
4. If the text starts with `/`, the command is split on whitespace, the `@botname` suffix is stripped, and a `switch` selects a `handle*` method. Unknown commands return a FAST-path "Unknown command" response.
5. Non-command text falls through to `handleAI` (`internal/router/router.go:583`), which reads the conversation ID for the chat, calls `backend.AIBackend.Ask`, stores the returned `ConversationID` via `setSession`, and returns `Response{Path:"ai"}`.
6. The adapter sends `Response.Text` (and `Buttons` / outbox files when present) back using its own client. Discord and Telegram use REST calls with typing loops (`startTypingLoop`); WhatsApp uses `Provider.SendText` / `SendMedia`.

### Confirmation Flow (HITL)

1. A risky command (e.g. `/wol`, task toggles, `/newtask`) calls `createPendingAction(msg, kind, summary)` (`internal/router/router.go:500`), which stores a `pendingAction` in `Router.pending` and returns an ID.
2. The response includes `ActionButton`s. Adapters render them as Discord components or Telegram inline keyboards (`buildComponents`, `buildTelegramKeyboardRows`).
3. A button click or `/confirm <id>` calls `popPendingAction` and `handleConfirm` (`internal/router/router.go:548`); `/cancel` calls `handleCancel`.

### Outbound Notification Flow

1. Caller POSTs to `POST /api/v1/notify` with `Authorization: Bearer <APISecret>` (`internal/server/server.go`, checked by `verifyBearer`).
2. Body `{platform, recipient, text, outbox_files}` is passed to `channels.Registry.Send` or `SendFile`, which looks up the adapter by lower-cased platform name. Notification does not grant inbound access.

### Outbox File Flow

1. `/outbox` lists files via `OutboxBackend.ListOutbox`; `/dl` or `DownloadOutboxFile` on the router fetches bytes (`internal/router/router.go:644`).
2. Adapters deliver files via `channels.FileSender` (Discord `SendFile`/`SendChannelFile`, Telegram `SendFile`, WhatsApp `SendFile`).

### UTCP Progressive Loop

1. `/utcp` or AI-mode tool use calls `utcp.Registry.RunProgressiveLoop` (`internal/utcp/agent.go:21`) with an `AskFunc` bound to the AI backend.
2. The model emits directives that are parsed by `parseDirective`. Discovery returns `CompactCatalog` / `DescribeTool`; invocation calls `Registry.Call` (`internal/utcp/executor.go:21`) which substitutes path params and applies auth from the manual.
3. Loop is bounded by `maxSteps`.

### Home Assistant Flow

1. `/casa` or `/ha` (`handleHomeAssistant`, `internal/router/router.go:995`) first tries deterministic `homeassistant.ParseFast`. On failure it calls `ParseWithAI`. The resulting `Intent` runs through `ExecuteIntent` against `homeassistant.Client`.

**State Management:**
- Conversation sessions: in-memory `Router.sessions` map guarded by `Router.mu`, optionally mirrored to a JSON file through `SessionStore` (`SetSessionStore`).
- Pending confirmations: in-memory `Router.pending` map only; lost on restart.
- Custom commands: loaded once at startup from `cfg.CommandsFile`.
- Backends hold their own conversation state (AGY Gateway owns `ConversationID` semantics on its side).

## Key Abstractions

**`router.InboundMessage` / `router.Response`:**
- Purpose: The only shape exchanged between adapters and the core.
- Definitions: `internal/router/router.go:34` and `:60`.
- Pattern: Adapters are dumb; `Response.Path` (`fast`, `ai`, `denied`) labels which branch handled the request.

**`backend.AIBackend` (+ optional extension interfaces):**
- Purpose: Pluggable LLM/agent engine.
- Definition: `internal/backend/backend.go`.
- Implementations: `agy-gateway` (`agygateway.go`), `ollama` (`ollama.go`), `openai` (`openai.go`), `mock` (`mock.go`). Selected by `AI_BACKEND` in `NewFromConfig`.
- Pattern: Factory + optional capability interfaces checked by type assertion in the router.

**`channels.Sender` / `channels.FileSender` / `channels.Registry`:**
- Purpose: Outbound delivery abstraction keyed by platform name.
- Definition: `internal/channels/channel.go`.
- Pattern: Registry with lower-cased platform keys; `Register` ignores nil.

**`whatsapp.Provider`:**
- Purpose: Swappable WhatsApp transport (`evolution-v2` or `generic-webhook`).
- Definitions: `internal/channels/whatsapp/provider.go`, `evolution.go`, `generic_webhook.go`.
- Pattern: Strategy. `NewProviderFromConfig` selects via `WHATSAPP_PROVIDER`.

**`rbac.Guard` / `rbac.Role`:**
- Purpose: Authorization by platform-scoped identity.
- Definition: `internal/rbac/rbac.go`.
- Pattern: Identity strings normalized as `platform:id`; admin IDs are checked before allowed IDs in `RoleFor`; a `dmOnly` flag is passed to the guard.

**`utcp.Registry` / `utcp.Manual` / `utcp.ToolDef`:**
- Purpose: Runtime-loaded HTTP tool catalog described by JSON manuals in `config/utcp-*.json`.
- Definition: `internal/utcp/manual.go`.
- Pattern: Progressive disclosure: compact catalog first, full description on demand.

**`homeassistant.Catalog` / `Intent`:**
- Purpose: Map natural phrases to Home Assistant entity IDs and actions.
- Definitions: `internal/homeassistant/catalog.go`, `intent.go`.
- Pattern: Two-stage parse (deterministic fast path, AI fallback).

## Entry Points

**Binary `aegys`:**
- Location: `cmd/aegys/main.go` (`func main`).
- Triggers: process start (Docker `ENTRYPOINT ["aegys"]` in `Dockerfile`; `scripts/deploy-rpi.sh`; `compose.yaml`).
- Modes: default server mode; `-dev-cli` runs `mock.RunCLI` against stdin/stdout with `EnableMock` forced on and default admin/user IDs for mock, discord, telegram and whatsapp.

**HTTP routes (`internal/server/server.go`, `Routes()`):**
- `GET /healthz`: liveness, returns bot name, AI backend, enabled channels.
- `POST /api/v1/notify`: bearer-authenticated outbound message/file send.
- `POST /webhooks/whatsapp`: WhatsApp provider webhook, secret-checked.
- `POST /webhooks/telegram`: Telegram webhook (used when `TelegramMode == "webhook"`).
- `POST /webhooks/github`: GitHub webhook handler for devhub.
- `POST /api/v1/dev/simulate`: present only when mock channel is enabled.

**Long-running goroutines started from main:**
- `tgAdapter.StartPolling(ctx)` when Telegram mode is polling.
- `dcAdapter.StartGateway(ctx)` for Discord websocket gateway (`internal/channels/discord/discord.go:314`).

**Dev CLI:**
- `mock.RunCLI(ctx, rt, os.Stdin, os.Stdout)` in `internal/channels/mock/mock.go`.

## Architectural Constraints

- **Threading:** Go goroutines. Router state is protected by `Router.mu` (`sync.RWMutex`). Channel registry uses its own `sync.RWMutex`. Discord and Telegram each run background loops; typing indicators are per-chat goroutines started by `startTypingLoop` and stopped by the returned func.
- **Global state:** Package-level compiled regexes only (`utcp/manual.go` `envVarPattern`, `utcp/executor.go` `pathParamPattern`, `homeassistant/intent.go` `intPattern`). No mutable package singletons were identified in the core packages.
- **Circular imports:** None observed. Adapters import `router`; `router` does not import channel packages. `server` imports `whatsapp` and `telegram` concretely for webhook handling.
- **Single router instance:** All adapters share one `*router.Router`, so session and pending-action state are process-wide.
- **Config is read once:** `config.Load` runs at startup; changing `.env` or `config/*.json` requires restart (`commands.json` and HA entities are loaded only at startup).
- **Optional feature wiring is nil-checked:** `router` methods such as `getDisbox`, `getUTCP`, `getHomeAssistant` return nil-able clients; handlers must check before use.

## Anti-Patterns

### Large multi-responsibility router file

**What happens:** `internal/router/router.go` is about 1250 lines and contains parsing, RBAC-dependent branching, every command handler for every integration, help text, and session persistence hooks.
**Why it's wrong:** Each new integration adds another `handle*` method and another `case` to the central switch, so changes to one feature touch the same file as all others.
**Do this instead:** Put integration-specific command logic in its own package with a handler function, and add one `case` that delegates. Existing examples to follow: GitHub webhook signature checks live in `internal/devhub/github.go` (`VerifySignature`), and Home Assistant parsing lives in `internal/homeassistant/intent.go`. Note that the `/gh`, `/casa` and other command handlers themselves still sit in `router.go`.

### Adapter-specific command logic

**What happens:** Platform-specific behavior (Discord components, Telegram inline keyboards, Telegram `@botname` stripping) is in adapters, but command parsing and authorization are in the router. Telegram's `@botname` stripping is done inside `Router.Handle` (`strings.Cut` on `@`), not in the adapter.
**Why it's wrong:** Adapters can't normalize their own command syntax without the router knowing platform quirks.
**Do this instead:** Normalize platform-specific syntax in the adapter before building `InboundMessage.Text`.

### Process-local pending actions and sessions

**What happens:** `Router.pending` is an in-memory map. Confirmations created before a restart cannot be confirmed afterward.
**Why it's wrong:** HITL confirmation cards silently stop working across deploys.
**Do this instead:** When adding long-lived confirmations, persist them alongside the session store or accept that they expire on restart and say so in the reply text.

## Error Handling

**Strategy:** Errors are returned as values. Handlers convert errors to user-facing `Response.Text` rather than propagating them. Startup failures for required components use `log.Fatalf`; optional integrations log a warning and continue (`cmd/aegys/main.go`: UTCP, session store, Home Assistant catalog).

**Patterns:**
- `Response{Allowed, Path, Role, Text}` is always returned from `Router.Handle`, even for errors.
- Backends wrap HTTP errors with `fmt.Errorf`; the router reports them through the AI-path response.
- Webhook handlers verify secrets before parsing (`verifyBearer`, `secureEquals` in `internal/server/server.go`).
- UTCP responses are capped at 16 KiB (`maxResponseBytes` in `internal/utcp/executor.go`).

## Cross-Cutting Concerns

**Logging:** Standard library `log` with `[aegys]` prefix in `cmd/aegys/main.go`, and component-prefixed messages in adapters.
**Validation:** Config booleans and CSV lists are parsed in `internal/config/config.go` (`boolEnv`, `splitCSV`). Request bodies are size-limited (`io.LimitReader(r.Body, 1<<20)` for notify). Webhook bodies are validated by each provider's `ParseWebhook`.
**Authentication:** Inbound: per-platform allowlists and admin lists via `internal/rbac`. Webhooks: shared secrets (`WHATSAPP_WEBHOOK_SECRET`, `TELEGRAM_WEBHOOK_SECRET`) and GitHub webhooks verified with HMAC-SHA256 (`devhub.VerifySignature`). Outbound notify: static bearer token (`APISecret`). Backends and external APIs: tokens from `Settings` (for example `AgyGatewaySecret`, `OpenAIAPIKey`, `DisboxAPIToken`).

---

*Architecture analysis: 2026-12-04*
