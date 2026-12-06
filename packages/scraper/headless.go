package scraper

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// HeadlessFetcher renders JavaScript-heavy SPA pages when the lightweight HTTP extractor
// detects an empty client-rendered shell.
type HeadlessFetcher interface {
	FetchHTML(ctx context.Context, rawURL string, maxBytes int64) (htmlBody string, finalURL string, err error)
}

// NodePlaywrightFetcher invokes the bundled packages/scraper/headless.mjs helper using Node + Playwright.
type NodePlaywrightFetcher struct {
	Bin    string
	Script string
}

// NewNodePlaywrightFetcher constructs an opt-in Playwright headless fallback fetcher.
func NewNodePlaywrightFetcher(bin, script string) *NodePlaywrightFetcher {
	if strings.TrimSpace(bin) == "" {
		bin = "node"
	}
	if strings.TrimSpace(script) == "" {
		script = "packages/scraper/headless.mjs"
	}
	return &NodePlaywrightFetcher{
		Bin:    strings.TrimSpace(bin),
		Script: strings.TrimSpace(script),
	}
}

func (f *NodePlaywrightFetcher) FetchHTML(ctx context.Context, rawURL string, maxBytes int64) (string, string, error) {
	if _, err := ValidateURL(ctx, rawURL, false); err != nil {
		return "", rawURL, err
	}
	if _, err := os.Stat(f.Script); err != nil {
		return "", rawURL, fmt.Errorf("headless script %q not found: %w", f.Script, err)
	}
	cmd := exec.CommandContext(ctx, f.Bin, f.Script, rawURL)
	cmd.Env = sanitizedHeadlessEnv(rawURL, maxBytes)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitedWriter{buf: &stdout, limit: maxBytes + 1}
	cmd.Stderr = &limitedWriter{buf: &stderr, limit: 8192}

	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", rawURL, fmt.Errorf("%w: headless renderer exceeded deadline", ErrTimeout)
		}
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg == "" {
			errMsg = err.Error()
		}
		return "", rawURL, fmt.Errorf("headless fetch failed: %s", errMsg)
	}
	if int64(stdout.Len()) > maxBytes {
		return "", rawURL, fmt.Errorf("%w: headless output exceeded %d bytes", ErrPayloadTooLarge, maxBytes)
	}
	return stdout.String(), rawURL, nil
}

type limitedWriter struct {
	buf   *bytes.Buffer
	limit int64
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	rem := w.limit - int64(w.buf.Len())
	if rem <= 0 {
		return len(p), nil
	}
	if int64(len(p)) > rem {
		p = p[:rem]
	}
	_, _ = w.buf.Write(p)
	return len(p), nil
}

var _ io.Writer = (*limitedWriter)(nil)

// sanitizedHeadlessEnv strips Aegys secrets and channel tokens before spawning the Playwright helper.
func sanitizedHeadlessEnv(rawURL string, maxBytes int64) []string {
	var out []string
	for _, kv := range os.Environ() {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(strings.TrimSpace(k))
		if isSensitiveHeadlessEnv(upper) {
			continue
		}
		out = append(out, kv)
	}
	out = append(out,
		"SCRAPER_URL="+strings.TrimSpace(rawURL),
		fmt.Sprintf("SCRAPER_MAX_BYTES=%d", maxBytes),
	)
	return out
}

func isSensitiveHeadlessEnv(upperKey string) bool {
	for _, needle := range []string{
		"SECRET", "TOKEN", "API_KEY", "APIKEY", "PASSWORD", "PASSWD", "PRIVATE_KEY",
		"GITHUB_TOKEN", "DISCORD_", "TELEGRAM_", "EVOLUTION_API_KEY", "AGY_GATEWAY_",
		"OPENAI_", "HOMEASSISTANT_TOKEN", "DISBOX_API_TOKEN", "PLANE_API_KEY",
	} {
		if strings.Contains(upperKey, needle) {
			return true
		}
	}
	return false
}
