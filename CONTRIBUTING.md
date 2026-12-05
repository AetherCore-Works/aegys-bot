# Contributing to Aegys Bot

Thanks for contributing to **Aegys Bot**! This project is designed to stay clean, modular, and easy to run locally without requiring external infrastructure or private credentials.

## Development Setup

Requirements: **Go 1.26+**.

```bash
git clone https://github.com/AetherCore-Works/aegys-bot.git
cd aegys-bot

# Run the test suite with race detector
go test -race ./...

# Try the interactive CLI sandbox (no API keys required)
go run ./cmd/aegys --dev-cli
```

### Running the tests without a local Go install

Docker with Compose v2 is the only requirement.

```bash
docker compose -f compose.test.yaml run --rm test
```

This runs `go test -race -cover ./...` in the official `golang:1.26` image, the same command CI runs, and works the same from PowerShell, cmd, Git Bash, Linux and macOS shells.

Any command can follow the service name to override the default, so contributors without Go can also run the other checks CI runs:

```bash
docker compose -f compose.test.yaml run --rm test go vet ./...
docker compose -f compose.test.yaml run --rm test go build ./...
```

The second command compiles every package (`GOFLAGS=-buildvcs=false` in the service is what lets it build from the bind mount), and `docker build .` remains the way to produce the static release binary through the Dockerfile. The first run downloads the image and the Go modules, and later runs reuse the named volumes `go-mod-cache` and `go-build-cache`. `docker compose -f compose.test.yaml down -v` removes those cache volumes. `CGO_ENABLED=1` in the test service is there only because the race detector needs cgo, while the release binary is still built with `CGO_ENABLED=0` (Dockerfile and the CI build step), so the product stays CGO-free.

## Project Layout & Docs

See the authoritative **Repository Map** in [AGENTS.md](AGENTS.md) and the full documentation/ADR catalog in [docs/INDEX.md](docs/INDEX.md).

## How to Extend Aegys

1. **Add a WhatsApp Provider:** Implement `whatsapp.Provider` in `internal/channels/whatsapp/` and wire it in `NewProviderFromConfig`.
2. **Add an AI Backend:** Implement `backend.AIBackend` (and optionally `backend.OpsBackend`) in `internal/backend/`.
3. **Add a Custom Command:** Add entries to `config/commands.example.json` (or your local `AEGYS_COMMANDS_FILE`) without modifying Go code.

## Privacy & Security Rules

- **Never commit secrets or personal data:** No `.env` files, API tokens, real phone numbers, real Discord/Telegram user IDs, personal hostnames, or real LAN/MAC addresses.
- Use RFC 5737 documentation IPs (`192.0.2.x`), placeholder phone numbers (`5500999990000`), and dummy IDs (`111111111111111111`) in tests and documentation.
- CI runs `gitleaks` on every PR alongside `go vet` and `go test -race ./...`.

## Pull Request Workflow

1. Create a feature branch from `main` (`feat/...`, `fix/...`, `docs/...`).
2. Keep commit messages and PR descriptions in English.
3. Ensure `go vet ./...` and `go test -race ./...` pass before opening a PR, either with a local Go toolchain or with the container commands above.

## Safe Sandboxing (`ai-jail` + `compose.sandbox.yaml`)

When testing AI coding agents or untrusted prompts locally without risking host credentials:

- **Agent-level OS sandbox ([`akitaonrails/ai-jail`](https://github.com/akitaonrails/ai-jail)):** Copy `.ai-jail.example` to `.ai-jail` (or pass `--config .ai-jail.example`) to isolate your coding agent inside this repository using Linux Bubblewrap (or macOS sandbox-exec) with `~/.ssh`, `~/.aws`, and `.env*` hidden.
- **Runtime container sandbox (`compose.sandbox.yaml`):** Runs Aegys in `AI_BACKEND=mock` mode with `read_only: true`, `cap_drop: [ALL]`, `no-new-privileges:true`, `internal: true` network, and no production `.env`:
  ```bash
  docker compose -f compose.sandbox.yaml up --build
  ```
