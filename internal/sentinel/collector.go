package sentinel

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	maxCollectorBytes   = 5 << 20 // 5 MiB safety cap per fetched document
	maxRedirects        = 5
	defaultScriptTimout = 30 * time.Second
)

// FetchRequest specifies how a Sentinel pipeline acquires raw content.
type FetchRequest struct {
	Collector       string // http | script | playwright
	URL             string
	Method          string
	Headers         map[string]string
	Body            []byte
	Command         string
	Args            []string
	WaitSelector    string
	ExtractSelector string
	Timeout         time.Duration
}

// FetchResult holds the acquired payload returned by a Collector.
type FetchResult struct {
	Body        []byte
	ContentType string
	StatusCode  int
	FinalURL    string
}

// Collector abstracts lightweight HTTP, custom Script, and Playwright browser scraping.
type Collector interface {
	Fetch(ctx context.Context, req FetchRequest) (FetchResult, error)
}

// MultiCollector dispatches fetch requests to HTTP, Script, or Playwright backends.
type MultiCollector struct {
	HTTPClient            *http.Client
	UserAgent             string
	PlaywrightBin         string // e.g. "node"
	PlaywrightScript      string // e.g. "scripts/sentinel-playwright.mjs"
	AllowScripts          bool
	AllowPrivateURLs      bool     // Default false: SSRF guard blocks loopback/private/metadata IPs
	AllowedScriptCommands []string // Optional allowlist of permitted executable names/paths when AllowScripts=true
}

// NewMultiCollector builds a collector with safe defaults (SSRF protection enabled, scripts disabled).
func NewMultiCollector(playwrightBin, playwrightScript string, allowScripts bool) *MultiCollector {
	if strings.TrimSpace(playwrightBin) == "" {
		playwrightBin = "node"
	}
	if strings.TrimSpace(playwrightScript) == "" {
		playwrightScript = "scripts/sentinel-playwright.mjs"
	}
	return &MultiCollector{
		UserAgent:        "AegysSentinel/1.0 (+https://github.com/AetherCore-Works/aegys-bot)",
		PlaywrightBin:    playwrightBin,
		PlaywrightScript: playwrightScript,
		AllowScripts:     allowScripts,
		AllowPrivateURLs: false,
	}
}

func (c *MultiCollector) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	allowPrivate := c.AllowPrivateURLs
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 15 * time.Second,
	}
	transport := &http.Transport{
		Proxy:                 nil, // Disable ambient HTTP_PROXY so SSRF checks cannot be bypassed
		DialContext:           safeSentinelDialContext(dialer, allowPrivate),
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 25 * time.Second,
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return fmt.Errorf("stopped after %d redirects", maxRedirects)
			}
			if _, err := ValidateTargetURL(req.Context(), req.URL.String(), allowPrivate); err != nil {
				return err
			}
			return nil
		},
	}
}

func (c *MultiCollector) Fetch(ctx context.Context, req FetchRequest) (FetchResult, error) {
	mode := strings.ToLower(strings.TrimSpace(req.Collector))
	if mode == "" {
		mode = CollectorHTTP
	}
	if req.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}

	switch mode {
	case CollectorHTTP:
		return c.fetchHTTP(ctx, req)
	case CollectorScript:
		return c.fetchScript(ctx, req)
	case CollectorPlaywright:
		return c.fetchPlaywright(ctx, req)
	default:
		return FetchResult{}, fmt.Errorf("unsupported collector %q (supported: http, script, playwright)", mode)
	}
}

func (c *MultiCollector) fetchHTTP(ctx context.Context, req FetchRequest) (FetchResult, error) {
	if strings.TrimSpace(req.URL) == "" {
		return FetchResult{}, fmt.Errorf("http collector requires a url")
	}
	if _, err := ValidateTargetURL(ctx, req.URL, c.AllowPrivateURLs); err != nil {
		return FetchResult{}, err
	}

	method := strings.TrimSpace(req.Method)
	if method == "" {
		method = http.MethodGet
	}
	var bodyReader io.Reader
	if len(req.Body) > 0 {
		bodyReader = bytes.NewReader(req.Body)
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, req.URL, bodyReader)
	if err != nil {
		return FetchResult{}, err
	}
	httpReq.Header.Set("User-Agent", c.UserAgent)
	for k, v := range req.Headers {
		if strings.TrimSpace(k) != "" {
			httpReq.Header.Set(k, v)
		}
	}

	resp, err := c.httpClient().Do(httpReq)
	if err != nil {
		return FetchResult{}, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxCollectorBytes))
	if err != nil {
		return FetchResult{}, err
	}
	if resp.StatusCode >= 400 {
		return FetchResult{
			Body:        raw,
			ContentType: resp.Header.Get("Content-Type"),
			StatusCode:  resp.StatusCode,
			FinalURL:    resp.Request.URL.String(),
		}, fmt.Errorf("http %s %s returned %d: %s", method, req.URL, resp.StatusCode, truncateText(strings.TrimSpace(string(raw)), 200))
	}
	return FetchResult{
		Body:        raw,
		ContentType: resp.Header.Get("Content-Type"),
		StatusCode:  resp.StatusCode,
		FinalURL:    resp.Request.URL.String(),
	}, nil
}

