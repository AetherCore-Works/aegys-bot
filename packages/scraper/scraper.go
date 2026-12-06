package scraper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	DefaultTimeout           = 12 * time.Second
	HardMaxTimeout           = 30 * time.Second
	DefaultMaxBodyBytes      = int64(2 << 20) // 2 MiB
	DefaultMaxMarkdownChars  = 16000
	DefaultMaxRedirects      = 5
	DefaultGlobalRatePerMin  = 20
	DefaultPerHostRatePerMin = 6
	DefaultUserAgent         = "AegysScraper/1.0 (+https://github.com/AetherCore-Works/aegys-bot)"
)

// Config configures the optional packages/scraper extractor and its mandatory security guards.
type Config struct {
	Timeout                   time.Duration
	MaxBodyBytes              int64
	MaxMarkdownChars          int
	MaxRedirects              int
	UserAgent                 string
	RateLimitPerMinute        int
	RateLimitPerHostPerMinute int

	// Optional headless SPA fallback (disabled by default).
	EnableHeadless  bool
	HeadlessBin     string
	HeadlessScript  string
	HeadlessFetcher HeadlessFetcher

	// AllowPrivateNetworksForTests disables SSRF IP blocking strictly for local httptest unit tests.
	// Never expose this setting in production configuration or .env files.
	AllowPrivateNetworksForTests bool
}

// Result contains the cleaned Markdown extraction, images, and page metadata for a scraped URL.
type Result struct {
	URL          string      `json:"url"`
	FinalURL     string      `json:"final_url"`
	Title        string      `json:"title,omitempty"`
	Description  string      `json:"description,omitempty"`
	ContentType  string      `json:"content_type,omitempty"`
	Markdown     string      `json:"markdown"`
	Images       []ImageInfo `json:"images,omitempty"`
	Excerpt      string      `json:"excerpt,omitempty"`
	WordCount    int         `json:"word_count"`
	UsedHeadless bool        `json:"used_headless"`
	Truncated    bool        `json:"truncated"`
	FetchedAt    time.Time   `json:"fetched_at"`
	DurationMs   int64       `json:"duration_ms"`
}

// Scraper fetches public web URLs with mandatory SSRF blocking, rigid timeouts, payload limits,
// per-host/global rate limiting, Readability HTML-to-Markdown conversion, and optional SPA headless fallback.
type Scraper struct {
	cfg      Config
	client   *http.Client
	limiter  *RateLimiter
	headless HeadlessFetcher
}

// New constructs a hardened Scraper instance with safe defaults.
func New(cfg Config) *Scraper {
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.Timeout > HardMaxTimeout {
		cfg.Timeout = HardMaxTimeout
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = DefaultMaxBodyBytes
	}
	if cfg.MaxMarkdownChars <= 0 {
		cfg.MaxMarkdownChars = DefaultMaxMarkdownChars
	}
	if cfg.MaxRedirects <= 0 {
		cfg.MaxRedirects = DefaultMaxRedirects
	}
	if strings.TrimSpace(cfg.UserAgent) == "" {
		cfg.UserAgent = DefaultUserAgent
	}
	if cfg.RateLimitPerMinute <= 0 {
		cfg.RateLimitPerMinute = DefaultGlobalRatePerMin
	}
	if cfg.RateLimitPerHostPerMinute <= 0 {
		cfg.RateLimitPerHostPerMinute = DefaultPerHostRatePerMin
	}

	dialer := &net.Dialer{
		Timeout:   minDuration(cfg.Timeout, 8*time.Second),
		KeepAlive: 15 * time.Second,
	}
	transport := &http.Transport{
		Proxy:                 nil, // Explicitly disable ambient HTTP_PROXY to preserve SSRF guarantees
		DialContext:           safeDialContext(dialer, cfg.AllowPrivateNetworksForTests),
		TLSHandshakeTimeout:   minDuration(cfg.Timeout, 8*time.Second),
		ResponseHeaderTimeout: cfg.Timeout,
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
		ForceAttemptHTTP2:     true,
	}

	maxRedirects := cfg.MaxRedirects
	allowPrivate := cfg.AllowPrivateNetworksForTests
	client := &http.Client{
		Transport: transport,
		Timeout:   cfg.Timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return fmt.Errorf("stopped after %d redirects", maxRedirects)
			}
			if _, err := ValidateURL(req.Context(), req.URL.String(), allowPrivate); err != nil {
				return err
			}
			return nil
		},
	}

	var hl HeadlessFetcher
	if cfg.EnableHeadless {
		if cfg.HeadlessFetcher != nil {
			hl = cfg.HeadlessFetcher
		} else {
			hl = NewNodePlaywrightFetcher(cfg.HeadlessBin, cfg.HeadlessScript)
		}
	}

	return &Scraper{
		cfg:      cfg,
		client:   client,
		limiter:  NewRateLimiter(cfg.RateLimitPerMinute, cfg.RateLimitPerHostPerMinute),
		headless: hl,
	}
}

