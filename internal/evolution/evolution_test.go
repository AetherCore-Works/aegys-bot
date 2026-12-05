package evolution

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AetherCore-Works/aegys-bot/internal/channels"
)

type captureButtonSender struct {
	mu      sync.Mutex
	sent    []string
	buttons [][]channels.ActionButton
}

func (c *captureButtonSender) Platform() string { return "discord" }
func (c *captureButtonSender) Send(_ context.Context, _ string, text string) error {
	c.mu.Lock()
	c.sent = append(c.sent, text)
	c.mu.Unlock()
	return nil
}
func (c *captureButtonSender) SendWithButtons(_ context.Context, _ string, text string, btns []channels.ActionButton) error {
	c.mu.Lock()
	c.sent = append(c.sent, text)
	c.buttons = append(c.buttons, btns)
	c.mu.Unlock()
	return nil
}

func TestConsolidationWithOllamaWorkerAndMCPAIMemory(t *testing.T) {
	// 1. Fake local Ollama worker returning a <think>-wrapped JSON synthesis
	ollamaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_, _ = w.Write([]byte(`{"models":[{"name":"qwen3:8b"}]}`))
		case "/api/chat":
			_, _ = w.Write([]byte(`{"message":{"content":"<think>analyzing telemetry</think>{\"proposals\":[{\"kind\":\"fast_path_shortcut\",\"title\":\"Atalho /deploy-check\",\"rationale\":\"Prompt de deploy repetido 4 vezes\",\"command_name\":\"/deploy-check\",\"command_desc\":\"Verificar status do deploy\",\"prompt_template\":\"Verifique o status do ultimo deploy e logs de erro. {{input}}\"}]}"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ollamaSrv.Close()

	// 2. Fake MCP ai-memory server speaking Streamable HTTP (JSON-RPC 2.0 + SSE)
	var mcpMu sync.Mutex
	calledTools := make(map[string]int)
	mcpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int64  `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Mcp-Session-Id", "sess-test-1")
		if req.Method == "initialize" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-03-26","capabilities":{}}}`))
			return
		}
		mcpMu.Lock()
		calledTools[req.Params.Name]++
		mcpMu.Unlock()

		switch req.Params.Name {
		case "memory_consolidate":
			// Strictly validate real ai-memory schema keys (session_id, multi_page, instructions)
			for k := range req.Params.Arguments {
				if k != "session_id" && k != "multi_page" && k != "instructions" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":"Consolidated 3 memories"}]}}`))
		case "memory_auto_improve":
			// Strictly validate real ai-memory schema keys (session_id, min_confidence)
			for k := range req.Params.Arguments {
				if k != "session_id" && k != "min_confidence" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
			}
			// Exercise SSE response parsing (text/event-stream)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":3,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"{\\\"suggestions\\\":[{\\\"kind\\\":\\\"preference\\\",\\\"title\\\":\\\"Responder sempre em portugues direto\\\",\\\"rationale\\\":\\\"Baseado em feedback recorrente\\\",\\\"rule_text\\\":\\\"Responda sempre em portugues claro e objetivo.\\\"}]}\"}]}}\n\n"))
		case "memory_write_page":
			// Strictly validate real ai-memory memory_write_page schema (required: path, body)
			pathVal, _ := req.Params.Arguments["path"].(string)
			bodyVal, _ := req.Params.Arguments["body"].(string)
			if pathVal == "" || !strings.HasPrefix(bodyVal, "# ") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			for k := range req.Params.Arguments {
				switch k {
				case "workspace", "project", "path", "body", "kind", "expires_at":
				default:
					w.WriteHeader(http.StatusBadRequest)
					return
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":4,"result":{"content":[{"type":"text","text":"page written"}]}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mcpSrv.Close()

	statePath := filepath.Join(t.TempDir(), "evolution-state.json")
	store, err := NewStateStore(statePath)
	if err != nil {
		t.Fatalf("NewStateStore failed: %v", err)
	}

	sender := &captureButtonSender{}
	reg := channels.NewRegistry()
	reg.Register(sender)

	eng, err := NewEngine(EngineOptions{
		State:            store,
		Worker:           NewOllamaWorker(ollamaSrv.URL, "qwen3:8b"),
		AIMemory:         NewMCPMemoryClient(mcpSrv.URL, "mem-secret"),
		Registry:         reg,
		NotifyTargets:    ParseNotifyTargets("discord:111111111111111111"),
		ConsolidateHour:  3,
		MinPromptRepeats: 3,
	})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}

	var approvedCmd LearnedCommand
	eng.OnCommandApproved = func(cmd LearnedCommand) {
		approvedCmd = cmd
	}

	// Capture telemetry signals
	eng.RecordCommand("discord", "u1", "/status", 12*time.Millisecond, "")
	for i := 0; i < 4; i++ {
		eng.RecordAIPrompt("discord", "u1", "verifica o status do ultimo deploy", 400*time.Millisecond, "")
	}
	if _, err := eng.RecordFeedback("discord", "u1", "conv-1", "", "Prefiro respostas sempre curtas em portugues"); err != nil {
		t.Fatalf("RecordFeedback failed: %v", err)
	}

	run, added, err := eng.Consolidate(context.Background(), true)
	if err != nil {
		t.Fatalf("Consolidate failed: %v", err)
	}
	if len(added) < 2 {
		t.Fatalf("expected proposals from ollama-worker and ai-memory, got %d (%+v)", len(added), added)
	}
	if run.AIMemoryStatus != "consolidated+auto_improved" {
		t.Fatalf("unexpected ai_memory_status: %q", run.AIMemoryStatus)
	}
	if !strings.Contains(run.WorkerUsed, "ollama-worker") {
		t.Fatalf("expected ollama-worker used, got %q", run.WorkerUsed)
	}

	// Verify both MCP tools were invoked
	mcpMu.Lock()
	cCons, cImp := calledTools["memory_consolidate"], calledTools["memory_auto_improve"]
	mcpMu.Unlock()
	if cCons != 1 || cImp != 1 {
		t.Fatalf("expected memory_consolidate=1 and memory_auto_improve=1, got %d and %d", cCons, cImp)
	}

	// Verify proactive 1-click buttons were delivered
	if len(sender.sent) != 1 || len(sender.buttons) != 1 || len(sender.buttons[0]) < 2 {
		t.Fatalf("expected proactive report with 1-click buttons, sent=%d buttons=%+v", len(sender.sent), sender.buttons)
	}

	// Approve shortcut and preference proposals
	var shortcutID, prefID string
	for _, p := range added {
		if p.Kind == KindFastPathShortcut && p.CommandName == "/deploy-check" {
			shortcutID = p.ID
		}
		if p.Kind == KindPreference {
			prefID = p.ID
		}
	}
	if shortcutID == "" || prefID == "" {
		t.Fatalf("expected both shortcut and preference proposals, got %+v", added)
	}

	msg, found, err := eng.DecideProposal(context.Background(), shortcutID, true)
	if err != nil || !found || !strings.Contains(msg, "/deploy-check") || approvedCmd.Name != "/deploy-check" {
		t.Fatalf("shortcut approval failed: msg=%q found=%v err=%v cmd=%+v", msg, found, err, approvedCmd)
	}

	msg, found, err = eng.DecideProposal(context.Background(), prefID, true)
	if err != nil || !found || !strings.Contains(msg, "synced to ai-memory") {
		t.Fatalf("preference approval failed: msg=%q found=%v err=%v", msg, found, err)
	}
	if !strings.Contains(eng.PromptGuidance(), "portugues") {
		t.Fatalf("expected approved preference in PromptGuidance, got %q", eng.PromptGuidance())
	}

	mcpMu.Lock()
	cWrite := calledTools["memory_write_page"]
	mcpMu.Unlock()
	if cWrite != 1 {
		t.Fatalf("expected memory_write_page=1 after approving preference, got %d", cWrite)
	}

	// Reload persisted state from disk and verify learned rule & command survived restart
	reloaded, err := NewStateStore(statePath)
	if err != nil {
		t.Fatalf("reload NewStateStore failed: %v", err)
	}
	snap := reloaded.Snapshot()
	if len(snap.LearnedCommands) != 1 || snap.LearnedCommands[0].Name != "/deploy-check" {
		t.Fatalf("expected persisted learned command after reload, got %+v", snap.LearnedCommands)
	}
	if len(snap.ActiveRules) != 1 {
		t.Fatalf("expected persisted active rule after reload, got %+v", snap.ActiveRules)
	}
}

func TestDeterministicFallbackAndOffPeakScheduler(t *testing.T) {
	eng, err := NewEngine(EngineOptions{
		Worker:           NewOllamaWorker("http://127.0.0.1:1", "qwen3:8b"), // unreachable -> deterministic fallback
		ConsolidateHour:  3,
		MinPromptRepeats: 3,
	})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}

	// Seed telemetry: 3x repeated AI prompt, 1 correction, 2 recurring errors
	for i := 0; i < 3; i++ {
		eng.RecordAIPrompt("telegram", "u1", "resuma os containers docker rodando", 120*time.Millisecond, "")
	}
	_, _ = eng.RecordFeedback("telegram", "u1", "c1", "", "Sempre use bullet points curtos")
	eng.RecordCommand("telegram", "u1", "/casa", 50*time.Millisecond, "Home Assistant error: connection refused")
	eng.RecordCommand("telegram", "u1", "/casa", 55*time.Millisecond, "Home Assistant error: connection refused")

	// Non-off-peak hour (14:00) must NOT run
	eng.Now = func() time.Time { return time.Date(2026, 12, 5, 14, 0, 0, 0, time.Local) }
	if eng.Tick(context.Background()) {
		t.Fatal("expected Tick at 14:00 to skip off-peak consolidation")
	}

	// Off-peak hour (03:15) MUST run once and generate 3 proposals deterministically
	eng.Now = func() time.Time { return time.Date(2026, 12, 5, 3, 15, 0, 0, time.Local) }
	if !eng.Tick(context.Background()) {
		t.Fatal("expected Tick at 03:15 to run off-peak consolidation")
	}

	// Second tick in the same off-peak window must NOT re-run
	eng.Now = func() time.Time { return time.Date(2026, 12, 5, 3, 45, 0, 0, time.Local) }
	if eng.Tick(context.Background()) {
		t.Fatal("expected second Tick within 20h window to be skipped")
	}

	rep := eng.Report(context.Background())
	if rep.PendingCount != 3 {
		t.Fatalf("expected 3 deterministic proposals (shortcut + preference + error_mitigation), got %d (%+v)", rep.PendingCount, rep.Proposals)
	}

	// Running Consolidate again without new signals must NOT duplicate proposals
	_, added2, err := eng.Consolidate(context.Background(), false)
	if err != nil {
		t.Fatalf("second Consolidate failed: %v", err)
	}
	if len(added2) != 0 {
		t.Fatalf("expected 0 duplicate proposals on re-run, got %d", len(added2))
	}
}
