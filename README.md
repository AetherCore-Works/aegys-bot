# Aegys Bot

**Aegys Bot** is an open-source, multi-channel personal operations and AI assistant written in pure Go (zero CGO). It unifies **Discord**, **Telegram**, and **WhatsApp** under a single hybrid command router with strict Role-Based Access Control (RBAC), pluggable messaging drivers, and pluggable AI backends.

---

## Architecture

```mermaid
flowchart LR
  subgraph Channels
    DC["Discord (Gateway v10 + Slash Commands)"]
    TG["Telegram (Polling / Webhook + Inline Keyboards)"]
    WA["WhatsApp (Pluggable Provider: Evolution API v2 / Webhook)"]
    MK["Mock CLI / Dev Simulator"]
  end

  subgraph Core["Aegys Core (Go)"]
    RBAC["RBAC Guard (Admin / User / DM-Only)"]
    RT["Hybrid Router (Fast-Path vs AI-Path + SessionStore)"]
    UTCP["UTCP 2-Stage Runtime (Admin AI-Path)"]
    FMT["Channel Formatter, Chunker & Outbox"]
    API["Outbound Notify & Webhooks API"]
  end

  subgraph Backends
    AGY["AGY Mobile Gateway (202 SSE)"]
    OL["Ollama (Local LLM)"]
    OA["OpenAI-Compatible API"]
    MB["Mock Backend (Dev)"]
  end

  DC --> RBAC
  TG --> RBAC
  WA --> RBAC
  MK --> RBAC
  RBAC --> RT
  RT -->|"Fast-Path (/ping, /status, /tasks, /wol, /gh, /fila..)"| FMT
  RT -->|"AI-Path (/ask, custom commands, free text)"| UTCP
  UTCP --> AGY
  UTCP --> OL
  UTCP --> OA
  UTCP --> MB
  API --> FMT
```

---

## Key Features

- **Multi-Channel Native Support:**
  - **Discord:** Gateway WebSocket v10 client with automatic slash command sync (`/ping`, `/status`, `/cockpit`, `/tasks`, `/outbox`, `/newtask`, `/wol`, `/reset`, `/read`, `/ask`, `/sentinel`, `/watch`), optional server `@mention`/reply chatbot, guild/channel discovery (`/watch servers`), and DM/channel chunking.
  - **Telegram:** Supports both zero-config **long-polling** and production **webhooks**, optional `@mention`/reply chatbot in groups, plus Inline Keyboards for task execution and HITL confirmation.
  - **WhatsApp (Provider Abstraction):** Ships with an **Evolution API v2** driver (default instance `aegys`) with group discovery, media caption parsing, and safe anti-loop self-chat ("Message Yourself") commands, plus a **Generic Webhook** driver so contributors can plug in Cloud API proxies or WPPConnect without touching the core.
- **Hybrid Routing (`Fast-Path` vs `AI-Path`) + `SessionStore`:**
  - Deterministic system, DevHub (`/gh`), Disbox (`/fila`, `/historico`, `/dl`, `/buscar`), and Sentinel/Watchlist (`/sentinel`, `/watch`) commands execute in milliseconds at zero LLM token cost; `/wol` uses an in-memory HITL confirmation card (`/confirm <id>` / `/cancel <id>`, 5-min TTL, requester-only).
  - Free-text prompts, `/ask`, and declarative custom commands (`config/commands.example.json`) route to your chosen AI backend (`agy-gateway` with 202 SSE streaming, `ollama`, `openai`, or `mock`) with atomic JSON `SessionStore` persistence and `outbox_files` attachment delivery.
  - **UTCP 2-Stage Progressive Discovery:** Admin `AI-Path` prompts can inspect and invoke external tool manuals (`config/utcp-*.json`) on demand without bloating baseline prompts.
