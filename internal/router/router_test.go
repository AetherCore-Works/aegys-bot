package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AetherCore-Works/aegys-bot/internal/backend"
	"github.com/AetherCore-Works/aegys-bot/internal/disbox"
	"github.com/AetherCore-Works/aegys-bot/internal/homeassistant"
	"github.com/AetherCore-Works/aegys-bot/internal/rbac"
	"github.com/AetherCore-Works/aegys-bot/internal/sentinel"
	"github.com/AetherCore-Works/aegys-bot/internal/utcp"
)

func TestHybridRouterRBACAndPaths(t *testing.T) {
	guard := rbac.New([]string{"mock:admin"}, []string{"mock:user"}, true)
	custom := []CustomCommand{
		{Name: "/briefing", Description: "Daily briefing", PromptTemplate: "Brief: {{input}}", AdminOnly: true},
		{Name: "/summarize", Description: "Summarize", PromptTemplate: "Sum: {{input}}", AdminOnly: false},
	}
	r := New("Aegys", guard, backend.NewMock(), custom)
	ctx := context.Background()

	// Denied unknown user
	denied := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "intruder", ChatID: "c1", Text: "/ping", IsDM: true})
	if denied.Allowed || denied.Path != "denied" {
		t.Fatalf("expected denied response, got %+v", denied)
	}

	// Standard user can run /ping and /summarize, but NOT /tasks or /briefing
	ping := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "user", ChatID: "c1", Text: "/ping", IsDM: true})
	if !ping.Allowed || ping.Path != "fast" || !strings.Contains(ping.Text, "online") {
		t.Fatalf("unexpected /ping response: %+v", ping)
	}

	tasksUser := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "user", ChatID: "c1", Text: "/tasks", IsDM: true})
	if tasksUser.Path != "denied" || !strings.Contains(tasksUser.Text, "admin") {
		t.Fatalf("expected admin-only block for /tasks, got %+v", tasksUser)
	}

	sumUser := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "user", ChatID: "c1", Text: "/summarize hello world", IsDM: true})
	if sumUser.Path != "ai" || !strings.Contains(sumUser.Text, "Sum: hello world") {
		t.Fatalf("unexpected custom command response: %+v", sumUser)
	}

	// Admin can run /tasks (with action buttons) and /run
	tasksAdmin := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/tasks", IsDM: true})
	if tasksAdmin.Path != "fast" || len(tasksAdmin.Buttons) == 0 {
		t.Fatalf("expected admin /tasks with buttons, got %+v", tasksAdmin)
	}

	runAdmin := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/run daily-briefing", IsDM: true})
	if runAdmin.Path != "fast" || !strings.Contains(runAdmin.Text, "daily-briefing") {
		t.Fatalf("unexpected /run response: %+v", runAdmin)
	}
}

type fakeEvoBackend struct {
	backend.AIBackend
	lastRating     string
	lastCorrection string
	lastApproved   *bool
}

func (f *fakeEvoBackend) SubmitFeedback(_ context.Context, _ string, rating, correction string) (string, error) {
	f.lastRating = rating
	f.lastCorrection = correction
	if correction != "" {
		return "user_correction", nil
	}
	return "feedback_" + rating, nil
}

func (f *fakeEvoBackend) EvolutionReport(_ context.Context) (backend.EvolutionReportSummary, error) {
	return backend.EvolutionReportSummary{
		Enabled:      true,
		PendingCount: 1,
		Proposals: []backend.EvolutionProposalSummary{
			{ID: "prop-7", Kind: "prompt_rule", Title: "Always verify builds", Status: "pending"},
		},
	}, nil
}

func (f *fakeEvoBackend) DecideProposal(_ context.Context, id string, approve bool) (string, error) {
	f.lastApproved = &approve
	if approve {
		return "Proposal `" + id + "` approved.", nil
	}
	return "Proposal `" + id + "` rejected.", nil
}

