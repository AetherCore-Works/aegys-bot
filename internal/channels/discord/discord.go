package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/AetherCore-Works/aegys-bot/internal/channels"
	"github.com/AetherCore-Works/aegys-bot/internal/format"
	"github.com/AetherCore-Works/aegys-bot/internal/router"
)

// Adapter connects Aegys to Discord via REST API v10 and Gateway WebSocket v10.
type Adapter struct {
	Token      string
	AppID      string
	DevGuildID string
	APIBase    string
	GatewayURL string
	Router     *router.Router
	Client     *http.Client
	OnObserve  func(ctx context.Context, channelID, author, msgID, text string)

	botMu     sync.RWMutex
	botUserID string
}

func (a *Adapter) setBotUserID(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	a.botMu.Lock()
	a.botUserID = id
	a.botMu.Unlock()
}

// BotUserID returns the bot's Discord user ID (from Gateway READY or AppID fallback).
func (a *Adapter) BotUserID() string {
	a.botMu.RLock()
	id := a.botUserID
	a.botMu.RUnlock()
	if id != "" {
		return id
	}
	return strings.TrimSpace(a.AppID)
}

func NewAdapter(token, appID, devGuildID string, r *router.Router) *Adapter {
	return &Adapter{
		Token:      token,
		AppID:      appID,
		DevGuildID: devGuildID,
		APIBase:    "https://discord.com/api/v10",
		GatewayURL: "wss://gateway.discord.gg/?v=10&encoding=json",
		Router:     r,
		Client:     &http.Client{Timeout: 20 * time.Second},
	}
}

func (a *Adapter) Platform() string { return "discord" }

// openDM opens (or reuses) a Discord DM channel with recipient (user ID).
func (a *Adapter) openDM(ctx context.Context, recipient string) (string, error) {
	if a.Token == "" {
		return "", fmt.Errorf("DISCORD_BOT_TOKEN not configured")
	}
	chBody, _ := json.Marshal(map[string]string{"recipient_id": recipient})
	chReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.APIBase+"/users/@me/channels", bytes.NewReader(chBody))
	if err != nil {
		return "", err
	}
	chReq.Header.Set("Content-Type", "application/json")
	chReq.Header.Set("Authorization", "Bot "+a.Token)

	chResp, err := a.Client.Do(chReq)
	if err != nil {
		return "", err
	}
	var ch struct {
		ID string `json:"id"`
	}
	if chResp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(chResp.Body, 512))
		chResp.Body.Close()
		return "", fmt.Errorf("discord open DM failed (%d): %s", chResp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	_ = json.NewDecoder(chResp.Body).Decode(&ch)
	chResp.Body.Close()
	if ch.ID == "" {
		return "", fmt.Errorf("discord returned empty DM channel id")
	}
	return ch.ID, nil
}

// Send opens (or reuses) a Discord DM channel with recipient (user ID) and delivers formatted chunks.
// If recipient has the prefix "channel:<channelID>", messages are delivered directly to that channel.
func (a *Adapter) Send(ctx context.Context, recipient, text string) error {
	if chID, ok := strings.CutPrefix(strings.TrimSpace(recipient), "channel:"); ok && chID != "" {
		return a.SendChannelMessage(ctx, chID, text)
	}
	chID, err := a.openDM(ctx, recipient)
	if err != nil {
		return err
	}
	return a.SendChannelMessage(ctx, chID, text)
}

// SendWithButtons opens (or reuses) a Discord DM channel and delivers interactive 1-click buttons.
func (a *Adapter) SendWithButtons(ctx context.Context, recipient, text string, buttons []channels.ActionButton) error {
	chID, err := a.openDM(ctx, recipient)
	if err != nil {
		return err
	}
	rb := make([]router.ActionButton, 0, len(buttons))
	for _, b := range buttons {
		rb = append(rb, router.ActionButton{Label: b.Label, Command: b.Command, Row: b.Row})
	}
	return a.SendChannelMessageWithButtons(ctx, chID, text, rb)
}

// SendFile opens (or reuses) a Discord DM channel with recipient (user ID) and uploads a file attachment.
// If recipient has the prefix "channel:<channelID>", the attachment is delivered directly to that channel.
func (a *Adapter) SendFile(ctx context.Context, recipient string, file channels.FileAttachment) error {
	if chID, ok := strings.CutPrefix(strings.TrimSpace(recipient), "channel:"); ok && chID != "" {
		return a.SendChannelFile(ctx, chID, file)
	}
	chID, err := a.openDM(ctx, recipient)
	if err != nil {
		return err
	}
	return a.SendChannelFile(ctx, chID, file)
}

