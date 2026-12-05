---
last_mapped_commit: 23c7e4b6374c02edfdfd35128e13645064c29aa5
last_mapped_at: 2026-12-04
---
# Codebase Concerns

**Analysis Date:** 2026-12-04

## Lead Verification Summary

Each lead from the mapping request was checked against the code. Status: CONFIRMED, PARTIAL (part of the claim holds), or REFUTED.

| # | Lead | Status | Evidence |
|---|------|--------|----------|
| 1 | `handleAI` does not pass RBAC role to backend | CONFIRMED (with a nuance) | `internal/backend/backend.go:12-18` (`AskRequest` has no role field); `internal/router/router.go:583-600` and `:611-620` build the request without role. The UTCP tool loop IS admin-gated at `router.go:605`, so regular users do not enter the tool loop. The backend, however, cannot distinguish user from admin for any capability it exposes itself. |
| 2 | Non-UTCP AI path returns `OutboxFiles` to any role | CONFIRMED | `internal/router/router.go:612-626` assigns `outboxFiles = res.OutboxFiles` with no role check; `:638` returns them in `Response`. Delivery happens for all roles at `internal/channels/discord/discord.go:522-523` and `internal/server/server.go` (WhatsApp outbox loop after `Router.Handle`). Only the explicit `/outbox` command is admin-gated (`router.go:652-654`). |
| 3 | UTCP progressive loop persists intermediate turns and drops outbox files | CONFIRMED | `internal/router/router.go:585-601`: `askOnce` calls `r.setSession(...)` on every turn it is given, including each intermediate tool-directive prompt. `:604-611`: the UTCP branch never reads `res.OutboxFiles`, because `askOnce` returns only `res.Reply`. Outbox files from the backend are silently dropped on that path. |
| 4 | `compose.yaml` publishes port without host IP while forcing `AEGYS_HOST=0.0.0.0` | CONFIRMED | `compose.yaml:7-8` publishes `${AEGYS_PORT:-8090}:8090` on all host interfaces; `compose.yaml:14` sets `AEGYS_HOST=0.0.0.0`. Contrast: `compose.sandbox.yaml:15` binds `127.0.0.1:8099:8090`, and the code default is `127.0.0.1` (`internal/config/config.go:91`). |
| 5 | WhatsApp/Telegram webhooks accept any POST when secret is empty; RBAC trusts payload user ID | CONFIRMED | `internal/server/server.go:99` and `:158` only verify when the secret is non-empty (`.env.example:57,63` ship it blank). Sender identity comes straight from the payload: `internal/channels/telegram/telegram.go:260-270` (`From.ID`), `internal/channels/whatsapp/evolution.go:59-82` (`remoteJid` number). The GitHub webhook has the same pattern at `server.go:188`. |
| 6 | `/api/v1/dev/simulate` has no auth and lets caller choose `user_id` | CONFIRMED | `internal/server/server.go:221-224` gates only on `EnableMock`; no bearer check. `server.go:250` accepts `user_id` from the body and passes it to `Router.Handle`, so any admin ID can be impersonated. Default is off (`.env.example:16`, `ENABLE_MOCK=false`). |
| 7 | `/api/v1/notify` accepts any recipient and `outbox_files` | PARTIAL | Bearer auth IS enforced and fails closed when `AEGYS_API_SECRET` is empty (`server.go:43-46`, `verifyBearer` at `server.go:268-271`). Recipient is unrestricted (`server.go:63` passes `body.Recipient` straight to `Registry.Send`), and `outbox_files` can be sent to any recipient (`server.go:70-80`). Risk is real only if the shared secret leaks. |
| 8 | `router.go` ~1250 lines, growing switch; README command list out of date | CONFIRMED | `internal/router/router.go` is 1252 lines. The `Handle` switch has ~25 command cases (`router.go:178-268`). README documents about 13 commands; it omits `/outbox`, `/utcp`, `/gh`, `/casa`, `/ha`, `/fila`, `/historico`, `/dl`, `/buscar`, `/toggle`, `/tasklog`, `/newtask`, `/cockpit`, `/cancel`, `/confirm`. It also lists HTTP paths (`/api`, `/webhooks`) under commands. |
| 9 | AI output formatting escapes `@everyone`, mentions, links? | CONFIRMED (not escaped) | `internal/format/format.go:9-20` converts only headings, bold, and links. Discord payload has no `allowed_mentions` field (`internal/channels/discord/discord.go:166-171`), so AI-generated `@everyone` is sent verbatim. Telegram uses legacy `parse_mode: Markdown` (`internal/channels/telegram/telegram.go:144`) with a plain-text fallback on HTTP 400 (`:155-157`). |