func TestRouterEvolutionAndFeedback(t *testing.T) {
	guard := rbac.New([]string{"mock:admin"}, []string{"mock:user"}, true)
	evo := &fakeEvoBackend{AIBackend: backend.NewMock()}
	r := New("Aegys", guard, evo, nil)
	ctx := context.Background()

	fbUp := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "user", ChatID: "c1", Text: "/feedback 👍", IsDM: true})
	if fbUp.Path != "fast" || !strings.Contains(fbUp.Text, "feedback_up") || evo.lastRating != "up" {
		t.Fatalf("unexpected /feedback up: %+v", fbUp)
	}

	fbNote := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "user", ChatID: "c1", Text: "/feedback use go test -race", IsDM: true})
	if fbNote.Path != "fast" || !strings.Contains(fbNote.Text, "user_correction") || evo.lastCorrection != "use go test -race" {
		t.Fatalf("unexpected /feedback note: %+v", fbNote)
	}

	deniedEvo := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "user", ChatID: "c1", Text: "/evolution", IsDM: true})
	if deniedEvo.Path != "denied" {
		t.Fatalf("expected /evolution denied for standard user, got %+v", deniedEvo)
	}

	listEvo := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/evolution", IsDM: true})
	if listEvo.Path != "fast" || !strings.Contains(listEvo.Text, "prop-7") {
		t.Fatalf("unexpected /evolution list: %+v", listEvo)
	}

	appEvo := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/evolution approve prop-7", IsDM: true})
	if appEvo.Path != "fast" || !strings.Contains(appEvo.Text, "approved") || evo.lastApproved == nil || !*evo.lastApproved {
		t.Fatalf("unexpected /evolution approve: %+v", appEvo)
	}
}

type fakeSentinelController struct {
	lastRunID     string
	lastRunNotify bool
	lastRefresh   bool
}

func (f *fakeSentinelController) ListJobs() []sentinel.JobStatus {
	return []sentinel.JobStatus{
		{ID: "price-gpu", Name: "GPU Watch", Type: sentinel.TypePrice, Schedule: "0 */4 * * *", Enabled: true, LastStatus: "quiet"},
	}
}

func (f *fakeSentinelController) RunJob(_ context.Context, jobID string, notify bool) (sentinel.RunResult, error) {
	f.lastRunID = jobID
	f.lastRunNotify = notify
	return sentinel.RunResult{JobID: jobID, Summary: "## Price Alert: GPU Watch", ShouldNotify: true}, nil
}

func (f *fakeSentinelController) LatestBriefing(_ context.Context, refresh bool) (sentinel.BriefingSnapshot, error) {
	f.lastRefresh = refresh
	return sentinel.BriefingSnapshot{Text: "## Aegys Morning Briefing\n- Top story"}, nil
}

func (f *fakeSentinelController) Health(_ context.Context) (string, error) {
	return "sentinel active (1/1 jobs enabled, worker=ollama-worker:qwen3:8b)", nil
}

func TestRouterSentinelCommandsAndRBAC(t *testing.T) {
	guard := rbac.New([]string{"mock:admin"}, []string{"mock:user"}, true)
	r := New("Aegys", guard, backend.NewMock(), nil)
	fs := &fakeSentinelController{}
	r.SetSentinel(fs)
	ctx := context.Background()

	// Standard user is blocked from /sentinel
	denied := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "user", ChatID: "c1", Text: "/sentinel", IsDM: true})
	if denied.Path != "denied" {
		t.Fatalf("expected /sentinel denied for standard user, got %+v", denied)
	}

	// Admin lists Sentinel pipelines with action buttons
	listRes := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/sentinel", IsDM: true})
	if listRes.Path != "fast" || !strings.Contains(listRes.Text, "price-gpu") || len(listRes.Buttons) != 1 {
		t.Fatalf("unexpected /sentinel list response: %+v", listRes)
	}

	// Admin runs a pipeline on demand
	runRes := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/sentinel run price-gpu notify", IsDM: true})
	if runRes.Path != "fast" || fs.lastRunID != "price-gpu" || !fs.lastRunNotify || !strings.Contains(runRes.Text, "Price Alert") {
		t.Fatalf("unexpected /sentinel run response: %+v", runRes)
	}

	// Admin fetches Morning Briefing with refresh
	brRes := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/sentinel briefing now", IsDM: true})
	if brRes.Path != "fast" || !fs.lastRefresh || !strings.Contains(brRes.Text, "Morning Briefing") {
		t.Fatalf("unexpected /sentinel briefing response: %+v", brRes)
	}

	// /status includes Sentinel health line
	stRes := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/status", IsDM: true})
	if !strings.Contains(stRes.Text, "sentinel active") {
		t.Fatalf("expected /status to include Sentinel health, got: %s", stRes.Text)
	}
}

