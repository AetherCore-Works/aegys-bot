package evolution

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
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

// OllamaWorker runs off-peak telemetry synthesis against a local Ollama server at zero cloud token cost.
type OllamaWorker struct {
	BaseURL string
	Model   string
	Client  *http.Client
}

// NewOllamaWorker constructs a local Ollama evolution synthesizer.
func NewOllamaWorker(baseURL, model string) *OllamaWorker {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = "http://127.0.0.1:11434"
	}
	if strings.TrimSpace(model) == "" {
		model = "qwen3:8b"
	}
	return &OllamaWorker{
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		Model:   strings.TrimSpace(model),
		Client:  &http.Client{Timeout: 60 * time.Second},
	}
}

func (w *OllamaWorker) Name() string { return "ollama-worker:" + w.Model }

// Health checks whether the local Ollama instance is reachable.
func (w *OllamaWorker) Health(ctx context.Context) (bool, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.BaseURL+"/api/tags", nil)
	if err != nil {
		return false, err.Error()
	}
	client := &http.Client{Timeout: 4 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return false, err.Error()
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return false, fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return true, "online"
}

// Synthesize asks the local Ollama model to distill telemetry, repeated AI prompts, failures,
// and user corrections into concrete self-improvement proposals.
func (w *OllamaWorker) Synthesize(ctx context.Context, input SynthesisInput) ([]SynthesizedProposal, error) {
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

	payload, _ := json.Marshal(map[string]any{
		"model":  w.Model,
		"stream": false,
		"think":  false,
		"format": "json",
		"messages": []map[string]string{
			{"role": "system", "content": sysPrompt},
			{"role": "user", "content": string(inputJSON)},
		},
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.BaseURL+"/api/chat", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := w.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("ollama-worker HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}

	var parsed struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, err
	}

	content := stripThinkBlocks(parsed.Message.Content)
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

func stripThinkBlocks(s string) string {
	for {
		start := strings.Index(s, "<think>")
		if start < 0 {
			break
		}
		end := strings.Index(s[start:], "</think>")
		if end < 0 {
			s = s[:start]
			break
		}
		s = s[:start] + s[start+end+len("</think>"):]
	}
	return strings.TrimSpace(s)
}
