# Optional Web Scraper & Link Reader (`packages/scraper`)

> Self-contained, pure-Go (zero external dependencies) URL-to-Markdown extractor with mandatory SSRF blocking, rigid timeouts, payload caps, sliding-window rate limiting, optional Playwright SPA fallback, `/read <url>` chat command, and embedded `/reader` Web UI.

---

## Architecture Overview

`packages/scraper` is an opt-in module (`ENABLE_SCRAPER=true`, disabled by default) designed to be used both inside Aegys Bot and as a standalone importable Go package:

1. **SSRF Guard (`packages/scraper/ssrf.go`):** Validates every target URL before request creation, on every HTTP redirect (up to `MaxRedirects`, default `5`), and at TCP dial time via a custom `safeDialContext` (preventing DNS rebinding). Ambient `HTTP_PROXY` is explicitly disabled on the transport.
2. **Rate Limiter (`packages/scraper/ratelimit.go`):** Thread-safe sliding-window rate limiter enforcing both global (`SCRAPER_RATE_LIMIT_PER_MIN`, default `20/min`) and per-host (`SCRAPER_RATE_LIMIT_PER_HOST`, default `6/min`) caps.
3. **Quote-Aware Readability HTML-to-Markdown & Image Extractor (`packages/scraper/markdown.go`):**
   - Zero-dependency quote-aware HTML parser that safely skips quoted attribute values (preventing HTML-in-attribute JSON leaks such as MediaWiki `data-mw='...<br/>...'`).
   - Strips boilerplate (`script`, `style`, `noscript`, `svg`, `iframe`, `nav`, `header`, `footer`, `aside`, `form`), isolates `<article>` / `<main>` when present, and emits clean Markdown (`h1`-`h6`, `p`, `ul`/`ol`, `blockquote`, `pre`/`code`, links).
   - Extracts up to 12 deduplicated meaningful images (`og:image`, `twitter:image`, `<img src>` / `srcset` / `data-src`) resolved to absolute HTTP/HTTPS URLs while ignoring tracking pixels, icons, and `data:` URIs.
   - `FormatForPrompt(res, maxChars)` formats extracted title, final URL, summary, Markdown body, and image index as compact LLM prompt context.
4. **Optional Headless SPA Fallback (`packages/scraper/headless.go`, `packages/scraper/headless.mjs`):**
   - Disabled by default (`SCRAPER_ENABLE_HEADLESS=false`).
   - Only invoked when the lightweight HTTP fetch returns an empty client-rendered SPA shell (`<div id="root">`, Next.js/Nuxt/Vite shell, or `enable javascript` stub).
   - Re-validates the URL through `ValidateURL` (SSRF check) and scrubs Aegys secrets/tokens from the subprocess environment before spawning Node/Playwright.

---

## Standalone Go Package Usage

Because `packages/scraper` lives outside `internal/` and depends strictly on the Go standard library, external Go tools can import it directly:

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/AetherCore-Works/aegys-bot/packages/scraper"
)

