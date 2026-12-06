package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AetherCore-Works/aegys-bot/internal/backend"
	"github.com/AetherCore-Works/aegys-bot/internal/channels"
	"github.com/AetherCore-Works/aegys-bot/internal/channels/mock"
	"github.com/AetherCore-Works/aegys-bot/internal/config"
	"github.com/AetherCore-Works/aegys-bot/internal/evolution"
	"github.com/AetherCore-Works/aegys-bot/internal/rbac"
	"github.com/AetherCore-Works/aegys-bot/internal/router"
	"github.com/AetherCore-Works/aegys-bot/internal/sentinel"
	"github.com/AetherCore-Works/aegys-bot/packages/scraper"
)

func TestNotifyAndDevSimulateEndpoints(t *testing.T) {
	cfg := config.Settings{
		BotName:    "Aegys",
		APISecret:  "super-secret",
		AIBackend:  "mock",
		EnableMock: true,
	}
	guard := rbac.New([]string{"mock:admin"}, []string{"mock:user"}, true)
	rt := router.New(cfg.BotName, guard, backend.NewMock(), nil)
	reg := channels.NewRegistry()
	mockCh := mock.NewAdapter()
	reg.Register(mockCh)

	srv := &Server{Cfg: cfg, Router: rt, Registry: reg}
	mux := srv.Routes()

	// 1. /healthz
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %d", rec.Code)
	}

	// 2. /api/v1/notify rejects missing token
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/notify", strings.NewReader(`{"platform":"mock","recipient":"user-1","text":"hi"}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer token, got %d", rec.Code)
	}

	// 3. /api/v1/notify succeeds with valid token
	req := httptest.NewRequest(http.MethodPost, "/api/v1/notify", strings.NewReader(`{"platform":"mock","recipient":"user-1","text":"Deploy complete"}`))
	req.Header.Set("Authorization", "Bearer super-secret")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || len(mockCh.History) != 1 || mockCh.History[0].Text != "Deploy complete" {
		t.Fatalf("unexpected notify result: code=%d history=%+v", rec.Code, mockCh.History)
	}

	// 4. /api/v1/dev/simulate runs hybrid router locally
	simReq := httptest.NewRequest(http.MethodPost, "/api/v1/dev/simulate", strings.NewReader(`{"platform":"mock","user_id":"admin","text":"/ping"}`))
	simRec := httptest.NewRecorder()
	mux.ServeHTTP(simRec, simReq)
	var simBody map[string]any
	_ = json.NewDecoder(simRec.Body).Decode(&simBody)
	if simRec.Code != http.StatusOK || simBody["path"] != "fast" || simBody["allowed"] != true {
		t.Fatalf("unexpected simulate response: code=%d body=%+v", simRec.Code, simBody)
	}
}