// GuildInfo describes a Discord server the bot is currently a member of.
type GuildInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ChannelInfo describes a channel inside a Discord server.
type ChannelInfo struct {
	ID      string `json:"id"`
	GuildID string `json:"guild_id"`
	Name    string `json:"name"`
	Type    int    `json:"type"`
}

// ChannelMessage is a normalized message read from a Discord channel history.
type ChannelMessage struct {
	ID        string
	ChannelID string
	Author    string
	Text      string
	Timestamp time.Time
}

type discordEmbed struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	URL         string `json:"url"`
	Fields      []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"fields"`
}

func extractDiscordMessageText(content string, embeds []discordEmbed) string {
	var parts []string
	if t := strings.TrimSpace(content); t != "" {
		parts = append(parts, t)
	}
	for _, emb := range embeds {
		if t := strings.TrimSpace(emb.Title); t != "" {
			parts = append(parts, t)
		}
		if d := strings.TrimSpace(emb.Description); d != "" {
			parts = append(parts, d)
		}
		for _, f := range emb.Fields {
			name := strings.TrimSpace(f.Name)
			val := strings.TrimSpace(f.Value)
			switch {
			case name != "" && val != "":
				parts = append(parts, name+": "+val)
			case val != "":
				parts = append(parts, val)
			case name != "":
				parts = append(parts, name)
			}
		}
		if u := strings.TrimSpace(emb.URL); u != "" {
			parts = append(parts, u)
		}
	}
	return strings.Join(parts, "\n")
}

func (a *Adapter) getJSON(ctx context.Context, path string, out any) error {
	if a.Token == "" {
		return fmt.Errorf("DISCORD_BOT_TOKEN not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.APIBase+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bot "+a.Token)
	resp, err := a.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("discord GET %s failed (%d): %s", path, resp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// ListGuilds returns all Discord servers (guilds) that the bot is currently a member of.
func (a *Adapter) ListGuilds(ctx context.Context) ([]GuildInfo, error) {
	var guilds []GuildInfo
	if err := a.getJSON(ctx, "/users/@me/guilds", &guilds); err != nil {
		return nil, err
	}
	return guilds, nil
}

// ListGuildChannels returns channels for a given Discord guild.
func (a *Adapter) ListGuildChannels(ctx context.Context, guildID string) ([]ChannelInfo, error) {
	guildID = strings.TrimSpace(guildID)
	if guildID == "" {
		return nil, fmt.Errorf("guild ID is required")
	}
	var chans []ChannelInfo
	if err := a.getJSON(ctx, "/guilds/"+guildID+"/channels", &chans); err != nil {
		return nil, err
	}
	for i := range chans {
		if chans[i].GuildID == "" {
			chans[i].GuildID = guildID
		}
	}
	return chans, nil
}

// FetchChannelMessages fetches recent messages (text + embeds) from a Discord channel.
func (a *Adapter) FetchChannelMessages(ctx context.Context, channelID string, limit int) ([]ChannelMessage, error) {
	channelID = strings.TrimSpace(channelID)
	if channelID == "" {
		return nil, fmt.Errorf("channel ID is required")
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	var rawMsgs []struct {
		ID        string         `json:"id"`
		ChannelID string         `json:"channel_id"`
		Content   string         `json:"content"`
		Timestamp string         `json:"timestamp"`
		Embeds    []discordEmbed `json:"embeds"`
		Author    struct {
			ID       string `json:"id"`
			Username string `json:"username"`
			Bot      bool   `json:"bot"`
		} `json:"author"`
	}
	path := fmt.Sprintf("/channels/%s/messages?limit=%d", channelID, limit)
	if err := a.getJSON(ctx, path, &rawMsgs); err != nil {
		return nil, err
	}
	botID := a.BotUserID()
	out := make([]ChannelMessage, 0, len(rawMsgs))
	for _, m := range rawMsgs {
		if botID != "" && m.Author.ID == botID {
			continue
		}
		txt := extractDiscordMessageText(m.Content, m.Embeds)
		if txt == "" {
			continue
		}
		author := m.Author.Username
		if author == "" {
			author = m.Author.ID
		}
		var ts time.Time
		if m.Timestamp != "" {
			if parsed, err := time.Parse(time.RFC3339Nano, m.Timestamp); err == nil {
				ts = parsed
			} else if parsed, err := time.Parse(time.RFC3339, m.Timestamp); err == nil {
				ts = parsed
			}
		}
		out = append(out, ChannelMessage{
			ID:        m.ID,
			ChannelID: channelID,
			Author:    author,
			Text:      txt,
			Timestamp: ts,
		})
	}
	return out, nil
}

// SendChannelFile uploads a binary attachment via multipart/form-data to a Discord channel ID.
func (a *Adapter) SendChannelFile(ctx context.Context, channelID string, file channels.FileAttachment) error {
	if a.Token == "" {
		return fmt.Errorf("DISCORD_BOT_TOKEN not configured")
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	if caption := strings.TrimSpace(file.Caption); caption != "" {
		if len(caption) > 1900 {
			caption = caption[:1900]
		}
		payloadRaw, _ := json.Marshal(map[string]string{"content": caption})
		if err := mw.WriteField("payload_json", string(payloadRaw)); err != nil {
			return err
		}
	}

	filename := strings.TrimSpace(file.Filename)
	if filename == "" {
		filename = "attachment.bin"
	}
	mimeType := strings.TrimSpace(file.MimeType)
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="files[0]"; filename="%s"`, strings.ReplaceAll(filename, `"`, "_")))
	h.Set("Content-Type", mimeType)
	part, err := mw.CreatePart(h)
	if err != nil {
		return err
	}
	if _, err := part.Write(file.Data); err != nil {
		return err
	}
	if err := mw.Close(); err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.APIBase+"/channels/"+channelID+"/messages", &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bot "+a.Token)
	resp, err := a.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("discord sendFile failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	return nil
}

