package scraper

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSSRFGuardBlocksPrivateAndSpecialTargets(t *testing.T) {
	blockedIPs := []string{
		"127.0.0.1",
		"127.0.0.254",
		"10.0.0.1",
		"172.16.0.1",
		"172.31.255.254",
		"192.168.1.10",
		"169.254.169.254",
		"100.64.0.1",
		"0.0.0.0",
		"224.0.0.1",
		"255.255.255.255",
		"::1",
		"::",
		"fe80::1",
		"fc00::1",
		"fd12:3456::1",
		"::ffff:127.0.0.1",
		"::ffff:169.254.169.254",
		"::ffff:10.0.0.5",
		"64:ff9b::10.0.0.1",
	}
	for _, raw := range blockedIPs {
		ip := net.ParseIP(raw)
		if !IsBlockedIP(ip) {
			t.Fatalf("expected IP %q to be blocked by SSRF guard", raw)
		}
	}

	publicIPs := []string{"1.1.1.1", "8.8.8.8", "93.184.216.34", "2606:4700:4700::1111"}
	for _, raw := range publicIPs {
		ip := net.ParseIP(raw)
		if IsBlockedIP(ip) {
			t.Fatalf("expected public IP %q to be allowed", raw)
		}
	}

	blockedURLs := []string{
		"http://127.0.0.1:8088/api/health",
		"http://localhost:8090/healthz",
		"http://sub.localhost/test",
		"http://[::1]:8080/",
		"http://[::ffff:127.0.0.1]/",
		"http://10.0.0.1/admin",
		"http://192.168.0.1/router",
		"http://169.254.169.254/latest/meta-data/",
		"http://metadata.google.internal/computeMetadata/v1/",
		"http://host.docker.internal:8085/",
		"file:///etc/passwd",
		"ftp://example.com/file",
		"gopher://127.0.0.1:6379/_INFO",
		"http://user:pass@1.1.1.1/",
	}
	sc := New(Config{})
	for _, u := range blockedURLs {
		_, err := sc.Fetch(context.Background(), u)
		if !errors.Is(err, ErrSSRFBlocked) {
			t.Fatalf("expected ErrSSRFBlocked for %q, got %v", u, err)
		}
	}
}

func TestReadabilityHTMLToMarkdownExtraction(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html>
<html>
<head>
  <title>Go Concurrency Guide</title>
  <meta name="description" content="Practical patterns for Go goroutines and channels.">
  <style>.nav { color: red; }</style>
</head>
<body>
  <header><nav><a href="/home">Home</a> <a href="/pricing">Pricing</a></nav></header>
  <main>
    <article>
      <h1>Go Concurrency Guide</h1>
      <p>Use <strong>goroutines</strong> and <em>channels</em> carefully. Read the <a href="/docs/context">context docs</a> for cancellation.</p>
      <h2>Example Code</h2>
      <pre><code class="language-go">ctx, cancel := context.WithTimeout(bg, time.Second)
defer cancel()</code></pre>
      <ul>
        <li>Always cancel contexts</li>
        <li>Bound worker pools</li>
      </ul>
      <table>
        <tr><th>Mode</th><th>Latency</th></tr>
        <tr><td>HTTP</td><td>Fast</td></tr>
      </table>
      <blockquote>Keep concurrency simple.</blockquote>
    </article>
  </main>
  <footer>Copyright 2026 Boilerplate Footer</footer>
  <script>alert("xss")</script>
</body>
</html>`))
	}))
	defer srv.Close()

	sc := New(Config{AllowPrivateNetworksForTests: true})
	res, err := sc.Fetch(context.Background(), srv.URL+"/articles/concurrency")
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	if res.Title != "Go Concurrency Guide" {
		t.Fatalf("unexpected title: %q", res.Title)
	}
	if res.Description != "Practical patterns for Go goroutines and channels." {
		t.Fatalf("unexpected description: %q", res.Description)
	}
	if strings.Contains(res.Markdown, "Boilerplate Footer") || strings.Contains(res.Markdown, "alert(\"xss\")") || strings.Contains(res.Markdown, "Pricing") {
		t.Fatalf("boilerplate leaked into markdown:\n%s", res.Markdown)
	}
	wantParts := []string{
		"# Go Concurrency Guide",
		"**goroutines**",
		"*channels*",
		"[context docs](" + srv.URL + "/docs/context)",
		"```go",
		"ctx, cancel := context.WithTimeout(bg, time.Second)",
		"- Always cancel contexts",
		"| Mode | Latency |",
		"> Keep concurrency simple.",
	}
	for _, want := range wantParts {
		if !strings.Contains(res.Markdown, want) {
			t.Fatalf("expected %q in markdown:\n%s", want, res.Markdown)
		}
	}

	promptCtx := FormatForPrompt(res, 4000)
	if !strings.Contains(promptCtx, "[Web Page Context]") || !strings.Contains(promptCtx, "Title: Go Concurrency Guide") {
		t.Fatalf("unexpected FormatForPrompt output:\n%s", promptCtx)
	}
}