- **2-Tier RBAC + Outbound Notify API:**
  - `ADMIN_USER_IDS`: Full access (`/status`, `/cockpit`, `/tasks`, `/outbox`, `/run`, `/toggle`, `/tasklog`, `/newtask`, `/wol`, `/confirm`, `/cancel`, `/evolution`, `/gh`, `/fila`, `/historico`, `/dl`, `/buscar`, `/utcp`, AI).
  - `ALLOWED_USER_IDS`: Safe commands (`/help`, `/ping`, `/whoami`, `/reset`, `/feedback`, `/read`, `/ask`) and AI chat.
  - `POST /api/v1/notify`: Authenticated outbound notification endpoint for scripts, homelab monitors, and CI pipelines — recipients receive alerts without gaining inbound command access.
- **Zero-Token Developer Sandbox (`--dev-cli`):**
  - Contributors can clone and test RBAC, commands, and channel formatting in seconds with zero API keys or external servers.
- **Sentinel & Watchlist (`ENABLE_SENTINEL=true`):**
  - Built-in cron scheduler (`price`, `jobs`, `github`, `briefing`) with local `ollama-worker` summarization, passive multi-channel Watchlist (`/watch`, natural language, and embedded `/dashboard` Web UI), and SSRF-protected HTTP collection. See [docs/sentinel.md](docs/sentinel.md) for architecture, commands, security notes, and Docker/Playwright limitations.
- **Self-Improving Evolution Loop (`ENABLE_EVOLUTION=true`):**
  - Captures command usage, failures, repeated AI prompts, and explicit `/feedback` corrections; runs off-peak nightly consolidation via the shared local `ollama-worker` + optional MCP `ai-memory` (`memory_consolidate`, `memory_auto_improve`, `memory_write_page`) and sends 1-click approval buttons in chat (`/evolution`). See [docs/evolution.md](docs/evolution.md) for commands, environment variables, REST endpoints, and approval workflow.
- **Optional Web Scraper & Link Reader (`ENABLE_SCRAPER=true`):**
  - Standalone pure-Go `packages/scraper` extractor converting public URLs to clean Markdown + meaningful images with mandatory SSRF protection, rigid timeouts, payload caps, sliding-window rate limits, `/read <url> [question]` chat command, and the embedded two-phase `/reader` Web UI. See [docs/scraper.md](docs/scraper.md) for architecture, REST API, guardrails, and Docker/Playwright notes.

---

## Quickstart (30 Seconds — No Tokens Required)

```bash
git clone https://github.com/AetherCore-Works/aegys-bot.git
cd aegys-bot
go run ./cmd/aegys --dev-cli
```

Inside the interactive sandbox:

```text
[mock:admin dm=true]> /help
[mock:admin dm=true]> /tasks
[mock:admin dm=true]> :as user
[mock:user dm=true]> /tasks          # Blocked by RBAC (admin only)
[mock:user dm=true]> :platform whatsapp
[whatsapp:user dm=true]> /summarize Release notes ready
```

---

## Running in Production (Docker Compose)

1. Copy `.env.example` to `.env` and configure only the channels and AI backend you need:

```bash
cp .env.example .env
```

2. Start Aegys:

```bash
docker compose up -d --build
```

3. Verify health:

```bash
curl http://127.0.0.1:8090/healthz
```

---

## API Endpoints

