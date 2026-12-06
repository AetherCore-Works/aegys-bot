package router

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/AetherCore-Works/aegys-bot/internal/backend"
	"github.com/AetherCore-Works/aegys-bot/internal/rbac"
	"github.com/AetherCore-Works/aegys-bot/packages/scraper"
)

type fakeScraperClient struct {
	res scraper.Result
	err error
}

func (f *fakeScraperClient) Fetch(_ context.Context, _ string) (scraper.Result, error) {
	return f.res, f.err
}

type echoPromptBackend struct {
	lastPrompt string
}

func (e *echoPromptBackend) Name() string                           { return "echo" }
func (e *echoPromptBackend) Health(context.Context) (string, error) { return "ok", nil }
func (e *echoPromptBackend) Ask(_ context.Context, req backend.AskRequest) (backend.AskResponse, error) {
	e.lastPrompt = req.Prompt
	return backend.AskResponse{Reply: "Summary ready for: " + req.Prompt[:min(len(req.Prompt), 40)]}, nil
}

func TestRouterReadCommandFastPathAIContextAndSSRF(t *testing.T) {
	ctx := context.Background()
	guard := rbac.New([]string{"discord:admin"}, []string{"discord:user"}, true)
	ai := &echoPromptBackend{}
	r := New("Aegys", guard, ai, nil)

	// 1. Disabled by default when no scraper attached
	disabled := r.Handle(ctx, InboundMessage{Platform: "discord", UserID: "user", ChatID: "c1", Text: "/read https://go.dev", IsDM: true})
	if !disabled.Allowed || !strings.Contains(disabled.Text, "ENABLE_SCRAPER=true") {
		t.Fatalf("expected disabled guidance, got %+v", disabled)
	}

	// 2. Fast-Path clean Markdown extraction (no AI prompt)
	r.SetScraper(&fakeScraperClient{
		res: scraper.Result{
			URL:         "https://go.dev/doc",
			FinalURL:    "https://go.dev/doc",
			Title:       "Go Documentation",
			Description: "Official Go docs",
			Markdown:    "# Go Documentation\n\nGo is an open source programming language.",
			WordCount:   10,
			DurationMs:  42,
		},
	})
	fast := r.Handle(ctx, InboundMessage{Platform: "discord", UserID: "user", ChatID: "c1", Text: "/read https://go.dev/doc", IsDM: true})
	if fast.Path != "fast" || !strings.Contains(fast.Text, "## Go Documentation") || !strings.Contains(fast.Text, "open source programming language") {
		t.Fatalf("unexpected /read fast-path response: %+v", fast)
	}

	// 3. /read <url> <question> injects cleaned Markdown into AI prompt context
	withAI := r.Handle(ctx, InboundMessage{Platform: "discord", UserID: "user", ChatID: "c1", Text: "/read https://go.dev/doc resuma em uma linha", IsDM: true})
	if withAI.Path != "ai" || !strings.Contains(ai.lastPrompt, "[Web Page Context]") || !strings.Contains(ai.lastPrompt, "resuma em uma linha") {
		t.Fatalf("expected AI prompt context injection, got res=%+v lastPrompt=%q", withAI, ai.lastPrompt)
	}

	// 4. SSRF blocked error surfaces cleanly
	r.SetScraper(&fakeScraperClient{
		err: fmt.Errorf("%w: localhost blocked", scraper.ErrSSRFBlocked),
	})
	blocked := r.Handle(ctx, InboundMessage{Platform: "discord", UserID: "user", ChatID: "c1", Text: "/read http://127.0.0.1:8088", IsDM: true})
	if blocked.Path != "fast" || !strings.Contains(blocked.Text, "SSRF protection") {
		t.Fatalf("expected SSRF error message, got %+v", blocked)
	}
}
