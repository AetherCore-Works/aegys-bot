---
last_mapped_commit: 23c7e4b6374c02edfdfd35128e13645064c29aa5
last_mapped_at: 2026-12-04
---
# Testing Patterns

**Analysis Date:** 2026-12-04

## Test Framework

**Runner:**
- Go standard `testing` package. No third-party test framework.
- Go toolchain: 1.24 (`go.mod`, `module github.com/AetherCore-Works/aegys-bot`, `go 1.24`).
- Config: none. No test config file exists. Test behavior is controlled through the `go test` command line and CI in `.github/workflows/ci.yml`.

**Assertion Library:**
- None. Assertions are plain `if` checks followed by `t.Fatalf` or `t.Fatal` with formatted diagnostic output (see Test Structure).
- `t.Errorf` is not used in the current suite; assertions stop the test on first failure.

**Run Commands:**
```bash
go test -race ./...                 # Run all tests with the race detector (matches CONTRIBUTING.md and CI)
go test -race -cover ./...          # Run with coverage summary (matches CI)
go test -race ./internal/router/... # Run one package
go test -run TestHybridRouterRBACAndPaths ./internal/router/   # Run one test
go test -race -coverprofile=cover.out ./... && go tool cover -html=cover.out   # HTML coverage report
go vet ./...                        # Static check run in CI before tests
```

**Status in this environment:** The Go toolchain is not on `PATH` in the current Windows workspace. Tests cannot be executed locally here; the analysis in this document is static. CI on Ubuntu runs the commands above.

## Test File Organization

**Location:**
- Co-located with the code under test, in the same package directory (white-box tests). Test files use the same `package <name>` declaration as the implementation, not `<name>_test`, so unexported helpers can be exercised.
- Example: `internal/router/router_test.go` tests `internal/router/router.go` and `internal/router/session_store.go`.

**Naming:**
- File: `<area>_test.go`. Current files: `internal/backend/backend_test.go`, `internal/channels/discord/discord_test.go`, `internal/channels/telegram/telegram_test.go`, `internal/channels/whatsapp/whatsapp_test.go`, `internal/config/config_test.go`, `internal/devhub/github_test.go`, `internal/disbox/client_test.go`, `internal/format/format_test.go`, `internal/homeassistant/homeassistant_test.go`, `internal/rbac/rbac_test.go`, `internal/router/router_test.go`, `internal/server/server_test.go`, `internal/utcp/utcp_test.go`.
- Test functions: `Test<Area><Behavior>` in PascalCase, describing the scenario: `TestGuardRolesAndDMOnly`, `TestTelegramMarkdownFallbackOn400`, `TestRouterSessionPersistenceAcrossRestarts`, `TestRunProgressiveLoopTwoStageDiscovery`. There are about 42 test functions in total.
- No `Benchmark*`, `Fuzz*`, or `Example*` functions exist.
- Some tests bundle several related assertions into one function (for example `TestHybridRouterRBACAndPaths` covers denial, paths, and admin-only gating). Prefer adding a new scenario to an existing bundled test only when it shares setup; otherwise create a new `Test...` function.

**Structure:**
```
internal/<pkg>/
├── <pkg>.go or <topic>.go
└── <topic>_test.go        # same package name, co-located
```
Test data is written at runtime to `t.TempDir()`. The repository has no `testdata/` directories.

## Test Structure

**Suite Organization:**
Tests are flat top-level functions, not table-driven and not grouped with `t.Run`. A typical test builds the system under test, performs a call, then checks each expected outcome with an `if` and `t.Fatalf`. From `internal/router/router_test.go`:

```go
func TestHybridRouterRBACAndPaths(t *testing.T) {
	guard := rbac.New([]string{"mock:admin"}, []string{"mock:user"}, true)
	custom := []CustomCommand{
		{Name: "/briefing", Description: "Daily briefing", PromptTemplate: "Brief: {{input}}", AdminOnly: true},
	}
	r := New("Aegys", guard, backend.NewMock(), custom)
	ctx := context.Background()

	denied := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "intruder", ChatID: "c1", Text: "/ping", IsDM: true})
	if denied.Allowed || denied.Path != "denied" {
		t.Fatalf("expected denied response, got %+v", denied)
	}
	...
}
```