| Method | Path | Auth | Description |
| :--- | :--- | :--- | :--- |
| `GET` | `/healthz` | None | Health status, active AI backend, and enabled channels |
| `GET` | `/dashboard` | UI Bearer (`AEGYS_API_SECRET`) | Embedded Web UI for Sentinel pipelines, Watchlist rules & monitored groups/channels |
| `GET` | `/reader` | UI Bearer (`AEGYS_API_SECRET`) | Embedded Link Reader Web UI for `packages/scraper` (when `ENABLE_SCRAPER=true`) |
| `POST` | `/api/v1/notify` | `Bearer <AEGYS_API_SECRET>` | Send outbound notifications (`platform`, `recipient`, `text`, optional `outbox_files`) |
| `GET` | `/api/v1/watch` | `Bearer <AEGYS_API_SECRET>` | List Watchlist rules, sources, jobs, and worker status |
| `GET` | `/api/v1/watch/whatsapp/groups` | `Bearer <AEGYS_API_SECRET>` | Fetch live WhatsApp groups from Evolution API v2 |
| `POST` | `/api/v1/watch/rules` | `Bearer <AEGYS_API_SECRET>` | Create/update product price or job stack/topic watch rules |
| `DELETE` | `/api/v1/watch/rules/{id}` | `Bearer <AEGYS_API_SECRET>` | Remove a Watchlist product or job rule |
| `POST` | `/api/v1/watch/sources` | `Bearer <AEGYS_API_SECRET>` | Register a WhatsApp group, Discord channel, or Telegram channel (`focus: job \| price \| all`) |
| `DELETE` | `/api/v1/watch/sources/{id}` | `Bearer <AEGYS_API_SECRET>` | Remove a monitored group or channel source |
| `POST` | `/api/v1/watch/scan` | `Bearer <AEGYS_API_SECRET>` | Scan recent messages in watched sources |
| `GET` | `/api/v1/sentinel/jobs` | `Bearer <AEGYS_API_SECRET>` | List scheduled Sentinel pipelines and last/next run status |
| `POST` | `/api/v1/sentinel/jobs` | `Bearer <AEGYS_API_SECRET>` | Create or update custom scheduled Sentinel pipelines |
| `PATCH` | `/api/v1/sentinel/jobs/{id}` | `Bearer <AEGYS_API_SECRET>` | Pause or resume a scheduled Sentinel pipeline (`{"enabled": true\|false}`) |
| `DELETE` | `/api/v1/sentinel/jobs/{id}` | `Bearer <AEGYS_API_SECRET>` | Remove a dynamically created Sentinel pipeline |
| `POST` | `/api/v1/sentinel/run/{id}` | `Bearer <AEGYS_API_SECRET>` | Trigger a Sentinel pipeline on demand |
| `GET` | `/api/v1/sentinel/briefing` | `Bearer <AEGYS_API_SECRET>` | Fetch latest consolidated Morning Briefing (`?refresh=true` to regenerate) |
| `GET` | `/api/v1/evolution/report` | `Bearer <AEGYS_API_SECRET>` | Fetch telemetry summary, active learned rules/commands, and evolution proposals |
| `POST` | `/api/v1/evolution/consolidate` | `Bearer <AEGYS_API_SECRET>` | Trigger an off-peak consolidation cycle (`ollama-worker` + MCP `ai-memory`) |
| `POST` | `/api/v1/evolution/proposals/{id}/{action}` | `Bearer <AEGYS_API_SECRET>` | Approve or reject an evolution proposal (`action`: `approve` \| `reject`) |
| `GET` | `/api/v1/scraper/status` | `Bearer <AEGYS_API_SECRET>` | Fetch active `packages/scraper` limits, rate-limit caps, and SSRF guard status |
| `POST` | `/api/v1/scraper/read` | `Bearer <AEGYS_API_SECRET>` | Extract clean Markdown + images from a public URL (`url`, optional `prompt`) |
| `POST` | `/api/v1/scraper/ask` | `Bearer <AEGYS_API_SECRET>` | Run an async AI question against already-extracted `prompt_context` |
| `POST` | `/webhooks/whatsapp` | `X-Webhook-Secret` or `Authorization: Bearer` (optional) | Inbound WhatsApp webhook for Evolution API v2 or generic driver |
| `POST` | `/webhooks/telegram` | `X-Telegram-Bot-Api-Secret-Token` | Inbound Telegram webhook (when `TELEGRAM_MODE=webhook`) |
| `POST` | `/webhooks/github` | `X-Hub-Signature-256` (optional) | Inbound GitHub DevHub webhook (when `ENABLE_DEVHUB=true`) |
| `POST` | `/api/v1/dev/simulate` | Enabled when `ENABLE_MOCK=true` | Simulate inbound messages and inspect formatted channel output |

---

## Contributing

We welcome contributions! See [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines on adding new channel adapters, WhatsApp providers, AI backends, or Fast-Path commands, [docs/INDEX.md](docs/INDEX.md) for architecture notes and ADRs, and [AGENTS.md](AGENTS.md) for AI coding agent conventions.

## License

Released under the [MIT License](LICENSE).