func TestRouterWatchCommandsAndRBAC(t *testing.T) {
	guard := rbac.New([]string{"mock:admin"}, []string{"mock:user"}, true)
	r := New("Aegys", guard, backend.NewMock(), nil)
	eng, err := sentinel.NewEngine(sentinel.EngineOptions{Summarizer: sentinel.NoopSummarizer{}})
	if err != nil {
		t.Fatal(err)
	}
	r.SetSentinel(eng)
	ctx := context.Background()

	// Non-admin denied
	denied := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "user", ChatID: "c1", Text: "/watch", IsDM: true})
	if denied.Path != "denied" {
		t.Fatalf("expected /watch denied for user, got %+v", denied)
	}

	// Add price watch, job watch, and source
	pRes := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: `/watch price "RTX 4070 Super" 3800 exclude:usado,capinha`, IsDM: true})
	if pRes.Path != "fast" || !strings.Contains(pRes.Text, "price-rtx-4070-super") {
		t.Fatalf("unexpected /watch price response: %+v", pRes)
	}

	jRes := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: `/watch job "Dev Go" go,golang,docker remote`, IsDM: true})
	if jRes.Path != "fast" || !strings.Contains(jRes.Text, "job-dev-go") {
		t.Fatalf("unexpected /watch job response: %+v", jRes)
	}

	sRes := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: `/watch source add whatsapp 120363000000000000@g.us "Empregos TI"`, IsDM: true})
	if sRes.Path != "fast" || !strings.Contains(sRes.Text, "whatsapp:120363000000000000") {
		t.Fatalf("unexpected /watch source add response: %+v", sRes)
	}

	lRes := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/watch list", IsDM: true})
	if !strings.Contains(lRes.Text, "RTX 4070 Super") || !strings.Contains(lRes.Text, "Dev Go") || !strings.Contains(lRes.Text, "Empregos TI") {
		t.Fatalf("unexpected /watch list response: %+v", lRes)
	}

	dRes := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/watch del price-rtx-4070-super", IsDM: true})
	if !strings.Contains(dRes.Text, "removed") {
		t.Fatalf("unexpected /watch del response: %+v", dRes)
	}
}

type fakeOutboxCockpitBackend struct {
	*backend.Mock
}

func (f *fakeOutboxCockpitBackend) ListOutbox(_ context.Context) ([]backend.OutboxFileInfo, error) {
	return []backend.OutboxFileInfo{{Name: "summary.pdf", Size: 2048}}, nil
}

func (f *fakeOutboxCockpitBackend) DownloadOutboxFile(_ context.Context, filename string) ([]byte, string, error) {
	return []byte("pdf"), "application/pdf", nil
}

func (f *fakeOutboxCockpitBackend) CockpitOverview(_ context.Context) (map[string]any, error) {
	return map[string]any{
		"host":             "CachyCore",
		"cpu_pct":          18.4,
		"ram_used_mb":      8192.0,
		"ram_total_mb":     32768.0,
		"gpu_temp_c":       52.0,
		"vram_used_mb":     4096.0,
		"vram_total_mb":    16384.0,
		"docker_available": true,
		"containers":       []any{"c1", "c2", "c3"},
	}, nil
}

