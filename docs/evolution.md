# Self-Improving Evolution Loop (`internal/evolution`)

> Continuous telemetry capture, off-peak nightly consolidation via shared local `ollama-worker` + MCP `ai-memory`, and 1-click chat approvals for live Fast-Path shortcuts and learned rules.

---

## Architecture Overview

When `ENABLE_EVOLUTION=true`, Aegys runs an optional self-improvement loop composed of four stages:

1. **Telemetry & Feedback Capture (`internal/router/`, `internal/evolution/engine.go`, `state.go`):**
   - Records slash command usage counts, latency, and execution failures (`RecordCommand`).
   - Clusters repeated free-text AI prompts by normalized fingerprint (`RecordAIPrompt`) to spot repetitive workflows that belong on Fast-Path.
   - Records explicit thumbs-up/down ratings and free-text user corrections via `/feedback` (`RecordFeedback`).
   - Persists all state atomically (`temp file + os.Rename`) to `EVOLUTION_STATE_FILE`.
2. **Off-Peak Nightly Consolidation (`Engine.Start` / `Engine.Tick` / `Engine.Consolidate`):**
   - Runs automatically once per 20-hour window at `EVOLUTION_CONSOLIDATE_HOUR` (default `03:00` local time) or on demand via `/evolution consolidate` / `POST /api/v1/evolution/consolidate`.
   - **MCP `ai-memory` sync (`internal/evolution/aimemory.go`):** When `EVOLUTION_AI_MEMORY_URL` is configured, calls Streamable HTTP JSON-RPC 2.0 tools matching the `ai-memory` server schema:
     - `memory_consolidate` (`multi_page`, `instructions`, optional `session_id`)
     - `memory_auto_improve` (`min_confidence`, optional `session_id`)
   - **Local `ollama-worker` synthesis (`internal/ollama/worker.go`, `internal/evolution/ollama_worker.go`):** Uses the shared `internal/ollama` client at zero cloud token cost to synthesize up to 5 high-signal proposals (`fast_path_shortcut`, `prompt_refinement`, `preference`, `error_mitigation`), with a deterministic fallback analyzer when Ollama is offline.
3. **1-Click Chat Approvals (`channels.ButtonSender`, `FormatReport`):**
   - After consolidation produces new pending proposals, Aegys proactively delivers an Evolution Report with interactive **Approve / Reject** buttons to `EVOLUTION_NOTIFY_TARGETS` on Discord (Component ActionRows) and Telegram (Inline Keyboards), or falls back to text commands on channels without buttons.
4. **Live Activation (`Engine.DecideProposal`):**
   - Approving a `fast_path_shortcut` activates the new `/command` immediately in the Hybrid Router without restarting Aegys.
   - Approving a `preference`, `prompt_refinement`, or `error_mitigation` appends the rule to `PromptGuidance()` (injected into subsequent AI-Path prompts) and, when `EVOLUTION_AI_MEMORY_URL` is configured, persists a Markdown wiki page via MCP `memory_write_page` (`_rules/aegys-<id>.md`, `body`, `kind`, `project`).

---

## Chat Commands

| Command | Role | Description |
| :--- | :--- | :--- |
| `/feedback up` (`+1`) | `user` / `admin` | Record positive feedback on recent interaction |
| `/feedback down` (`-1`) | `user` / `admin` | Record negative feedback on recent interaction |
| `/feedback <correction text>` | `user` / `admin` | Record a direct correction/preference for the next consolidation cycle |
| `/evolution` | `admin` | Display Evolution Report with telemetry summary and 1-click Approve/Reject buttons |
| `/evolution stats` | `admin` | Inspect top commands, repeated AI prompt clusters, recent errors, and learned rules/commands |
| `/evolution consolidate` | `admin` | Trigger an off-peak consolidation cycle immediately |
| `/evolution approve <id>` | `admin` | Approve a pending proposal and activate it live |
| `/evolution reject <id>` | `admin` | Reject a pending proposal (prevents re-proposing the same fingerprint) |

---

## Environment Variables (`.env`)

| Variable | Default | Description |
| :--- | :--- | :--- |
| `ENABLE_EVOLUTION` | `false` | Enable telemetry capture, off-peak scheduler, `/evolution` local engine, and REST endpoints |
| `EVOLUTION_STATE_FILE` | `data/evolution-state.json` | Atomic JSON state path storing metrics, feedback, proposals, learned rules, and dynamic shortcuts |
| `EVOLUTION_NOTIFY_TARGETS` | *(empty)* | Comma-separated destinations (`discord:111111111111111111,telegram:222222222`) for proactive 1-click reports |
| `EVOLUTION_OLLAMA_URL` | `OLLAMA_URL` (`http://127.0.0.1:11434`) | Local Ollama server used by the shared `internal/ollama` worker |
| `EVOLUTION_OLLAMA_MODEL` | `OLLAMA_MODEL` (`qwen3:8b`) | Local Ollama model tag for off-peak synthesis |
| `EVOLUTION_AI_MEMORY_URL` | *(empty)* | Optional Streamable HTTP endpoint for an `ai-memory` MCP server |
| `EVOLUTION_AI_MEMORY_TOKEN` | *(empty)* | Optional Bearer token for `EVOLUTION_AI_MEMORY_URL` |
| `EVOLUTION_CONSOLIDATE_HOUR` | `3` | Local hour (`0`–`23`) for automatic off-peak nightly consolidation |
| `EVOLUTION_MIN_PROMPT_REPEATS` | `3` | Minimum repeated occurrences of a similar AI prompt before suggesting a Fast-Path shortcut |

---

## REST API Endpoints

All `/api/v1/evolution/*` routes require `Authorization: Bearer <AEGYS_API_SECRET>` verified in constant time and return `403` when `ENABLE_EVOLUTION=false`.

| Method | Path | Description |
| :--- | :--- | :--- |
| `GET` | `/api/v1/evolution/report` | Fetch telemetry summary, worker & `ai-memory` status, active learned rules/commands, and proposals |
| `POST` | `/api/v1/evolution/consolidate` | Run a consolidation cycle (`{"notify": true\|false}`) and return newly generated proposals |
| `POST` | `/api/v1/evolution/proposals/{id}/{action}` | Approve or reject a proposal (`action`: `approve` \| `reject`) |

---

## Approval & Fallback Flow

1. **Human-in-the-Loop by Design:** Consolidation never silently mutates prompts or registers new slash commands; every candidate enters `pending` state until explicitly approved via 1-click button, `/evolution approve <id>`, or the REST API.
2. **Offline Resilience:** If Ollama is unavailable during the off-peak window, the engine falls back to deterministic clustering (repeated prompts ≥ `EVOLUTION_MIN_PROMPT_REPEATS`, explicit `/feedback` corrections, and recurring errors ≥ 2). If `ai-memory` is unconfigured or unreachable, local JSON state persistence and approval workflows continue unaffected.
3. **Backend Delegation:** When `ENABLE_EVOLUTION=false` but the active AI backend implements `backend.EvolutionBackend` (e.g., `agy-gateway`), `/feedback` and `/evolution` fall back seamlessly to the remote backend.