## Security Concerns

**Admin-only outbox files leak through the AI path (High):**
- Risk: Any user who triggers an AI reply can receive files the backend placed in its outbox, including files intended for admins only.
- Files: `internal/router/router.go:612-638`, `internal/channels/discord/discord.go:522-523`, `internal/server/server.go` (WhatsApp outbox loop)
- Current mitigation: `/outbox` listing and download are admin-only (`router.go:652-654`). Nothing gates the AI-path delivery.
- Recommendations: Strip `OutboxFiles` from `Response` unless `rbac.CanExecute(role, rbac.RoleAdmin)`. Add a test in `internal/router/router_test.go` that a user prompt never yields `OutboxFiles`.

**Role is not propagated to the AI backend (High):**
- Risk: The backend receives only `Platform`, `UserID`, `ChatID`, `ConversationID`, `Prompt` (`internal/backend/backend.go:12-18`). Any capability the backend exposes (agent mode, task tools, outbox writes) is invoked identically for users and admins. The repository-side tool loop is protected, but the backend-side protection cannot be verified from this repo.
- Files: `internal/backend/backend.go:12-18`, `internal/backend/agygateway.go:77-130`, `internal/router/router.go:583-600`
- Current mitigation: Router-level admin gate on the UTCP loop (`router.go:605`).
- Recommendations: Add `Role string` to `AskRequest` and forward it to agy-gateway as a header or body field. Confirm the gateway enforces it.

**UTCP tool loop is steerable by tool output (High):**
- Risk: Each tool result is appended verbatim to the transcript (`internal/utcp/agent.go`, the `[UTCP result from ...]` writes). External content from GitHub, Plane, Disbox, or Home Assistant can contain text that the model interprets as a new `{"utcp_action":"call"...}` directive. The loop then executes it with the configured bearer tokens. Calls are not confirmed by a human, unlike the HITL cards used for `/wol` and `/newtask`.
- Files: `internal/utcp/agent.go` (`RunProgressiveLoop`), `internal/utcp/executor.go:30-100` (`applyAuth` and request build), `config/utcp-*.json`
- Current mitigation: Loop is admin-only (`router.go:605`); max 4 steps (`router.go:607`); path parameters are `url.PathEscape`d (`executor.go:149`).
- Recommendations: Mark write-capable tools (POST/PUT/PATCH/DELETE) as requiring a HITL confirmation before execution, reusing `createPendingAction` (`router.go:500`). Wrap tool output in an explicit untrusted-data delimiter in the transcript.

**Webhooks fail open when secrets are unset (High):**
- Risk: With `WHATSAPP_WEBHOOK_SECRET`, `TELEGRAM_WEBHOOK_SECRET`, or `DEVHUB_GITHUB_WEBHOOK_SECRET` blank, any POST is processed. Because RBAC uses the payload's user ID, an attacker can post a forged update claiming an admin ID.
- Files: `internal/server/server.go:99`, `:158`, `:188`; `internal/channels/telegram/telegram.go:260-270`; `internal/channels/whatsapp/evolution.go:59-82`; `.env.example:57,63,83`
- Current mitigation: Endpoints return 403 unless their channel flag is enabled (`server.go:95` and `:154` and equivalents).
- Recommendations: Require the secret whenever the channel is enabled; fail startup in `internal/config/config.go` if `ENABLE_TELEGRAM`/`ENABLE_WHATSAPP` is true and the secret is empty. For Telegram, prefer `getUpdates` or the secret token; for Evolution, verify the instance API key.