// ConfigSnapshot returns the active normalized configuration limits (safe for status/UI display).
func (s *Scraper) ConfigSnapshot() Config {
	return s.cfg
}

// Fetch validates rawURL, enforces rate limiting, fetches content within strict timeout/payload bounds,
// extracts clean Readability Markdown, and optionally invokes the headless fallback for JS SPA shells.
func (s *Scraper) Fetch(ctx context.Context, rawURL string) (Result, error) {
	started := time.Now()
	parsedURL, err := ValidateURL(ctx, rawURL, s.cfg.AllowPrivateNetworksForTests)
	if err != nil {
		return Result{}, err
	}
	if err := s.limiter.Allow(parsedURL.Hostname()); err != nil {
		return Result{}, err
	}

	fetchCtx, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
	defer cancel()

	bodyBytes, contentType, finalURL, err := s.fetchHTTP(fetchCtx, parsedURL.String())
	if err != nil {
		return Result{}, err
	}

	finalParsed, _ := url.Parse(finalURL)
	if finalParsed == nil {
		finalParsed = parsedURL
	}

	res := Result{
		URL:         parsedURL.String(),
		FinalURL:    finalParsed.String(),
		ContentType: contentType,
		FetchedAt:   time.Now().UTC(),
	}

	lowerCT := strings.ToLower(contentType)
	switch {
	case strings.Contains(lowerCT, "application/json") || strings.Contains(lowerCT, "+json"):
		res.Title = finalParsed.Host + finalParsed.Path
		res.Markdown = formatJSONAsMarkdown(bodyBytes)

	case strings.Contains(lowerCT, "text/markdown") || strings.Contains(lowerCT, "text/plain"):
		res.Title = finalParsed.Host + finalParsed.Path
		res.Markdown = strings.TrimSpace(string(bodyBytes))

	default:
		rawHTML := string(bodyBytes)
		doc := ExtractHTMLToMarkdown(rawHTML, finalParsed)

		// Optional headless fallback when page is an empty JS SPA shell.
		if s.headless != nil && looksLikeEmptySPA(rawHTML, doc.Markdown) {
			if hlHTML, hlURL, hlErr := s.headless.FetchHTML(fetchCtx, finalParsed.String(), s.cfg.MaxBodyBytes); hlErr == nil && strings.TrimSpace(hlHTML) != "" {
				hlParsed, _ := url.Parse(hlURL)
				if hlParsed == nil {
					hlParsed = finalParsed
				}
				hlDoc := ExtractHTMLToMarkdown(hlHTML, hlParsed)
				if len(hlDoc.Markdown) > len(doc.Markdown) {
					doc = hlDoc
					res.UsedHeadless = true
					res.FinalURL = hlParsed.String()
				}
			}
		}

		res.Title = doc.Title
		res.Description = doc.Description
		res.Markdown = doc.Markdown
		res.Images = doc.Images
	}

	if len(res.Markdown) > s.cfg.MaxMarkdownChars {
		res.Markdown = truncateRunes(res.Markdown, s.cfg.MaxMarkdownChars)
		res.Truncated = true
	}
	res.WordCount = len(strings.Fields(res.Markdown))
	res.Excerpt = buildExcerpt(res.Markdown, res.Description, 420)
	res.DurationMs = time.Since(started).Milliseconds()
	return res, nil
}

