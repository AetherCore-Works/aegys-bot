package discord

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

func TestDiscordSendDM(t *testing.T) {
	var sentContent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bot test-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/users/@me/channels":
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "dm-chan-1"})
		case "/channels/dm-chan-1/messages":
			var body struct {
				Content string `json:"content"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			sentContent = body.Content
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	adapter := NewAdapter("test-tok", "app-1", "", nil)
	adapter.APIBase = srv.URL

	if err := adapter.Send(context.Background(), "111111111111111111", "Aegys alert online"); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if sentContent != "Aegys alert online" {
		t.Fatalf("expected delivered content, got %q", sentContent)
	}
}

type longReplyBackend struct{ text string }

func (l longReplyBackend) Name() string { return "stub" }
func (l longReplyBackend) Health(context.Context) (string, error) {
	return "ok", nil
}
func (l longReplyBackend) Ask(context.Context, backend.AskRequest) (backend.AskResponse, error) {
	return backend.AskResponse{Reply: l.text}, nil
}

func TestDiscordInteractionDeferredAndChunkedFollowup(t *testing.T) {
	var sequence []string
	var deferredType float64
	var editedContent string
	var followupContents []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sequence = append(sequence, r.Method+" "+r.URL.Path)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/interactions/int-1/tok-1/callback":
			deferredType, _ = body["type"].(float64)
		case r.Method == http.MethodPatch && r.URL.Path == "/webhooks/app-1/tok-1/messages/@original":
			editedContent, _ = body["content"].(string)
		case r.Method == http.MethodPost && r.URL.Path == "/webhooks/app-1/tok-1":
			c, _ := body["content"].(string)
			followupContents = append(followupContents, c)
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	longText := strings.Repeat("A", 1800) + "\n\n" + strings.Repeat("B", 500)
	guard := rbac.New([]string{"discord:u-admin"}, nil, true)
	rt := router.New("Aegys", guard, longReplyBackend{text: longText}, nil)
	adapter := NewAdapter("test-tok", "app-1", "", rt)
	adapter.APIBase = srv.URL

	raw := json.RawMessage(`{"id":"int-1","application_id":"app-1","token":"tok-1","channel":{"id":"c-1"},"user":{"id":"u-admin"},"data":{"name":"ask","options":[{"name":"prompt","value":"hello"}]}}`)
	adapter.handleInteractionCreate(context.Background(), raw)

	if deferredType != 5 {
		t.Fatalf("expected deferred ACK type=5, got %v (seq=%v)", deferredType, sequence)
	}
	if len(sequence) < 3 || sequence[0] != "POST /interactions/int-1/tok-1/callback" || sequence[1] != "PATCH /webhooks/app-1/tok-1/messages/@original" {
		t.Fatalf("unexpected interaction call sequence: %v", sequence)
	}
	if !strings.Contains(editedContent, "AAA") || len(followupContents) != 1 || !strings.Contains(followupContents[0], "BBB") {
		t.Fatalf("expected chunked original+followup, got editLen=%d followups=%d", len(editedContent), len(followupContents))
	}
}

func TestDiscordInteractionUnauthorizedEphemeral(t *testing.T) {
	var gotType float64
	var gotFlags float64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotType, _ = body["type"].(float64)
		if data, ok := body["data"].(map[string]any); ok {
			gotFlags, _ = data["flags"].(float64)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	guard := rbac.New([]string{"discord:u-admin"}, nil, true)
	rt := router.New("Aegys", guard, backend.NewMock(), nil)
	adapter := NewAdapter("test-tok", "app-1", "", rt)
	adapter.APIBase = srv.URL

	raw := json.RawMessage(`{"id":"int-2","application_id":"app-1","token":"tok-2","channel":{"id":"c-1"},"user":{"id":"intruder"},"data":{"name":"ping"}}`)
	adapter.handleInteractionCreate(context.Background(), raw)

	if gotType != 4 || gotFlags != 64 {
		t.Fatalf("expected ephemeral rejection (type=4, flags=64), got type=%v flags=%v", gotType, gotFlags)
	}
}

func TestFormatWatchSubcommands(t *testing.T) {
	priceCmd := formatInteractionCommand("watch", []interactionOption{{
		Name: "price",
		Type: 1,
		Options: []interactionOption{
			{Name: "produto", Type: 3, Value: "RTX 4070 Super"},
			{Name: "preco_max", Type: 10, Value: 3800},
			{Name: "excluir", Type: 3, Value: "usado,capinha"},
		},
	}})
	if priceCmd != `/watch price "RTX 4070 Super" 3800 exclude:usado,capinha` {
		t.Fatalf("unexpected price subcommand: %q", priceCmd)
	}

	jobCmd := formatInteractionCommand("watch", []interactionOption{{
		Name: "job",
		Type: 1,
		Options: []interactionOption{
			{Name: "nome", Type: 3, Value: "Backend Go"},
			{Name: "stack", Type: 3, Value: "go,docker"},
			{Name: "topicos", Type: 3, Value: "pleno,pj"},
			{Name: "remoto", Type: 5, Value: true},
		},
	}})
	if jobCmd != `/watch job "Backend Go" go,docker topics:pleno,pj remote` {
		t.Fatalf("unexpected job subcommand: %q", jobCmd)
	}

	srcCmd := formatInteractionCommand("watch", []interactionOption{{
		Name: "source_add",
		Type: 1,
		Options: []interactionOption{
			{Name: "plataforma", Type: 3, Value: "whatsapp"},
			{Name: "id_ou_canal", Type: 3, Value: "120363000000000000@g.us"},
			{Name: "nome", Type: 3, Value: "Empregos TI"},
			{Name: "foco", Type: 3, Value: "job"},
		},
	}})
	if srcCmd != `/watch source add whatsapp 120363000000000000@g.us "Empregos TI" focus:job` {
		t.Fatalf("unexpected source_add subcommand: %q", srcCmd)
	}
}

func TestFormatReadSlashCommand(t *testing.T) {
	urlOnly := formatInteractionCommand("read", []interactionOption{
		{Name: "url", Type: 3, Value: "https://go.dev/doc"},
	})
	if urlOnly != "/read https://go.dev/doc" {
		t.Fatalf("unexpected url-only /read command: %q", urlOnly)
	}

	withPrompt := formatInteractionCommand("read", []interactionOption{
		{Name: "url", Type: 3, Value: "https://go.dev/doc"},
		{Name: "prompt", Type: 3, Value: "summarize in 3 bullets"},
	})
	if withPrompt != "/read https://go.dev/doc summarize in 3 bullets" {
		t.Fatalf("unexpected /read command with prompt: %q", withPrompt)
	}

	// Ensure option order from Discord payload does not break URL-first parsing
	reversed := formatInteractionCommand("read", []interactionOption{
		{Name: "prompt", Type: 3, Value: "extract key takeaways"},
		{Name: "url", Type: 3, Value: "https://example.com/article"},
	})
	if reversed != "/read https://example.com/article extract key takeaways" {
		t.Fatalf("unexpected reversed /read command: %q", reversed)
	}
}

func TestDiscordGuildMentionChatbot(t *testing.T) {
	var mu sync.Mutex
	var sentContent string
	var gotRefID string
	var gotTyping bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/typing") {
			mu.Lock()
			gotTyping = true
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var body struct {
			Content          string `json:"content"`
			MessageReference *struct {
				MessageID string `json:"message_id"`
			} `json:"message_reference"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		sentContent = body.Content
		if body.MessageReference != nil {
			gotRefID = body.MessageReference.MessageID
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	guard := rbac.New([]string{"discord:u-admin"}, nil, true)
	guard.SetAllowGroupMentions(true)
	rt := router.New("Aegys", guard, &fakeOutboxBackend{Mock: backend.NewMock()}, nil)
	adapter := NewAdapter("test-tok", "bot-999", "", rt)
	adapter.APIBase = srv.URL

	// Casual non-mention in guild must be ignored
	casual := json.RawMessage(`{"id":"m-1","channel_id":"c-1","guild_id":"g-1","content":"fala galera","author":{"id":"u-admin","bot":false}}`)
	adapter.handleMessageCreate(context.Background(), casual)
	mu.Lock()
	c1 := sentContent
	mu.Unlock()
	if c1 != "" {
		t.Fatalf("expected casual guild message to be ignored, got %q", c1)
	}

	// Mentioning the bot in guild triggers chatbot reply with stripped prompt and message_reference
	mention := json.RawMessage(`{"id":"m-2","channel_id":"c-1","guild_id":"g-1","content":"<@!bot-999> qual o status?","mentions":[{"id":"bot-999"}],"author":{"id":"u-admin","bot":false}}`)
	adapter.handleMessageCreate(context.Background(), mention)
	mu.Lock()
	typing, ref, content := gotTyping, gotRefID, sentContent
	mu.Unlock()
	if !typing || ref != "m-2" || !strings.Contains(content, "qual o status?") || strings.Contains(content, "bot-999") {
		t.Fatalf("unexpected mention chatbot reply: typing=%v ref=%q content=%q", typing, ref, content)
	}
}

type fakeOutboxBackend struct {
	*backend.Mock
}

func (f *fakeOutboxBackend) ListOutbox(_ context.Context) ([]backend.OutboxFileInfo, error) {
	return []backend.OutboxFileInfo{{Name: "report.txt", Size: 11}}, nil
}

func (f *fakeOutboxBackend) DownloadOutboxFile(_ context.Context, filename string) ([]byte, string, error) {
	time.Sleep(25 * time.Millisecond)
	return []byte("hello world"), "text/plain", nil
}

func (f *fakeOutboxBackend) Ask(ctx context.Context, req backend.AskRequest) (backend.AskResponse, error) {
	time.Sleep(25 * time.Millisecond)
	return f.Mock.Ask(ctx, req)
}

func TestDiscordSendChannelFileAndOutboxDelivery(t *testing.T) {
	var mu sync.Mutex
	var multipartSeen bool
	var typingSeen bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/channels/c-1/typing":
			typingSeen = true
		case r.Method == http.MethodPost && r.URL.Path == "/channels/c-1/messages":
			if strings.Contains(r.Header.Get("Content-Type"), "multipart/form-data") {
				multipartSeen = true
			}
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"msg-1"}`))
	}))
	defer srv.Close()

	guard := rbac.New([]string{"discord:u-admin"}, nil, true)
	guard.SetAllowGroupMentions(true)
	rt := router.New("Aegys", guard, &fakeOutboxBackend{Mock: backend.NewMock()}, nil)
	adapter := NewAdapter("test-tok", "app-1", "", rt)
	adapter.APIBase = srv.URL

	if err := adapter.SendChannelFile(context.Background(), "c-1", channels.FileAttachment{
		Filename: "direct.txt",
		MimeType: "text/plain",
		Caption:  "Direct",
		Data:     []byte("abc"),
	}); err != nil {
		t.Fatalf("SendChannelFile failed: %v", err)
	}
	if !multipartSeen {
		t.Fatal("expected multipart upload on SendChannelFile")
	}

	multipartSeen = false
	evRaw := json.RawMessage(`{"channel_id":"c-1","content":"/outbox report.txt","author":{"id":"u-admin","bot":false}}`)
	adapter.handleMessageCreate(context.Background(), evRaw)
	aiRaw := json.RawMessage(`{"channel_id":"c-1","content":"hello","author":{"id":"u-admin","bot":false}}`)
	adapter.handleMessageCreate(context.Background(), aiRaw)
	if !typingSeen || !multipartSeen {
		t.Fatalf("expected typing and outbox multipart delivery, got typing=%v multipart=%v", typingSeen, multipartSeen)
	}
}

func TestDiscordComponentsAndButtonInteraction(t *testing.T) {
	var seenComponents int
	var editedContent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/messages/@original"):
			var body struct {
				Content    string           `json:"content"`
				Components []map[string]any `json:"components"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			editedContent = body.Content
			seenComponents = len(body.Components)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"m1"}`))
	}))
	defer srv.Close()

	guard := rbac.New([]string{"discord:u-admin"}, nil, true)
	rt := router.New("Aegys", guard, backend.NewMock(), nil)
	adapter := NewAdapter("test-tok", "app-1", "", rt)
	adapter.APIBase = srv.URL

	// Slash /wol returns 1 ActionRow with 2 HITL buttons
	wolRaw := json.RawMessage(`{"id":"int-wol","type":2,"application_id":"app-1","token":"tok-w","channel":{"id":"c-1"},"user":{"id":"u-admin"},"data":{"name":"wol"}}`)
	adapter.handleInteractionCreate(context.Background(), wolRaw)
	if seenComponents != 1 || !strings.Contains(editedContent, "Confirm Action") {
		t.Fatalf("expected 1 component row on /wol, got components=%d content=%q", seenComponents, editedContent)
	}

	// Component click (type 3) routes custom_id directly to Router
	btnRaw := json.RawMessage(`{"id":"int-btn","type":3,"application_id":"app-1","token":"tok-b","channel":{"id":"c-1"},"user":{"id":"u-admin"},"data":{"custom_id":"/ping"}}`)
	adapter.handleInteractionCreate(context.Background(), btnRaw)
	if !strings.Contains(editedContent, "online") {
		t.Fatalf("expected /ping response from button custom_id, got %q", editedContent)
	}
}

func TestDiscordSendWithButtonsDM(t *testing.T) {
	var sentComps int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users/@me/channels":
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "dm-evo-1"})
		case "/channels/dm-evo-1/messages":
			var body struct {
				Components []map[string]any `json:"components"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			sentComps = len(body.Components)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	adapter := NewAdapter("test-tok", "app-1", "", nil)
	adapter.APIBase = srv.URL

	err := adapter.SendWithButtons(context.Background(), "111111111111111111", "Evolution Report", []channels.ActionButton{
		{Label: "✅ Aprovar", Command: "/evolution approve evo-1", Row: 1},
		{Label: "❌ Rejeitar", Command: "/evolution reject evo-1", Row: 1},
	})
	if err != nil || sentComps != 1 {
		t.Fatalf("expected 1 component row on SendWithButtons DM, got err=%v comps=%d", err, sentComps)
	}
}

