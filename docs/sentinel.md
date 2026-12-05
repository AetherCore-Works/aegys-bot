# Sentinel Monitoring, Passive Watchlist & Manager Dashboard

> Scheduled monitoring pipelines (`price`, `jobs`, `github`, `briefing`), passive multi-channel Watchlist radar (`/watch` + natural language), and the embedded `/dashboard` Web UI powered by local `ollama-worker` summarization.

---

## Architecture Overview

Sentinel runs inside Aegys Bot as an optional background engine (`ENABLE_SENTINEL=true`) with four layers:

1. **Scheduler (`internal/sentinel/schedule.go`, `engine.go`):** Evaluates 5-field cron expressions and macros (`@every`, `@hourly`, `@daily`, `@morning`) on a configurable tick (`SENTINEL_TICK_SECONDS`, default `30s`) and persists deduplication state atomically in `SENTINEL_STATE_FILE`.
2. **Collectors (`internal/sentinel/collector.go`, `ssrf.go`):**
   - `http`: Default pure-Go HTTP collector with mandatory SSRF protection (blocks loopback, RFC1918 LAN, CGNAT, link-local/cloud metadata `169.254.169.254`, IPv4-mapped IPv6, DNS rebinding, and redirects to private hosts).
   - `script` / `playwright`: Opt-in local command/browser execution (`SENTINEL_ALLOW_SCRIPTS=true`), disabled by default.
3. **Local Summarizer (`internal/ollama/worker.go`, `internal/sentinel/ollama_worker.go`):** Uses the shared `internal/ollama` client (`SENTINEL_AI_MODE=ollama`) to filter and condense alerts locally at zero cloud token cost, with deterministic fallback (`none`) or active backend (`backend`).
4. **Passive Watchlist & Multi-Channel Radar (`internal/sentinel/watch.go`, `internal/router/natural_watch.go`):**
   - Silently observes configured WhatsApp groups (Evolution API v2 webhooks + history scan), Discord guild/followed announcement channels (including embed fields), and public Telegram channels (`t.me/s/<channel>`) without ever replying inside monitored groups.
   - Delivers matched product price drops or stack/topic job offers directly to your private `SENTINEL_NOTIFY_TARGETS`.

---

## Chat Commands & Natural Language

All Sentinel and Watchlist management commands require the `admin` role.

### Scheduled Pipelines (`/sentinel`)

| Command | Description |
| :--- | :--- |
| `/sentinel list` | List configured scheduled pipelines, schedules, and last/next run status |
| `/sentinel status` | Check Sentinel engine and local `ollama-worker` health |
| `/sentinel run <job-id>` | Trigger a specific pipeline immediately |
| `/sentinel briefing [now]` | Show latest Morning Briefing (`now` forces an immediate refresh) |

### Watchlist & Passive Radar (`/watch`)

| Command | Description |
| :--- | :--- |
| `/watch list` | Show active product price targets, job radars, and monitored groups/channels |
| `/watch groups` | List WhatsApp groups discovered via Evolution API v2 |
| `/watch servers` | List Discord servers and channels accessible to the bot |
| `/watch price "<product>" <max_price> [exclude:a,b]` | Track a product up to a target price |
| `/watch job "<name>" <stack,csv> [topics:a,b] [exclude:c,d] [remote]` | Track job postings matching stack keywords and optional topics |
| `/watch source add <whatsapp\|discord\|telegram\|telegram-public> <target> ["Name"] [focus:all\|job\|price]` | Start silently monitoring a group or channel |
| `/watch source del <id>` | Stop monitoring a group or channel |
| `/watch scan [notify]` | Scan recent messages across watched WhatsApp/Discord/Telegram sources |
| `/watch del <id>` | Delete a Watchlist price or job rule |

### Natural-Language Watch Requests

Authorized admins can create Watchlist rules and register sources conversationally in **Discord DMs**, **WhatsApp self-chat ("Message Yourself")**, or opted-in group `@mention` chats (e.g., *"no servidor Ofertas no canal placa-video procure RTX 4070 por ate 3800"*). The interpreter resolves Discord server/channel names, WhatsApp group names, Telegram `@channels`, and public URLs, persists the rule + source, and surfaces them immediately in `/dashboard`.

