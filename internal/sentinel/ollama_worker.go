package sentinel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/AetherCore-Works/aegys-bot/internal/backend"
)

// Summarizer abstracts local LLM filtering and summarization (default: ollama-worker).
type Summarizer interface {
	Name() string
	Summarize(ctx context.Context, systemPrompt, userContent string) (string, error)
	Health(ctx context.Context) (string, error)
}

var reThinkBlock = regexp.MustCompile(`(?is)<think>.*?</think>`)

// OllamaWorker runs lightweight local summarization via Ollama for zero cloud token cost.
type OllamaWorker struct {
	BaseURL string
	Model   string
	Client  *http.Client
}

func NewOllamaWorker(baseURL, model string) *OllamaWorker {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:11434"
	}
	model = strings.TrimSpace(model)
	if model == "" {
		model = "qwen3:8b"
	}
	return &OllamaWorker{
		BaseURL: baseURL,
		Model:   model,
		Client:  &http.Client{Timeout: 90 * time.Second},
	}
}

func (o *OllamaWorker) Name() string {
	return "ollama-worker:" + o.Model
}

func (o *OllamaWorker) Summarize(ctx context.Context, systemPrompt, userContent string) (string, error) {
	messages := make([]map[string]string, 0, 2)
	if strings.TrimSpace(systemPrompt) != "" {
		messages = append(messages, map[string]string{"role": "system", "content": systemPrompt})
	}
	messages = append(messages, map[string]string{"role": "user", "content": userContent})

	raw, _ := json.Marshal(map[string]any{
		"model":    o.Model,
		"messages": messages,
		"stream":   false,
		"think":    false,
		"options": map[string]any{
			"temperature": 0.2,
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.BaseURL+"/api/chat", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := o.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("ollama-worker error (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return "", err
	}
	cleaned := strings.TrimSpace(reThinkBlock.ReplaceAllString(parsed.Message.Content, ""))
	if cleaned == "" {
		return "", fmt.Errorf("ollama-worker returned empty content")
	}
	return cleaned, nil
}

func (o *OllamaWorker) Health(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.BaseURL+"/api/tags", nil)
	if err != nil {
		return "", err
	}
	resp, err := o.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("ollama-worker tags returned %d", resp.StatusCode)
	}
	return fmt.Sprintf("ollama-worker reachable (%s, model=%s)", o.BaseURL, o.Model), nil
}

// NoopSummarizer disables LLM summarization so pipelines always emit deterministic summaries.
type NoopSummarizer struct{}

func (NoopSummarizer) Name() string { return "none (deterministic)" }

func (NoopSummarizer) Summarize(_ context.Context, _, _ string) (string, error) {
	return "", fmt.Errorf("local AI summarizer disabled")
}

func (NoopSummarizer) Health(_ context.Context) (string, error) {
	return "deterministic mode (no LLM)", nil
}

// BackendSummarizer adapts any Aegys AIBackend as a Sentinel summarizer when requested.
type BackendSummarizer struct {
	Backend backend.AIBackend
}

func (b *BackendSummarizer) Name() string {
	if b.Backend == nil {
		return "none"
	}
	return "backend:" + b.Backend.Name()
}

func (b *BackendSummarizer) Summarize(ctx context.Context, systemPrompt, userContent string) (string, error) {
	if b.Backend == nil {
		return "", fmt.Errorf("backend summarizer not configured")
	}
	prompt := strings.TrimSpace(systemPrompt + "\n\n" + userContent)
	res, err := b.Backend.Ask(ctx, backend.AskRequest{
		Platform: "sentinel",
		UserID:   "sentinel-worker",
		ChatID:   "sentinel",
		Prompt:   prompt,
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(reThinkBlock.ReplaceAllString(res.Reply, "")), nil
}

func (b *BackendSummarizer) Health(ctx context.Context) (string, error) {
	if b.Backend == nil {
		return "", fmt.Errorf("backend summarizer not configured")
	}
	return b.Backend.Health(ctx)
}
