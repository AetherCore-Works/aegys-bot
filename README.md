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
    RT["Hybrid Router (Fast-Path vs AI-Path)"]
    FMT["Channel Formatter & Chunker"]
    API["Outbound Notify API (/api/v1/notify)"]
  end

  subgraph Backends
    AGY["AGY Mobile Gateway"]
    OL["Ollama (Local LLM)"]
    OA["OpenAI-Compatible API"]
    MB["Mock Backend (Dev)"]
  end

  DC --> RBAC
  TG --> RBAC
  WA --> RBAC
  MK --> RBAC
  RBAC --> RT
  RT -->|"Fast-Path (/ping, /status, /tasks, /wol)"| FMT
  RT -->|"AI-Path (/ask, custom commands, free text)"| AGY
  RT --> OL
  RT --> OA
  RT --> MB
  API --> FMT
```

---

## Key Features

- **Multi-Channel Native Support:**
  - **Discord:** Gateway WebSocket v10 client with automatic slash command sync (`/ping`, `/status`, `/tasks`, `/wol`, `/reset`, `/ask`, `/sentinel`, `/watch`), server `@mention`/reply chatbot, guild/channel discovery (`/watch servers`), and DM/channel chunking.
  - **Telegram:** Supports both zero-config **long-polling** and production **webhooks**, `@mention`/reply chatbot in groups, plus Inline Keyboards for task execution.
  - **WhatsApp (Provider Abstraction):** Ships with an **Evolution API v2** driver (default instance `aegys`) with group discovery, media caption parsing, and safe anti-loop self-chat ("Message Yourself") commands, plus a **Generic Webhook** driver so contributors can plug in Cloud API proxies or WPPConnect without touching the core.
- **Hybrid Routing (`Fast-Path` vs `AI-Path`):**
  - Deterministic system commands execute in milliseconds at zero LLM token cost.
  - Free-text prompts, `/ask`, and declarative custom commands (`config/commands.example.json`) route to your chosen AI backend (`agy-gateway`, `ollama`, `openai`, or `mock`).
- **2-Tier RBAC + Outbound Notify API:**
  - `ADMIN_USER_IDS`: Full access (`/status`, `/tasks`, `/run`, `/wol`, `/evolution`, AI).
  - `ALLOWED_USER_IDS`: Safe commands (`/ping`, `/whoami`, `/reset`, `/feedback`) and AI chat.
  - `POST /api/v1/notify`: Authenticated outbound notification endpoint for scripts, homelab monitors, and CI pipelines — recipients receive alerts without gaining inbound command access.
- **Zero-Token Developer Sandbox (`--dev-cli`):**
  - Contributors can clone and test RBAC, commands, and channel formatting in seconds with zero API keys or external servers.
- **Sentinel & Intelligent Scheduled Monitoring (`ENABLE_SENTINEL=true`):**
  - Lightweight built-in cron scheduler (`5-field cron` + `@every`, `@hourly`, `@daily`, `@morning`) with pluggable `http`, `script`, and `playwright` collectors plus local `ollama-worker` filtering/summarization for zero cloud token cost:
    - **Price Monitor (`price`):** Tracks price/stock changes (JSON, JSON-LD, meta tags, regex) and notifies only when hitting target price, percentage drop, or restock.
    - **Jobs Radar (`jobs`):** Filters RSS/Atom/JSON/HTML job boards against your stack keywords and deduplicates noise.
    - **GitHub & Releases Radar (`github`):** Watches repositories for new releases, PRs, issues, and security advisories/CVEs.
    - **Morning Briefing (`briefing`):** Consolidates daily tech/news feeds + last 24h Sentinel alerts into a direct TL;DR briefing (`/sentinel briefing`).
    - **Watchlist & Passive Group Radar (`/watch` + Natural Language + Web Dashboard `/dashboard`):** Manage product price targets, job stacks/topics, and scheduled website pipelines via chat commands (`/watch`), natural-language requests from Discord or WhatsApp "Message Yourself", or the embedded `/dashboard` UI (with user-friendly schedule presets). Silently observes WhatsApp groups (real-time webhook + Evolution history scan), public Telegram channels (`t.me/s/`), and Discord guild/followed announcement channels (including embed fields) without ever replying inside monitored groups.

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
| `GET` | `/dashboard` | UI Bearer (`AEGYS_API_SECRET`) | Embedded Web UI for WhatsApp groups (Evolution API), job stacks/topics, product prices & Cron jobs |
| `POST` | `/api/v1/notify` | `Bearer <AEGYS_API_SECRET>` | Send outbound notifications (`platform`, `recipient`, `text`) |
| `GET` | `/api/v1/watch` | `Bearer <AEGYS_API_SECRET>` | List Watchlist rules (jobs/prices), watched groups/channels, and Evolution Manager link |
| `GET` | `/api/v1/watch/whatsapp/groups` | `Bearer <AEGYS_API_SECRET>` | Fetch live WhatsApp groups from Evolution API v2 |
| `POST` | `/api/v1/watch/rules` | `Bearer <AEGYS_API_SECRET>` | Create/update product price or job stack/topic watch rules |
| `POST` | `/api/v1/watch/sources` | `Bearer <AEGYS_API_SECRET>` | Enable/focus a WhatsApp group, Discord channel, or Telegram channel (`focus: job \| price \| all`) |
| `POST` | `/api/v1/watch/scan` | `Bearer <AEGYS_API_SECRET>` | Scan recent messages in watched WhatsApp groups & public Telegram channels |
| `GET` | `/api/v1/sentinel/jobs` | `Bearer <AEGYS_API_SECRET>` | List scheduled Sentinel pipelines and last/next run status |
| `POST` | `/api/v1/sentinel/jobs` | `Bearer <AEGYS_API_SECRET>` | Create or update custom scheduled website/feed/GitHub/briefing Cron pipelines |
| `PATCH` | `/api/v1/sentinel/jobs/{id}` | `Bearer <AEGYS_API_SECRET>` | Pause or resume a scheduled Sentinel pipeline (`{"enabled": true\|false}`) |
| `DELETE` | `/api/v1/sentinel/jobs/{id}` | `Bearer <AEGYS_API_SECRET>` | Remove a dynamically created Sentinel pipeline |
| `POST` | `/api/v1/sentinel/run/{id}` | `Bearer <AEGYS_API_SECRET>` | Trigger a Sentinel pipeline on demand (also usable from external Cron/Gateway) |
| `GET` | `/api/v1/sentinel/briefing` | `Bearer <AEGYS_API_SECRET>` | Fetch latest consolidated Morning Briefing (`?refresh=true` to regenerate) |
| `POST` | `/webhooks/whatsapp` | `X-Webhook-Secret` (optional) | Inbound WhatsApp webhook for Evolution API v2 or generic driver |
| `POST` | `/webhooks/telegram` | `X-Telegram-Bot-Api-Secret-Token` | Inbound Telegram webhook (when `TELEGRAM_MODE=webhook`) |
| `POST` | `/api/v1/dev/simulate` | Enabled when `ENABLE_MOCK=true` | Simulate inbound messages and inspect formatted channel output |

---

## Contributing

We welcome contributions! See [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines on adding new channel adapters, WhatsApp providers, AI backends, or Fast-Path commands.

## License

Released under the [MIT License](LICENSE).
