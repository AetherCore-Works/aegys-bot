package sentinel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AetherCore-Works/aegys-bot/internal/channels"
)

type sentAlert struct {
	Recipient string
	Text      string
}

type fakeSender struct {
	mu      sync.Mutex
	history []sentAlert
}

func (f *fakeSender) Platform() string { return "mock" }

func (f *fakeSender) Send(_ context.Context, recipient, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.history = append(f.history, sentAlert{Recipient: recipient, Text: text})
	return nil
}

func (f *fakeSender) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.history)
}

func (f *fakeSender) lastText() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.history) == 0 {
		return ""
	}
	return f.history[len(f.history)-1].Text
}

func TestCronScheduleParsingAndMatching(t *testing.T) {
	sched, err := ParseSchedule("0 */4 * * *")
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	t0 := time.Date(2026, 5, 10, 8, 0, 0, 0, time.UTC)
	if !sched.Matches(t0) {
		t.Fatalf("expected 08:00 to match '0 */4 * * *'")
	}
	if sched.Matches(t0.Add(time.Hour)) {
		t.Fatalf("did not expect 09:00 to match '0 */4 * * *'")
	}
	if !sched.IsDue(t0, time.Time{}) {
		t.Fatalf("expected first run at matching minute to be due")
	}
	if sched.IsDue(t0.Add(20*time.Second), t0) {
		t.Fatalf("expected second check within same minute not to re-fire")
	}
	next := sched.Next(t0)
	wantNext := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	if !next.Equal(wantNext) {
		t.Fatalf("expected next=%s, got %s", wantNext, next)
	}

	every, err := ParseSchedule("@every 2h")
	if err != nil {
		t.Fatalf("unexpected @every error: %v", err)
	}
	if !every.IsDue(t0, time.Time{}) {
		t.Fatal("expected @every with zero lastRun to be due")
	}
	if every.IsDue(t0.Add(90*time.Minute), t0) {
		t.Fatal("expected @every 2h not due after 90m")
	}
	if !every.IsDue(t0.Add(2*time.Hour), t0) {
		t.Fatal("expected @every 2h due after 2h")
	}

	morning, err := ParseSchedule("@morning")
	if err != nil {
		t.Fatalf("unexpected @morning error: %v", err)
	}
	if !morning.Matches(time.Date(2026, 5, 10, 8, 0, 0, 0, time.UTC)) {
		t.Fatal("expected @morning to match 08:00")
	}

	if _, err := ParseSchedule("invalid cron"); err == nil {
		t.Fatal("expected error for invalid cron expression")
	}
	if _, err := ParseSchedule("@every 10s"); err == nil {
		t.Fatal("expected error for sub-minute @every duration")
	}
}

func TestPriceExtractionFormats(t *testing.T) {
	cases := []struct {
		raw  string
		want float64
	}{
		{"R$ 1.299,90", 1299.90},
		{"R$ 4.199", 4199.00},
		{"R$ 3.699", 3699.00},
		{"$499.99", 499.99},
		{"US$ 2,499.50", 2499.50},
		{"899,00", 899.00},
		{"3499", 3499.00},
	}
	for _, tc := range cases {
		got, ok := ParsePrice(tc.raw)
		if !ok || got != tc.want {
			t.Errorf("ParsePrice(%q) = (%v, %v), want (%v, true)", tc.raw, got, ok, tc.want)
		}
	}

	htmlPage := `<html><head><script type="application/ld+json">{"@type":"Product","offers":{"price":"3599.90","availability":"https://schema.org/InStock"}}</script></head></html>`
	p, ok, stock := ExtractPriceFromJSONLD(htmlPage)
	if !ok || p != 3599.90 || stock == nil || !*stock {
		t.Fatalf("unexpected JSON-LD extraction: price=%v ok=%v stock=%v", p, ok, stock)
	}
}