func TestRouterOutboxAndCockpit(t *testing.T) {
	guard := rbac.New([]string{"mock:admin"}, []string{"mock:user"}, true)
	r := New("Aegys", guard, &fakeOutboxCockpitBackend{Mock: backend.NewMock()}, nil)
	ctx := context.Background()

	if res := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "user", ChatID: "c1", Text: "/outbox", IsDM: true}); res.Path != "denied" {
		t.Fatalf("expected /outbox denied for user, got %+v", res)
	}
	if res := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "user", ChatID: "c1", Text: "/cockpit", IsDM: true}); res.Path != "denied" {
		t.Fatalf("expected /cockpit denied for user, got %+v", res)
	}

	listRes := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/outbox", IsDM: true})
	if listRes.Path != "fast" || !strings.Contains(listRes.Text, "summary.pdf") || len(listRes.Buttons) != 1 {
		t.Fatalf("unexpected /outbox list: %+v", listRes)
	}

	dlRes := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/outbox summary.pdf", IsDM: true})
	if dlRes.Path != "fast" || len(dlRes.OutboxFiles) != 1 || dlRes.OutboxFiles[0] != "summary.pdf" {
		t.Fatalf("unexpected /outbox file response: %+v", dlRes)
	}

	badRes := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/outbox ../etc/passwd", IsDM: true})
	if len(badRes.OutboxFiles) != 0 || !strings.Contains(badRes.Text, "Invalid") {
		t.Fatalf("expected invalid filename rejection, got %+v", badRes)
	}

	cockpitRes := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/cockpit", IsDM: true})
	if cockpitRes.Path != "fast" || !strings.Contains(cockpitRes.Text, "CachyCore") || !strings.Contains(cockpitRes.Text, "Docker Containers: `3`") {
		t.Fatalf("unexpected /cockpit response: %+v", cockpitRes)
	}
}

type convCapturingBackend struct {
	lastSeenConvID string
	nextConvID     string
}

func (c *convCapturingBackend) Name() string { return "fake-conv" }
func (c *convCapturingBackend) Health(context.Context) (string, error) {
	return "ok", nil
}
func (c *convCapturingBackend) Ask(_ context.Context, req backend.AskRequest) (backend.AskResponse, error) {
	c.lastSeenConvID = req.ConversationID
	return backend.AskResponse{Reply: "ok", ConversationID: c.nextConvID}, nil
}

func TestRouterSessionPersistenceAcrossRestarts(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "sessions.json")
	guard := rbac.New([]string{"mock:admin"}, nil, true)
	ctx := context.Background()

	b1 := &convCapturingBackend{nextConvID: "conv-persisted-42"}
	r1 := New("Aegys", guard, b1, nil)
	if err := r1.SetSessionStore(storePath); err != nil {
		t.Fatalf("SetSessionStore r1: %v", err)
	}
	_ = r1.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c1", Text: "hello", IsDM: true})

	// New router instance simulating process restart
	b2 := &convCapturingBackend{nextConvID: "conv-persisted-42"}
	r2 := New("Aegys", guard, b2, nil)
	if err := r2.SetSessionStore(storePath); err != nil {
		t.Fatalf("SetSessionStore r2: %v", err)
	}
	_ = r2.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c1", Text: "follow up", IsDM: true})
	if b2.lastSeenConvID != "conv-persisted-42" {
		t.Fatalf("expected persisted conv id conv-persisted-42, got %q", b2.lastSeenConvID)
	}

	// /reset clears persisted session
	_ = r2.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c1", Text: "/reset", IsDM: true})
	b3 := &convCapturingBackend{nextConvID: "conv-new-99"}
	r3 := New("Aegys", guard, b3, nil)
	if err := r3.SetSessionStore(storePath); err != nil {
		t.Fatalf("SetSessionStore r3: %v", err)
	}
	_ = r3.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c1", Text: "fresh", IsDM: true})
	if b3.lastSeenConvID != "" {
		t.Fatalf("expected empty conv id after /reset, got %q", b3.lastSeenConvID)
	}
}

type fakeTaskManagerBackend struct {
	*backend.Mock
	wolCalls int
}

func (f *fakeTaskManagerBackend) ListTasks(context.Context) ([]backend.TaskInfo, error) {
	return []backend.TaskInfo{{
		ID:          "t-1",
		Name:        "Morning Briefing",
		Schedule:    "0 8 * * *",
		Enabled:     true,
		LastStatus:  "completed",
		LastSummary: "Sent 3 alerts",
	}}, nil
}

func (f *fakeTaskManagerBackend) RunTask(_ context.Context, id string) (string, error) {
	return "Triggered " + id, nil
}