func TestSentinelAPIEndpoints(t *testing.T) {
	newsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(`<?xml version="1.0"?><rss version="2.0"><channel><item><guid>1</guid><title>Test News</title><link>https://example.com/1</link></item></channel></rss>`))
	}))
	defer newsSrv.Close()

	reg := channels.NewRegistry()
	mockCh := mock.NewAdapter()
	reg.Register(mockCh)

	testCol := sentinel.NewMultiCollector("", "", false)
	testCol.AllowPrivateURLs = true
	useAI := false
	eng, err := sentinel.NewEngine(sentinel.EngineOptions{
		Config: sentinel.ConfigFile{
			DefaultNotify: []sentinel.NotifyTarget{{Platform: "mock", Recipient: "admin"}},
			Jobs: []sentinel.JobConfig{{
				ID:         "daily-brief",
				Name:       "Daily Briefing",
				Type:       sentinel.TypeBriefing,
				Schedule:   "@morning",
				Enabled:    true,
				UseLocalAI: &useAI,
				Briefing: &sentinel.BriefingConfig{
					Title:   "Morning Briefing",
					Sources: []sentinel.NewsSource{{Name: "Feed", URL: newsSrv.URL, Format: "rss"}},
				},
			}},
		},
		Collector: testCol,
		Registry:  reg,
	})
	if err != nil {
		t.Fatal(err)
	}

	cfg := config.Settings{
		BotName:   "Aegys",
		APISecret: "sentinel-secret",
		AIBackend: "mock",
	}
	guard := rbac.New([]string{"mock:admin"}, nil, true)
	rt := router.New(cfg.BotName, guard, backend.NewMock(), nil)
	rt.SetSentinel(eng)

	srv := &Server{Cfg: cfg, Router: rt, Registry: reg, Sentinel: eng}
	mux := srv.Routes()

	// Unauthorized request rejected
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/sentinel/jobs", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer token, got %d", rec.Code)
	}

	// List jobs
	req := httptest.NewRequest(http.MethodGet, "/api/v1/sentinel/jobs", nil)
	req.Header.Set("Authorization", "Bearer sentinel-secret")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "daily-brief") {
		t.Fatalf("unexpected sentinel jobs response: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Run job via API (notifies mock channel)
	runReq := httptest.NewRequest(http.MethodPost, "/api/v1/sentinel/run/daily-brief", strings.NewReader(`{"notify":true}`))
	runReq.Header.Set("Authorization", "Bearer sentinel-secret")
	runRec := httptest.NewRecorder()
	mux.ServeHTTP(runRec, runReq)
	if runRec.Code != http.StatusOK || len(mockCh.History) != 1 {
		t.Fatalf("unexpected sentinel run response: code=%d body=%s history=%d", runRec.Code, runRec.Body.String(), len(mockCh.History))
	}

	// Fetch cached Morning Briefing
	brReq := httptest.NewRequest(http.MethodGet, "/api/v1/sentinel/briefing", nil)
	brReq.Header.Set("Authorization", "Bearer sentinel-secret")
	brRec := httptest.NewRecorder()
	mux.ServeHTTP(brRec, brReq)
	if brRec.Code != http.StatusOK || !strings.Contains(brRec.Body.String(), "Test News") {
		t.Fatalf("unexpected sentinel briefing response: code=%d body=%s", brRec.Code, brRec.Body.String())
	}

	// Embedded Web Dashboard
	dashRec := httptest.NewRecorder()
	mux.ServeHTTP(dashRec, httptest.NewRequest(http.MethodGet, "/dashboard", nil))
	if dashRec.Code != http.StatusOK || !strings.Contains(dashRec.Body.String(), "Aegys Sentinel") {
		t.Fatalf("unexpected /dashboard response: code=%d", dashRec.Code)
	}

	// Add job rule with topics via REST API
	addJob := httptest.NewRequest(http.MethodPost, "/api/v1/watch/rules", strings.NewReader(`{"kind":"job","name":"Backend Go","keywords":["go","docker"],"topics":["pleno","pj"],"remote_only":true}`))
	addJob.Header.Set("Authorization", "Bearer sentinel-secret")
	addJobRec := httptest.NewRecorder()
	mux.ServeHTTP(addJobRec, addJob)
	if addJobRec.Code != http.StatusOK || !strings.Contains(addJobRec.Body.String(), "job-backend-go") {
		t.Fatalf("unexpected POST /api/v1/watch/rules response: code=%d body=%s", addJobRec.Code, addJobRec.Body.String())
	}

	// Add WhatsApp source with job focus via REST API
	addSrc := httptest.NewRequest(http.MethodPost, "/api/v1/watch/sources", strings.NewReader(`{"platform":"whatsapp","target":"120363000000000000@g.us","name":"Empregos TI","focus":"job"}`))
	addSrc.Header.Set("Authorization", "Bearer sentinel-secret")
	addSrcRec := httptest.NewRecorder()
	mux.ServeHTTP(addSrcRec, addSrc)
	if addSrcRec.Code != http.StatusOK || !strings.Contains(addSrcRec.Body.String(), `"focus":"job"`) {
		t.Fatalf("unexpected POST /api/v1/watch/sources response: code=%d body=%s", addSrcRec.Code, addSrcRec.Body.String())
	}

	// GET /api/v1/watch returns created rule & source
	getWatch := httptest.NewRequest(http.MethodGet, "/api/v1/watch", nil)
	getWatch.Header.Set("Authorization", "Bearer sentinel-secret")
	getWatchRec := httptest.NewRecorder()
	mux.ServeHTTP(getWatchRec, getWatch)
	if getWatchRec.Code != http.StatusOK || !strings.Contains(getWatchRec.Body.String(), "Backend Go") || !strings.Contains(getWatchRec.Body.String(), "Empregos TI") {
		t.Fatalf("unexpected GET /api/v1/watch response: code=%d body=%s", getWatchRec.Code, getWatchRec.Body.String())
	}

	// Delete rule & source
	delRule := httptest.NewRequest(http.MethodDelete, "/api/v1/watch/rules/job-backend-go", nil)
	delRule.Header.Set("Authorization", "Bearer sentinel-secret")
	delRuleRec := httptest.NewRecorder()
	mux.ServeHTTP(delRuleRec, delRule)
	if delRuleRec.Code != http.StatusOK || !strings.Contains(delRuleRec.Body.String(), `"removed":true`) {
		t.Fatalf("unexpected DELETE /api/v1/watch/rules response: code=%d body=%s", delRuleRec.Code, delRuleRec.Body.String())
	}

	// Dynamic Cron Job CRUD via REST API (create custom website monitor, pause, delete)
	addCron := httptest.NewRequest(http.MethodPost, "/api/v1/sentinel/jobs", strings.NewReader(`{"name":"Custom Site Watch","type":"price","schedule":"0 */2 * * *","enabled":true,"price":{"url":"https://example.com/item","target_price":999,"currency":"BRL"}}`))
	addCron.Header.Set("Authorization", "Bearer sentinel-secret")
	addCronRec := httptest.NewRecorder()
	mux.ServeHTTP(addCronRec, addCron)
	if addCronRec.Code != http.StatusOK || !strings.Contains(addCronRec.Body.String(), "price-custom-site-watch") {
		t.Fatalf("unexpected POST /api/v1/sentinel/jobs: code=%d body=%s", addCronRec.Code, addCronRec.Body.String())
	}

	pauseCron := httptest.NewRequest(http.MethodPatch, "/api/v1/sentinel/jobs/price-custom-site-watch", strings.NewReader(`{"enabled":false}`))
	pauseCron.Header.Set("Authorization", "Bearer sentinel-secret")
	pauseCronRec := httptest.NewRecorder()
	mux.ServeHTTP(pauseCronRec, pauseCron)
	if pauseCronRec.Code != http.StatusOK || !strings.Contains(pauseCronRec.Body.String(), `"enabled":false`) {
		t.Fatalf("unexpected PATCH /api/v1/sentinel/jobs: code=%d body=%s", pauseCronRec.Code, pauseCronRec.Body.String())
	}

	delCron := httptest.NewRequest(http.MethodDelete, "/api/v1/sentinel/jobs/price-custom-site-watch", nil)
	delCron.Header.Set("Authorization", "Bearer sentinel-secret")
	delCronRec := httptest.NewRecorder()
	mux.ServeHTTP(delCronRec, delCron)
	if delCronRec.Code != http.StatusOK || !strings.Contains(delCronRec.Body.String(), `"removed":true`) {
		t.Fatalf("unexpected DELETE /api/v1/sentinel/jobs: code=%d body=%s", delCronRec.Code, delCronRec.Body.String())
	}
}

type fakeOutboxServerBackend struct {
	*backend.Mock
}

func (f *fakeOutboxServerBackend) ListOutbox(context.Context) ([]backend.OutboxFileInfo, error) {
	return []backend.OutboxFileInfo{{Name: "deal.png", Size: 8}}, nil
}

func (f *fakeOutboxServerBackend) DownloadOutboxFile(_ context.Context, filename string) ([]byte, string, error) {
	return []byte("png-data"), "image/png", nil
}

func TestNotifyWithOutboxFiles(t *testing.T) {
	cfg := config.Settings{
		BotName:    "Aegys",
		APISecret:  "super-secret",
		AIBackend:  "mock",
		EnableMock: true,
	}
	guard := rbac.New([]string{"mock:admin"}, nil, true)
	rt := router.New(cfg.BotName, guard, &fakeOutboxServerBackend{Mock: backend.NewMock()}, nil)
	reg := channels.NewRegistry()
	mockCh := mock.NewAdapter()
	reg.Register(mockCh)

	srv := &Server{Cfg: cfg, Router: rt, Registry: reg}
	mux := srv.Routes()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/notify", strings.NewReader(`{"platform":"mock","recipient":"user-1","text":"Promo found","outbox_files":["deal.png"]}`))
	req.Header.Set("Authorization", "Bearer super-secret")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(mockCh.History) != 1 || mockCh.History[0].Text != "Promo found" {
		t.Fatalf("unexpected text history: %+v", mockCh.History)
	}
	if len(mockCh.Files) != 1 || mockCh.Files[0].Filename != "deal.png" || mockCh.Files[0].MimeType != "image/png" {
		t.Fatalf("unexpected delivered files: %+v", mockCh.Files)
	}
}

func TestGitHubWebhookEndpoint(t *testing.T) {
	cfg := config.Settings{
		BotName:             "Aegys",
		AIBackend:           "mock",
		EnableDevHub:        false,
		DevHubWebhookSecret: "whsec",
		DevHubNotifyTargets: []string{"mock:dev-1"},
	}
	guard := rbac.New([]string{"mock:admin"}, nil, true)
	rt := router.New(cfg.BotName, guard, backend.NewMock(), nil)
	reg := channels.NewRegistry()
	mockCh := mock.NewAdapter()
	reg.Register(mockCh)

	srv := &Server{Cfg: cfg, Router: rt, Registry: reg}
	mux := srv.Routes()

	// Disabled returns 403
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhooks/github", strings.NewReader(`{}`)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when devhub disabled, got %d", rec.Code)
	}

	// Enable DevHub
	srv.Cfg.EnableDevHub = true
	mux = srv.Routes()

	// Bad signature returns 401
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/webhooks/github", strings.NewReader(`{}`))
	req.Header.Set("X-GitHub-Event", "pull_request")
	req.Header.Set("X-Hub-Signature-256", "sha256=bad")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on bad signature, got %d", rec.Code)
	}

	// Valid signature delivers notification
	payload := []byte(`{"action":"opened","pull_request":{"number":12,"title":"DevHub","html_url":"https://github.com/org/repo/pull/12","user":{"login":"ryan"}},"repository":{"full_name":"org/repo"}}`)
	mac := hmac.New(sha256.New, []byte("whsec"))
	mac.Write(payload)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/webhooks/github", strings.NewReader(string(payload)))
	req.Header.Set("X-GitHub-Event", "pull_request")
	req.Header.Set("X-Hub-Signature-256", sig)
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || len(mockCh.History) != 1 || !strings.Contains(mockCh.History[0].Text, "PR #12 opened") {
		t.Fatalf("unexpected github webhook result: code=%d history=%+v", rec.Code, mockCh.History)
	}
}

