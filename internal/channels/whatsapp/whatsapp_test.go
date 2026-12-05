package whatsapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/AetherCore-Works/aegys-bot/internal/channels"
)

func TestEvolutionProviderParseAndSend(t *testing.T) {
	var gotPath, gotNumber, gotText string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		var body struct {
			Number string `json:"number"`
			Text   string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotNumber = body.Number
		gotText = body.Text
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	p := NewEvolutionProvider(srv.URL, "aegys", "test-key")
	msg, ok, err := p.ParseWebhook([]byte(`{"data":{"key":{"remoteJid":"5500999990000@s.whatsapp.net","fromMe":false},"message":{"conversation":"/ping"}}}`))
	if err != nil || !ok || !msg.IsDM || msg.UserID != "5500999990000" {
		t.Fatalf("unexpected parse result: msg=%+v ok=%v err=%v", msg, ok, err)
	}

	if err := p.SendText(context.Background(), "5500999990000", "## OK\n**Aegys** ready"); err != nil {
		t.Fatalf("SendText failed: %v", err)
	}
	if gotPath != "/message/sendText/aegys" || gotNumber != "5500999990000" || gotText != "*OK*\n*Aegys* ready" {
		t.Fatalf("unexpected send payload: path=%q number=%q text=%q", gotPath, gotNumber, gotText)
	}
}

func TestEvolutionProviderGroupDiscoveryAndCaptions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/group/fetchAllGroups/aegys":
			_, _ = w.Write([]byte(`[{"id":"120363000000000000@g.us","subject":"Ofertas Tech","size":120}]`))
		case r.URL.Path == "/chat/findMessages/aegys":
			_, _ = w.Write([]byte(`{"messages":{"records":[
				{"id":"r1","key":{"id":"m1","remoteJid":"120363000000000000@g.us","fromMe":false},"pushName":"Admin","message":{"imageMessage":{"caption":"RTX 4070 Super por R$ 3.699 no Pix"}},"messageTimestamp":1700000000}
			]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p := NewEvolutionProvider(srv.URL, "aegys", "test-key")

	// Caption extraction via ParseWebhookObserved
	obs, ok, err := p.ParseWebhookObserved([]byte(`{"data":{"key":{"id":"w1","remoteJid":"120363000000000000@g.us","fromMe":false},"pushName":"Bot","message":{"imageMessage":{"caption":"Vaga Go Backend Remoto"}}}}`))
	if err != nil || !ok || obs.IsDM || obs.Text != "Vaga Go Backend Remoto" {
		t.Fatalf("unexpected caption parse: obs=%+v ok=%v err=%v", obs, ok, err)
	}

	groups, err := p.ListGroups(context.Background())
	if err != nil || len(groups) != 1 || groups[0].Name != "Ofertas Tech" {
		t.Fatalf("unexpected ListGroups: groups=%+v err=%v", groups, err)
	}

	msgs, err := p.FetchGroupMessages(context.Background(), "120363000000000000@g.us", 10)
	if err != nil || len(msgs) != 1 || msgs[0].ID != "m1" || msgs[0].Text != "RTX 4070 Super por R$ 3.699 no Pix" {
		t.Fatalf("unexpected FetchGroupMessages: msgs=%+v err=%v", msgs, err)
	}
}

func TestWhatsAppProvidersSendMedia(t *testing.T) {
	var evoPath, evoMediaType, evoFile string
	var genFile, genRecipient string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/message/sendMedia/aegys":
			evoPath = r.URL.Path
			var body struct {
				Mediatype string `json:"mediatype"`
				FileName  string `json:"fileName"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			evoMediaType = body.Mediatype
			evoFile = body.FileName
		case "/generic":
			var body struct {
				Recipient string `json:"recipient"`
				Filename  string `json:"filename"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			genRecipient = body.Recipient
			genFile = body.Filename
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	evo := NewEvolutionProvider(srv.URL, "aegys", "test-key")
	if err := evo.SendMedia(context.Background(), "5500999990000", channels.FileAttachment{
		Filename: "pic.png",
		MimeType: "image/png",
		Data:     []byte("img"),
	}); err != nil {
		t.Fatalf("Evolution SendMedia failed: %v", err)
	}
	if evoPath != "/message/sendMedia/aegys" || evoMediaType != "image" || evoFile != "pic.png" {
		t.Fatalf("unexpected evolution media payload: path=%q type=%q file=%q", evoPath, evoMediaType, evoFile)
	}

	gen := NewGenericWebhookProvider(srv.URL+"/generic", "tok")
	if err := gen.SendMedia(context.Background(), "5500999990000", channels.FileAttachment{
		Filename: "doc.pdf",
		MimeType: "application/pdf",
		Data:     []byte("pdf"),
	}); err != nil {
		t.Fatalf("Generic SendMedia failed: %v", err)
	}
	if genRecipient != "5500999990000" || genFile != "doc.pdf" {
		t.Fatalf("unexpected generic media payload: recipient=%q file=%q", genRecipient, genFile)
	}
}

func TestEvolutionSelfChatAndAntiLoop(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/instance/fetchInstances":
			_, _ = w.Write([]byte(`[{"name":"aegys","ownerJid":"550099990000@s.whatsapp.net"}]`))
		case "/message/sendText/aegys":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"key":{"id":"BOT_SENT_ID_1"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p := NewEvolutionProvider(srv.URL, "aegys", "test-key")
	if err := p.LoadOwnerIdentity(context.Background()); err != nil {
		t.Fatalf("LoadOwnerIdentity failed: %v", err)
	}

	// 1. Message sent by owner to a friend MUST be ignored
	_, ok, err := p.ParseWebhook([]byte(`{"event":"messages.upsert","sender":"550099990000@s.whatsapp.net","data":{"key":{"id":"M_FRIEND","remoteJid":"550088887777@s.whatsapp.net","fromMe":true},"message":{"conversation":"oi amigo"}}}`))
	if err != nil || ok {
		t.Fatalf("expected fromMe message to friend to be ignored, got ok=%v err=%v", ok, err)
	}

	// 2. Message sent by owner in a group MUST be ignored for commands
	_, ok, err = p.ParseWebhook([]byte(`{"event":"messages.upsert","sender":"550099990000@s.whatsapp.net","data":{"key":{"id":"M_GRP","remoteJid":"120363000000000000@g.us","fromMe":true},"message":{"conversation":"/ping"}}}`))
	if err != nil || ok {
		t.Fatalf("expected fromMe message in group to be ignored, got ok=%v err=%v", ok, err)
	}

	// 3. Non-messages.upsert events (e.g. send.message) MUST be ignored
	_, ok, err = p.ParseWebhook([]byte(`{"event":"send.message","sender":"550099990000@s.whatsapp.net","data":{"key":{"id":"M_EVT","remoteJid":"550099990000@s.whatsapp.net","fromMe":true},"message":{"conversation":"/ping"}}}`))
	if err != nil || ok {
		t.Fatalf("expected send.message event to be ignored, got ok=%v err=%v", ok, err)
	}

	// 4. Owner's own message in "Message Yourself" (including @lid + remoteJidAlt) MUST be accepted
	msg, ok, err := p.ParseWebhook([]byte(`{"event":"messages.upsert","sender":"550099990000@s.whatsapp.net","data":{"key":{"id":"M_SELF_1","remoteJid":"123456@lid","remoteJidAlt":"5500999990000@s.whatsapp.net","fromMe":true},"message":{"conversation":"no grupo Ofertas procure por RTX 4070 ate 3800"}}}`))
	if err != nil || !ok || !msg.IsDM || msg.UserID != "5500999990000" {
		t.Fatalf("expected self-chat message to be accepted, got msg=%+v ok=%v err=%v", msg, ok, err)
	}

	// 5. Duplicate webhook for same ID MUST be ignored
	_, ok, err = p.ParseWebhook([]byte(`{"event":"messages.upsert","sender":"550099990000@s.whatsapp.net","data":{"key":{"id":"M_SELF_1","remoteJid":"550099990000@s.whatsapp.net","fromMe":true},"message":{"conversation":"no grupo Ofertas procure por RTX 4070 ate 3800"}}}`))
	if err != nil || ok {
		t.Fatalf("expected duplicate inbound message ID to be ignored, got ok=%v err=%v", ok, err)
	}

	// 6. Bot sends reply to owner's self-chat -> echo via messages.upsert MUST be blocked (by ID AND by text fingerprint)
	if err := p.SendText(context.Background(), "5500999990000", "Monitoramento ativado!"); err != nil {
		t.Fatalf("SendText failed: %v", err)
	}
	// Echo with same key.id
	_, ok, err = p.ParseWebhook([]byte(`{"event":"messages.upsert","sender":"550099990000@s.whatsapp.net","data":{"key":{"id":"BOT_SENT_ID_1","remoteJid":"550099990000@s.whatsapp.net","fromMe":true},"message":{"conversation":"Monitoramento ativado!"}}}`))
	if err != nil || ok {
		t.Fatalf("expected bot echo (matching ID) to be blocked, got ok=%v err=%v", ok, err)
	}
	// Echo with a different ID (simulating webhook arriving before response key.id was stored)
	_, ok, err = p.ParseWebhook([]byte(`{"event":"messages.upsert","sender":"550099990000@s.whatsapp.net","data":{"key":{"id":"RACE_ID_999","remoteJid":"550099990000@s.whatsapp.net","fromMe":true},"message":{"conversation":"Monitoramento ativado!"}}}`))
	if err != nil || ok {
		t.Fatalf("expected bot echo (matching outbound text fingerprint) to be blocked, got ok=%v err=%v", ok, err)
	}
}