**Dev simulator impersonation (High when enabled):**
- Risk: With `ENABLE_MOCK=true`, anyone who can reach port 8090 can call `/api/v1/dev/simulate` with any `user_id` and receive admin output, including `raw_text` and formatted output.
- Files: `internal/server/server.go:221-244`; `cmd/aegys/main.go:98` (logs that simulator is active)
- Current mitigation: Off by default (`.env.example:16`). Logged at startup.
- Recommendations: Require `AEGYS_API_SECRET` bearer on this route too, and bind only to loopback. Never expose when compose is used (see port exposure below).

**Blanket LAN exposure in default compose (High):**
- Risk: `compose.yaml:7-8` publishes the port on every host interface and `compose.yaml:14` binds the process to `0.0.0.0`. Combined with the unauthenticated webhook and simulator paths above, LAN peers can reach the bot.
- Files: `compose.yaml:7-8`, `compose.yaml:14`
- Current mitigation: Bearer auth on `/api/v1/notify`. Health endpoint is harmless.
- Recommendations: Change to `"127.0.0.1:${AEGYS_PORT:-8090}:8090"` (as `compose.sandbox.yaml:15` already does) and document reverse-proxy use for webhooks.

**Notify API blast radius (Medium):**
- Risk: One shared bearer (`AEGYS_API_SECRET`) can send text and any outbox file to any platform recipient. No allowlist, no per-recipient scoping, no rotation mechanism.
- Files: `internal/server/server.go:43-82`, `internal/channels/channel.go:48` (`Registry.Send`)
- Current mitigation: Fails closed when secret is empty (`server.go:268-271`).
- Recommendations: Add a recipient allowlist per platform in config. Restrict `outbox_files` to an explicit allowlist. Support multiple scoped tokens.

**Error text returned to end users (Low):**
- Risk: Backend errors are echoed to chat as `AI backend error: %v` (`internal/router/router.go:609-620`), potentially leaking internal URLs or gateway details.
- Files: `internal/router/router.go:609`, `:620`, and similar `fmt.Sprintf("... error: %v")` sites in Disbox and DevHub handlers
- Current mitigation: None.
- Recommendations: Log full error server-side; return generic text to non-admin roles.

**Mention and markdown injection in AI output (Medium):**
- Risk: AI replies can contain `@everyone`, `@here`, or role mentions that Discord will ping. Telegram legacy Markdown may render attacker-controlled links.
- Files: `internal/channels/discord/discord.go:166-171` (no `allowed_mentions`), `internal/format/format.go:9-20`, `internal/channels/telegram/telegram.go:144`
- Current mitigation: Telegram fallback to plain text on 400 (`telegram.go:155-157`).
- Recommendations: Send `"allowed_mentions": {"parse": []}` on every Discord message. Escape `@` mentions in `format.ForChannel` or strip them for non-admin roles.

## Tech Debt

**Router is a monolithic switch (Medium):**
- Issue: `internal/router/router.go` (1252 lines) combines command parsing, RBAC checks, pending-action state, session persistence, and per-integration handlers (DevHub, Disbox, Home Assistant, UTCP, WOL).
- Files: `internal/router/router.go:163-270` (switch), `:276-1196` (handlers)
- Impact: Every new integration adds a switch case and another `if !rbac.CanExecute(...)` block. The repeated `Response{Allowed: true, Path: "fast", Role: role.String(), ...}` literal appears 100+ times, which makes RBAC mistakes easy (the outbox and UTCP issues above are examples).
- Fix approach: Introduce a command registry (`map[string]commandSpec{AdminOnly, Handler}`) that enforces RBAC centrally. Split handlers into per-integration files (`router/devhub.go`, `router/disbox.go`, `router/homeassistant.go`, `router/utcp.go`).

**Documentation drift (Medium):**
- Issue: README command table is incomplete (see lead 8 above). `.env.example` may not document every variable read in `internal/config/config.go` (not exhaustively verified).
- Files: `README.md:100-120`, `.env.example`, `internal/config/config.go`
- Impact: Operators miss security-relevant settings such as webhook secrets.
- Fix approach: Generate the command list from the registry. Add a test that fails when `config.go` reads an env var absent from `.env.example`.

