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