// SendChannelMessage posts formatted text chunks to a Discord channel ID.
func (a *Adapter) SendChannelMessage(ctx context.Context, channelID, text string) error {
	return a.SendChannelReplyWithButtons(ctx, channelID, "", text, nil)
}

// SendChannelMessageWithButtons posts formatted text chunks to a Discord channel ID with optional button components.
func (a *Adapter) SendChannelMessageWithButtons(ctx context.Context, channelID, text string, buttons []router.ActionButton) error {
	return a.SendChannelReplyWithButtons(ctx, channelID, "", text, buttons)
}

// SendChannelReplyWithButtons posts formatted text chunks with optional message reply reference and button components.
func (a *Adapter) SendChannelReplyWithButtons(ctx context.Context, channelID, replyToMsgID, text string, buttons []router.ActionButton) error {
	chunks := format.SplitChunks(text, 1900)
	components := buildComponents(buttons)
	for i, chunk := range chunks {
		payload := map[string]any{"content": chunk}
		if i == 0 && strings.TrimSpace(replyToMsgID) != "" {
			payload["message_reference"] = map[string]any{
				"message_id":         replyToMsgID,
				"fail_if_not_exists": false,
			}
		}
		if i == len(chunks)-1 && len(components) > 0 {
			payload["components"] = components
		}
		raw, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.APIBase+"/channels/"+channelID+"/messages", bytes.NewReader(raw))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bot "+a.Token)
		resp, err := a.Client.Do(req)
		if err != nil {
			return err
		}
		if resp.StatusCode >= 300 {
			errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			resp.Body.Close()
			return fmt.Errorf("discord sendMessage failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
		}
		resp.Body.Close()
	}
	return nil
}

func buildComponents(buttons []router.ActionButton) []map[string]any {
	if len(buttons) == 0 {
		return nil
	}
	var grouped [][]router.ActionButton
	rowIdxByNum := make(map[int]int)
	for _, btn := range buttons {
		if btn.Row > 0 {
			if idx, ok := rowIdxByNum[btn.Row]; ok {
				if len(grouped[idx]) < 5 {
					grouped[idx] = append(grouped[idx], btn)
				}
				continue
			}
			if len(grouped) >= 5 {
				continue
			}
			rowIdxByNum[btn.Row] = len(grouped)
			grouped = append(grouped, []router.ActionButton{btn})
			continue
		}
		if len(grouped) >= 5 {
			continue
		}
		grouped = append(grouped, []router.ActionButton{btn})
	}

	rows := make([]map[string]any, 0, len(grouped))
	for _, grp := range grouped {
		comps := make([]map[string]any, 0, len(grp))
		for _, btn := range grp {
			label := btn.Label
			if len(label) > 80 {
				label = label[:80]
			}
			customID := btn.Command
			if len(customID) > 100 {
				customID = customID[:100]
			}
			style := 2 // Secondary
			switch {
			case strings.HasPrefix(label, "✅") || strings.HasPrefix(label, "▶"):
				style = 3 // Success
			case strings.HasPrefix(label, "❌"):
				style = 4 // Danger
			}
			comps = append(comps, map[string]any{
				"type":      2,
				"style":     style,
				"label":     label,
				"custom_id": customID,
			})
		}
		rows = append(rows, map[string]any{
			"type":       1,
			"components": comps,
		})
	}
	return rows
}