**Formatting not gofmt-clean (Low):**
- Issue: The `Guard` struct fields in `internal/rbac/rbac.go` use double-space alignment that `gofmt` would normalize.
- Files: `internal/rbac/rbac.go` (`Guard` type)
- Impact: CI does not run `gofmt -l`, so drift persists.
- Fix approach: Add `gofmt -l` to `.github/workflows/ci.yml`.

## Known Bugs

**Intermediate UTCP prompts pollute conversation history (High):**
- Symptoms: After an admin uses an AI prompt that triggers tools, the backend conversation contains JSON directives and raw tool outputs. Subsequent turns continue from that polluted context.
- Files: `internal/router/router.go:585-601` (`askOnce` persists on each turn), `internal/utcp/agent.go` (`RunProgressiveLoop`)
- Trigger: Any admin `/ask` or free-text message while `ENABLE_UTCP=true` and the model chooses a tool.
- Workaround: `/reset` clears the session.
- Fix approach: Persist only the final turn's `ConversationID`, or use a separate ephemeral conversation for tool-loop sub-prompts.

**Outbox files lost on UTCP path (Medium):**
- Symptoms: Files the backend produces during an admin UTCP-loop reply are never delivered.
- Files: `internal/router/router.go:604-611` (UTCP branch does not set `outboxFiles`), `:585-590` (`askOnce` discards `OutboxFiles`)
- Trigger: Admin prompt that causes a tool-loop run and backend outbox output.
- Workaround: Use `/outbox` to fetch the file manually.
- Fix approach: Have `askOnce` return the full `AskResponse`, and merge `OutboxFiles` from the final turn.

**Session store races (Medium):**
- Symptoms: Under concurrent messages, a stale snapshot can overwrite a newer one, and concurrent `Save` calls can fail on rename.
- Files: `internal/router/router.go:1220-1234` (`setSession` releases the lock before `Save`), `:1237-1250` (`resetSession` same), `internal/router/session_store.go:45-59` (`Save` writes a fixed `path + ".tmp"`)
- Trigger: Simultaneous messages from multiple chats.
- Workaround: None; mostly self-heals on the next write.
- Fix approach: Serialize persistence with a dedicated mutex or single writer goroutine, and use `os.CreateTemp` in the target directory.

**Sessions shared across all users in a chat (Medium):**
- Symptoms: In group chats, all members share one conversation context. `/reset` by any member clears it for everyone.
- Files: `internal/router/router.go:1196-1199` (`sessionKey` is platform plus chat ID only)
- Trigger: Any group or channel use of the bot.
- Workaround: Use DMs for sensitive work.
- Fix approach: Key sessions by `platform:chatID:userID` in group contexts, or document the behavior.

## Fragile Areas

**`router.go` command dispatch and RBAC checks:**
- Files: `internal/router/router.go`
- Why fragile: RBAC is hand-coded per handler. A new handler without `if !rbac.CanExecute(...)` is admin-open by default. The outbox and UTCP issues are examples of paths that skip checks or pass data through without one.
- Safe modification: Add the new command to the test table in `internal/router/router_test.go` and assert both admin and user outcomes before merging.
- Test coverage: `router_test.go` covers outbox and UTCP fast paths for admins (`TestRouterOutboxAndCockpit` at `:154`, `TestRouterUTCPFastPath` at `:394`), but no test asserts that a user prompt never receives `OutboxFiles`, or that the UTCP loop does not persist intermediate turns.

**Pending-action confirmation IDs:**
- Files: `internal/router/router.go:500-523` (`createPendingAction`), `:525-546` (`popPendingAction`)
- Why fragile: IDs are 3 random bytes (24 bits, `router.go:502-503`). Ownership check (`:538-540`) prevents cross-user confirmation, so impact is limited, but IDs are short enough to collide over many pending actions.
- Safe modification: Use 16 random bytes.
- Test coverage: Covered by `TestRouterInteractiveTasksNewTaskAndHITL` (`router_test.go:273`).

