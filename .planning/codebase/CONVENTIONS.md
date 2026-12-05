---
last_mapped_commit: 23c7e4b6374c02edfdfd35128e13645064c29aa5
last_mapped_at: 2026-12-04
---
# Coding Conventions

**Analysis Date:** 2026-12-04

## Naming Patterns

**Files:**
- Lowercase, single-word or underscore-separated names: `router.go`, `session_store.go`, `custom_commands.go`, `generic_webhook.go`, `agygateway.go` (mixed: follow the existing name, do not rename).
- Tests are co-located and named `<package>_test.go` or `<topic>_test.go`: `internal/router/router_test.go`, `internal/channels/telegram/telegram_test.go`.
- Each channel adapter lives in its own directory under `internal/channels/<name>/` with a single main file named after the adapter (`discord.go`, `telegram.go`) plus helpers (`evolution.go`, `generic_webhook.go`, `provider.go` in `internal/channels/whatsapp/`).

**Packages:**
- Lowercase, single word, no underscores: `rbac`, `router`, `backend`, `homeassistant`, `utcp`, `devhub`, `disbox`, `format`.
- Package name matches the directory name. Internal packages only; everything is under `internal/` except the entrypoint `cmd/aegys/main.go` (package `main`).

**Functions:**
- Exported constructors use `New` or `New<Type>`: `router.New` (`internal/router/router.go`), `backend.NewMock()` (`internal/backend/mock.go`), `backend.NewAgyGateway(...)`, `channels.NewRegistry()`, `telegram.NewAdapter(...)`, `homeassistant.LoadCatalog(...)`.
- Config-from-env factory: `backend.NewFromConfig(cfg)` in `internal/backend/backend.go`.
- Unexported handler methods on `Router` are prefixed by intent: `handleStatus`, `handleTasks`, `handleRunTask`, `handleToggleTask`, `handleTaskLog` (see `internal/router/router.go`).
- Slash commands map to `handle<Verb><Noun>` methods; the dispatch is a `switch cmd` inside `Router.Handle`.
- Boolean-returning predicates follow Go idiom, e.g. `Resolve(...) (Entity, bool)`, `ParseWebhook(...) (msg, ok bool, err error)`.

**Variables:**
- Short local names are idiomatic: `r` for receivers (`func (r *Router)`, `func (g *Guard)`, `func (m *Mock)`), `ctx` for contexts, `err` for errors, `cfg` for `config.Settings`, `msg` for `InboundMessage`, `res` for responses in tests.
- Receivers are one or two letters and consistent within a type. Do not mix receiver names across methods of the same type.
- Package-level regex and lookup tables use `Pattern` / `Replacer` suffixes: `intPattern` (`internal/homeassistant/intent.go`), `pathParamPattern` (`internal/utcp/executor.go`), `envVarPattern` (`internal/utcp/manual.go`), `accentReplacer` (`internal/homeassistant/catalog.go`).
- Constants for limits use a `max` prefix: `maxOutboxDownloadBytes` (`internal/backend/agygateway.go`), `maxResponseBytes` (`internal/utcp/executor.go`).

**Types:**
- Exported structs for wire/domain data carry JSON tags in snake_case: `TaskInfo` (`internal/backend/backend.go`), `ActionButton` (`internal/router/router.go`), `Response` (`internal/router/router.go`).
- Interfaces are named by capability with an `-er`-style or domain suffix: `AIBackend`, `OpsBackend`, `TaskManagerBackend`, `EvolutionBackend`, `OutboxBackend`, `CockpitBackend` (`internal/backend/backend.go`); `Sender`, `FileSender` (`internal/channels/channel.go`); `Provider`, `MediaProvider` (`internal/channels/whatsapp/provider.go`); `DisboxClient`, `DevHubClient` (`internal/router/router.go`).
- Optional capabilities are expressed as **separate small interfaces** that a backend may also implement, and are type-asserted at the call site. Do not add optional methods to the core `AIBackend` interface.
- Enum-like types are named string-free integers with `iota` and a `String()` method: `rbac.Role` with `RoleDenied`, `RoleUser`, `RoleAdmin` (`internal/rbac/rbac.go`).
- Acronyms are upper-cased per Go convention: `APISecret`, `URL`, `ID`, `HTTP`. Config fields in `Settings` mirror env var names in CamelCase (`DiscordBotToken` <- `DISCORD_BOT_TOKEN`).

