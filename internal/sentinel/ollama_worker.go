package sentinel

import (
	"context"
	"fmt"
	"strings"

	"github.com/AetherCore-Works/aegys-bot/internal/backend"
	"github.com/AetherCore-Works/aegys-bot/internal/ollama"
)

// Summarizer abstracts local LLM filtering and summarization (default: ollama-worker).
type Summarizer interface {
	Name() string
	Summarize(ctx context.Context, systemPrompt, userContent string) (string, error)
	Health(ctx context.Context) (string, error)
}

// OllamaWorker runs lightweight local summarization via the shared internal/ollama worker client.
type OllamaWorker struct {
	*ollama.Worker
}

func NewOllamaWorker(baseURL, model string) *OllamaWorker {
	return &OllamaWorker{Worker: ollama.NewWorker(baseURL, model)}
}

func (o *OllamaWorker) Summarize(ctx context.Context, systemPrompt, userContent string) (string, error) {
	if o == nil || o.Worker == nil {
		return "", fmt.Errorf("ollama-worker not configured")
	}
	return o.Worker.Chat(ctx, systemPrompt, userContent)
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
	return ollama.StripThinkBlocks(res.Reply), nil
}

func (b *BackendSummarizer) Health(ctx context.Context) (string, error) {
	if b.Backend == nil {
		return "", fmt.Errorf("backend summarizer not configured")
	}
	return b.Backend.Health(ctx)
}