func TestEvolutionRESTEndpoints(t *testing.T) {
	cfg := config.Settings{
		BotName:         "Aegys",
		APISecret:       "evo-secret",
		AIBackend:       "mock",
		EnableEvolution: true,
	}
	guard := rbac.New([]string{"mock:admin"}, nil, true)
	rt := router.New(cfg.BotName, guard, backend.NewMock(), nil)
	reg := channels.NewRegistry()
	reg.Register(mock.NewAdapter())

	evoEng, err := evolution.NewEngine(evolution.EngineOptions{
		Registry:         reg,
		MinPromptRepeats: 2,
	})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}
	rt.SetEvolution(evoEng)
	_, _ = evoEng.RecordFeedback("mock", "admin", "c1", "", "Prefiro respostas sempre curtas")

	srv := &Server{Cfg: cfg, Router: rt, Registry: reg, Evolution: evoEng}
	mux := srv.Routes()

	// Unauthenticated request returns 401
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/evolution/report", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer token, got %d", rec.Code)
	}

	// Trigger consolidation via POST /api/v1/evolution/consolidate
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/evolution/consolidate", strings.NewReader(`{"notify":false}`))
	req.Header.Set("Authorization", "Bearer evo-secret")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on consolidate, got %d (%s)", rec.Code, rec.Body.String())
	}
	var consResp struct {
		OK           bool                 `json:"ok"`
		NewProposals []evolution.Proposal `json:"new_proposals"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&consResp); err != nil || !consResp.OK || len(consResp.NewProposals) != 1 {
		t.Fatalf("unexpected consolidate response: %+v err=%v", consResp, err)
	}

	// Approve proposal via POST /api/v1/evolution/proposals/{id}/approve
	propID := consResp.NewProposals[0].ID
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/evolution/proposals/"+propID+"/approve", nil)
	req.Header.Set("Authorization", "Bearer evo-secret")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "approved") {
		t.Fatalf("expected 200 on proposal approve, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Verify report reflects 0 pending, 1 approved
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/evolution/report", nil)
	req.Header.Set("Authorization", "Bearer evo-secret")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"approved_count":1`) {
		t.Fatalf("unexpected evolution report: %d %s", rec.Code, rec.Body.String())
	}
}