func TestWikipediaQuotedAttrAndImageExtraction(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html>
<html>
<head>
  <title>The Hunger Games (filme) – Wikipédia</title>
  <meta property="og:image" content="https://upload.wikimedia.org/wikipedia/pt/poster.jpg">
</head>
<body>
  <div id="mw-content-text">
    <div class="mw-parser-output">
      <table class="infobox" data-mw='{"parts":[{"template":{"params":{"roteiro":{"wt":"Gary Ross<br/>[[Suzanne Collins]]<br/>Billy Ray"}}}}]}'>
        <tr><th>Direção</th><td>Gary Ross</td></tr>
      </table>
      <figure>
        <a href="/wiki/File:Cast.jpg"><img src="//upload.wikimedia.org/wikipedia/commons/thumb/cast.jpg" alt="Elenco principal" width="220" height="160"></a>
        <figcaption>Elenco em 2012</figcaption>
      </figure>
      <img src="https://example.com/pixel.gif" width="1" height="1" alt="tracker">
      <img src="/static/images/wikimedia-button.png" width="88" height="31">
      <p>The Hunger Games é um filme norte-americano de 2012 baseado no romance homônimo de Suzanne Collins, dirigido por Gary Ross e estrelado por Jennifer Lawrence.</p>
      <span class="mw-editsection">[editar | editar código-fonte]</span>
    </div>
  </div>
</body>
</html>`))
	}))
	defer srv.Close()

	sc := New(Config{AllowPrivateNetworksForTests: true})
	res, err := sc.Fetch(context.Background(), srv.URL+"/wiki/The_Hunger_Games_(filme)")
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	if strings.Contains(res.Markdown, `"roteiro"`) || strings.Contains(res.Markdown, `data-mw`) || strings.Contains(res.Markdown, `editar código-fonte`) {
		t.Fatalf("quoted attribute or editsection leaked into markdown:\n%s", res.Markdown)
	}
	if !strings.Contains(res.Markdown, "| Direção | Gary Ross |") || !strings.Contains(res.Markdown, "Jennifer Lawrence") {
		t.Fatalf("expected clean article text and infobox row, got:\n%s", res.Markdown)
	}
	if len(res.Images) != 2 {
		t.Fatalf("expected 2 meaningful images (og:image + cast), got %d: %+v", len(res.Images), res.Images)
	}
	if res.Images[0].URL != "https://upload.wikimedia.org/wikipedia/pt/poster.jpg" {
		t.Fatalf("unexpected first image (og:image): %+v", res.Images[0])
	}
	if !strings.HasSuffix(res.Images[1].URL, "://upload.wikimedia.org/wikipedia/commons/thumb/cast.jpg") || res.Images[1].Alt != "Elenco principal" {
		t.Fatalf("unexpected second image: %+v", res.Images[1])
	}
	promptCtx := FormatForPrompt(res, 100)
	if !strings.Contains(promptCtx, "Extracted Images (2):") || !strings.Contains(promptCtx, "upload.wikimedia.org/wikipedia/pt/poster.jpg") {
		t.Fatalf("expected Extracted Images preserved in prompt context even when body truncated:\n%s", promptCtx)
	}
}

func TestPayloadLimitTimeoutAndRateLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/huge":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(strings.Repeat("A", 4096)))
		case "/slow":
			time.Sleep(400 * time.Millisecond)
			_, _ = w.Write([]byte("too late"))
		case "/ok":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok","items":[1,2,3]}`))
		}
	}))
	defer srv.Close()

	// 1. Payload limit enforcement
	scSmall := New(Config{
		MaxBodyBytes:                 512,
		AllowPrivateNetworksForTests: true,
	})
	if _, err := scSmall.Fetch(context.Background(), srv.URL+"/huge"); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge, got %v", err)
	}

	// 2. Rigid timeout enforcement
	scFast := New(Config{
		Timeout:                      120 * time.Millisecond,
		AllowPrivateNetworksForTests: true,
	})
	if _, err := scFast.Fetch(context.Background(), srv.URL+"/slow"); !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected ErrTimeout, got %v", err)
	}

	// 3. Per-host rate limit enforcement + JSON formatting
	scRate := New(Config{
		RateLimitPerMinute:           10,
		RateLimitPerHostPerMinute:    2,
		AllowPrivateNetworksForTests: true,
	})
	res, err := scRate.Fetch(context.Background(), srv.URL+"/ok")
	if err != nil || !strings.Contains(res.Markdown, "```json") || !strings.Contains(res.Markdown, `"status": "ok"`) {
		t.Fatalf("expected clean JSON markdown on 1st call, got res=%+v err=%v", res, err)
	}
	if _, err := scRate.Fetch(context.Background(), srv.URL+"/ok"); err != nil {
		t.Fatalf("2nd call within per-host limit failed: %v", err)
	}
	if _, err := scRate.Fetch(context.Background(), srv.URL+"/ok"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited on 3rd call, got %v", err)
	}
}

