package sentinel

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const maxCollectorBytes = 5 << 20 // 5 MiB safety cap per fetched document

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
	HTTPClient       *http.Client
	UserAgent        string
	PlaywrightBin    string // e.g. "node"
	PlaywrightScript string // e.g. "scripts/sentinel-playwright.mjs"
	AllowScripts     bool
}

// NewMultiCollector builds a collector with safe defaults.
func NewMultiCollector(playwrightBin, playwrightScript string, allowScripts bool) *MultiCollector {
	if strings.TrimSpace(playwrightBin) == "" {
		playwrightBin = "node"
	}
	if strings.TrimSpace(playwrightScript) == "" {
		playwrightScript = "scripts/sentinel-playwright.mjs"
	}
	return &MultiCollector{
		HTTPClient:       &http.Client{Timeout: 30 * time.Second},
		UserAgent:        "AegysSentinel/1.0 (+https://github.com/AetherCore-Works/aegys-bot)",
		PlaywrightBin:    playwrightBin,
		PlaywrightScript: playwrightScript,
		AllowScripts:     allowScripts,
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

	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(httpReq)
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
	if strings.TrimSpace(req.Command) == "" {
		return FetchResult{}, fmt.Errorf("script collector requires a command")
	}
	cmd := exec.CommandContext(ctx, req.Command, req.Args...)
	if req.URL != "" {
		cmd.Env = append(os.Environ(), "AEGYS_TARGET_URL="+req.URL)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitedBuffer{buf: &stdout, limit: maxCollectorBytes}
	cmd.Stderr = &limitedBuffer{buf: &stderr, limit: 16 << 10}
	if err := cmd.Run(); err != nil {
		return FetchResult{}, fmt.Errorf("script collector %q failed: %w (stderr: %s)", req.Command, err, strings.TrimSpace(stderr.String()))
	}
	return FetchResult{
		Body:       stdout.Bytes(),
		StatusCode: http.StatusOK,
		FinalURL:   req.URL,
	}, nil
}

func (c *MultiCollector) fetchPlaywright(ctx context.Context, req FetchRequest) (FetchResult, error) {
	if !c.AllowScripts {
		return FetchResult{}, fmt.Errorf("playwright collector is disabled (set SENTINEL_ALLOW_SCRIPTS=true to enable)")
	}
	if strings.TrimSpace(req.URL) == "" {
		return FetchResult{}, fmt.Errorf("playwright collector requires a url")
	}

	bin := strings.TrimSpace(req.Command)
	if bin == "" {
		bin = c.PlaywrightBin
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