**Patterns:**
- **Setup:** Construct real objects directly in the test body with `New...` constructors and in-memory fakes. There are no `TestMain` functions and no shared suite setup.
- **Temp files:** `dir := t.TempDir()` then `os.WriteFile(filepath.Join(dir, name), content, 0o600)` (see `internal/config/config_test.go`, `internal/utcp/utcp_test.go`, and the `writeTempFile(t, dir, name, content)` helper in `internal/utcp/utcp_test.go`).
- **Environment:** Use `t.Setenv("NAME", value)` for env-dependent tests. `t.Setenv` restores the value automatically. `internal/config/config_test.go` also calls `os.Unsetenv` after `t.Setenv(...,"")` to ensure absence; follow that pattern when a variable must be truly unset.
- **Teardown:** `defer srv.Close()` after `httptest.NewServer`. `t.Cleanup` is not used in the current suite; prefer `t.TempDir()` and `defer` for teardown.
- **Helpers:** Mark helper functions with `t.Helper()` as the first statement (`testCatalog` in `internal/homeassistant/homeassistant_test.go`, `writeTempFile` in `internal/utcp/utcp_test.go`).
- **Assertions:** Use `t.Fatalf` with `%+v` for structs, `%q` for strings, `%v` for slices and errors. Assertions compare with `!=`, `strings.Contains`, or `len(...) != n`. Do not add an assertion library.
- **Error checks:** `if err != nil { t.Fatalf("Operation failed: %v", err) }` at the top of the test, then assertions on the result.

## Mocking

**Framework:** None. Mocks are hand-written in the test file or in production code.

**Layer 1: In-process fake backends (most common).**
- `backend.NewMock()` in `internal/backend/mock.go` is a production zero-dependency backend used by tests, the `--dev-cli` sandbox, and `AI_BACKEND=mock`. Use it as the default backend in router, server, and adapter tests.
- To add behavior for a test, embed the interface or the Mock and override only the methods under test. Example from `internal/router/router_test.go`:
```go
type fakeEvoBackend struct {
	backend.AIBackend
	lastRating     string
	lastCorrection string
	lastApproved   *bool
}

func (f *fakeEvoBackend) SubmitFeedback(_ context.Context, _ string, rating, correction string) (string, error) {
	f.lastRating = rating
	f.lastCorrection = correction
	...
}
```
- The same embedding pattern is used in `internal/server/server_test.go` (`fakeOutboxServerBackend` embeds `*backend.Mock`) and `internal/channels/telegram/telegram_test.go` (`slowMockBackend` embeds `*backend.Mock`).
- Naming: test doubles are prefixed `fake` (`fakeDevHubClient`, `fakeDisboxClient`, `fakeTaskManagerBackend`, `fakeOutboxBackend`) or describe the behavior (`longReplyBackend`, `slowMockBackend`). Keep the prefix for new fakes.
- Fakes record calls in exported-to-test struct fields (`lastRating`, `lastApproved`) and the test asserts on them afterward.

**Layer 2: `httptest` servers for every outbound HTTP integration.**
- Every HTTP client has a test server that replaces its base URL. The adapter or client exposes the URL as a public field: `adapter.BaseURL = srv.URL` (`internal/channels/telegram/telegram_test.go`), `adapter.APIBase = srv.URL` (`internal/channels/discord/discord_test.go`), and `NewAgyGateway(srv.URL, "tok-1")` (`internal/backend/backend_test.go`).
- Handlers switch on `r.URL.Path`, check `r.Header.Get("Authorization")`, and decode the request body into `map[string]any` or a small anonymous struct to assert what was sent.
- Unknown paths return `404` via `default:` in the handler switch. Auth failures return `401`. Follow this so tests fail explicitly on unexpected calls.

