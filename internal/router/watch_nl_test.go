package router

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/AetherCore-Works/aegys-bot/internal/backend"
	"github.com/AetherCore-Works/aegys-bot/internal/channels"
	"github.com/AetherCore-Works/aegys-bot/internal/rbac"
	"github.com/AetherCore-Works/aegys-bot/internal/sentinel"
)

func TestNaturalWatchIntentParsing(t *testing.T) {
	cases := []struct {
		name       string
		input      string
		wantKind   string
		wantServer string
		wantChan   string
		wantProd   string
		wantPrice  float64
		wantNotify string
		wantRemote bool
	}{
		{
			name:       "user exact example with parens",
			input:      "no servidor Promoções Tech no chat ofertas-seguidas procure por (RTX 4070) pelo preco (3800) me informe aqui no chat q estou falando com vc",
			wantKind:   "price",
			wantServer: "Promoções Tech",
			wantChan:   "ofertas-seguidas",
			wantProd:   "RTX 4070",
			wantPrice:  3800,
			wantNotify: "here",
		},
		{
			name:       "brazilian thousands price with R$ and #channel",
			input:      "no server Central Aegys, no canal #ofertas, procura por iPhone 15 até R$ 4.200,00 e me avisa aqui",
			wantKind:   "price",
			wantServer: "Central Aegys",
			wantChan:   "ofertas",
			wantProd:   "iPhone 15",
			wantPrice:  4200,
			wantNotify: "here",
		},
		{
			name:       "discord channel mention and dm notification",
			input:      "no chat <#123456789012345678> procure por SSD NVMe 1TB por 350 reais me informe no privado",
			wantKind:   "price",
			wantServer: "",
			wantChan:   "<#123456789012345678>",
			wantProd:   "SSD NVMe 1TB",
			wantPrice:  350,
			wantNotify: "dm",
		},
		{
			name:       "action first order",
			input:      "procure no servidor Ofertas BR no canal promocoes por Monitor 144Hz abaixo de R$ 950 e me informe neste chat",
			wantKind:   "price",
			wantServer: "Ofertas BR",
			wantChan:   "promocoes",
			wantProd:   "Monitor 144Hz",
			wantPrice:  950,
			wantNotify: "here",
		},
		{
			name:       "job radar with stack and remote",
			input:      "no servidor Dev Brasil no chat vagas-ti procure por vagas de Go, Docker remoto pleno e me informe aqui",
			wantKind:   "job",
			wantServer: "Dev Brasil",
			wantChan:   "vagas-ti",
			wantPrice:  0,
			wantNotify: "here",
			wantRemote: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !looksLikeNaturalWatchIntent("discord", tc.input) {
				t.Fatalf("expected looksLikeNaturalWatchIntent=true for %q", tc.input)
			}
			got := parseNaturalWatchIntent(tc.input)
			if got.Kind != tc.wantKind {
				t.Fatalf("kind=%q want %q (got=%+v)", got.Kind, tc.wantKind, got)
			}
			if got.Server != tc.wantServer {
				t.Fatalf("server=%q want %q (got=%+v)", got.Server, tc.wantServer, got)
			}
			if got.Channel != tc.wantChan {
				t.Fatalf("channel=%q want %q (got=%+v)", got.Channel, tc.wantChan, got)
			}
			if tc.wantKind == "price" && got.Product != tc.wantProd {
				t.Fatalf("product=%q want %q (got=%+v)", got.Product, tc.wantProd, got)
			}
			if got.MaxPrice != tc.wantPrice {
				t.Fatalf("maxPrice=%v want %v (got=%+v)", got.MaxPrice, tc.wantPrice, got)
			}
			if got.NotifyMode != tc.wantNotify {
				t.Fatalf("notifyMode=%q want %q (got=%+v)", got.NotifyMode, tc.wantNotify, got)
			}
			if got.RemoteOnly != tc.wantRemote {
				t.Fatalf("remoteOnly=%v want %v", got.RemoteOnly, tc.wantRemote)
			}
			if tc.wantKind == "job" {
				if len(got.Keywords) < 2 {
					t.Fatalf("expected job stack keywords, got %v", got.Keywords)
				}
				if len(got.Topics) == 0 || !strings.EqualFold(got.Topics[0], "pleno") {
					t.Fatalf("expected topic 'pleno', got %v", got.Topics)
				}
			}
		})
	}
}