// RegisterSlashCommands registers core Aegys slash commands globally or in a dev guild.
func (a *Adapter) RegisterSlashCommands(ctx context.Context) error {
	if a.Token == "" || a.AppID == "" {
		return nil
	}
	endpoint := fmt.Sprintf("%s/applications/%s/commands", a.APIBase, a.AppID)
	if a.DevGuildID != "" {
		endpoint = fmt.Sprintf("%s/applications/%s/guilds/%s/commands", a.APIBase, a.AppID, a.DevGuildID)
	}

	commands := []map[string]any{
		{"name": "ping", "description": "Check Aegys uptime and latency"},
		{"name": "status", "description": "Check backend and host health (admin)"},
		{"name": "cockpit", "description": "Show host telemetry and container summary (admin)"},
		{"name": "outbox", "description": "List or download host outbox files (admin)"},
		{"name": "tasks", "description": "List scheduled backend tasks (admin)"},
		{
			"name":        "newtask",
			"description": "Create a scheduled automation (admin)",
			"options": []map[string]any{{
				"type":        3,
				"name":        "spec",
				"description": "Cron and prompt, e.g. 0 8 * * * | Morning briefing",
				"required":    true,
			}},
		},
		{"name": "wol", "description": "Request Wake-on-LAN with confirmation (admin)"},
		{"name": "reset", "description": "Reset your AI conversation session"},
		{
			"name":        "feedback",
			"description": "Send thumbs up/down or a correction to Aegys evolution telemetry",
			"options": []map[string]any{{
				"type":        3,
				"name":        "note",
				"description": "up, down, or correction text",
				"required":    true,
			}},
		},
		{
			"name":        "evolution",
			"description": "Inspect self-improvement report, telemetry stats, or trigger consolidation (admin)",
			"options": []map[string]any{{
				"type":        3,
				"name":        "action",
				"description": "Optional: report | stats | consolidate | approve <id> | reject <id>",
				"required":    false,
			}},
		},
		{
			"name":        "sentinel",
			"description": "Manage scheduled Sentinel monitors and Morning Briefing (admin)",
			"options": []map[string]any{{
				"type":        3,
				"name":        "action",
				"description": "list | status | run <job-id> | briefing [now]",
				"required":    false,
			}},
		},
		{
			"name":        "watch",
			"description": "Watchlist de produtos, vagas (stack/topicos) e radar de grupos (admin)",
			"options": []map[string]any{
				{
					"type":        1,
					"name":        "list",
					"description": "Listar produtos, radares de vagas e grupos/canais vigiados",
				},
				{
					"type":        1,
					"name":        "groups",
					"description": "Listar grupos do WhatsApp conectados na Evolution API",
				},
				{
					"type":        1,
					"name":        "servers",
					"description": "Listar servidores e canais do Discord onde o bot esta conectado",
				},
				{
					"type":        1,
					"name":        "price",
					"description": "Cadastrar alerta de produto e preco maximo",
					"options": []map[string]any{
						{"type": 3, "name": "produto", "description": "Nome do produto (ex: RTX 4070 Super)", "required": true},
						{"type": 10, "name": "preco_max", "description": "Preco maximo desejado (ex: 3800)", "required": true},
						{"type": 3, "name": "excluir", "description": "Palavras a ignorar separadas por virgula (ex: usado,capinha)", "required": false},
					},
				},
				{
					"type":        1,
					"name":        "job",
					"description": "Cadastrar radar de vagas por stack e topicos",
					"options": []map[string]any{
						{"type": 3, "name": "nome", "description": "Nome do radar (ex: Backend Go)", "required": true},
						{"type": 3, "name": "stack", "description": "Tecnologias separadas por virgula (ex: go,docker,node)", "required": true},
						{"type": 3, "name": "topicos", "description": "Topicos extras (ex: pleno,senior,pj,clt)", "required": false},
						{"type": 5, "name": "remoto", "description": "Filtrar apenas vagas remotas", "required": false},
						{"type": 3, "name": "excluir", "description": "Palavras a ignorar (ex: estagio,php)", "required": false},
					},
				},
				{
					"type":        1,
					"name":        "source_add",
					"description": "Adicionar grupo ou canal para vigiar silenciosamente",
					"options": []map[string]any{
						{
							"type":        3,
							"name":        "plataforma",
							"description": "Plataforma do grupo/canal",
							"required":    true,
							"choices": []map[string]any{
								{"name": "WhatsApp (Grupo Evolution)", "value": "whatsapp"},
								{"name": "Telegram Canal Publico (@canal)", "value": "telegram-public"},
								{"name": "Discord (Canal do Servidor)", "value": "discord"},
								{"name": "Telegram (Grupo com Bot)", "value": "telegram"},
							},
						},
						{"type": 3, "name": "id_ou_canal", "description": "JID do grupo, ID do canal ou @canal", "required": true},
						{"type": 3, "name": "nome", "description": "Nome amigavel do grupo/canal", "required": false},
						{
							"type":        3,
							"name":        "foco",
							"description": "Tipo de conteudo a vigiar neste grupo",
							"required":    false,
							"choices": []map[string]any{
								{"name": "Ambos (Vagas + Produtos)", "value": "all"},
								{"name": "Somente Vagas", "value": "job"},
								{"name": "Somente Produtos / Precos", "value": "price"},
							},
						},
					},
				},
				{
					"type":        1,
					"name":        "source_del",
					"description": "Remover grupo ou canal vigiado",
					"options": []map[string]any{
						{"type": 3, "name": "id", "description": "ID da fonte (veja em /watch list)", "required": true},
					},
				},
				{
					"type":        1,
					"name":        "scan",
					"description": "Varrer mensagens recentes dos grupos WhatsApp e canais Telegram",
					"options": []map[string]any{
						{"type": 5, "name": "notificar", "description": "Tambem disparar alerta no WhatsApp/Discord privados", "required": false},
					},
				},
				{
					"type":        1,
					"name":        "del",
					"description": "Remover alerta de produto ou vaga",
					"options": []map[string]any{
						{"type": 3, "name": "id", "description": "ID da regra (veja em /watch list)", "required": true},
					},
				},
			},
		},
		{
			"name":        "read",
			"description": "Extract clean Markdown from a public URL (optional AI prompt)",
			"options": []map[string]any{
				{
					"type":        3,
					"name":        "url",
					"description": "Public HTTP/HTTPS URL to read",
					"required":    true,
				},
				{
					"type":        3,
					"name":        "prompt",
					"description": "Optional question or instruction to run with page context",
					"required":    false,
				},
			},
		},
		{
			"name":        "ask",
			"description": "Ask Aegys AI assistant",
			"options": []map[string]any{{
				"type":        3,
				"name":        "prompt",
				"description": "Prompt to send to the AI backend",
				"required":    true,
			}},
		},
	}

	raw, _ := json.Marshal(commands)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bot "+a.Token)
	resp, err := a.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("discord slash command registration failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	return nil
}

// StartGateway maintains a reconnecting Discord Gateway v10 WebSocket session.
func (a *Adapter) StartGateway(ctx context.Context) {
	if err := a.RegisterSlashCommands(ctx); err != nil {
		log.Printf("[discord] slash command sync warning: %v", err)
	}
	for {
		if ctx.Err() != nil {
			return
		}
		if err := a.runGatewaySession(ctx); err != nil && ctx.Err() == nil {
			log.Printf("[discord] gateway disconnected: %v (reconnecting in 5s)", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
	}
}

type gatewayPayload struct {
	Op int             `json:"op"`
	D  json.RawMessage `json:"d,omitempty"`
	S  *int64          `json:"s,omitempty"`
	T  string          `json:"t,omitempty"`
}

func (a *Adapter) runGatewaySession(ctx context.Context) error {
	conn, _, err := websocket.Dial(ctx, a.GatewayURL, nil)
	if err != nil {
		return err
	}
	defer conn.Close(websocket.StatusNormalClosure, "shutdown")
	conn.SetReadLimit(4 << 20)

	var lastSeq atomic.Int64
	hbCtx, cancelHB := context.WithCancel(ctx)
	defer cancelHB()

	// Read initial Hello (op 10)
	_, raw, err := conn.Read(ctx)
	if err != nil {
		return err
	}
	var hello gatewayPayload
	if err := json.Unmarshal(raw, &hello); err != nil || hello.Op != 10 {
		return fmt.Errorf("expected gateway Hello op=10, got op=%d err=%v", hello.Op, err)
	}
	var helloData struct {
		HeartbeatInterval int `json:"heartbeat_interval"`
	}
	_ = json.Unmarshal(hello.D, &helloData)
	interval := time.Duration(helloData.HeartbeatInterval) * time.Millisecond
	if interval <= 0 {
		interval = 41250 * time.Millisecond
	}

	// Send Identify (op 2): Guilds(1) | GuildMessages(512) | DirectMessages(4096) | MessageContent(32768)
	identify, _ := json.Marshal(map[string]any{
		"op": 2,
		"d": map[string]any{
			"token":   a.Token,
			"intents": 1 | 512 | 4096 | 32768,
			"properties": map[string]string{
				"os":      "linux",
				"browser": "aegys-bot",
				"device":  "aegys-bot",
			},
		},
	})
	if err := conn.Write(ctx, websocket.MessageText, identify); err != nil {
		return err
	}

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-ticker.C:
				seq := lastSeq.Load()
				var d any
				if seq > 0 {
					d = seq
				}
				hb, _ := json.Marshal(map[string]any{"op": 1, "d": d})
				_ = conn.Write(hbCtx, websocket.MessageText, hb)
			}
		}
	}()

	log.Println("[discord] gateway connected")
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		var p gatewayPayload
		if err := json.Unmarshal(data, &p); err != nil {
			continue
		}
		if p.S != nil {
			lastSeq.Store(*p.S)
		}
		if p.Op == 7 { // Reconnect requested
			return fmt.Errorf("gateway requested reconnect")
		}
		if p.Op != 0 {
			continue
		}
		switch p.T {
		case "READY":
			var ready struct {
				User struct {
					ID string `json:"id"`
				} `json:"user"`
			}
			if err := json.Unmarshal(p.D, &ready); err == nil && ready.User.ID != "" {
				a.setBotUserID(ready.User.ID)
			}
		case "MESSAGE_CREATE":
			go a.handleMessageCreate(ctx, p.D)
		case "INTERACTION_CREATE":
			go a.handleInteractionCreate(ctx, p.D)
		}
	}
}