func (f *fakeTaskManagerBackend) WakeHost(context.Context) (string, error) {
	f.wolCalls++
	return "WoL sent", nil
}

func (f *fakeTaskManagerBackend) ToggleTask(_ context.Context, id string, enabled bool) (string, error) {
	if enabled {
		return "Enabled " + id, nil
	}
	return "Paused " + id, nil
}

func (f *fakeTaskManagerBackend) CreateTask(_ context.Context, cronExpr, prompt string) (backend.TaskInfo, error) {
	return backend.TaskInfo{ID: "t-2", Name: prompt, Schedule: cronExpr, Enabled: true}, nil
}

func TestRouterInteractiveTasksNewTaskAndHITL(t *testing.T) {
	guard := rbac.New([]string{"mock:admin", "mock:admin2"}, []string{"mock:user"}, true)
	fb := &fakeTaskManagerBackend{Mock: backend.NewMock()}
	r := New("Aegys", guard, fb, nil)
	ctx := context.Background()

	tasksRes := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c1", Text: "/tasks", IsDM: true})
	if len(tasksRes.Buttons) != 3 || tasksRes.Buttons[0].Row != 1 || tasksRes.Buttons[1].Command != "/toggle t-1 off" || tasksRes.Buttons[2].Command != "/tasklog t-1" {
		t.Fatalf("unexpected interactive /tasks buttons: %+v", tasksRes.Buttons)
	}

	toggleRes := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c1", Text: "/toggle t-1 off", IsDM: true})
	if toggleRes.Text != "Paused t-1" {
		t.Fatalf("unexpected /toggle response: %+v", toggleRes)
	}

	logRes := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c1", Text: "/tasklog t-1", IsDM: true})
	if !strings.Contains(logRes.Text, "Sent 3 alerts") || !strings.Contains(logRes.Text, "completed") {
		t.Fatalf("unexpected /tasklog response: %+v", logRes)
	}

	newRes := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c1", Text: "/newtask 0 9 * * * | Check promos", IsDM: true})
	if !strings.Contains(newRes.Text, "t-2") || !strings.Contains(newRes.Text, "0 9 * * *") {
		t.Fatalf("unexpected /newtask response: %+v", newRes)
	}

	// HITL flow for /wol
	wolRes := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c1", Text: "/wol", IsDM: true})
	if fb.wolCalls != 0 || len(wolRes.Buttons) != 2 || !strings.HasPrefix(wolRes.Buttons[0].Command, "/confirm ") {
		t.Fatalf("expected HITL confirmation card without immediate execution, got wolCalls=%d res=%+v", fb.wolCalls, wolRes)
	}
	confirmCmd := wolRes.Buttons[0].Command
	cancelCmd := wolRes.Buttons[1].Command

	// Different admin cannot confirm someone else's pending action
	otherRes := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin2", ChatID: "c1", Text: confirmCmd, IsDM: true})
	if fb.wolCalls != 0 || !strings.Contains(otherRes.Text, "Only the requester") {
		t.Fatalf("expected requester check to block admin2, got %+v", otherRes)
	}

	// Requester confirms
	okRes := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c1", Text: confirmCmd, IsDM: true})
	if fb.wolCalls != 1 || okRes.Text != "WoL sent" {
		t.Fatalf("expected WoL executed on confirm, got wolCalls=%d res=%+v", fb.wolCalls, okRes)
	}

	// Second /wol followed by /cancel
	wol2 := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c1", Text: "/wol", IsDM: true})
	_ = wol2
	_ = cancelCmd
	cancel2 := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c1", Text: wol2.Buttons[1].Command, IsDM: true})
	if fb.wolCalls != 1 || cancel2.Text != "Action cancelled." {
		t.Fatalf("expected cancel to abort without executing, got wolCalls=%d res=%+v", fb.wolCalls, cancel2)
	}
}

type fakeDevHubClient struct{}

func (f *fakeDevHubClient) GetPRSummary(_ context.Context, owner, repo string, number int) (string, error) {
	return "PR summary: " + owner + "/" + repo, nil
}