func TestPriceMonitorTargetStockAndNoNoise(t *testing.T) {
	var step atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch step.Load() {
		case 0:
			_, _ = w.Write([]byte(`{"offers":{"price":4200.00,"in_stock":true}}`))
		case 1, 2:
			_, _ = w.Write([]byte(`{"offers":{"price":3750.00,"in_stock":true}}`))
		case 3:
			_, _ = w.Write([]byte(`{"offers":{"price":3750.00,"in_stock":false}}`))
		default:
			_, _ = w.Write([]byte(`{"offers":{"price":3750.00,"in_stock":true}}`))
		}
	}))
	defer ts.Close()

	reg := channels.NewRegistry()
	mockCh := &fakeSender{}
	reg.Register(mockCh)

	statePath := filepath.Join(t.TempDir(), "state.json")
	store, err := NewStateStore(statePath)
	if err != nil {
		t.Fatal(err)
	}

	testCol := NewMultiCollector("", "", false)
	testCol.AllowPrivateURLs = true
	useAI := false
	eng, err := NewEngine(EngineOptions{
		Config: ConfigFile{
			DefaultNotify: []NotifyTarget{{Platform: "mock", Recipient: "admin"}},
			Jobs: []JobConfig{{
				ID:         "gpu-watch",
				Name:       "GPU Watch",
				Type:       TypePrice,
				Schedule:   "0 */4 * * *",
				Enabled:    true,
				UseLocalAI: &useAI,
				Price: &PriceConfig{
					ProductName:     "RTX 4070 Super",
					URL:             ts.URL,
					Currency:        "BRL",
					TargetPrice:     3800.00,
					NotifyOnRestock: true,
					PriceJSONPath:   "offers.price",
					StockJSONPath:   "offers.in_stock",
				},
			}},
		},
		Collector: testCol,
		State:     store,
		Registry:  reg,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	// Step 0: Price above target -> silent (zero noise)
	res0, err := eng.RunJob(ctx, "gpu-watch", true)
	if err != nil || res0.ShouldNotify || mockCh.count() != 0 {
		t.Fatalf("expected silent run above target: res=%+v err=%v history=%d", res0, err, mockCh.count())
	}

	// Step 1: Price drops below target -> notifies once
	step.Store(1)
	res1, err := eng.RunJob(ctx, "gpu-watch", true)
	if err != nil || !res1.ShouldNotify || mockCh.count() != 1 || !strings.Contains(mockCh.lastText(), "3750.00") {
		t.Fatalf("expected alert on target price: res=%+v err=%v last=%q", res1, err, mockCh.lastText())
	}

	// Step 2: Same price again -> suppressed (no duplicate spam)
	step.Store(2)
	res2, err := eng.RunJob(ctx, "gpu-watch", true)
	if err != nil || res2.ShouldNotify || mockCh.count() != 1 {
		t.Fatalf("expected duplicate alert suppression: res=%+v err=%v history=%d", res2, err, mockCh.count())
	}

	// Step 3: Goes out of stock -> silent
	step.Store(3)
	res3, err := eng.RunJob(ctx, "gpu-watch", true)
	if err != nil || res3.ShouldNotify || mockCh.count() != 1 {
		t.Fatalf("expected silent out-of-stock run: res=%+v err=%v", res3, err)
	}

	// Step 4: Back in stock -> notifies restock + target
	step.Store(4)
	res4, err := eng.RunJob(ctx, "gpu-watch", true)
	if err != nil || !res4.ShouldNotify || mockCh.count() != 2 {
		t.Fatalf("expected restock alert: res=%+v err=%v history=%d", res4, err, mockCh.count())
	}

	// Verify state persisted cleanly to disk
	reloaded, err := NewStateStore(statePath)
	if err != nil {
		t.Fatal(err)
	}
	ps, ok := reloaded.GetPrice("gpu-watch")
	if !ok || ps.LastPrice != 3750.00 || !ps.InStock {
		t.Fatalf("unexpected reloaded price state: %+v ok=%v", ps, ok)
	}
}

func TestJobsRadarFilteringDedupAndOllamaWorker(t *testing.T) {
	feedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/jobs.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"jobs": [
					{"id":"j1","title":"Senior Go Backend Engineer","company_name":"Acme Cloud","candidate_required_location":"Worldwide Remote","url":"https://example.com/jobs/1","description":"Golang microservices and Docker"},
					{"id":"j2","title":"PHP WordPress Intern","company_name":"Legacy Co","candidate_required_location":"Remote","url":"https://example.com/jobs/2","description":"PHP themes"},
					{"id":"j3","title":"Go Distributed Systems","company_name":"OfficeCorp","candidate_required_location":"Onsite Only","url":"https://example.com/jobs/3","description":"Golang onsite"}
				]
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer feedServer.Close()

	var ollamaCalls atomic.Int32
	ollamaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			_, _ = w.Write([]byte(`{"models":[{"name":"qwen3:8b"}]}`))
			return
		}
		ollamaCalls.Add(1)
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"message":{"content":"<think>filtering</think>- **Senior Go Backend Engineer** @ Acme Cloud — Strong Go + Docker remote fit — https://example.com/jobs/1"}}`))
	}))
	defer ollamaServer.Close()

	reg := channels.NewRegistry()
	mockCh := &fakeSender{}
	reg.Register(mockCh)

	testCol := NewMultiCollector("", "", false)
	testCol.AllowPrivateURLs = true
	eng, err := NewEngine(EngineOptions{
		Config: ConfigFile{
			DefaultNotify: []NotifyTarget{{Platform: "mock", Recipient: "admin"}},
			Jobs: []JobConfig{{
				ID:       "jobs-radar",
				Name:     "Go Jobs Radar",
				Type:     TypeJobs,
				Schedule: "0 */6 * * *",
				Enabled:  true,
				Jobs: &JobsConfig{
					StackProfile:    "Go, Docker, Backend",
					IncludeKeywords: []string{"go", "golang", "docker"},
					ExcludeKeywords: []string{"intern", "php"},
					RemoteOnly:      true,
					Sources: []JobSource{{
						Name:      "MockBoard",
						URL:       feedServer.URL + "/jobs.json",
						Format:    "json",
						ItemsPath: "jobs",
					}},
				},
			}},
		},
		Collector:  testCol,
		Summarizer: NewOllamaWorker(ollamaServer.URL, "qwen3:8b"),
		Registry:   reg,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	res1, err := eng.RunJob(ctx, "jobs-radar", true)
	if err != nil {
		t.Fatalf("unexpected jobs radar error: %v", err)
	}
	if res1.MatchedCount != 1 || !res1.ShouldNotify || mockCh.count() != 1 {
		t.Fatalf("expected 1 matched remote Go job: res=%+v history=%d", res1, mockCh.count())
	}
	if strings.Contains(res1.Summary, "<think>") || !strings.Contains(res1.Summary, "Acme Cloud") {
		t.Fatalf("expected clean Ollama summary without <think> tags, got: %s", res1.Summary)
	}
	if ollamaCalls.Load() != 1 {
		t.Fatalf("expected 1 ollama-worker call, got %d", ollamaCalls.Load())
	}

	// Second run: same job is deduplicated -> silent & zero Ollama calls
	res2, err := eng.RunJob(ctx, "jobs-radar", true)
	if err != nil || res2.MatchedCount != 0 || res2.ShouldNotify || mockCh.count() != 1 || ollamaCalls.Load() != 1 {
		t.Fatalf("expected deduplicated silent run: res=%+v history=%d ollamaCalls=%d", res2, mockCh.count(), ollamaCalls.Load())
	}
}

func TestGitHubRadarReleasesPRsIssuesAndCVEs(t *testing.T) {
	ghServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/org/repo/releases":
			_, _ = w.Write([]byte(`[{"id":1,"tag_name":"v1.4.0","name":"Release v1.4.0","html_url":"https://github.com/org/repo/releases/v1.4.0","body":"Adds Sentinel","draft":false}]`))
		case "/repos/org/repo/pulls":
			_, _ = w.Write([]byte(`[{"number":42,"title":"Add cron scheduler","state":"open","html_url":"https://github.com/org/repo/pull/42","user":{"login":"dev"}}]`))
		case "/repos/org/repo/issues":
			_, _ = w.Write([]byte(`[
				{"number":42,"title":"Add cron scheduler","html_url":"https://github.com/org/repo/pull/42","pull_request":{"url":"x"}},
				{"number":99,"title":"Memory leak on reconnect","html_url":"https://github.com/org/repo/issues/99","labels":[{"name":"bug"}]}
			]`))
		case "/repos/org/repo/security-advisories":
			_, _ = w.Write([]byte(`[
				{"ghsa_id":"GHSA-1111","cve_id":"CVE-2026-0001","summary":"Auth bypass","severity":"critical","html_url":"https://github.com/advisories/GHSA-1111"},
				{"ghsa_id":"GHSA-2222","cve_id":"CVE-2026-0002","summary":"Minor info leak","severity":"low","html_url":"https://github.com/advisories/GHSA-2222"}
			]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghServer.Close()

	testCol := NewMultiCollector("", "", false)
	testCol.AllowPrivateURLs = true
	eng, err := NewEngine(EngineOptions{
		Config: ConfigFile{
			Jobs: []JobConfig{{
				ID:       "gh-radar",
				Name:     "GitHub Radar",
				Type:     TypeGitHub,
				Schedule: "0 */3 * * *",
				Enabled:  true,
				GitHub: &GitHubConfig{
					APIBaseURL:          ghServer.URL,
					Repos:               []string{"org/repo"},
					WatchReleases:       true,
					WatchPRs:            true,
					WatchIssues:         true,
					WatchAdvisories:     true,
					AdvisoryMinSeverity: "high",
				},
			}},
		},
		Collector:  testCol,
		Summarizer: NoopSummarizer{},
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	res1, err := eng.RunJob(ctx, "gh-radar", false)
	if err != nil {
		t.Fatalf("unexpected github radar error: %v", err)
	}
	// Expected: 1 release + 1 PR + 1 real issue (PR-as-issue skipped) + 1 critical CVE (low skipped) = 4
	if res1.MatchedCount != 4 || !res1.ShouldNotify {
		t.Fatalf("expected 4 github events, got %d: %s", res1.MatchedCount, res1.Summary)
	}
	if !strings.Contains(res1.Summary, "CVE-2026-0001") || strings.Contains(res1.Summary, "CVE-2026-0002") {
		t.Fatalf("severity filter mismatch in summary: %s", res1.Summary)
	}

	// Second run must deduplicate all 4 items
	res2, err := eng.RunJob(ctx, "gh-radar", false)
	if err != nil || res2.MatchedCount != 0 || res2.ShouldNotify {
		t.Fatalf("expected deduplicated github radar run, got %+v err=%v", res2, err)
	}
}

func TestBriefingConsolidatesNewsAndSentinelDigests(t *testing.T) {
	newsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rss":
			w.Header().Set("Content-Type", "application/rss+xml")
			_, _ = w.Write([]byte(`<?xml version="1.0"?><rss version="2.0"><channel><title>Tech</title>
				<item><guid>n1</guid><title>Go 1.25 Performance Improvements</title><link>https://example.com/go-125</link><description>Faster GC and compiler</description></item>
			</channel></rss>`))
		case "/atom":
			w.Header().Set("Content-Type", "application/atom+xml")
			_, _ = w.Write([]byte(`<?xml version="1.0"?><feed xmlns="http://www.w3.org/2005/Atom">
				<entry><id>a1</id><title>Local LLMs with Ollama</title><link href="https://example.com/ollama"/><summary>Run models locally at zero cloud cost</summary></entry>
			</feed>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer newsServer.Close()

	store, err := NewStateStore("")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 5, 10, 8, 0, 0, 0, time.UTC)
	_ = store.AddDigest(DigestEntry{
		JobID:   "gpu-watch",
		Type:    TypePrice,
		Title:   "RTX 4070 Super",
		Summary: "BRL 3750.00 (target reached)",
		At:      now.Add(-2 * time.Hour),
	})

	testCol := NewMultiCollector("", "", false)
	testCol.AllowPrivateURLs = true
	useAI := false
	eng, err := NewEngine(EngineOptions{
		Config: ConfigFile{
			Jobs: []JobConfig{{
				ID:         "morning-briefing",
				Name:       "Morning Briefing",
				Type:       TypeBriefing,
				Schedule:   "@morning",
				Enabled:    true,
				UseLocalAI: &useAI,
				Briefing: &BriefingConfig{
					Title:               "Aegys Morning Briefing",
					Language:            "pt-BR",
					IncludeSentinelLogs: true,
					Sources: []NewsSource{
						{Name: "RSS", URL: newsServer.URL + "/rss", Format: "rss"},
						{Name: "Atom", URL: newsServer.URL + "/atom", Format: "atom"},
					},
				},
			}},
		},
		Collector: testCol,
		State:     store,
	})
	if err != nil {
		t.Fatal(err)
	}
	eng.Now = func() time.Time { return now }

	snap, err := eng.LatestBriefing(context.Background(), true)
	if err != nil {
		t.Fatalf("unexpected briefing error: %v", err)
	}
	if !strings.Contains(snap.Text, "RTX 4070 Super") || !strings.Contains(snap.Text, "Go 1.25") || !strings.Contains(snap.Text, "Ollama") {
		t.Fatalf("expected consolidated briefing content, got:\n%s", snap.Text)
	}

	// Cached fetch without refresh should return the same briefing
	cached, err := eng.LatestBriefing(context.Background(), false)
	if err != nil || cached.Text != snap.Text {
		t.Fatalf("expected cached briefing match: err=%v", err)
	}
}

func TestLoadExampleSentinelConfigAndScriptGuard(t *testing.T) {
	cfgPath := filepath.Join("..", "..", "config", "sentinel.example.json")
	cfg, err := LoadConfigFile(cfgPath)
	if err != nil {
		t.Fatalf("failed to load shipped sentinel.example.json: %v", err)
	}
	if len(cfg.Jobs) != 4 {
		t.Fatalf("expected 4 example sentinel jobs (price, jobs, github, briefing), got %d", len(cfg.Jobs))
	}

	collector := NewMultiCollector("node", "scripts/sentinel-playwright.mjs", false)
	if _, err := collector.Fetch(context.Background(), FetchRequest{Collector: CollectorScript, Command: "echo"}); err == nil {
		t.Fatal("expected script collector to be blocked when AllowScripts=false")
	}
	if _, err := collector.Fetch(context.Background(), FetchRequest{Collector: CollectorPlaywright, URL: "https://example.com"}); err == nil {
		t.Fatal("expected playwright collector to be blocked when AllowScripts=false")
	}

	// SSRF protection must block loopback, private LAN, and cloud metadata endpoints by default.
	for _, blocked := range []string{
		"http://127.0.0.1:8088/api/health",
		"http://localhost:8090/healthz",
		"http://169.254.169.254/latest/meta-data/",
		"http://192.168.1.1/admin",
		"http://10.0.0.1/",
		"http://host.docker.internal:8085/",
		"file:///etc/passwd",
	} {
		if _, err := collector.Fetch(context.Background(), FetchRequest{Collector: CollectorHTTP, URL: blocked}); err == nil || !strings.Contains(err.Error(), "ssrf blocked") {
			t.Fatalf("expected SSRF block for %q, got err=%v", blocked, err)
		}
	}

	// Script collector hardening: block shells by default and enforce explicit allowlists + secret scrubbing.
	scriptCol := NewMultiCollector("node", "scripts/sentinel-playwright.mjs", true)
	if err := scriptCol.validateScriptCommand("bash"); err == nil {
		t.Fatal("expected bash shell interpreter to be rejected by default")
	}
	if err := scriptCol.validateScriptCommand("python3;rm -rf /"); err == nil {
		t.Fatal("expected shell metacharacters to be rejected")
	}
	scriptCol.AllowedScriptCommands = []string{"python3"}
	if err := scriptCol.validateScriptCommand("python3"); err != nil {
		t.Fatalf("expected allowlisted command to pass, got %v", err)
	}
	if err := scriptCol.validateScriptCommand("curl"); err == nil {
		t.Fatal("expected non-allowlisted command to be rejected")
	}
	t.Setenv("AEGYS_API_SECRET", "top-secret-test-value")
	for _, kv := range sanitizedScriptEnv("https://example.com") {
		if strings.HasPrefix(kv, "AEGYS_API_SECRET=") {
			t.Fatal("expected sensitive secret env var to be stripped from script subprocess environment")
		}
	}
}

type fakeHistoryFetcher struct {
	groups []WatchedGroup
	msgs   map[string][]ObservedMessage
}

func (f *fakeHistoryFetcher) ListWhatsAppGroups(_ context.Context) ([]WatchedGroup, error) {
	return f.groups, nil
}

func (f *fakeHistoryFetcher) FetchWhatsAppMessages(_ context.Context, groupJID string, _ int) ([]ObservedMessage, error) {
	return f.msgs[groupJID], nil
}

func TestWatchlistPassiveGroupRadarAndScan(t *testing.T) {
	reg := channels.NewRegistry()
	mockCh := &fakeSender{}
	reg.Register(mockCh)

	hist := &fakeHistoryFetcher{
		groups: []WatchedGroup{{ID: "120363000000000000@g.us", Name: "Ofertas & Vagas", Size: 50}},
		msgs: map[string][]ObservedMessage{
			"120363000000000000": {
				{ID: "h1", Text: "De R$ 4.599 por R$ 3.699 no Pix com cupom TECH10 — RTX 4070 Super https://example.com/gpu"},
				{ID: "h2", Text: "RTX 4070 Super usado por R$ 2.900"},
				{ID: "h3", Text: "RTX 4070 Super por R$ 4.199"},
				{ID: "h4", Text: "Cargo de suporte presencial sem tecnologia"},
				{ID: "h5", Text: "Estágio Golang Remoto — bolsa auxilio"},
				{ID: "h6", Text: "Vaga Desenvolvedor Backend Go + Docker 100% Remoto https://example.com/vaga-go"},
			},
		},
	}

	eng, err := NewEngine(EngineOptions{
		Config: ConfigFile{
			DefaultNotify: []NotifyTarget{{Platform: "mock", Recipient: "admin"}},
		},
		Registry:       reg,
		HistoryFetcher: hist,
		Summarizer:     NoopSummarizer{},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := eng.AddWatchPrice("RTX 4070 Super", 3800, "BRL", nil, []string{"usado", "capinha"}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.AddWatchJob("Dev Go", []string{"go", "golang", "docker"}, []string{"estagio"}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.AddWatchSource("whatsapp", "120363000000000000@g.us", "Ofertas & Vagas"); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	matches, scanned, err := eng.ScanWatchSources(ctx, true)
	if err != nil {
		t.Fatalf("ScanWatchSources failed: %v", err)
	}
	if scanned != 6 || len(matches) != 2 || mockCh.count() != 2 {
		t.Fatalf("expected 6 scanned and 2 valid matches (1 deal + 1 job), got scanned=%d matches=%d sent=%d", scanned, len(matches), mockCh.count())
	}
	if matches[0].Price != 3699.00 || matches[0].Coupon != "TECH10" {
		t.Fatalf("expected promotional price 3699 and coupon TECH10, got %+v", matches[0])
	}
	if matches[1].Kind != "job" || !strings.Contains(matches[1].Summary, "https://example.com/vaga-go") {
		t.Fatalf("unexpected job match: %+v", matches[1])
	}

	// Cross-source / repeat repost must be deduplicated (zero spam)
	dupMatches := eng.ObserveMessage(ctx, ObservedMessage{
		ID:       "new-id-same-text",
		Platform: "whatsapp",
		SourceID: "120363000000000000@g.us",
		Text:     "De R$ 4.599 por R$ 3.699 no Pix com cupom TECH10 — RTX 4070 Super https://example.com/gpu",
	}, true)
	if len(dupMatches) != 0 || mockCh.count() != 2 {
		t.Fatalf("expected duplicate offer to be suppressed, got %d matches", len(dupMatches))
	}

	// Unwatched group must be ignored silently
	ignored := eng.ObserveMessage(ctx, ObservedMessage{
		ID:       "other-group",
		Platform: "whatsapp",
		SourceID: "120363999999999999@g.us",
		Text:     "RTX 4070 Super por R$ 3.200",
	}, true)
	if len(ignored) != 0 {
		t.Fatalf("expected unwatched group to be ignored, got %+v", ignored)
	}

	// Verify Telegram public preview HTML parser
	tgHTML := `<div class="tgme_widget_message" data-post="ofertasdemo/101"><div class="tgme_widget_message_text">SSD NVMe 2TB por R$ 599 <a href="https://example.com/ssd">link</a></div></div>`
	parsedTg := parseTelegramPublicHTML(tgHTML, "ofertasdemo", 10)
	if len(parsedTg) != 1 || parsedTg[0].ID != "tg:ofertasdemo/101" || !strings.Contains(parsedTg[0].Text, "599") {
		t.Fatalf("unexpected telegram public HTML parse: %+v", parsedTg)
	}

	// Source focus isolation: job-only group must ignore price deals, and job topics must highlight
	if _, err := eng.AddWatchJobWithTopics("Senior Go", []string{"golang"}, []string{"pj", "pleno"}, nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.AddWatchSourceWithFocus("whatsapp", "120363111111111111@g.us", "Apenas Vagas", "job"); err != nil {
		t.Fatal(err)
	}
	priceInJobGroup := eng.ObserveMessage(ctx, ObservedMessage{
		ID:       "p-in-job",
		Platform: "whatsapp",
		SourceID: "120363111111111111@g.us",
		Text:     "RTX 4070 Super por R$ 3.100 no Pix",
	}, false)
	if len(priceInJobGroup) != 0 {
		t.Fatalf("expected job-only source to ignore price alerts, got %+v", priceInJobGroup)
	}
	jobWithTopic := eng.ObserveMessage(ctx, ObservedMessage{
		ID:       "j-with-topic",
		Platform: "whatsapp",
		SourceID: "120363111111111111@g.us",
		Text:     "Oportunidade Golang Pleno PJ — enviar CV",
	}, false)
	if len(jobWithTopic) != 1 || !strings.Contains(jobWithTopic[0].Summary, "Topics:") {
		t.Fatalf("expected job match with topics highlight, got %+v", jobWithTopic)
	}
}