---

## Environment Variables (`.env`)

| Variable | Default | Description |
| :--- | :--- | :--- |
| `ENABLE_SENTINEL` | `false` | Enable the Sentinel scheduler, Watchlist radar, and `/dashboard` data APIs |
| `SENTINEL_CONFIG_FILE` | `config/sentinel.example.json` | JSON file defining scheduled pipelines (use `config/sentinel.local.json` for private rules; gitignored) |
| `SENTINEL_STATE_FILE` | `data/sentinel-state.json` | Atomic JSON state file storing deduplication IDs, Watchlist rules/sources, and dynamic jobs |
| `SENTINEL_NOTIFY_TARGETS` | *(empty)* | Comma-separated alert destinations (`discord:111111111111111111,whatsapp:5500999990000`) |
| `SENTINEL_AI_MODE` | `ollama` | Summarization worker: `ollama`, `none` (deterministic), or `backend` |
| `SENTINEL_OLLAMA_URL` | `OLLAMA_URL` (`http://127.0.0.1:11434`) | Local Ollama endpoint for zero-cloud-cost summarization |
| `SENTINEL_OLLAMA_MODEL` | `OLLAMA_MODEL` (`qwen3:8b`) | Ollama model tag |
| `SENTINEL_TICK_SECONDS` | `30` | Scheduler evaluation interval in seconds |
| `SENTINEL_ALLOW_PRIVATE_URLS` | `false` | Opt-in override to allow HTTP/Playwright collection against trusted private/LAN hosts |
| `SENTINEL_ALLOW_SCRIPTS` | `false` | Opt-in execution for `script` and `playwright` collectors (keep `false` unless configs are strictly trusted) |
| `SENTINEL_ALLOWED_SCRIPT_COMMANDS` | *(empty)* | Optional comma-separated allowlist of permitted executable names/paths when `SENTINEL_ALLOW_SCRIPTS=true` |
| `SENTINEL_PLAYWRIGHT_BIN` | `node` | Executable used by the `playwright` collector |
| `SENTINEL_PLAYWRIGHT_SCRIPT` | `scripts/sentinel-playwright.mjs` | Helper script path for Playwright scraping (host-side only; see Docker limitations below) |
| `GITHUB_TOKEN` | *(empty)* | Optional GitHub PAT for higher API rate limits and private repository monitoring |
| `ALLOW_GROUP_MENTIONS` | `false` when `DM_ONLY=true` | Opt-in RBAC toggle allowing authorized users to invoke the bot via `@mention` in groups/servers |

---

## REST API & Embedded Web Dashboard

All `/api/v1/sentinel/*` and `/api/v1/watch/*` routes require `Authorization: Bearer <AEGYS_API_SECRET>` verified in constant time.

| Method | Path | Description |
| :--- | :--- | :--- |
| `GET` | `/dashboard` | Embedded Manager Web UI (authenticates API requests in-browser with `AEGYS_API_SECRET`) |
| `GET` | `/api/v1/watch` | List Watchlist rules, monitored sources, scheduled jobs, worker status, and Evolution Manager URL |
| `GET` | `/api/v1/watch/whatsapp/groups` | Fetch live WhatsApp groups from Evolution API v2 |
| `POST` | `/api/v1/watch/rules` | Create or update a product `price` or `job` Watchlist rule |
| `DELETE` | `/api/v1/watch/rules/{id}` | Remove a Watchlist rule by ID |
| `POST` | `/api/v1/watch/sources` | Add/update a monitored WhatsApp, Discord, or Telegram source (`focus`: `all` \| `job` \| `price`) |
| `DELETE` | `/api/v1/watch/sources/{id}` | Remove a monitored source by ID |
| `POST` | `/api/v1/watch/scan` | Run an on-demand history scan across watched sources (`{"notify": true\|false}`) |
| `GET` | `/api/v1/sentinel/jobs` | List scheduled Sentinel pipelines and status |
| `POST` | `/api/v1/sentinel/jobs` | Create or update a dynamic scheduled pipeline |
| `PATCH` | `/api/v1/sentinel/jobs/{id}` | Pause or resume a scheduled pipeline (`{"enabled": true\|false}`) |
| `DELETE` | `/api/v1/sentinel/jobs/{id}` | Delete a dynamically created pipeline |
| `POST` | `/api/v1/sentinel/run/{id}` | Trigger a scheduled pipeline immediately (`{"notify": true\|false}`) |
| `GET` | `/api/v1/sentinel/briefing` | Fetch cached Morning Briefing (`?refresh=true` to regenerate) |