func (s *Scraper) fetchHTTP(ctx context.Context, targetURL string) ([]byte, string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, "", "", fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}
	req.Header.Set("User-Agent", s.cfg.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/markdown,text/plain,application/json;q=0.9,*/*;q=0.5")
	req.Header.Set("Accept-Language", "pt-BR,pt;q=0.9,en-US;q=0.8,en;q=0.7")

	resp, err := s.client.Do(req)
	if err != nil {
		if errors.Is(err, ErrSSRFBlocked) {
			return nil, "", "", err
		}
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			return nil, "", "", fmt.Errorf("%w: fetch exceeded %s", ErrTimeout, s.cfg.Timeout)
		}
		return nil, "", "", fmt.Errorf("HTTP fetch failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", "", fmt.Errorf("upstream HTTP %d (%s)", resp.StatusCode, resp.Status)
	}
	if resp.ContentLength > s.cfg.MaxBodyBytes {
		return nil, "", "", fmt.Errorf("%w: Content-Length %d exceeds %d bytes", ErrPayloadTooLarge, resp.ContentLength, s.cfg.MaxBodyBytes)
	}

	ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if !isReadableContentType(ct) {
		return nil, "", "", fmt.Errorf("unsupported Content-Type %q (only HTML, Markdown, plain text, or JSON are supported)", ct)
	}

	limited := io.LimitReader(resp.Body, s.cfg.MaxBodyBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", "", fmt.Errorf("%w: read exceeded %s", ErrTimeout, s.cfg.Timeout)
		}
		return nil, "", "", fmt.Errorf("reading response body failed: %w", err)
	}
	if int64(len(raw)) > s.cfg.MaxBodyBytes {
		return nil, "", "", fmt.Errorf("%w: body exceeded %d bytes", ErrPayloadTooLarge, s.cfg.MaxBodyBytes)
	}

	finalURL := targetURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	return raw, ct, finalURL, nil
}

// FormatForPrompt wraps an extracted Result into a clean, bounded context block for LLM prompts.
func FormatForPrompt(res Result, maxChars int) string {
	if maxChars <= 0 {
		maxChars = 10000
	}
	body := res.Markdown
	if len(body) > maxChars {
		body = truncateRunes(body, maxChars) + "\n...[truncated]"
	}
	var b strings.Builder
	b.WriteString("[Web Page Context]\n")
	if res.Title != "" {
		b.WriteString("Title: " + res.Title + "\n")
	}
	b.WriteString("URL: " + res.FinalURL + "\n")
	if res.Description != "" {
		b.WriteString("Description: " + res.Description + "\n")
	}
	b.WriteString("\n" + body)
	if len(res.Images) > 0 {
		limit := min(len(res.Images), 25)
		b.WriteString(fmt.Sprintf("\n\nExtracted Images (%d):\n", len(res.Images)))
		for i := 0; i < limit; i++ {
			img := res.Images[i]
			if img.Alt != "" {
				b.WriteString(fmt.Sprintf("- %s: %s\n", img.Alt, img.URL))
			} else {
				b.WriteString(fmt.Sprintf("- %s\n", img.URL))
			}
		}
	}
	return strings.TrimSpace(b.String())
}

func isReadableContentType(ct string) bool {
	if ct == "" {
		return true
	}
	lower := strings.ToLower(ct)
	for _, allowed := range []string{
		"text/",
		"application/xhtml+xml",
		"application/xml",
		"application/json",
		"+json",
		"+xml",
	} {
		if strings.Contains(lower, allowed) {
			return true
		}
	}
	return false
}

func formatJSONAsMarkdown(raw []byte) string {
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "```json\n" + strings.TrimSpace(string(raw)) + "\n```"
	}
	pretty, err := json.MarshalIndent(parsed, "", "  ")
	if err != nil {
		return "```json\n" + strings.TrimSpace(string(raw)) + "\n```"
	}
	return "```json\n" + string(pretty) + "\n```"
}

func buildExcerpt(md, desc string, maxLen int) string {
	if strings.TrimSpace(desc) != "" {
		return truncateRunes(strings.TrimSpace(desc), maxLen)
	}
	plain := strings.TrimSpace(md)
	if plain == "" {
		return ""
	}
	return truncateRunes(plain, maxLen)
}

func truncateRunes(s string, maxLen int) string {
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return strings.TrimSpace(string(r[:maxLen])) + "…"
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
