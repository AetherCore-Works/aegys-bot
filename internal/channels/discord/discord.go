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
func (a *Adapter) Send(ctx context.Context, recipient, text string) error {
	chID, err := a.openDM(ctx, recipient)
	if err != nil {
		return err
	}
	return a.SendChannelMessage(ctx, chID, text)
}

// SendFile opens (or reuses) a Discord DM channel with recipient (user ID) and uploads a file attachment.
func (a *Adapter) SendFile(ctx context.Context, recipient string, file channels.FileAttachment) error {
	chID, err := a.openDM(ctx, recipient)
	if err != nil {
		return err
	}
	return a.SendChannelFile(ctx, chID, file)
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
	return a.SendChannelMessageWithButtons(ctx, channelID, text, nil)
}

// SendChannelMessageWithButtons posts formatted text chunks to a Discord channel ID with optional button components.
func (a *Adapter) SendChannelMessageWithButtons(ctx context.Context, channelID, text string, buttons []router.ActionButton) error {
	chunks := format.SplitChunks(text, 1900)
	components := buildComponents(buttons)
	for i, chunk := range chunks {
		payload := map[string]any{"content": chunk}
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
	if a.Token == "" {
		return nil
	}
	if a.AppID == "" {
		log.Println("[discord] DISCORD_APP_ID not set; skipping slash command registration")
		return nil
	}
	endpoint := fmt.Sprintf("%s/applications/%s/commands", a.APIBase, a.AppID)
	if a.DevGuildID != "" {
		endpoint = fmt.Sprintf("%s/applications/%s/guilds/%s/commands", a.APIBase, a.AppID, a.DevGuildID)
	}

	strOpt := func(name, desc string, required bool) map[string]any {
		return map[string]any{
			"type":        3,
			"name":        name,
			"description": desc,
			"required":    required,
		}
	}

	commands := []map[string]any{
		{"name": "ping", "description": "Check Aegys uptime and latency"},
		{"name": "help", "description": "List available Aegys commands"},
		{"name": "whoami", "description": "Show your platform ID and RBAC role"},
		{"name": "status", "description": "Check backend and host health (admin)"},
		{"name": "cockpit", "description": "Show host telemetry and container summary (admin)"},
		{"name": "outbox", "description": "List or download host outbox files (admin)", "options": []map[string]any{strOpt("file", "Optional filename to download", false)}},
		{"name": "tasks", "description": "List scheduled backend tasks (admin)"},
		{"name": "run", "description": "Trigger a scheduled task by ID (admin)", "options": []map[string]any{strOpt("id", "Task ID", true)}},
		{"name": "toggle", "description": "Pause or enable a scheduled task (admin)", "options": []map[string]any{strOpt("id", "Task ID", true), strOpt("state", "on or off", true)}},
		{"name": "tasklog", "description": "Inspect last run status and summary of a task (admin)", "options": []map[string]any{strOpt("id", "Task ID", true)}},
		{"name": "newtask", "description": "Create a scheduled automation (admin)", "options": []map[string]any{strOpt("spec", "Cron and prompt, e.g. 0 8 * * * | Morning briefing", true)}},
		{"name": "wol", "description": "Request Wake-on-LAN with confirmation (admin)"},
		{"name": "reset", "description": "Reset your AI conversation session"},
		{"name": "feedback", "description": "Send feedback to evolution telemetry", "options": []map[string]any{strOpt("note", "up, down, or correction note", true)}},
		{"name": "evolution", "description": "Manage evolution proposals (admin)", "options": []map[string]any{strOpt("action", "Optional: approve/reject <id>", false)}},
		{"name": "fila", "description": "Show active Disbox download queue (admin)"},
		{"name": "historico", "description": "Show recent Disbox download history (admin)", "options": []map[string]any{strOpt("limit", "Optional item count (max 20)", false)}},
		{"name": "dl", "description": "Queue a magnet link on Disbox (admin)", "options": []map[string]any{strOpt("magnet", "Magnet URI", true)}},
		{"name": "buscar", "description": "Search media on Disbox (admin)", "options": []map[string]any{strOpt("query", "Search term", true)}},
		{"name": "ask", "description": "Ask Aegys AI assistant", "options": []map[string]any{strOpt("prompt", "Prompt to send to the AI backend", true)}},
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
	log.Printf("[discord] synced %d slash commands", len(commands))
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
		ChannelID string `json:"channel_id"`
		GuildID   string `json:"guild_id"`
		Content   string `json:"content"`
		Author    struct {
			ID  string `json:"id"`
			Bot bool   `json:"bot"`
		} `json:"author"`
	}
	if err := json.Unmarshal(raw, &ev); err != nil || ev.Author.Bot || strings.TrimSpace(ev.Content) == "" {
		return
	}
	isDM := ev.GuildID == ""
	var stopTyping func()
	if a.Router.IsAllowed("discord", ev.Author.ID, isDM) {
		stopTyping = a.startTypingLoop(ctx, ev.ChannelID)
	}
	res := a.Router.Handle(ctx, router.InboundMessage{
		Platform: "discord",
		UserID:   ev.Author.ID,
		ChatID:   ev.ChannelID,
		Text:     ev.Content,
		IsDM:     isDM,
	})
	if stopTyping != nil {
		stopTyping()
	}
	if !res.Allowed {
		return
	}
	if err := a.SendChannelMessageWithButtons(ctx, ev.ChannelID, res.Text, res.Buttons); err != nil {
		log.Printf("[discord] reply error: %v", err)
		return
	}
	a.deliverOutboxFiles(ctx, ev.ChannelID, res.OutboxFiles)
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
			Name     string `json:"name"`
			CustomID string `json:"custom_id"`
			Options  []struct {
				Name  string `json:"name"`
				Value any    `json:"value"`
			} `json:"options"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &ev); err != nil {
		return
	}
	var cmd string
	if ev.Type == 3 {
		cmd = strings.TrimSpace(ev.Data.CustomID)
	} else if ev.Data.Name != "" {
		cmd = "/" + ev.Data.Name
		for _, opt := range ev.Data.Options {
			cmd += " " + fmt.Sprint(opt.Value)
		}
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
	if !a.Router.IsAllowed("discord", userID, isDM) {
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
		Platform: "discord",
		UserID:   userID,
		ChatID:   ev.Channel.ID,
		Text:     cmd,
		IsDM:     isDM,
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