func TestNaturalWatchNoFalsePositives(t *testing.T) {
	nonWatch := []string{
		"Q DIA É HJ?",
		"como funciona um servidor discord?",
		"qual o preço médio de uma RTX 4070?",
		"me ajuda a configurar o canal do youtube",
		"obrigado mano!",
		"/watch list",
	}
	for _, msg := range nonWatch {
		if looksLikeNaturalWatchIntent("discord", msg) {
			t.Fatalf("false positive natural watch intent for %q", msg)
		}
	}
}

type fakeDiscordFetcher struct {
	guilds   []sentinel.DiscordGuild
	channels map[string][]sentinel.DiscordChannel
	messages map[string][]sentinel.ObservedMessage
}

func (f *fakeDiscordFetcher) ListDiscordGuilds(_ context.Context) ([]sentinel.DiscordGuild, error) {
	return f.guilds, nil
}
func (f *fakeDiscordFetcher) ListDiscordChannels(_ context.Context, guildID string) ([]sentinel.DiscordChannel, error) {
	return f.channels[guildID], nil
}
func (f *fakeDiscordFetcher) FetchDiscordMessages(_ context.Context, channelID string, _ int) ([]sentinel.ObservedMessage, error) {
	return f.messages[channelID], nil
}

type captureDiscordSender struct {
	sent []struct {
		recipient string
		text      string
	}
}

func (c *captureDiscordSender) Platform() string { return "discord" }
func (c *captureDiscordSender) Send(_ context.Context, recipient, text string) error {
	c.sent = append(c.sent, struct {
		recipient string
		text      string
	}{recipient: recipient, text: text})
	return nil
}

func TestNaturalWatchEndToEndDiscord(t *testing.T) {
	sender := &captureDiscordSender{}
	reg := channels.NewRegistry()
	reg.Register(sender)

	fetcher := &fakeDiscordFetcher{
		guilds: []sentinel.DiscordGuild{
			{ID: "guild-1", Name: "Promoções Tech"},
			{ID: "guild-2", Name: "Outro Server"},
		},
		channels: map[string][]sentinel.DiscordChannel{
			"guild-1": {
				{ID: "chan-general", GuildID: "guild-1", Name: "geral", Type: 0},
				{ID: "chan-ofertas-42", GuildID: "guild-1", Name: "ofertas-seguidas", Type: 5},
			},
			"guild-2": {
				{ID: "chan-other-88", GuildID: "guild-2", Name: "ofertas", Type: 0},
			},
		},
		messages: map[string][]sentinel.ObservedMessage{
			"chan-ofertas-42": {
				{
					ID:       "hist-1",
					Platform: "discord",
					SourceID: "chan-ofertas-42",
					Author:   "PromobitBot",
					Text:     "RTX 4070 Super 12GB por R$ 3.699 no Pix! https://loja.example/rtx4070",
					At:       time.Now().Add(-5 * time.Minute),
				},
			},
		},
	}

	eng, err := sentinel.NewEngine(sentinel.EngineOptions{
		DefaultNotify:  []sentinel.NotifyTarget{{Platform: "discord", Recipient: "user-admin-dm"}},
		Registry:       reg,
		DiscordFetcher: fetcher,
	})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}

	guard := rbac.New([]string{"discord:u-admin"}, nil, true)
	guard.SetAllowGroupMentions(true)
	rt := New("Aegys", guard, backend.NewMock(), nil)
	rt.SetSentinel(eng)

	res := rt.Handle(context.Background(), InboundMessage{
		Platform:  "discord",
		UserID:    "u-admin",
		ChatID:    "chat-conversa-99",
		GuildID:   "guild-1",
		Text:      "no servidor Promoções Tech no chat ofertas seguidas procure por RTX 4070 pelo preco 3800 me informe aqui no chat q estou falando com vc",
		IsDM:      false,
		Mentioned: true,
	})

	if !res.Allowed || res.Path != "fast" {
		t.Fatalf("expected fast-path natural watch handling, got allowed=%v path=%q text=%q", res.Allowed, res.Path, res.Text)
	}
	if !strings.Contains(res.Text, "Monitoramento ativado") ||
		!strings.Contains(res.Text, "<#chan-ofertas-42>") ||
		!strings.Contains(res.Text, "<#chat-conversa-99>") ||
		!strings.Contains(res.Text, "3699.00") {
		t.Fatalf("unexpected confirmation/history reply:\n%s", res.Text)
	}

	// Register a second Discord source to prove the rule is scoped ONLY to chan-ofertas-42.
	if _, err := eng.AddWatchSourceWithFocus("discord", "chan-other-88", "Outro / #ofertas", "price"); err != nil {
		t.Fatalf("AddWatchSourceWithFocus failed: %v", err)
	}
	eng.ObserveMessage(context.Background(), sentinel.ObservedMessage{
		ID:       "other-msg-1",
		Platform: "discord",
		SourceID: "chan-other-88",
		Author:   "OtherBot",
		Text:     "RTX 4070 por R$ 3.400 https://other.example/gpu",
	}, true)
	if len(sender.sent) != 0 {
		t.Fatalf("scoped rule should NOT notify for unrelated channel, got %+v", sender.sent)
	}

	// Now a new real-time offer arrives in chan-ofertas-42 -> must notify directly in chat-conversa-99!
	eng.ObserveMessage(context.Background(), sentinel.ObservedMessage{
		ID:       "live-msg-2",
		Platform: "discord",
		SourceID: "chan-ofertas-42",
		Author:   "PromobitBot",
		Text:     "OFERTA RELAMPAGO RTX 4070 saindo por R$ 3.499 https://loja.example/gpu2",
	}, true)
	if len(sender.sent) != 1 {
		t.Fatalf("expected 1 real-time notification, got %d (%+v)", len(sender.sent), sender.sent)
	}
	if sender.sent[0].recipient != "channel:chat-conversa-99" {
		t.Fatalf("expected notification delivered to channel:chat-conversa-99, got %q", sender.sent[0].recipient)
	}
	if !strings.Contains(sender.sent[0].text, "3499.00") {
		t.Fatalf("expected price in notification, got %q", sender.sent[0].text)
	}
}