func (c *MultiCollector) fetchScript(ctx context.Context, req FetchRequest) (FetchResult, error) {
	if !c.AllowScripts {
		return FetchResult{}, fmt.Errorf("script collector is disabled (set SENTINEL_ALLOW_SCRIPTS=true to enable)")
	}
	command := strings.TrimSpace(req.Command)
	if command == "" {
		return FetchResult{}, fmt.Errorf("script collector requires a command")
	}
	if err := c.validateScriptCommand(command); err != nil {
		return FetchResult{}, err
	}
	if strings.TrimSpace(req.URL) != "" {
		if _, err := ValidateTargetURL(ctx, req.URL, c.AllowPrivateURLs); err != nil {
			return FetchResult{}, err
		}
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultScriptTimout)
		defer cancel()
	}

	cmd := exec.CommandContext(ctx, command, req.Args...)
	cmd.Env = sanitizedScriptEnv(req.URL)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitedBuffer{buf: &stdout, limit: maxCollectorBytes}
	cmd.Stderr = &limitedBuffer{buf: &stderr, limit: 16 << 10}
	if err := cmd.Run(); err != nil {
		return FetchResult{}, fmt.Errorf("script collector %q failed: %w (stderr: %s)", command, err, strings.TrimSpace(stderr.String()))
	}
	return FetchResult{
		Body:       stdout.Bytes(),
		StatusCode: http.StatusOK,
		FinalURL:   req.URL,
	}, nil
}

func (c *MultiCollector) validateScriptCommand(command string) error {
	if strings.ContainsAny(command, ";|&`$<>") || strings.Contains(command, "..") {
		return fmt.Errorf("script collector rejected unsafe command %q", command)
	}
	base := strings.ToLower(filepath.Base(command))
	// When an explicit command allowlist is configured, enforce exact match on command or basename.
	if len(c.AllowedScriptCommands) > 0 {
		for _, allowed := range c.AllowedScriptCommands {
			a := strings.TrimSpace(allowed)
			if a == "" {
				continue
			}
			if strings.EqualFold(command, a) || strings.EqualFold(base, strings.ToLower(filepath.Base(a))) {
				return nil
			}
		}
		return fmt.Errorf("script command %q is not in SENTINEL_ALLOWED_SCRIPT_COMMANDS allowlist", command)
	}
	// Block interactive shell binaries by default unless explicitly allowlisted.
	switch strings.TrimSuffix(base, ".exe") {
	case "sh", "bash", "zsh", "fish", "cmd", "powershell", "pwsh":
		return fmt.Errorf("shell interpreter %q blocked by default; specify the script runtime directly or allowlist it via SENTINEL_ALLOWED_SCRIPT_COMMANDS", command)
	}
	return nil
}

// sanitizedScriptEnv returns a filtered environment for script/Playwright subprocesses
// that strips Aegys secrets, channel tokens, and API keys to limit blast radius.
func sanitizedScriptEnv(targetURL string) []string {
	var out []string
	for _, kv := range os.Environ() {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(strings.TrimSpace(k))
		if isSensitiveEnvKey(upper) {
			continue
		}
		out = append(out, kv)
	}
	if strings.TrimSpace(targetURL) != "" {
		out = append(out, "AEGYS_TARGET_URL="+strings.TrimSpace(targetURL))
	}
	return out
}

func isSensitiveEnvKey(upperKey string) bool {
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

func (c *MultiCollector) fetchPlaywright(ctx context.Context, req FetchRequest) (FetchResult, error) {
	if !c.AllowScripts {
		return FetchResult{}, fmt.Errorf("playwright collector is disabled (set SENTINEL_ALLOW_SCRIPTS=true to enable)")
	}
	if strings.TrimSpace(req.URL) == "" {
		return FetchResult{}, fmt.Errorf("playwright collector requires a url")
	}
	if _, err := ValidateTargetURL(ctx, req.URL, c.AllowPrivateURLs); err != nil {
		return FetchResult{}, err
	}

	bin := strings.TrimSpace(req.Command)
	if bin == "" {
		bin = c.PlaywrightBin
	}
	if err := c.validateScriptCommand(bin); err != nil {
		return FetchResult{}, err
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
	}

	args := make([]string, 0, len(req.Args)+8)
	if len(req.Args) > 0 {
		args = append(args, req.Args...)
	} else {
		args = append(args, c.PlaywrightScript)
	}
	args = append(args, "--url", req.URL)
	if strings.TrimSpace(req.WaitSelector) != "" {
		args = append(args, "--wait-selector", req.WaitSelector)
	}
	if strings.TrimSpace(req.ExtractSelector) != "" {
		args = append(args, "--extract-selector", req.ExtractSelector)
	}
	if req.Timeout > 0 {
		args = append(args, "--timeout-ms", strconv.FormatInt(req.Timeout.Milliseconds(), 10))
	}

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = sanitizedScriptEnv(req.URL)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitedBuffer{buf: &stdout, limit: maxCollectorBytes}
	cmd.Stderr = &limitedBuffer{buf: &stderr, limit: 16 << 10}
	if err := cmd.Run(); err != nil {
		return FetchResult{}, fmt.Errorf("playwright collector failed: %w (stderr: %s)", err, strings.TrimSpace(stderr.String()))
	}
	return FetchResult{
		Body:        stdout.Bytes(),
		ContentType: "text/html; charset=utf-8",
		StatusCode:  http.StatusOK,
		FinalURL:    req.URL,
	}, nil
}

type limitedBuffer struct {
	buf   *bytes.Buffer
	limit int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	remaining := l.limit - l.buf.Len()
	if remaining <= 0 {
		return len(p), nil
	}
	if len(p) > remaining {
		_, _ = l.buf.Write(p[:remaining])
		return len(p), nil
	}
	return l.buf.Write(p)
}
