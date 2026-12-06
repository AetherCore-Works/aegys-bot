# ADR-0008: Modular Web Scraper (`packages/scraper`) and Link Reader Architecture

- **Status:** Accepted
- **Date:** 2026-12-05
- **Deciders:** AetherCore-Works maintainers
- **Related PRs / Issues:** `AGYGATEWAY-13`

## Context and Problem Statement

Users want to extract clean Markdown and key images from public documentation pages, articles, and web links—both directly from chat (`/read <url> [question]`) and from an optional web reader UI (`/reader`)—to feed accurate web context into AI prompts without exposing the host or internal LAN to Server-Side Request Forgery (SSRF), memory exhaustion, or heavy third-party browser/CGO dependencies.

## Decision

1. **Self-Contained Public Optional Package (`packages/scraper`):** Implement the scraper under `packages/scraper` using only the Go standard library (zero external dependencies, zero CGO) so it can be enabled optionally in Aegys (`ENABLE_SCRAPER=true`) or imported directly by external Go packages. Because Go prevents external callers from importing `internal/`, `packages/scraper/ssrf.go` stays self-contained rather than importing `internal/sentinel/ssrf.go`.
2. **Zero-Dependency Quote-Aware HTML-to-Markdown + Image Extractor (`packages/scraper/markdown.go`):** Parse HTML using a lightweight quote-aware scanner/DOM converter instead of naive regex tag stripping (`<[^>]+>`) or adding `golang.org/x/net/html` to `go.mod`. Quote-aware parsing skips `>` inside single- or double-quoted attributes (preventing JSON/HTML leaks such as MediaWiki `data-mw='...<br/>...'`) and extracts meaningful `og:image` / `<img>` URLs into `Result.Images`.
3. **Mandatory Security Guardrails:** Enforce SSRF protection (pre-flight URL validation, redirect validation, dial-time IP pinning defeating DNS rebinding, and disabled ambient `HTTP_PROXY`), hard-capped timeouts (`DefaultTimeout=12s`, `HardMaxTimeout=30s`), `io.LimitReader` payload caps (`2 MiB`), and global/per-host sliding-window rate limits (`20/min`, `6/min`). Do not expose any `.env` flag to bypass SSRF in production (`AllowPrivateNetworksForTests` is a code-only test hook).
4. **Two-Phase Async `/reader` UX (`POST /api/v1/scraper/read` + `POST /api/v1/scraper/ask`):** Decouple fast HTTP extraction from optional AI questioning in the embedded `/reader` Web UI so extracted Markdown and images render immediately (~0.5s) while optional AI calls stream/run asynchronously with elapsed-time feedback and client-side cancellation (`AbortController`).
5. **Opt-In Host-Side Headless Fallback Only:** Keep `Dockerfile` strictly pure Go + `alpine:3.24` (ADR-0003). `SCRAPER_ENABLE_HEADLESS=false` by default; when enabled on a host with Node/Playwright, `NodePlaywrightFetcher` re-checks SSRF via `ValidateURL` and strips sensitive environment variables before spawning `packages/scraper/headless.mjs`.

## Options Considered

- **Option A (Chosen):** Pure-Go self-contained `packages/scraper` with quote-aware HTML parser, mandatory SSRF/timeout/size/rate-limit guardrails, decoupled `/reader` async AI endpoint, and opt-in host-side Playwright fallback. Preserves ADR-0003 (zero CGO, single external dep in `go.mod`) and keeps Docker images tiny.
- **Option B:** Add third-party HTML/Readability libraries (`go-shiori/go-readability`, `golang.org/x/net/html`) or bundle Chromium/Playwright inside the official `Dockerfile`. Rejected because it expands the dependency/supply-chain footprint and bloats container image size by >500 MB for an optional module.
- **Option C:** Share `internal/sentinel/ssrf.go` directly from `packages/scraper`. Rejected because `packages/scraper` is designed as a public importable package outside `internal/`; depending on `internal/sentinel` would couple it tightly to Sentinel and break standalone reuse.

## Consequences

- **Positive:** Zero new entries in `go.mod`, fast deterministic `/read <url>` on Fast-Path (zero LLM tokens), clean Wikipedia/docs extraction without attribute-JSON leaks, instant `/reader` UX even when AI backends are slow, and defense-in-depth SSRF/subprocess isolation.
- **Negative / Trade-offs:** Minor SSRF helper logic exists in both `internal/sentinel/ssrf.go` and `packages/scraper/ssrf.go`; JavaScript-only SPAs require enabling host-side Node.js + Playwright (`SCRAPER_ENABLE_HEADLESS=true`) or building a custom derived container image.

## References

- `docs/scraper.md`
- `docs/adr/0003-pure-go-zero-cgo-and-zero-token-sandbox.md`
- `packages/scraper/{scraper.go,ssrf.go,ratelimit.go,markdown.go,headless.go,headless.mjs}`
- `internal/router/read.go`
- `internal/server/reader.html`, `internal/server/server.go`