type fakeHeadless struct {
	called bool
	html   string
}

func (f *fakeHeadless) FetchHTML(_ context.Context, rawURL string, _ int64) (string, string, error) {
	f.called = true
	return f.html, rawURL, nil
}

func TestHeadlessSPAFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><html><head><title>SPA App</title></head><body><div id="root"></div><noscript>You need to enable JavaScript to run this app.</noscript></body></html>`))
	}))
	defer srv.Close()

	hl := &fakeHeadless{
		html: `<!doctype html><html><head><title>Rendered SPA Docs</title></head><body><main><h1>Rendered SPA Docs</h1><p>This content was rendered dynamically by the client-side React application with complete API reference details and installation instructions for developers.</p></main></body></html>`,
	}
	sc := New(Config{
		EnableHeadless:               true,
		HeadlessFetcher:              hl,
		AllowPrivateNetworksForTests: true,
	})

	res, err := sc.Fetch(context.Background(), srv.URL+"/spa")
	if err != nil {
		t.Fatalf("Fetch SPA failed: %v", err)
	}
	if !hl.called || !res.UsedHeadless {
		t.Fatalf("expected headless fallback to activate on empty SPA shell, called=%v used=%v", hl.called, res.UsedHeadless)
	}
	if res.Title != "Rendered SPA Docs" || !strings.Contains(res.Markdown, "rendered dynamically") {
		t.Fatalf("unexpected rendered SPA result: %+v", res)
	}

	// Verify headless subprocess env strips secrets and rejects SSRF targets.
	t.Setenv("AEGYS_API_SECRET", "super-secret-do-not-leak")
	for _, kv := range sanitizedHeadlessEnv("https://example.com", 1024) {
		if strings.HasPrefix(kv, "AEGYS_API_SECRET=") {
			t.Fatal("expected sensitive secret env var stripped from headless subprocess")
		}
	}
	nf := NewNodePlaywrightFetcher("node", "packages/scraper/headless.mjs")
	if _, _, err := nf.FetchHTML(context.Background(), "http://127.0.0.1:8088", 1024); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected ErrSSRFBlocked on headless FetchHTML for localhost, got %v", err)
	}
}
