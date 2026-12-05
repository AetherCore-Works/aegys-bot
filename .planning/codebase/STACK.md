---
last_mapped_commit: 23c7e4b6374c02edfdfd35128e13645064c29aa5
last_mapped_at: 2026-12-04
---
# Technology Stack

**Analysis Date:** 2026-12-04

## Languages

**Primary:**
- Go 1.24 - All application code: entrypoint `cmd/aegys/main.go`, all packages under `internal/`
- Module path: `github.com/AetherCore-Works/aegys-bot` (declared in `go.mod`)

**Secondary:**
- Bash - Deployment script `scripts/deploy-rpi.sh` (rsync + ssh + `docker compose`)
- YAML - Docker Compose (`compose.yaml`, `compose.sandbox.yaml`), CI (`.github/workflows/ci.yml`)
- JSON - Command catalog and UTCP manuals in `config/` (`config/commands.example.json`, `config/utcp-*.json`, `config/homeassistant.entities.example.json`)

## Runtime

**Environment:**
- Go toolchain 1.24 (CI uses `actions/setup-go@v5` with `go-version: "1.24"`, see `.github/workflows/ci.yml`)
- Compiled to a static binary: `CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /out/aegys ./cmd/aegys` (`Dockerfile`)
- Container runtime: `alpine:3.21` final image, runs as non-root user `aegys` (UID 1000), exposes port 8090

**Package Manager:**
- Go modules
- Lockfile: present (`go.sum`)
- Direct dependency count: 1 (`github.com/coder/websocket v1.8.13`)

## Frameworks

**Core:**
- Go standard library `net/http` - HTTP server using `http.ServeMux` method-pattern routing (`GET /healthz`, `POST /webhooks/...`), see `internal/server/server.go`
- Go standard library `encoding/json`, `crypto/hmac`, `crypto/sha256`, `crypto/subtle`, `crypto/rand`, `mime/multipart`, `os/signal` - No third-party web or CLI frameworks

**Testing:**
- Go `testing` package with `net/http/httptest` for handler and client tests (`*_test.go` in `internal/**`)
- Race detector and coverage run in CI: `go test -race -cover ./...`

**Build/Dev:**
- `go vet ./...` - static checks (CI and `scripts/deploy-rpi.sh`)
- `go mod verify` - dependency integrity check (CI)
- Docker multi-stage build (`Dockerfile`)
- Gitleaks 8.24.2 - secret/PII scanning in CI (`.github/workflows/ci.yml`, job `secrets-scan`)

## Key Dependencies

**Critical:**
- `github.com/coder/websocket` v1.8.13 - The only third-party module. Used for the Discord Gateway WebSocket connection in `internal/channels/discord/discord.go` (`wss://gateway.discord.gg/?v=10&encoding=json`). Hashes pinned in `go.sum`.

**Infrastructure:**
- No ORM, no database driver, no message-queue client, no SDK libraries. All third-party services are called with raw `net/http` requests and hand-written JSON structs.
- Session persistence is a local JSON file (`AEGYS_SESSION_STORE_PATH`, default written under `data/`), implemented in `internal/router/session_store.go`.

## Configuration

**Environment:**
- Configuration is loaded from environment variables in `internal/config/config.go` (helpers `envOr`, `boolEnv`, `os.Getenv`).
- A `.env` file is loaded via Docker Compose `env_file: .env` (`compose.yaml`). Template: `.env.example` (variable names only; do not copy values from a real `.env`).
- Key config groups (names only):
  - Core: `AEGYS_HOST`, `AEGYS_PORT`, `AEGYS_BOT_NAME`, `AEGYS_API_SECRET`, `AEGYS_COMMANDS_FILE`, `AEGYS_SESSION_STORE_PATH`, `ENABLE_MOCK`, `AI_SYSTEM_PROMPT`, `DM_ONLY`, `ADMIN_USER_IDS`, `ALLOWED_USER_IDS`
  - AI backend: `AI_BACKEND` (`mock` | `agy-gateway` | `ollama` | `openai`), `AGY_GATEWAY_URL`, `AGY_GATEWAY_SECRET`, `OLLAMA_URL`, `OLLAMA_MODEL`, `OPENAI_BASE_URL`, `OPENAI_API_KEY`, `OPENAI_MODEL`
  - Channels: `ENABLE_DISCORD`, `DISCORD_BOT_TOKEN`, `DISCORD_APP_ID`, `DISCORD_DEV_GUILD_ID`, `ENABLE_TELEGRAM`, `TELEGRAM_BOT_TOKEN`, `TELEGRAM_MODE` (default `polling`), `TELEGRAM_WEBHOOK_SECRET`, `ENABLE_WHATSAPP`, `WHATSAPP_PROVIDER` (default `evolution`), `WHATSAPP_WEBHOOK_SECRET`, `EVOLUTION_API_URL`, `EVOLUTION_INSTANCE`, `EVOLUTION_API_KEY`, `WHATSAPP_GENERIC_SEND_URL`, `WHATSAPP_GENERIC_AUTH_TOKEN`
  - Feature modules: `DISBOX_URL`, `DISBOX_API_TOKEN`, `ENABLE_DEVHUB`, `DEVHUB_GITHUB_WEBHOOK_SECRET`, `DEVHUB_GITHUB_TOKEN`, `DEVHUB_NOTIFY_TARGETS`, `ENABLE_UTCP`, `UTCP_MANUALS_DIR`, `PLANE_URL`, `PLANE_WORKSPACE_SLUG`, `PLANE_API_KEY`, `HOMEASSISTANT_URL`, `HOMEASSISTANT_TOKEN`, `HOMEASSISTANT_ENTITIES_FILE`
- Defaults in code: `AI_BACKEND=mock`, `AGY_GATEWAY_URL=http://127.0.0.1:8088`, `OLLAMA_URL=http://127.0.0.1:11434`, `OLLAMA_MODEL=qwen3:8b`, `TELEGRAM_MODE=polling`, `WHATSAPP_PROVIDER=evolution`

**Build:**
- `go.mod`, `go.sum` - module definition and checksums
- `Dockerfile` - multi-stage build (golang:1.24-alpine builder, alpine:3.21 runtime)
- `compose.yaml` - production-style service `aegys-bot` (port `${AEGYS_PORT:-8090}:8090`, healthcheck on `/healthz`, volumes `./config` read-only and `./data`)
- `compose.sandbox.yaml` - hardened sandbox service `aegys-sandbox` (read-only root, `cap_drop: ALL`, `no-new-privileges`, internal bridge network, mock AI backend)
- `.ai-jail.example` - example sandbox configuration

## Platform Requirements

**Development:**
- Go 1.24+
- Optional: Docker and Docker Compose for container runs
- Optional: a local Ollama server (default `http://127.0.0.1:11434`) when `AI_BACKEND=ollama`
- Windows, Linux, or macOS for development (the code uses only portable standard library calls)

**Production:**
- Linux host, typically a Raspberry Pi reached over SSH (`RPI_HOST`, default `rpi`); deploy target path `/opt/stacks/aegys-bot` (`scripts/deploy-rpi.sh`)
- Docker with Compose v2 (`docker compose up -d --build`)
- Port 8090 inside the container (host port set by `AEGYS_PORT`, deploy script defaults to 8091)
- Outbound HTTPS to Discord, Telegram, GitHub, and OpenAI as enabled; optional host access via `host.docker.internal` (`compose.yaml` `extra_hosts`)

---

*Stack analysis: 2026-12-04*
