// Package ollama provides a shared local Ollama HTTP worker client used by
// background subsystems (e.g., Sentinel summarization and Evolution off-peak synthesis)
// to run LLM inference locally at zero cloud token cost.
package ollama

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
)

const (
	DefaultBaseURL = "http://127.0.0.1:11434"
	DefaultModel   = "qwen3:8b"
)

var reThinkBlock = regexp.MustCompile(`(?is)<think>.*?</think>`)

// Worker calls a local Ollama instance via /api/chat and /api/tags.
type Worker struct {
	BaseURL     string
	Model       string
	Temperature float64
	Client      *http.Client
}

// NewWorker returns a Worker with safe defaults (90s timeout, temperature 0.2).
func NewWorker(baseURL, model string) *Worker {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	model = strings.TrimSpace(model)
	if model == "" {
		model = DefaultModel
	}
	return &Worker{
		BaseURL:     baseURL,
		Model:       model,
		Temperature: 0.2,
		Client:      &http.Client{Timeout: 90 * time.Second},
	}
}

// Name returns a human-readable identifier for status displays and logs.
func (w *Worker) Name() string {
	return "ollama-worker:" + w.Model
}

// Chat sends a non-streaming /api/chat request with optional system prompt and strips <think> blocks.
func (w *Worker) Chat(ctx context.Context, systemPrompt, userContent string) (string, error) {
	messages := make([]map[string]string, 0, 2)
	if strings.TrimSpace(systemPrompt) != "" {
		messages = append(messages, map[string]string{"role": "system", "content": systemPrompt})
	}
	messages = append(messages, map[string]string{"role": "user", "content": userContent})

	temp := w.Temperature
	if temp <= 0 {
		temp = 0.2
	}
	raw, err := json.Marshal(map[string]any{
		"model":    w.Model,
		"messages": messages,
		"stream":   false,
		"think":    false,
		"options": map[string]any{
			"temperature": temp,
		},
	})
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.BaseURL+"/api/chat", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	client := w.Client
	if client == nil {
		client = &http.Client{Timeout: 90 * time.Second}
	}
	resp, err := client.Do(req)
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
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&parsed); err != nil {
		return "", err
	}
	cleaned := StripThinkBlocks(parsed.Message.Content)
	if cleaned == "" {
		return "", fmt.Errorf("ollama-worker returned empty content")
	}
	return cleaned, nil
}

// Health verifies connectivity against Ollama's /api/tags endpoint.
func (w *Worker) Health(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.BaseURL+"/api/tags", nil)
	if err != nil {
		return "", err
	}
	client := w.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("ollama-worker tags returned %d", resp.StatusCode)
	}
	return fmt.Sprintf("ollama-worker reachable (%s, model=%s)", w.BaseURL, w.Model), nil
}

// StripThinkBlocks removes reasoning <think>...</think> tags emitted by thinking models.
func StripThinkBlocks(s string) string {
	return strings.TrimSpace(reThinkBlock.ReplaceAllString(s, ""))
}