**Telegram legacy Markdown parsing:**
- Files: `internal/channels/telegram/telegram.go:144-157`
- Why fragile: Legacy Markdown breaks on unmatched `_`, `*`, or backticks common in LLM output. The fallback resends without formatting, but only after a failed API call.
- Safe modification: Switch to `MarkdownV2` with an escaper, or `HTML`.
- Test coverage: `internal/channels/telegram/telegram_test.go` exists; fallback path coverage not verified.

## Performance Bottlenecks

**Sequential UTCP loop with blocking backend calls:**
- Problem: Up to 4 sequential backend round-trips plus tool calls, each with a 75-second default client timeout (`internal/backend/agygateway.go:31`) and 10-minute stream timeout (`:32`).
- Files: `internal/router/router.go:607`, `internal/backend/agygateway.go:31-32`
- Cause: Synchronous per-message handling; typing loop runs for the duration.
- Improvement path: Stream intermediate progress or run tool calls concurrently where independent.

**Session snapshot on every write:**
- Problem: `setSession` copies the entire session map and rewrites the full JSON file on every AI reply.
- Files: `internal/router/router.go:1220-1234`, `internal/router/session_store.go:45-59`
- Cause: Single-file JSON store with full-snapshot writes.
- Improvement path: Write only on change, batch writes with a debounce, or use SQLite.

## Scaling Limits

**In-memory state:**
- Current capacity: Sessions and pending actions live in `Router` maps (`router.go:83`). Pending actions are pruned only when a new one is created (`router.go:508-512`).
- Limit: Memory and disk grow with distinct chats; expired pending actions persist until the next create.
- Scaling path: Add a periodic sweeper; move state to a store with TTLs.

**Single process, single file store:**
- Current capacity: One instance on a Raspberry Pi (`scripts/deploy-rpi.sh`).
- Limit: No horizontal scaling; session file is the only state.
- Scaling path: Out of scope for current deployment; document as a constraint.

## Dependencies at Risk

**Discord and Telegram are hand-rolled HTTP clients:**
- Risk: `internal/channels/discord/discord.go` implements the gateway and REST API directly rather than using a maintained SDK. Protocol changes are a maintenance burden.
- Impact: Breakage on API version changes; missed features like allowed mentions (see Security).
- Migration plan: Evaluate a maintained library, or at minimum pin API versions and add contract tests.

## Test Coverage Gaps

**RBAC on AI path:**
- What's not tested: Whether non-admins can receive `OutboxFiles`; whether the UTCP loop is skipped for users.
- Files: `internal/router/router.go:604-626`, `internal/router/router_test.go`
- Risk: The outbox leak and role gating regressions go unnoticed.
- Priority: High

**Webhook authentication:**
- What's not tested: Behavior when secrets are empty (should reject, currently accepts).
- Files: `internal/server/server.go:99-105`, `:158-162`, `:188-192`; `internal/server/server_test.go`
- Risk: Unauthenticated forged updates reach RBAC.
- Priority: High

**Dev simulator and notify endpoints:**
- What's not tested: Unauthenticated access to `/api/v1/dev/simulate`; recipient restriction on `/api/v1/notify`.
- Files: `internal/server/server.go:43-82`, `:221-244`; `internal/server/server_test.go`
- Risk: Auth regressions on operator endpoints.
- Priority: Medium

**Session persistence under concurrency:**
- What's not tested: Concurrent `setSession` calls and the `.tmp` file race.
- Files: `internal/router/session_store.go`, `internal/router/router.go:1220-1250`
- Risk: Lost or corrupted session state.
- Priority: Medium

**Formatting and mention escaping:**
- What's not tested: `@everyone` and mention output across channels.
- Files: `internal/format/format.go`, `internal/format/format_test.go`, `internal/channels/discord/discord.go:164-191`
- Risk: Unintended mass pings from AI output.
- Priority: Medium

---

*Concerns audit: 2026-12-04*