type fakeWAGroupFetcher struct {
	groups   []sentinel.WatchedGroup
	messages map[string][]sentinel.ObservedMessage
}

func (f *fakeWAGroupFetcher) ListWhatsAppGroups(_ context.Context) ([]sentinel.WatchedGroup, error) {
	return f.groups, nil
}
func (f *fakeWAGroupFetcher) FetchWhatsAppMessages(_ context.Context, groupJID string, _ int) ([]sentinel.ObservedMessage, error) {
	if msgs, ok := f.messages[groupJID]; ok {
		return msgs, nil
	}
	return f.messages[groupJID+"@g.us"], nil
}

type captureWhatsAppSender struct {
	sent []struct {
		recipient string
		text      string
	}
}

func (c *captureWhatsAppSender) Platform() string { return "whatsapp" }
func (c *captureWhatsAppSender) Send(_ context.Context, recipient, text string) error {
	c.sent = append(c.sent, struct {
		recipient string
		text      string
	}{recipient: recipient, text: text})
	return nil
}

func TestNaturalWatchEndToEndWhatsAppAndSite(t *testing.T) {
	waSender := &captureWhatsAppSender{}
	reg := channels.NewRegistry()
	reg.Register(waSender)

	waFetcher := &fakeWAGroupFetcher{
		groups: []sentinel.WatchedGroup{
			{ID: "120363000000000111@g.us", Name: "Empregos de TI - #4", Size: 200},
			{ID: "120363000000000222@g.us", Name: "Ofertas Hardware", Size: 150},
		},
		messages: map[string][]sentinel.ObservedMessage{
			"120363000000000111@g.us": {
				{
					ID:       "wa-hist-1",
					Platform: "whatsapp",
					SourceID: "120363000000000111@g.us",
					Author:   "Recruiter",
					Text:     "Vaga Backend Go + Docker 100% remoto Pleno! https://jobs.example/go1",
					At:       time.Now().Add(-10 * time.Minute),
				},
			},
		},
	}

	eng, err := sentinel.NewEngine(sentinel.EngineOptions{
		DefaultNotify:  []sentinel.NotifyTarget{{Platform: "whatsapp", Recipient: "5500999990000"}},
		Registry:       reg,
		HistoryFetcher: waFetcher,
	})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}

	guard := rbac.New([]string{"whatsapp:5500999990000"}, nil, true)
	rt := New("Aegys", guard, backend.NewMock(), nil)
	rt.SetSentinel(eng)

	// 1. User sends natural request in WhatsApp "Message Yourself" for a WhatsApp job group
	res := rt.Handle(context.Background(), InboundMessage{
		Platform: "whatsapp",
		UserID:   "550099990000",
		ChatID:   "550099990000",
		Text:     "no grupo Empregos de TI procure por vagas de Go, Docker remoto e me avise aqui",
		IsDM:     true,
	})
	if !res.Allowed || res.Path != "fast" {
		t.Fatalf("expected fast-path WhatsApp watch, got allowed=%v path=%q text=%q", res.Allowed, res.Path, res.Text)
	}
	if !strings.Contains(res.Text, "Painel do Sentinela") || !strings.Contains(res.Text, "Empregos de TI - #4") || !strings.Contains(res.Text, "jobs.example/go1") {
		t.Fatalf("unexpected WhatsApp watch reply:\n%s", res.Text)
	}

	// Verify it was persisted to Sentinel state (so /dashboard shows it immediately)
	sources := eng.ListWatchSources()
	rules := eng.ListWatchRules()
	if len(sources) != 1 || sources[0].Target != "120363000000000111" || sources[0].Focus != "job" {
		t.Fatalf("expected persisted WhatsApp source for dashboard, got %+v", sources)
	}
	if len(rules) != 1 || rules[0].Kind != "job" || !rules[0].RemoteOnly {
		t.Fatalf("expected persisted job rule for dashboard, got %+v", rules)
	}

	// Real-time match in that group notifies right back into WhatsApp self-chat
	eng.ObserveMessage(context.Background(), sentinel.ObservedMessage{
		ID:       "wa-live-2",
		Platform: "whatsapp",
		SourceID: "120363000000000111@g.us",
		Author:   "TechRecruiter",
		Text:     "Oportunidade Go e Docker trabalho remoto PJ https://jobs.example/go2",
	}, true)
	if len(waSender.sent) != 1 || waSender.sent[0].recipient != "550099990000" {
		t.Fatalf("expected WhatsApp self-chat alert, got %+v", waSender.sent)
	}

	// 2. Natural request for a website URL creates a scheduled Sentinel Cron job visible on /dashboard
	siteRes := rt.Handle(context.Background(), InboundMessage{
		Platform: "whatsapp",
		UserID:   "550099990000",
		ChatID:   "550099990000",
		Text:     "no site https://loja.example/gpu procure por RTX 4070 pelo preco 3800 a cada 2 horas me avise aqui",
		IsDM:     true,
	})
	if !siteRes.Allowed || siteRes.Path != "fast" || !strings.Contains(siteRes.Text, "Pipeline agendado criado") {
		t.Fatalf("expected scheduled site pipeline reply, got:\n%s", siteRes.Text)
	}
	jobs := eng.ListJobs()
	foundSiteJob := false
	for _, j := range jobs {
		if j.Type == sentinel.TypePrice && j.Schedule == "0 */2 * * *" && strings.Contains(j.TargetSummary, "https://loja.example/gpu") {
			foundSiteJob = true
			break
		}
	}
	if !foundSiteJob {
		t.Fatalf("expected custom site job persisted in Sentinel engine for dashboard, got %+v", jobs)
	}

	// 3. Verify Telegram public channel intent parsing
	tgIntent := parseNaturalWatchIntent("no canal @ofertas_tech do telegram procure por SSD 1TB até R$ 350 me avise aqui")
	if tgIntent.SourcePlatform != "telegram-public" || tgIntent.TelegramHandle != "ofertas_tech" || tgIntent.Product != "SSD 1TB" || tgIntent.MaxPrice != 350 {
		t.Fatalf("unexpected telegram-public parse: %+v", tgIntent)
	}
}