func (f *fakeDevHubClient) GetIssueSummary(_ context.Context, owner, repo string, number int) (string, error) {
	return "Issue summary: " + owner + "/" + repo, nil
}

func TestRouterDevHubCommand(t *testing.T) {
	guard := rbac.New([]string{"mock:admin"}, []string{"mock:user"}, true)
	r := New("Aegys", guard, backend.NewMock(), nil)
	r.SetDevHub(&fakeDevHubClient{})
	ctx := context.Background()

	if res := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "user", ChatID: "c1", Text: "/gh pr org/repo 42", IsDM: true}); res.Path != "denied" {
		t.Fatalf("expected /gh denied for user, got %+v", res)
	}
	if res := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/gh pr org/repo 42", IsDM: true}); !strings.Contains(res.Text, "PR summary: org/repo") {
		t.Fatalf("unexpected /gh pr response: %+v", res)
	}
	if res := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/gh issue org/repo 7", IsDM: true}); !strings.Contains(res.Text, "Issue summary: org/repo") {
		t.Fatalf("unexpected /gh issue response: %+v", res)
	}
}

type fakeDisboxClient struct{}

func (f *fakeDisboxClient) Queue(context.Context) ([]disbox.QueueItem, error) {
	return []disbox.QueueItem{{ID: "q1", Name: "Debian ISO", Status: "downloading", Progress: 50, Speed: "5 MB/s"}}, nil
}
func (f *fakeDisboxClient) History(context.Context, int) ([]disbox.HistoryItem, error) {
	return []disbox.HistoryItem{{ID: "h1", Name: "Fedora ISO", Status: "completed", SizeHuman: "2.1 GB"}}, nil
}
func (f *fakeDisboxClient) AddTorrent(_ context.Context, magnet string) (string, error) {
	return "Queued " + magnet, nil
}
func (f *fakeDisboxClient) Search(_ context.Context, query, _ string) ([]disbox.SearchResult, error) {
	return []disbox.SearchResult{{Title: "Matrix", Year: "1999", Quality: "1080p"}}, nil
}

func TestRouterDisboxFastPath(t *testing.T) {
	guard := rbac.New([]string{"mock:admin"}, []string{"mock:user"}, true)
	r := New("Aegys", guard, backend.NewMock(), nil)
	r.SetDisbox(&fakeDisboxClient{})
	ctx := context.Background()

	if res := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "user", ChatID: "c1", Text: "/fila", IsDM: true}); res.Path != "denied" {
		t.Fatalf("expected /fila denied for user, got %+v", res)
	}
	if res := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/fila", IsDM: true}); !strings.Contains(res.Text, "Debian ISO") {
		t.Fatalf("unexpected /fila response: %+v", res)
	}
	if res := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/historico 5", IsDM: true}); !strings.Contains(res.Text, "Fedora ISO") {
		t.Fatalf("unexpected /historico response: %+v", res)
	}
	if res := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/dl magnet:?xt=urn:btih:abc", IsDM: true}); !strings.Contains(res.Text, "Queued magnet:") {
		t.Fatalf("unexpected /dl response: %+v", res)
	}
	if res := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/buscar Matrix", IsDM: true}); !strings.Contains(res.Text, "Matrix") {
		t.Fatalf("unexpected /buscar response: %+v", res)
	}
}

func TestRouterUTCPFastPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ping" {
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "utcp-demo.json"), []byte(`{
		"utcp_version": "0.1.0",
		"name": "demo",
		"description": "Demo manual",
		"base_url": "`+srv.URL+`",
		"tools": [
			{"name": "demo.ping", "description": "Ping demo endpoint", "method": "GET", "path": "/ping"}
		]
	}`), 0o600); err != nil {
		t.Fatalf("write manual: %v", err)
	}

	reg, err := utcp.LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}

	guard := rbac.New([]string{"mock:admin"}, []string{"mock:user"}, true)
	r := New("Aegys", guard, backend.NewMock(), nil)
	r.SetUTCP(reg)
	ctx := context.Background()

	if res := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "user", ChatID: "c1", Text: "/utcp", IsDM: true}); res.Path != "denied" {
		t.Fatalf("expected /utcp denied for user, got %+v", res)
	}
	if res := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/utcp", IsDM: true}); !strings.Contains(res.Text, "demo") || !strings.Contains(res.Text, "active") {
		t.Fatalf("unexpected /utcp list response: %+v", res)
	}
	if res := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/utcp describe demo.ping", IsDM: true}); !strings.Contains(res.Text, "/ping") {
		t.Fatalf("unexpected /utcp describe response: %+v", res)
	}
	if res := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/utcp call demo.ping", IsDM: true}); !strings.Contains(res.Text, `"ok":true`) {
		t.Fatalf("unexpected /utcp call response: %+v", res)
	}
}