func TestScraperRESTEndpointsAndReaderUI(t *testing.T) {
	pageSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><head><title>Aegys Docs</title></head><body><main><h1>Aegys Docs</h1><p>Clean markdown extraction works end to end.</p></main></body></html>`))
	}))
	defer pageSrv.Close()

	cfg := config.Settings{
		BotName:       "Aegys",
		APISecret:     "reader-secret",
		AIBackend:     "mock",
		EnableScraper: true,
	}
	guard := rbac.New([]string{"mock:admin"}, nil, true)
	rt := router.New(cfg.BotName, guard, backend.NewMock(), nil)
	reg := channels.NewRegistry()
	reg.Register(mock.NewAdapter())

	// 0. Disabled scraper returns 403 on /reader and /api/v1/scraper/status
	disabledSrv := &Server{Cfg: cfg, Router: rt, Registry: reg}
	disabledMux := disabledSrv.Routes()
	rec := httptest.NewRecorder()
	disabledMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/reader", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on disabled /reader, got %d", rec.Code)
	}

	// 1. Default strict SSRF scraper rejects localhost with 403 and enforces Bearer auth
	strictScraper := scraper.New(scraper.Config{})
	srv := &Server{Cfg: cfg, Router: rt, Registry: reg, Scraper: strictScraper}
	mux := srv.Routes()

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"scraper_enabled":true`) {
		t.Fatalf("expected scraper_enabled:true on /healthz, got %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/reader", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Aegys Link Reader") {
		t.Fatalf("expected 200 HTML for /reader, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/scraper/status", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer token on /api/v1/scraper/status, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scraper/read", strings.NewReader(`{"url":"http://127.0.0.1:8088"}`))
	req.Header.Set("Authorization", "Bearer reader-secret")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 SSRF blocked on localhost, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 2. Test-enabled scraper fetches httptest server and returns result + prompt_context + ai_reply
	testScraper := scraper.New(scraper.Config{AllowPrivateNetworksForTests: true})
	srv.Scraper = testScraper
	mux = srv.Routes()

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/scraper/status", nil)
	req.Header.Set("Authorization", "Bearer reader-secret")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"timeout_sec"`) {
		t.Fatalf("unexpected /api/v1/scraper/status: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/scraper/read", strings.NewReader(`{"url":"`+pageSrv.URL+`","prompt":"resuma"}`))
	req.Header.Set("Authorization", "Bearer reader-secret")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/v1/scraper/read, got %d (%s)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Aegys Docs") || !strings.Contains(body, `"prompt_context"`) || !strings.Contains(body, `"ai_reply"`) {
		t.Fatalf("unexpected /api/v1/scraper/read body: %s", body)
	}

	// 3. Dedicated async /api/v1/scraper/ask endpoint (auth + success)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/scraper/ask", strings.NewReader(`{"prompt_context":"x","prompt":"y"}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer token on /api/v1/scraper/ask, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/scraper/ask", strings.NewReader(`{"prompt_context":"[Web Page Context]\nTitle: Aegys Docs","prompt":"resuma"}`))
	req.Header.Set("Authorization", "Bearer reader-secret")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ai_reply"`) {
		t.Fatalf("unexpected /api/v1/scraper/ask response: %d %s", rec.Code, rec.Body.String())
	}
}
