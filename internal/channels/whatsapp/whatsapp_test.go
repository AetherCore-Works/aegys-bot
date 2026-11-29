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
