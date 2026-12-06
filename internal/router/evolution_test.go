package router

import (
	"context"
	"strings"
	"testing"

	"github.com/AetherCore-Works/aegys-bot/internal/backend"
	"github.com/AetherCore-Works/aegys-bot/internal/evolution"
	"github.com/AetherCore-Works/aegys-bot/internal/rbac"
)

type capturePromptBackend struct {
	lastPrompt string
}

func (c *capturePromptBackend) Name() string                           { return "capture" }
func (c *capturePromptBackend) Health(context.Context) (string, error) { return "ok", nil }
func (c *capturePromptBackend) Ask(_ context.Context, req backend.AskRequest) (backend.AskResponse, error) {
	c.lastPrompt = req.Prompt
	return backend.AskResponse{Reply: "ACK: " + req.Prompt}, nil
}

func TestRouterSelfImprovingLoopEndToEnd(t *testing.T) {
	eng, err := evolution.NewEngine(evolution.EngineOptions{
		MinPromptRepeats: 3,
	})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}

	ai := &capturePromptBackend{}
	guard := rbac.New([]string{"discord:admin"}, []string{"discord:user"}, true)
	r := New("Aegys", guard, ai, nil)
	r.SetEvolution(eng)
	ctx := context.Background()

	// 1. Record command usage + 3 repeated AI prompts + user correction via /feedback
	r.Handle(ctx, InboundMessage{Platform: "discord", UserID: "admin", ChatID: "c1", Text: "/ping", IsDM: true})
	for i := 0; i < 3; i++ {
		r.Handle(ctx, InboundMessage{Platform: "discord", UserID: "admin", ChatID: "c1", Text: "verifique backups do servidor", IsDM: true})
	}
	fb := r.Handle(ctx, InboundMessage{Platform: "discord", UserID: "user", ChatID: "c2", Text: "/feedback Sempre responda em portugues curto", IsDM: true})
	if fb.Path != "fast" || !strings.Contains(fb.Text, "feedback_correction") {
		t.Fatalf("unexpected /feedback response: %+v", fb)
	}

	// 2. Trigger consolidation via /evolution consolidate -> returns 1-click Approve/Reject buttons
	cons := r.Handle(ctx, InboundMessage{Platform: "discord", UserID: "admin", ChatID: "c1", Text: "/evolution consolidate", IsDM: true})
	if !strings.Contains(cons.Text, "Consolidation completed") || len(cons.Buttons) < 4 {
		t.Fatalf("expected consolidation report with 1-click buttons, got text=%q buttons=%+v", cons.Text, cons.Buttons)
	}

	// 3. Click every "✅ Aprovar" button returned in the chat report
	approvedShortcut := ""
	for _, btn := range cons.Buttons {
		if strings.HasPrefix(btn.Command, "/evolution approve ") {
			dec := r.Handle(ctx, InboundMessage{Platform: "discord", UserID: "admin", ChatID: "c1", Text: btn.Command, IsDM: true})
			if !strings.Contains(dec.Text, "approved!") {
				t.Fatalf("1-click approve failed for %q: %+v", btn.Command, dec)
			}
			if strings.Contains(dec.Text, "Activated Fast-Path command") {
				// Extract /command name between backticks after "command "
				if _, after, ok := strings.Cut(dec.Text, "command `"); ok {
					if name, _, ok2 := strings.Cut(after, "`"); ok2 {
						approvedShortcut = name
					}
				}
			}
		}
	}
	if approvedShortcut == "" {
		t.Fatalf("expected an approved Fast-Path shortcut from buttons %+v", cons.Buttons)
	}

	// 4. Execute the newly approved Fast-Path shortcut immediately without restart!
	shortcutRes := r.Handle(ctx, InboundMessage{Platform: "discord", UserID: "admin", ChatID: "c1", Text: approvedShortcut + " hoje", IsDM: true})
	if !shortcutRes.Allowed || shortcutRes.Path != "ai" || !strings.Contains(ai.lastPrompt, "verifique backups do servidor") || !strings.Contains(ai.lastPrompt, "hoje") {
		t.Fatalf("expected dynamic shortcut %q to route expanded template, got res=%+v lastPrompt=%q", approvedShortcut, shortcutRes, ai.lastPrompt)
	}
	// Verify approved preference rule was automatically injected into AI prompt guidance!
	if !strings.Contains(ai.lastPrompt, "Sempre responda em portugues curto") {
		t.Fatalf("expected active learned rule injected into AI prompt, got %q", ai.lastPrompt)
	}

	// 5. Inspect /evolution stats
	stats := r.Handle(ctx, InboundMessage{Platform: "discord", UserID: "admin", ChatID: "c1", Text: "/evolution stats", IsDM: true})
	if !strings.Contains(stats.Text, "Evolution Telemetry") || !strings.Contains(stats.Text, "/ping") || !strings.Contains(stats.Text, approvedShortcut) {
		t.Fatalf("unexpected /evolution stats output:\n%s", stats.Text)
	}
}