**Constants and env vars:**
- Environment variables are `UPPER_SNAKE_CASE`, read only in `internal/config/config.go`. Channel and backend packages receive values through structs or constructor arguments; they do not call `os.Getenv` directly.
- Default values are supplied inline through `envOr("NAME", "default")` and `boolEnv("NAME", false)` helpers in `internal/config/config.go`.

## Code Style

**Formatting:**
- Standard `gofmt` / tabs for indentation. Formatting is not enforced by CI (`.github/workflows/ci.yml` runs only `go mod verify`, `go vet`, `go test -race -cover`, a build, and gitleaks).
- Drift exists. Example of non-gofmt struct alignment: `internal/rbac/rbac.go` (`admins  map[...]` and `dmOnly  bool` have extra padding) and `internal/config/config.go` (`AgyGatewaySecret string` is not column-aligned with its block). When editing these blocks, run `gofmt -w` on the file rather than hand-aligning.
- Long single-line composite literals and `fmt.Sprintf` calls are common; no hard line-length limit is enforced.

**Linting:**
- No `.golangci.yml` or other lint config is present in the repository. The only static check in CI is `go vet ./...`.
- Keep code `go vet`-clean; CI fails on vet findings.

**Secrets and personal data (project rule, from `CONTRIBUTING.md`):**
- Never commit secrets, real phone numbers, real Discord/Telegram IDs, or LAN addresses. Use placeholders: RFC 5737 IPs (`192.0.2.x`), phone `5500999990000`, IDs `111111111111111111`.
- Tests and docs must follow the same placeholder rules. CI runs gitleaks on every PR.

## Import Organization

**Order:**
1. Standard library (single block, alphabetically sorted).
2. Blank line.
3. Module-internal imports `github.com/AetherCore-Works/aegys-bot/internal/...` (single block, alphabetically sorted).
4. Third-party imports only where used (`github.com/coder/websocket` is used by the Discord adapter, `internal/channels/discord/discord.go`).

Example from `internal/router/router.go`:
```go
import (
	"context"
	"crypto/rand"
	"encoding/hex"
	...
	"time"

	"github.com/AetherCore-Works/aegys-bot/internal/backend"
	"github.com/AetherCore-Works/aegys-bot/internal/disbox"
	...
)
```

**Path Aliases:**
- Not used. Import the full module path. Aliasing is reserved for name collisions only.

## Error Handling

**Creating errors:**
- Use `fmt.Errorf` with a lowercase, prefix-scoped message that names the subsystem and the operation: `fmt.Errorf("agy-gateway %s %s failed (%d): %s", ...)` (`internal/backend/agygateway.go`), `fmt.Errorf("task %q not found", taskID)` (`internal/backend/mock.go`), `fmt.Errorf("unsupported AI_BACKEND %q (supported: mock, agy-gateway, ollama, openai)", ...)` (`internal/backend/backend.go`).
- Use `%q` for user-supplied identifiers and filenames; `%s` for error strings from remote bodies after `strings.TrimSpace`.
- Use `errors.New` only for fixed strings with no formatting.

**Wrapping:**
- Wrap with `%w` when the caller may need to inspect the cause: `fmt.Errorf("parse entities catalog %s: %w", p, err)` (`internal/homeassistant/catalog.go`), `fmt.Errorf("utcp %s: %w", bt.tool.Name, err)` (`internal/utcp/executor.go`).
- Current code wraps with `%w` in only a handful of places (about 12 occurrences across `internal/`). Prefer `%w` for new code that wraps a lower-level error; use `%v` only when the cause is intentionally hidden (for example, when formatting a remote response body).
- There are no exported sentinel errors (`var Err... = errors.New`) in `internal/`. Callers branch on return values and `ok` booleans, not on `errors.Is`. Do not introduce sentinels without a caller that needs them.

**Handling at the boundary:**
- Errors from channel adapters and background loops are logged with `log.Printf` and do not crash the process: e.g. `log.Printf("[discord] reply error: %v", err)` (`internal/channels/discord/discord.go`).
- Fatal startup errors use `log.Fatalf("[aegys] ...: %v", err)` in `cmd/aegys/main.go`. Use `log.Fatalf` only in `main`.
- The Router never returns a Go `error` to channel adapters. `Router.Handle` returns a `Response` value with `Allowed`, `Path`, `Role`, and a user-facing `Text`. Failures from backends become user-visible text in the response, not Go errors.
- Best-effort side effects discard the error explicitly with `_ =` (11 occurrences outside tests, e.g. best-effort JSON encodes and writes). Keep this pattern for fire-and-forget calls; do not silently drop errors on paths that affect correctness.

