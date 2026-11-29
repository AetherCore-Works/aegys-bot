package router

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AetherCore-Works/aegys-bot/internal/backend"
	"github.com/AetherCore-Works/aegys-bot/internal/rbac"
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
