package ollama

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkerChatAndHealth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_, _ = w.Write([]byte(`{"models":[{"name":"qwen3:8b"}]}`))
		case "/api/chat":
			var req map[string]any
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if req["model"] != "qwen3:8b" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"message":{"content":"<think>reasoning</think>Concise summary ready."}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	w := NewWorker(srv.URL, "qwen3:8b")
	if w.Name() != "ollama-worker:qwen3:8b" {
		t.Fatalf("unexpected worker name: %q", w.Name())
	}
	h, err := w.Health(context.Background())
	if err != nil || !strings.Contains(h, "reachable") {
		t.Fatalf("Health failed: %q err=%v", h, err)
	}
	out, err := w.Chat(context.Background(), "Be concise", "Summarize")
	if err != nil || out != "Concise summary ready." {
		t.Fatalf("unexpected Chat response: %q err=%v", out, err)
	}
}