```go
srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer tok-1" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case "/api/health":
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}))
defer srv.Close()
```

**Layer 3: `httptest.NewRecorder` and `httptest.NewRequest` for HTTP handlers.**
- `internal/server/server_test.go` builds `srv := &Server{Cfg: cfg, Router: rt, Registry: reg}`, calls `srv.Routes()` to get the mux, and then `mux.ServeHTTP(rec, req)` with a recorder. Check `rec.Code` and decode `rec.Body`.
- Test secrets are literal test values: `APISecret: "super-secret"`. This is acceptable only because the value is a test fixture; keep to the placeholder rules in `CONTRIBUTING.md`.

**Layer 4: Channel registry.**
- `channels.NewRegistry()` plus `mock.NewAdapter()` (`internal/channels/mock/mock.go`) captures outbound messages in `mockCh.History`. Assert against `History` rather than against network calls.

**What to Mock:**
- External HTTP APIs (Telegram, Discord, Evolution, GitHub, Disbox, Home Assistant, AGY gateway, Ollama, OpenAI, UTCP manuals) via `httptest.Server`.
- AI backends via `backend.Mock` or an embedded fake that overrides a single method.
- Outbound channels via `channels/mock`.
- Filesystem input via `t.TempDir()`, not by mocking `os`.

**What NOT to Mock:**
- The router, RBAC guard, format package, catalog resolution, and session store. These are pure or in-memory and are exercised directly with real instances (`rbac.New(...)`, `router.New(...)`, `format.ForChannel(...)`).
- Environment loading. Use `config.Load(path)` with a real temp `.env` file (`internal/config/config_test.go`).
- JSON parsing. Use real `json.Unmarshal` into the production types, e.g. `var u Update; json.Unmarshal([]byte(...), &u)` (`internal/channels/telegram/telegram_test.go`).

## Fixtures and Factories

**Test Data:**
Inline string literals and small Go literals are the norm. JSON fixtures are written as backtick raw strings in the test body:
```go
content := `[
	{
		"entity_id": "light.bedroom",
		"name": "Bedroom Light",
		"domain": "light",
		"aliases": ["luz do quarto", "abajur"]
	}
]`
```
(`internal/homeassistant/homeassistant_test.go`, `testCatalog` helper.)

Use realistic-looking but placeholder identifiers:
- Discord user/channel IDs: `111111111111111111`, `111111111111111111`-style snowflakes.
- Telegram IDs: `222222222`.
- WhatsApp numbers: `5500999990000`, JIDs `5500999990000@s.whatsapp.net`.
- Test API tokens: `test-tok`, `tok-1`, `ha-tok`, `fake-token`, `secret-key`.
- IPs and hosts: RFC 5737 / `example.com`.

**Location:**
- No shared fixtures directory. Each test file defines its own helper such as `testCatalog`, `writeTempFile`, or `newTestRouter`-style setup inline.
- Do not create `testdata/` unless a fixture is large enough to need it; if you do, place it next to the test file.

## Coverage

**Requirements:** None enforced. CI runs `go test -race -cover ./...` and prints the summary; there is no coverage threshold gate.

**View Coverage:**
```bash
go test -race -cover ./...
go test -race -coverprofile=cover.out ./... && go tool cover -func=cover.out
```

**Coverage gaps (static observations):**
- `cmd/aegys/main.go` has no test file. The `--dev-cli` path and startup wiring are untested.
- `internal/channels/whatsapp/generic_webhook.go` is exercised through `TestWhatsAppProvidersSendMedia` (send path only, via `NewGenericWebhookProvider`).
- `internal/backend/ollama.go` and `internal/backend/openai.go` share a single test (`TestOllamaAndOpenAIBackends`). Error and timeout branches are not individually tested.
- `internal/router/session_store.go` persistence is covered only indirectly by `TestRouterSessionPersistenceAcrossRestarts`.
- Only three `time.Sleep` calls exist in the test suite; timing-dependent behavior (Telegram typing indicators, Discord deferred replies) relies on short waits rather than synchronization primitives.