func TestRouterHomeAssistantCommand(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/services/light/turn_on":
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/states/light.bedroom":
			_, _ = w.Write([]byte(`{"entity_id":"light.bedroom","state":"on"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	catPath := filepath.Join(dir, "entities.json")
	if err := os.WriteFile(catPath, []byte(`[
		{"entity_id":"light.bedroom","name":"Bedroom Light","domain":"light","aliases":["luz do quarto"]}
	]`), 0o600); err != nil {
		t.Fatalf("write catalog: %v", err)
	}
	cat, err := homeassistant.LoadCatalog(catPath)
	if err != nil {
		t.Fatalf("LoadCatalog: %v", err)
	}

	guard := rbac.New([]string{"mock:admin"}, []string{"mock:user"}, true)
	r := New("Aegys", guard, backend.NewMock(), nil)
	r.SetHomeAssistant(homeassistant.NewClient(srv.URL, "tok"), cat)
	ctx := context.Background()

	if res := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "user", ChatID: "c1", Text: "/casa list", IsDM: true}); res.Path != "denied" {
		t.Fatalf("expected /casa denied for user, got %+v", res)
	}
	if res := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/casa list", IsDM: true}); !strings.Contains(res.Text, "light.bedroom") {
		t.Fatalf("unexpected /casa list response: %+v", res)
	}
	if res := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/casa ligar luz do quarto", IsDM: true}); res.Path != "fast" || !strings.Contains(res.Text, "turn_on") {
		t.Fatalf("unexpected /casa turn_on response: %+v", res)
	}
	if res := r.Handle(ctx, InboundMessage{Platform: "mock", UserID: "admin", ChatID: "c2", Text: "/casa status luz do quarto", IsDM: true}); res.Path != "fast" || !strings.Contains(res.Text, "**on**") {
		t.Fatalf("unexpected /casa status response: %+v", res)
	}
}

type outboxMockAI struct{}

func (outboxMockAI) Name() string { return "outbox-mock" }
func (outboxMockAI) Health(context.Context) (string, error) {
	return "ok", nil
}
func (outboxMockAI) Ask(context.Context, backend.AskRequest) (backend.AskResponse, error) {
	return backend.AskResponse{
		Reply:       "done",
		OutboxFiles: []string{"chart.png"},
	}, nil
}

func TestHandleAI_UTCPPropagatesOutboxFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "utcp-demo.json"), []byte(`{
		"utcp_version": "0.1.0",
		"name": "demo",
		"description": "Demo manual",
		"base_url": "http://127.0.0.1:1",
		"tools": [
			{"name": "demo.ping", "description": "Ping demo endpoint", "method": "GET", "path": "/ping"}
		]
	}`), 0o600); err != nil {
		t.Fatalf("write manual: %v", err)
	}

	reg, err := utcp.LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}

	guard := rbac.New([]string{"mock:admin"}, []string{"mock:user"}, true)
	r := New("Aegys", guard, outboxMockAI{}, nil)
	r.SetUTCP(reg)

	res := r.Handle(context.Background(), InboundMessage{
		Platform: "mock",
		UserID:   "admin",
		ChatID:   "c-utcp-outbox",
		Text:     "generate report",
		IsDM:     true,
	})
	if res.Text != "done" || len(res.OutboxFiles) != 1 || res.OutboxFiles[0] != "chart.png" {
		t.Fatalf("expected OutboxFiles=[chart.png], got %+v", res)
	}
}
