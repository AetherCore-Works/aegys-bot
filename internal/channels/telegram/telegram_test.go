package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AetherCore-Works/aegys-bot/internal/backend"
	"github.com/AetherCore-Works/aegys-bot/internal/channels"
	"github.com/AetherCore-Works/aegys-bot/internal/rbac"
	"github.com/AetherCore-Works/aegys-bot/internal/router"
)

func TestTelegramHandleUpdateWithInlineButtons(t *testing.T) {
	var gotText string
	var hasKeyboard bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotText, _ = body["text"].(string)
		_, hasKeyboard = body["reply_markup"]
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	guard := rbac.New([]string{"telegram:222222222"}, nil, true)
	rt := router.New("Aegys", guard, backend.NewMock(), nil)
	adapter := NewAdapter("fake-token", rt)
	adapter.BaseURL = srv.URL

	var u Update
	_ = json.Unmarshal([]byte(`{"update_id":1,"message":{"chat":{"id":222222222,"type":"private"},"from":{"id":222222222},"text":"/tasks"}}`), &u)

	if err := adapter.HandleUpdate(context.Background(), u); err != nil {
		t.Fatalf("HandleUpdate failed: %v", err)
	}
	if !strings.Contains(gotText, "daily-briefing") || !hasKeyboard {
		t.Fatalf("expected inline keyboard with tasks, got text=%q hasKeyboard=%v", gotText, hasKeyboard)
	}
}

func TestTelegramMarkdownFallbackOn400(t *testing.T) {
	attempts := 0
	var lastParseMode any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		lastParseMode = body["parse_mode"]
		if body["parse_mode"] != nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"ok":false,"description":"Bad Request: can't parse entities"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	adapter := NewAdapter("fake-token", nil)
	adapter.BaseURL = srv.URL

	if err := adapter.Send(context.Background(), "222222222", "Broken _markdown_ [unclosed"); err != nil {
		t.Fatalf("expected plain-text fallback to succeed, got %v", err)
	}
	if attempts != 2 || lastParseMode != nil {
		t.Fatalf("expected 2 attempts with plain-text fallback, got attempts=%d lastParseMode=%v", attempts, lastParseMode)
	}
}

type slowMockBackend struct {
	*backend.Mock
}

func (s *slowMockBackend) Ask(ctx context.Context, req backend.AskRequest) (backend.AskResponse, error) {
	time.Sleep(25 * time.Millisecond)
	return s.Mock.Ask(ctx, req)
}

func TestTelegramSendFileAndTyping(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	var photoCT, docCT string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/botfake-token/sendPhoto":
			photoCT = r.Header.Get("Content-Type")
		case "/botfake-token/sendDocument":
			docCT = r.Header.Get("Content-Type")
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	guard := rbac.New([]string{"telegram:100"}, nil, true)
	rt := router.New("Aegys", guard, &slowMockBackend{Mock: backend.NewMock()}, nil)
	adapter := NewAdapter("fake-token", rt)
	adapter.BaseURL = srv.URL

	if err := adapter.SendFile(context.Background(), "100", channels.FileAttachment{
		Filename: "chart.png",
		MimeType: "image/png",
		Caption:  "Summary chart",
		Data:     []byte("png-bytes"),
	}); err != nil {
		t.Fatalf("SendFile image failed: %v", err)
	}
	if err := adapter.SendFile(context.Background(), "100", channels.FileAttachment{
		Filename: "report.pdf",
		MimeType: "application/pdf",
		Data:     []byte("pdf-bytes"),
	}); err != nil {
		t.Fatalf("SendFile doc failed: %v", err)
	}

	upd := Update{UpdateID: 2}
	upd.Message = &struct {
		Chat struct {
			ID   int64  `json:"id"`
			Type string `json:"type"`
		} `json:"chat"`
		From struct {
			ID int64 `json:"id"`
		} `json:"from"`
		Text string `json:"text"`
	}{Text: "/ask hello"}
	upd.Message.Chat.ID = 100
	upd.Message.Chat.Type = "private"
	upd.Message.From.ID = 100
	if err := adapter.HandleUpdate(context.Background(), upd); err != nil {
		t.Fatalf("HandleUpdate failed: %v", err)
	}

	if !strings.Contains(photoCT, "multipart/form-data") || !strings.Contains(docCT, "multipart/form-data") {
		t.Fatalf("expected multipart uploads, got photo=%q doc=%q", photoCT, docCT)
	}
	joined := strings.Join(paths, ",")
	if !strings.Contains(joined, "sendChatAction") || !strings.Contains(joined, "sendPhoto") || !strings.Contains(joined, "sendDocument") {
		t.Fatalf("expected sendChatAction/sendPhoto/sendDocument calls, got %v", paths)
	}
}

func TestTelegramGroupedKeyboardRows(t *testing.T) {
	rows := buildTelegramKeyboardRows([]router.ActionButton{
		{Label: "A", Command: "/a", Row: 1},
		{Label: "B", Command: "/b", Row: 1},
		{Label: "C", Command: "/c", Row: 2},
		{Label: "D", Command: "/d"},
	})
	if len(rows) != 3 || len(rows[0]) != 2 || len(rows[1]) != 1 || len(rows[2]) != 1 {
		t.Fatalf("unexpected grouped keyboard rows: %+v", rows)
	}
}