**Remote response bodies:**
- Read error bodies with `io.ReadAll` and include `strings.TrimSpace(string(msg))` in the error text. Outbox downloads are size-capped (`maxOutboxDownloadBytes = 20 << 20` in `internal/backend/agygateway.go`); follow that pattern for any new unbounded read.

## Logging

**Framework:** Standard library `log` package. No structured logger is used (`slog` is not used anywhere in `internal/` or `cmd/`).

**Patterns:**
- Every log line starts with a bracketed subsystem tag: `[aegys]` (`cmd/aegys/main.go`), `[router]`, `[discord]`, `[telegram]`, `[whatsapp]`, `[devhub]`. Follow this for new log output.
- Use `log.Printf` for recoverable failures and warnings; `log.Fatalf` for startup failures in `main` only.
- Never log tokens, API keys, webhook secrets, or full user phone numbers. Log IDs only when needed for debugging and only at the subsystem level.

## Comments

**When to Comment:**
- Every exported type, function, and interface has a doc comment that starts with its name: `// Router implements ...`, `// AIBackend abstracts ...`, `// Mock is a zero-dependency local backend ...` (`internal/backend/mock.go`), `// Guard evaluates inbound sender permissions ...` (`internal/rbac/rbac.go`).
- Unexported helpers usually have no comment; add one when behavior is non-obvious (for example, the Telegram `@botname` suffix stripping in `Router.Handle`).
- Inline comments label phases of a function: `// Parse command prefix if present`, `// Deny unknown user`. Keep this style.

**JSDoc/TSDoc:** Not applicable. Go doc comments only.

## Function Design

**Size:**
- Large dispatch functions are accepted when they are a flat `switch` over commands (`Router.Handle` in `internal/router/router.go`). New commands should be added as a new `case` that delegates to a `handle<Verb><Noun>` method rather than inlining logic into the switch.

**Parameters:**
- Accept `ctx context.Context` as the first parameter for any I/O or backend call. All `Ask`, `Health`, `ListTasks`, `RunTask`, `Send`, and `SendFile` methods take a context first.
- Prefer request structs for multi-field inputs: `backend.AskRequest{Platform, UserID, ChatID, ConversationID, Prompt}`, `channels.FileAttachment{...}`, `router.InboundMessage{...}`.
- Use variadic or slice parameters for configuration lists, e.g. `rbac.New(adminIDs, allowedIDs []string, dmOnly bool)`.

**Return Values:**
- Return `(T, error)` for operations that can fail; return `(T, bool)` for lookups (`cat.Resolve(...)`).
- Return a result struct instead of many values when there are more than two outputs (`backend.AskResponse`, `homeassistant.Intent`).
- Named return values are not used in this codebase.

## Concurrency

- Shared mutable state is guarded by `sync.RWMutex` embedded as a named field (`mu sync.RWMutex` on `Router` and `channels.Registry`). Read with `RLock` in getters (`getHomeAssistant`, `getUTCP`, `Registry.Send`) and write with `Lock` in setters (`SetHomeAssistant`, `SetDevHub`, `SetDisbox`, `SetUTCP`).
- Follow the same getter/setter pattern for new optional clients attached to `Router`: a `SetX` method that takes the write lock, and a private `getX` returning under `RLock`.
- Pass `context.Context` for cancellation instead of goroutine-stop channels where possible.

## Module Design

**Exports:**
- Keep helper types unexported. Expose only the adapter constructor, its methods used by `cmd/aegys/main.go`, and the interface it satisfies.
- Adapters expose public fields that tests override, most often `BaseURL` (`telegram.Adapter`), `APIBase` (`discord.Adapter`), and `HTTPClient` / `Client` on backend clients. Keep this pattern so tests can point adapters at `httptest.Server`.

**Barrel Files:** Not used. Each package is imported directly by path.

**Dependency direction:**
- `cmd/aegys` wires everything. `internal/router` depends on `backend`, `rbac`, `disbox`, `homeassistant`, `utcp` through interfaces or concrete types as shown in `internal/router/router.go`. Channel adapters depend on `router` and `rbac`; `router` never imports a channel package.
- New integrations follow the `internal/disbox/`, `internal/devhub/`, `internal/homeassistant/` shape: a `client.go` with `Client` struct and `New...` constructor, an interface declared in `internal/router/router.go`, and optional wiring via `Router.Set<Name>(...)`.

---

*Convention analysis: 2026-12-04*