func (a *Adapter) sendTyping(ctx context.Context, channelID string) {
	if a.Token == "" || channelID == "" {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.APIBase+"/channels/"+channelID+"/typing", nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bot "+a.Token)
	if resp, err := a.Client.Do(req); err == nil {
		resp.Body.Close()
	}
}

func (a *Adapter) startTypingLoop(ctx context.Context, channelID string) func() {
	typingCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.sendTyping(typingCtx, channelID)
		ticker := time.NewTicker(8 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-typingCtx.Done():
				return
			case <-ticker.C:
				a.sendTyping(typingCtx, channelID)
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func (a *Adapter) deliverOutboxFiles(ctx context.Context, channelID string, files []string) {
	if channelID == "" || len(files) == 0 {
		return
	}
	for _, name := range files {
		data, mimeType, err := a.Router.DownloadOutboxFile(ctx, name)
		if err != nil {
			log.Printf("[discord] outbox download %q failed: %v", name, err)
			continue
		}
		if err := a.SendChannelFile(ctx, channelID, channels.FileAttachment{
			Filename: name,
			MimeType: mimeType,
			Data:     data,
		}); err != nil {
			log.Printf("[discord] outbox sendFile %q failed: %v", name, err)
		}
	}
}

func (a *Adapter) handleMessageCreate(ctx context.Context, raw json.RawMessage) {
	var ev struct {
		ID        string `json:"id"`
		ChannelID string `json:"channel_id"`
		GuildID   string `json:"guild_id"`
		WebhookID string `json:"webhook_id"`
		Content   string `json:"content"`
		Mentions  []struct {
			ID string `json:"id"`
		} `json:"mentions"`
		ReferencedMessage *struct {
			Author struct {
				ID string `json:"id"`
			} `json:"author"`
		} `json:"referenced_message"`
		Embeds []discordEmbed `json:"embeds"`
		Author struct {
			ID       string `json:"id"`
			Username string `json:"username"`
			Bot      bool   `json:"bot"`
		} `json:"author"`
	}
	if err := json.Unmarshal(raw, &ev); err != nil {
		return
	}
	botID := a.BotUserID()
	// Passive silent observation for watched guild channels (including Followed announcement webhooks, promo bots & embed fields).
	// Only Aegys's own messages are skipped so it never self-triggers.
	if a.OnObserve != nil && ev.GuildID != "" && (botID == "" || ev.Author.ID != botID) {
		if obsText := extractDiscordMessageText(ev.Content, ev.Embeds); obsText != "" {
			author := ev.Author.Username
			if author == "" {
				author = ev.Author.ID
			}
			a.OnObserve(ctx, ev.ChannelID, author, ev.ID, obsText)
		}
	}

	if ev.Author.Bot || strings.TrimSpace(ev.Content) == "" {
		return
	}

	isDM := ev.GuildID == ""
	mentioned := false
	content := strings.TrimSpace(ev.Content)
	if botID != "" {
		if strings.Contains(content, "<@"+botID+">") || strings.Contains(content, "<@!"+botID+">") {
			mentioned = true
		}
		for _, m := range ev.Mentions {
			if m.ID == botID {
				mentioned = true
				break
			}
		}
		if ev.ReferencedMessage != nil && ev.ReferencedMessage.Author.ID == botID {
			mentioned = true
		}
		if mentioned {
			content = stripDiscordMention(content, botID)
		}
	}

	// In guild channels, only respond as a chatbot when explicitly @mentioned/replied to or given a /command.
	if !isDM && !mentioned && !strings.HasPrefix(content, "/") {
		return
	}
	if !a.Router.IsAllowedMessage("discord", ev.Author.ID, isDM, mentioned) {
		return
	}
	stopTyping := a.startTypingLoop(ctx, ev.ChannelID)
	res := a.Router.Handle(ctx, router.InboundMessage{
		Platform:  "discord",
		UserID:    ev.Author.ID,
		ChatID:    ev.ChannelID,
		GuildID:   ev.GuildID,
		Text:      content,
		IsDM:      isDM,
		Mentioned: mentioned,
	})
	if stopTyping != nil {
		stopTyping()
	}
	if !res.Allowed {
		return
	}
	replyRef := ""
	if !isDM {
		replyRef = ev.ID
	}
	if err := a.SendChannelReplyWithButtons(ctx, ev.ChannelID, replyRef, res.Text, res.Buttons); err != nil {
		log.Printf("[discord] reply error: %v", err)
		return
	}
	a.deliverOutboxFiles(ctx, ev.ChannelID, res.OutboxFiles)
}

func stripDiscordMention(text, botID string) string {
	s := strings.ReplaceAll(text, "<@!"+botID+">", "")
	s = strings.ReplaceAll(s, "<@"+botID+">", "")
	return strings.TrimSpace(s)
}

type interactionOption struct {
	Name    string              `json:"name"`
	Type    int                 `json:"type"`
	Value   any                 `json:"value"`
	Options []interactionOption `json:"options"`
}

func formatInteractionCommand(name string, options []interactionOption) string {
	cmd := "/" + name
	if len(options) == 0 {
		return cmd
	}
	// Handle typed subcommands (type == 1), e.g. /watch price, /watch job, /watch source_add
	if options[0].Type == 1 {
		sub := options[0].Name
		vals := make(map[string]any, len(options[0].Options))
		for _, o := range options[0].Options {
			vals[o.Name] = o.Value
		}
		strVal := func(k string) string {
			if v, ok := vals[k]; ok && v != nil {
				return strings.TrimSpace(fmt.Sprint(v))
			}
			return ""
		}
		boolVal := func(k string) bool {
			if b, ok := vals[k].(bool); ok {
				return b
			}
			return false
		}
		quote := func(s string) string {
			return `"` + strings.ReplaceAll(s, `"`, `'`) + `"`
		}

		if name == "watch" {
			switch sub {
			case "price":
				parts := []string{"/watch", "price", quote(strVal("produto")), strVal("preco_max")}
				if ex := strVal("excluir"); ex != "" {
					parts = append(parts, "exclude:"+ex)
				}
				return strings.Join(parts, " ")
			case "job":
				parts := []string{"/watch", "job", quote(strVal("nome")), strVal("stack")}
				if tp := strVal("topicos"); tp != "" {
					parts = append(parts, "topics:"+tp)
				}
				if ex := strVal("excluir"); ex != "" {
					parts = append(parts, "exclude:"+ex)
				}
				if boolVal("remoto") {
					parts = append(parts, "remote")
				}
				return strings.Join(parts, " ")
			case "source_add":
				parts := []string{"/watch", "source", "add", strVal("plataforma"), strVal("id_ou_canal")}
				if nm := strVal("nome"); nm != "" {
					parts = append(parts, quote(nm))
				}
				if fc := strVal("foco"); fc != "" {
					parts = append(parts, "focus:"+fc)
				}
				return strings.Join(parts, " ")
			case "source_del":
				return "/watch source del " + strVal("id")
			case "scan":
				if boolVal("notificar") {
					return "/watch scan notify"
				}
				return "/watch scan"
			case "del":
				return "/watch del " + strVal("id")
			default:
				return "/watch " + sub
			}
		}

		parts := []string{cmd, sub}
		for _, o := range options[0].Options {
			if o.Value != nil {
				parts = append(parts, fmt.Sprint(o.Value))
			}
		}
		return strings.Join(parts, " ")
	}
	if name == "read" {
		var targetURL, prompt string
		for _, opt := range options {
			if opt.Value == nil {
				continue
			}
			val := strings.TrimSpace(fmt.Sprint(opt.Value))
			switch opt.Name {
			case "url":
				targetURL = val
			case "prompt":
				prompt = val
			}
		}
		parts := []string{cmd}
		if targetURL != "" {
			parts = append(parts, targetURL)
		}
		if prompt != "" {
			parts = append(parts, prompt)
		}
		return strings.Join(parts, " ")
	}
	parts := []string{cmd}
	for _, opt := range options {
		if opt.Value == nil {
			continue
		}
		if val := strings.TrimSpace(fmt.Sprint(opt.Value)); val != "" {
			parts = append(parts, val)
		}
	}
	return strings.Join(parts, " ")
}

func (a *Adapter) handleInteractionCreate(ctx context.Context, raw json.RawMessage) {
	var ev struct {
		ID            string `json:"id"`
		Type          int    `json:"type"`
		ApplicationID string `json:"application_id"`
		Token         string `json:"token"`
		GuildID       string `json:"guild_id"`
		Channel       struct {
			ID string `json:"id"`
		} `json:"channel"`
		Member *struct {
			User struct {
				ID string `json:"id"`
			} `json:"user"`
		} `json:"member"`
		User *struct {
			ID string `json:"id"`
		} `json:"user"`
		Data struct {
			Name     string              `json:"name"`
			CustomID string              `json:"custom_id"`
			Options  []interactionOption `json:"options"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &ev); err != nil {
		return
	}
	var cmd string
	if ev.Type == 3 {
		cmd = strings.TrimSpace(ev.Data.CustomID)
	} else if ev.Data.Name != "" {
		cmd = formatInteractionCommand(ev.Data.Name, ev.Data.Options)
	}
	if cmd == "" {
		return
	}
	userID := ""
	if ev.User != nil {
		userID = ev.User.ID
	} else if ev.Member != nil {
		userID = ev.Member.User.ID
	}
	isDM := ev.GuildID == ""
	callbackURL := fmt.Sprintf("%s/interactions/%s/%s/callback", a.APIBase, ev.ID, ev.Token)

	// Reject unauthorized interactions immediately with an ephemeral response (within Discord's 3s window).
	if !a.Router.IsAllowedMessage("discord", userID, isDM, true) {
		_ = a.postJSON(ctx, http.MethodPost, callbackURL, map[string]any{
			"type": 4,
			"data": map[string]any{
				"content": "Access denied.",
				"flags":   64, // Ephemeral
			},
		})
		return
	}

	// Acknowledge immediately with DEFERRED_CHANNEL_MESSAGE_WITH_SOURCE (type 5) to avoid Discord's 3s timeout.
	if err := a.postJSON(ctx, http.MethodPost, callbackURL, map[string]any{"type": 5}); err != nil {
		log.Printf("[discord] defer interaction failed: %v", err)
		return
	}

	res := a.Router.Handle(ctx, router.InboundMessage{
		Platform:  "discord",
		UserID:    userID,
		ChatID:    ev.Channel.ID,
		GuildID:   ev.GuildID,
		Text:      cmd,
		IsDM:      isDM,
		Mentioned: true,
	})

	reply := strings.TrimSpace(res.Text)
	if reply == "" {
		reply = "(empty response)"
	}

	appID := ev.ApplicationID
	if appID == "" {
		appID = a.AppID
	}
	if appID == "" {
		if ev.Channel.ID != "" {
			_ = a.SendChannelMessageWithButtons(ctx, ev.Channel.ID, reply, res.Buttons)
		}
		return
	}

	chunks := format.SplitChunks(reply, 1900)
	components := buildComponents(res.Buttons)
	editURL := fmt.Sprintf("%s/webhooks/%s/%s/messages/@original", a.APIBase, appID, ev.Token)
	firstPayload := map[string]any{"content": chunks[0]}
	if len(chunks) == 1 && len(components) > 0 {
		firstPayload["components"] = components
	}
	if err := a.postJSON(ctx, http.MethodPatch, editURL, firstPayload); err != nil {
		log.Printf("[discord] edit interaction response failed: %v", err)
		return
	}
	if len(chunks) > 1 {
		followupURL := fmt.Sprintf("%s/webhooks/%s/%s", a.APIBase, appID, ev.Token)
		for i, chunk := range chunks[1:] {
			payload := map[string]any{"content": chunk}
			if i == len(chunks)-2 && len(components) > 0 {
				payload["components"] = components
			}
			if err := a.postJSON(ctx, http.MethodPost, followupURL, payload); err != nil {
				log.Printf("[discord] followup message failed: %v", err)
				return
			}
		}
	}
	a.deliverOutboxFiles(ctx, ev.Channel.ID, res.OutboxFiles)
}

func (a *Adapter) postJSON(ctx context.Context, method, endpoint string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("discord %s %s failed (%d): %s", method, endpoint, resp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	return nil
}