## Test Types

**Unit Tests:**
- Most tests. Pure functions and in-memory objects: `rbac` guard, `format.ForChannel` / `SplitChunks`, `homeassistant.Catalog.Resolve`, `utcp` loader and path parameter substitution, `router` command dispatch.
- Scope: one behavior or one package per test function.

**Integration Tests (in-process):**
- Channel adapter tests drive the full flow: `Adapter.HandleUpdate` -> `router.Handle` -> backend -> outbound HTTP call to an `httptest.Server`. Examples: `TestTelegramHandleUpdateWithInlineButtons`, `TestDiscordInteractionDeferredAndChunkedFollowup`, `TestRouterUTCPFastPath`.
- Server tests run the whole `Routes()` mux with `httptest`. Example: `TestNotifyAndDevSimulateEndpoints`, `TestGitHubWebhookEndpoint`.
- No test talks to a real external service. No build tags (`//go:build integration`) are used.

**E2E Tests:**
- Not used. The closest equivalent is the `--dev-cli` sandbox (`go run ./cmd/aegys --dev-cli`, per `CONTRIBUTING.md`), which is manual.

## Common Patterns

**Async / concurrency testing:**
- Tests that exercise goroutines or long-running operations use `sync.Mutex` or `sync.WaitGroup` inside the fake to collect results, then read them after the call returns. Example pattern from `internal/channels/telegram/telegram_test.go`:
```go
type slowMockBackend struct {
	*backend.Mock
}
```
- The race detector is required (`go test -race`). Any new shared state in a test fake must be protected by a mutex or the test will be flagged by CI.
- Prefer synchronous calls to `Handle`, `HandleUpdate`, or `Send` over `time.Sleep`. Use `context.WithTimeout` when a test needs to bound a blocking call.

**Error testing:**
- Trigger an error from the server side and check the returned error string or the `Response.Text`:
```go
if rec.Code != http.StatusUnauthorized {
	t.Fatalf("expected 401 without bearer token, got %d", rec.Code)
}
```
- For router-level errors, assert on `Response.Path`, `Response.Allowed`, and a substring of `Response.Text`, not on a Go `error` (the router does not return errors).
- For adapter retries, count attempts in the handler and assert the count. Example: `TestTelegramMarkdownFallbackOn400` asserts `attempts != 2`.

**Outbound request verification:**
- Capture the decoded request body into a variable in the handler closure, then assert on it after the call:
```go
var seenPayload map[string]any
srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	_ = json.NewDecoder(r.Body).Decode(&seenPayload)
	...
}))
```
- Also assert absence of fields that must not be sent, e.g. `if _, hasLegacy := seenPayload["conv_id"]; hasLegacy { t.Fatalf(...) }` (`internal/backend/backend_test.go`).

**Table-driven tests:**
- Not used in the current suite. When adding multiple input/output cases for the same function (for example a new set of intent phrases or RBAC identities), it is acceptable to introduce a `tests := []struct{...}{...}` loop with `t.Run(tc.name, ...)`; keep the existing flat style for single scenarios.

## Writing New Tests: Checklist

1. Put the test in `internal/<pkg>/<area>_test.go` with `package <pkg>` (white-box).
2. Name it `Test<Area><Behavior>`.
3. Use `t.TempDir()`, `t.Setenv()`, and `t.Helper()` where they apply.
4. For any HTTP integration, use `httptest.NewServer` and set the adapter's public base URL field.
5. Use `backend.NewMock()` or an embedded fake for the AI backend; do not call real providers.
6. Use only placeholder IDs, tokens, phone numbers, and IPs as described in `CONTRIBUTING.md`.
7. Make the test pass under `go test -race ./...` and `go vet ./...`.
8. Call `t.Fatalf` on the first failure; include `%+v` or `%q` context in the message.

---

*Testing analysis: 2026-12-04*