func TestDiscordChannelSendAndGuildLookup(t *testing.T) {
	var sentToChannel string
	var sentText string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/channels/c-99/messages":
			sentToChannel = "c-99"
			var body struct {
				Content string `json:"content"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			sentText = body.Content
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/users/@me/guilds":
			_ = json.NewEncoder(w).Encode([]GuildInfo{{ID: "g-1", Name: "Central Aegys"}})
		case r.Method == http.MethodGet && r.URL.Path == "/guilds/g-1/channels":
			_ = json.NewEncoder(w).Encode([]ChannelInfo{{ID: "c-42", Name: "ofertas", Type: 5}})
		case r.Method == http.MethodGet && r.URL.Path == "/channels/c-42/messages":
			_, _ = w.Write([]byte(`[
				{"id":"m-self","channel_id":"c-42","content":"ignored own msg","author":{"id":"bot-1","username":"Aegys","bot":true}},
				{"id":"m-promo","channel_id":"c-42","content":"","embeds":[{"title":"RTX 4070","fields":[{"name":"Preco","value":"R$ 3.699"}],"url":"https://loja.example/gpu"}],"author":{"id":"other-bot","username":"PromoBot","bot":true}}
			]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	adapter := NewAdapter("test-tok", "bot-1", "", nil)
	adapter.APIBase = srv.URL

	if err := adapter.Send(context.Background(), "channel:c-99", "Oferta encontrada"); err != nil {
		t.Fatalf("channel Send failed: %v", err)
	}
	if sentToChannel != "c-99" || sentText != "Oferta encontrada" {
		t.Fatalf("unexpected channel delivery: chan=%q text=%q", sentToChannel, sentText)
	}

	guilds, err := adapter.ListGuilds(context.Background())
	if err != nil || len(guilds) != 1 || guilds[0].Name != "Central Aegys" {
		t.Fatalf("ListGuilds unexpected: guilds=%+v err=%v", guilds, err)
	}
	chans, err := adapter.ListGuildChannels(context.Background(), "g-1")
	if err != nil || len(chans) != 1 || chans[0].ID != "c-42" {
		t.Fatalf("ListGuildChannels unexpected: chans=%+v err=%v", chans, err)
	}
	msgs, err := adapter.FetchChannelMessages(context.Background(), "c-42", 20)
	if err != nil || len(msgs) != 1 || !strings.Contains(msgs[0].Text, "R$ 3.699") {
		t.Fatalf("FetchChannelMessages unexpected: msgs=%+v err=%v", msgs, err)
	}

	// Verify OnObserve captures promo bot embed fields while ignoring Aegys itself
	var observed []string
	adapter.OnObserve = func(_ context.Context, chID, author, msgID, text string) {
		observed = append(observed, chID+"|"+author+"|"+text)
	}
	adapter.handleMessageCreate(context.Background(), json.RawMessage(`{"id":"m-1","channel_id":"c-42","guild_id":"g-1","content":"own","author":{"id":"bot-1","username":"Aegys","bot":true}}`))
	adapter.handleMessageCreate(context.Background(), json.RawMessage(`{"id":"m-2","channel_id":"c-42","guild_id":"g-1","content":"","embeds":[{"title":"RTX 4070","fields":[{"name":"Valor","value":"R$ 3.599"}]}],"author":{"id":"other-bot","username":"PromoBot","bot":true}}`))
	if len(observed) != 1 || !strings.Contains(observed[0], "R$ 3.599") {
		t.Fatalf("expected 1 observed promo embed message, got %+v", observed)
	}
}