---

## Security Considerations & Guardrails

1. **Secure-by-Default Group Mentions (`ALLOW_GROUP_MENTIONS`):**
   - When `DM_ONLY=true`, `ALLOW_GROUP_MENTIONS` defaults to `false` both in `config.Load` and `rbac.New`. Authorized admins/users can only invoke the bot via `@mention` inside servers/groups if the operator explicitly sets `ALLOW_GROUP_MENTIONS=true`.
   - Passive Watchlist observation remains silent and read-only regardless of `ALLOW_GROUP_MENTIONS`.
2. **SSRF Protection on HTTP & Playwright Collectors:**
   - By default (`SENTINEL_ALLOW_PRIVATE_URLS=false`), `internal/sentinel/ssrf.go` blocks non-`http`/`https` schemes, embedded URL credentials, `localhost`, `*.local`, `*.internal`, `host.docker.internal`, cloud metadata (`169.254.169.254`, `metadata.google.internal`), RFC1918 private networks, CGNAT (`100.64.0.0/10`), and IPv4-mapped IPv6 addresses both before request creation, across redirects, and at dial time (mitigating DNS rebinding). Ambient `HTTP_PROXY` is disabled on the hardened transport.
   - Only enable `SENTINEL_ALLOW_PRIVATE_URLS=true` if you intentionally monitor trusted internal homelab endpoints.
3. **Arbitrary Command Execution Risk (`SENTINEL_ALLOW_SCRIPTS=true`):**
   - Enabling `SENTINEL_ALLOW_SCRIPTS=true` allows configured Sentinel jobs to spawn local OS commands (`script` / `playwright` collectors). Keep it `false` in untrusted or multi-tenant deployments.
   - When enabled, Aegys enforces:
     - Shell metacharacter and path traversal (`..`) rejection on command names.
     - Blocking of interactive shell binaries (`sh`, `bash`, `cmd`, `powershell`, `pwsh`) unless explicitly listed in `SENTINEL_ALLOWED_SCRIPT_COMMANDS`.
     - Explicit command allowlisting whenever `SENTINEL_ALLOWED_SCRIPT_COMMANDS` is set.
     - Environment sanitization stripping Aegys secrets and channel tokens (`*SECRET*`, `*TOKEN*`, `*API_KEY*`, `DISCORD_*`, `TELEGRAM_*`, `EVOLUTION_API_KEY`, `AGY_GATEWAY_*`, `GITHUB_TOKEN`, etc.) from child processes.
     - Bounded stdout (`5 MiB`), stderr (`16 KiB`), and execution timeouts (`30s` default for scripts, `45s` for Playwright).

---

## Docker & Playwright Limitations

The official [Dockerfile](../Dockerfile) stays **pure Go + minimal `alpine:3.24`** (see [ADR-0003](adr/0003-pure-go-zero-cgo-and-zero-token-sandbox.md)):

- It **does NOT install Node.js, Chromium, or Playwright**, and **does NOT copy `scripts/sentinel-playwright.mjs`** into the container image.
- Inside Docker, use the default `http` collector (which handles JSON APIs, RSS/Atom feeds, GitHub APIs, JSON-LD, meta tags, and static HTML pages at minimal RAM/CPU).
- If a specific site strictly requires JS rendering via Playwright (`collector: "playwright"`), either:
  1. Run Aegys directly on the host with Node.js + Playwright installed and `SENTINEL_ALLOW_SCRIPTS=true`, or
  2. Build a custom sidecar/derived image that installs Playwright and mounts `scripts/sentinel-playwright.mjs`.