func main() {
	sc := scraper.New(scraper.Config{})
	res, err := sc.Fetch(context.Background(), "https://go.dev/doc/")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(scraper.FormatForPrompt(res, 10000))
}
```

---

## Chat Commands (`/read`)

Authorized users (`ADMIN_USER_IDS` and `ALLOWED_USER_IDS`) can extract public links on Discord, Telegram, WhatsApp, and `--dev-cli`:

| Command | Path | Description |
| :--- | :--- | :--- |
| `/read <url>` | Fast-Path (zero LLM tokens) | Fetch public URL, extract clean Markdown + metadata + image count, and return formatted preview directly in chat |
| `/read <url> <question>` | AI-Path | Extract clean Markdown + image index, inject it via `FormatForPrompt`, and send it with `<question>` to the configured AI backend |

On **Discord**, Aegys automatically syncs the native `/read` slash command with `url` (required) and `prompt` (optional) parameters.

---

## Embedded Web UI (`/reader`)

When `ENABLE_SCRAPER=true`, Aegys serves an embedded single-page Link Reader at `GET /reader`:

- **Two-Phase Non-Blocking UX:**
  1. **Step 1 (Instant Extraction):** Calls `POST /api/v1/scraper/read` without a prompt so the cleaned Markdown, word count, latency, copy buttons (`Copy Markdown` / `Copy Prompt Context`), and clickable extracted image gallery render immediately (typically `<1s`).
  2. **Step 2 (Async AI Question):** If an optional question is entered (or when clicking *"Perguntar à IA"* later), the browser calls `POST /api/v1/scraper/ask` asynchronously with the already-extracted `prompt_context`, showing a live elapsed timer and a **Cancel** (`AbortController`) button so slow AI backends never block reading the scraped page.
- All API calls from `/reader` authenticate with `Authorization: Bearer <AEGYS_API_SECRET>` stored locally in browser `localStorage`.

---

## Environment Variables (`.env`)

| Variable | Default | Description |
| :--- | :--- | :--- |
| `ENABLE_SCRAPER` | `false` | Enable optional `packages/scraper`, `/read`, `/reader`, and `/api/v1/scraper/*` |
| `SCRAPER_TIMEOUT_SECONDS` | `12` | Per-request HTTP/headless timeout in seconds (hard-capped at `30s`) |
| `SCRAPER_MAX_BODY_BYTES` | `2097152` | Maximum HTTP response payload size in bytes (`2 MiB`) |
| `SCRAPER_MAX_MARKDOWN_CHARS` | `16000` | Maximum characters retained in extracted Markdown output |
| `SCRAPER_RATE_LIMIT_PER_MIN` | `20` | Global sliding-window fetch limit per minute |
| `SCRAPER_RATE_LIMIT_PER_HOST` | `6` | Per-host sliding-window fetch limit per minute |
| `SCRAPER_ENABLE_HEADLESS` | `false` | Opt-in Node.js + Playwright fallback for JS-only SPA shells (host-side only; see Docker limitations) |
| `SCRAPER_HEADLESS_BIN` | `node` | Node executable used when `SCRAPER_ENABLE_HEADLESS=true` |
| `SCRAPER_HEADLESS_SCRIPT` | `packages/scraper/headless.mjs` | Playwright helper script path |

---

## REST API Reference

All `/api/v1/scraper/*` routes require `Authorization: Bearer <AEGYS_API_SECRET>` (constant-time verified) and return `403 Forbidden` when `ENABLE_SCRAPER=false`.

| Method | Path | Description |
| :--- | :--- | :--- |
| `GET` | `/reader` | Embedded Link Reader Web UI (returns `403` when `ENABLE_SCRAPER=false`) |
| `GET` | `/api/v1/scraper/status` | Active limits snapshot (`timeout_sec`, `max_body_bytes`, `max_markdown_chars`, rate limits, `headless_enabled`, `ssrf_guard`) |
| `POST` | `/api/v1/scraper/read` | Fetch & convert `{"url": "https://...", "prompt": "optional"}` returning `result`, `prompt_context`, and optional `ai_reply` |
| `POST` | `/api/v1/scraper/ask` | Run an AI question against already-extracted `{"prompt_context": "...", "prompt": "..."}` (used by `/reader` Step 2) |

### Error Status Mapping (`POST /api/v1/scraper/read`)

| Sentinel Error | HTTP Status | Meaning |
| :--- | :--- | :--- |
| `scraper.ErrInvalidURL` | `400 Bad Request` | Malformed URL or missing host |
| `scraper.ErrSSRFBlocked` | `403 Forbidden` | Non-HTTP(S) scheme, embedded credentials, localhost, private/LAN/CGNAT/link-local/metadata IP, or blocked redirect target |
| `scraper.ErrPayloadTooLarge` | `413 Request Entity Too Large` | Response body exceeded `SCRAPER_MAX_BODY_BYTES` |
| `scraper.ErrRateLimited` | `429 Too Many Requests` | Global or per-host sliding-window rate limit exceeded |
| `scraper.ErrTimeout` | `504 Gateway Timeout` | Upstream fetch or headless render exceeded `SCRAPER_TIMEOUT_SECONDS` |
| Other upstream errors | `502 Bad Gateway` | Upstream HTTP 4xx/5xx or network error |

---

## Mandatory Security Guardrails

1. **SSRF Protection (Always On in Production):**
   - Rejects non-`http`/`https` schemes (`file://`, `gopher://`, `ftp://`, etc.) and embedded userinfo (`user:pass@host`).
   - Blocks `localhost`, `*.localhost`, `*.local`, `*.internal`, `*.home.arpa`, `host.docker.internal`, and cloud metadata hosts (`metadata.google.internal`, `169.254.169.254`, `100.100.100.200`).
   - Blocks loopback (`127.0.0.0/8`, `::1`), RFC1918 private ranges (`10/8`, `172.16/12`, `192.168/16`), CGNAT (`100.64/10`), link-local (`169.254/16`, `fe80::/10`), IPv6 ULA (`fc00::/7`), unspecified/multicast, and IPv4-mapped IPv6 (`::ffff:127.0.0.1`).
   - Resolves DNS and validates every resolved IP at dial time, connecting directly to the validated IP to defeat DNS rebinding; ambient `HTTP_PROXY` is disabled.
   - `AllowPrivateNetworksForTests` is a Go struct field strictly for local `httptest` unit tests and is **never exposed via `.env`**.
2. **Rigid Timeouts & Bounded Payloads:**
   - Request timeout defaults to `12s` and is hard-capped at `30s` (`HardMaxTimeout`).
   - HTTP responses are capped with `io.LimitReader(resp.Body, maxBodyBytes+1)` (and reject oversized `Content-Length` headers upfront).
3. **Sliding-Window Rate Limits:**
   - Limits both global fetches (`20/min`) and per-host fetches (`6/min`) before opening outbound connections.
4. **Hardened Optional Headless Subprocess:**
   - `NodePlaywrightFetcher` re-runs `ValidateURL(..., false)` before spawning, bounds stdout to `maxBytes+1` and stderr to `8 KiB`, and strips Aegys secrets/tokens (`*SECRET*`, `*TOKEN*`, `*API_KEY*`, `DISCORD_*`, `TELEGRAM_*`, `EVOLUTION_API_KEY`, `AGY_GATEWAY_*`, `OPENAI_*`, etc.) from the child process environment.

---

## Docker & Playwright Limitations

The official [Dockerfile](../Dockerfile) remains **pure Go + minimal `alpine:3.24`** (see [ADR-0003](adr/0003-pure-go-zero-cgo-and-zero-token-sandbox.md) and [ADR-0008](adr/0008-modular-web-scraper-and-link-reader.md)):

- The official container image **does NOT install Node.js, Chromium, or Playwright**, and **does NOT copy `packages/scraper/headless.mjs`**.
- Inside Docker, `packages/scraper` runs cleanly in pure-Go HTTP Readability mode (`SCRAPER_ENABLE_HEADLESS=false`), which handles documentation sites, Wikipedia, news articles, blogs, Markdown/text endpoints, and JSON pages with zero extra RAM/CPU overhead.
- If you explicitly need the optional headless SPA fallback (`SCRAPER_ENABLE_HEADLESS=true`), either:
  1. Run Aegys on the host with Node.js + Playwright (`npm i playwright && npx playwright install chromium`) installed, or
  2. Build a custom derived container image with Node.js + Playwright and mount `packages/scraper/headless.mjs`.
