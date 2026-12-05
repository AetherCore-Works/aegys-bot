package evolution

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/AetherCore-Works/aegys-bot/internal/ollama"
)

// SynthesisInput carries compact telemetry signals into the local ollama-worker for off-peak analysis.
type SynthesisInput struct {
	TopCommands      []CommandMetric  `json:"top_commands,omitempty"`
	RepeatedPrompts  []PromptCluster  `json:"repeated_prompts,omitempty"`
	RecentFailures   []FailureEvent   `json:"recent_failures,omitempty"`
	PendingFeedback  []FeedbackEvent  `json:"pending_feedback,omitempty"`
	ExistingRules    []LearnedRule    `json:"existing_rules,omitempty"`
	ExistingCommands []LearnedCommand `json:"existing_commands,omitempty"`
}

// SynthesizedProposal is a structured improvement proposal produced by ollama-worker.
type SynthesizedProposal struct {
	Kind           string `json:"kind"` // fast_path_shortcut | prompt_refinement | preference | error_mitigation
	Title          string `json:"title"`
	Rationale      string `json:"rationale"`
	CommandName    string `json:"command_name,omitempty"`
	CommandDesc    string `json:"command_desc,omitempty"`
	PromptTemplate string `json:"prompt_template,omitempty"`
	RuleText       string `json:"rule_text,omitempty"`
}

// Synthesizer abstracts the local LLM worker (ollama-worker) used during off-peak consolidation.
type Synthesizer interface {
	Name() string
	Health(ctx context.Context) (bool, string)
	Synthesize(ctx context.Context, input SynthesisInput) ([]SynthesizedProposal, error)
}

// OllamaWorker runs off-peak telemetry synthesis using the shared internal/ollama worker client.
type OllamaWorker struct {
	Worker *ollama.Worker
}

// NewOllamaWorker constructs a local Ollama evolution synthesizer backed by internal/ollama.
func NewOllamaWorker(baseURL, model string) *OllamaWorker {
	return &OllamaWorker{Worker: ollama.NewWorker(baseURL, model)}
}

func (w *OllamaWorker) Name() string {
	if w == nil || w.Worker == nil {
		return "ollama-worker"
	}
	return w.Worker.Name()
}

// Health checks whether the local Ollama instance is reachable.
func (w *OllamaWorker) Health(ctx context.Context) (bool, string) {
	if w == nil || w.Worker == nil {
		return false, "not configured"
	}
	hCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if _, err := w.Worker.Health(hCtx); err != nil {
		return false, err.Error()
	}
	return true, "online"
}

// Synthesize asks the local Ollama model to distill telemetry, repeated AI prompts, failures,
// and user corrections into concrete self-improvement proposals.
func (w *OllamaWorker) Synthesize(ctx context.Context, input SynthesisInput) ([]SynthesizedProposal, error) {
	if w == nil || w.Worker == nil {
		return nil, fmt.Errorf("ollama-worker not configured")
	}
	inputJSON, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	sysPrompt := `You are Aegys Evolution Worker (local off-peak self-improvement analyzer).
Analyze the telemetry JSON and return ONLY valid JSON in the exact format:
{"proposals":[{"kind":"fast_path_shortcut|prompt_refinement|preference|error_mitigation","title":"short title","rationale":"why this helps","command_name":"/slug (only for fast_path_shortcut)","command_desc":"short description","prompt_template":"template with {{input}} (only for fast_path_shortcut)","rule_text":"concise rule/preference (for prompt_refinement/preference/error_mitigation)"}]}

Rules:
- Suggest fast_path_shortcut ONLY for repeated_prompts that are clear, reusable workflows.
- Suggest preference or prompt_refinement ONLY from explicit user corrections or negative feedback.
- Suggest error_mitigation ONLY for recurring failures (>= 2 similar errors).
- Never duplicate existing_rules or existing_commands.
- Keep titles <= 60 chars and rule_text <= 180 chars. Return at most 5 high-signal proposals.`

	content, err := w.Worker.Chat(ctx, sysPrompt, string(inputJSON))
	if err != nil {
		return nil, err
	}
	start := strings.Index(content, "{")
	end := strings.LastIndex(content, "}")
	if start < 0 || end <= start {
		return nil, fmt.Errorf("ollama-worker returned non-JSON synthesis")
	}

	var out struct {
		Proposals []SynthesizedProposal `json:"proposals"`
	}
	if err := json.Unmarshal([]byte(content[start:end+1]), &out); err != nil {
		return nil, err
	}
	return out.Proposals, nil
}
