package whatsapp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/AetherCore-Works/aegys-bot/internal/channels"
	"github.com/AetherCore-Works/aegys-bot/internal/format"
	"github.com/AetherCore-Works/aegys-bot/internal/router"
)

// EvolutionProvider implements WhatsApp messaging via Evolution API v2.
type EvolutionProvider struct {
	BaseURL  string
	Instance string
	APIKey   string
	Client   *http.Client

	mu           sync.Mutex
	ownerNumber  string
	sentIDs      map[string]time.Time
	sentTexts    map[string]time.Time
	seenInbound  map[string]time.Time
}

func NewEvolutionProvider(baseURL, instance, apiKey string) *EvolutionProvider {
	if strings.TrimSpace(instance) == "" {
		instance = "aegys"
	}
	return &EvolutionProvider{
		BaseURL:     strings.TrimRight(baseURL, "/"),
		Instance:    instance,
		APIKey:      apiKey,
		Client:      &http.Client{Timeout: 20 * time.Second},
		sentIDs:     make(map[string]time.Time),
		sentTexts:   make(map[string]time.Time),
		seenInbound: make(map[string]time.Time),
	}
}

// SetOwnerNumber caches the connected WhatsApp account's phone digits for safe self-chat detection.
func (e *EvolutionProvider) SetOwnerNumber(jidOrNumber string) {
	num := whatsappDigits(jidOrNumber)
	if num == "" {
		return
	}
	e.mu.Lock()
	e.ownerNumber = num
	e.mu.Unlock()
}

// LoadOwnerIdentity queries Evolution API v2 to discover the connected WhatsApp ownerJid.
func (e *EvolutionProvider) LoadOwnerIdentity(ctx context.Context) error {
	if e.BaseURL == "" || e.Instance == "" {
		return nil
	}
	endpoint := fmt.Sprintf("%s/instance/fetchInstances?instanceName=%s", e.BaseURL, e.Instance)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	if e.APIKey != "" {
		req.Header.Set("apikey", e.APIKey)
	}
	resp, err := e.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil
	}
	var instances []struct {
		Name     string `json:"name"`
		OwnerJID string `json:"ownerJid"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&instances); err != nil {
		return err
	}
	for _, inst := range instances {
		if strings.EqualFold(inst.Name, e.Instance) && strings.TrimSpace(inst.OwnerJID) != "" {
			e.SetOwnerNumber(inst.OwnerJID)
			return nil
		}
	}
	if len(instances) == 1 && strings.TrimSpace(instances[0].OwnerJID) != "" {
		e.SetOwnerNumber(instances[0].OwnerJID)
	}
	return nil
}

func whatsappDigits(raw string) string {
	s := strings.TrimSpace(raw)
	if before, _, ok := strings.Cut(s, "@"); ok {
		s = before
	}
	if before, _, ok := strings.Cut(s, ":"); ok {
		s = before
	}
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func sameWhatsAppNumber(a, b string) bool {
	da := whatsappDigits(a)
	db := whatsappDigits(b)
	if da == "" || db == "" {
		return false
	}
	if da == db {
		return true
	}
	// Handle Brazilian 9th-digit discrepancy (55 + DD + 9 + 8 digits vs 55 + DD + 8 digits).
	alt := func(d string) string {
		if !strings.HasPrefix(d, "55") {
			return ""
		}
		if len(d) == 13 && d[4] == '9' {
			return d[:4] + d[5:]
		}
		if len(d) == 12 {
			return d[:4] + "9" + d[4:]
		}
		return ""
	}
	return alt(da) == db || alt(db) == da
}

func outboundTextFingerprint(recipient, text string) string {
	norm := strings.TrimSpace(text)
	sum := sha256.Sum256([]byte(whatsappDigits(recipient) + "\x00" + norm))
	return hex.EncodeToString(sum[:12])
}

func (e *EvolutionProvider) recordOutboundText(recipient, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	now := time.Now()
	e.mu.Lock()
	if e.sentTexts == nil {
		e.sentTexts = make(map[string]time.Time)
	}
	for k, ts := range e.sentTexts {
		if now.Sub(ts) > 3*time.Minute {
			delete(e.sentTexts, k)
		}
	}
	e.sentTexts[outboundTextFingerprint(recipient, text)] = now
	// Also store BR 12/13-digit variant so webhook recipient mismatch cannot bypass anti-loop.
	d := whatsappDigits(recipient)
	if strings.HasPrefix(d, "55") {
		if len(d) == 13 && d[4] == '9' {
			e.sentTexts[outboundTextFingerprint(d[:4]+d[5:], text)] = now
		} else if len(d) == 12 {
			e.sentTexts[outboundTextFingerprint(d[:4]+"9"+d[4:], text)] = now
		}
	}
	e.mu.Unlock()
}

func (e *EvolutionProvider) recordOutboundID(msgID string) {
	msgID = strings.TrimSpace(msgID)
	if msgID == "" {
		return
	}
	now := time.Now()
	e.mu.Lock()
	if e.sentIDs == nil {
		e.sentIDs = make(map[string]time.Time)
	}
	for k, ts := range e.sentIDs {
		if now.Sub(ts) > 15*time.Minute {
			delete(e.sentIDs, k)
		}
	}
	e.sentIDs[msgID] = now
	e.mu.Unlock()
}

func (e *EvolutionProvider) isBotEchoOrDuplicate(msgID, recipient, text string) bool {
	now := time.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	if msgID != "" {
		if ts, ok := e.sentIDs[msgID]; ok && now.Sub(ts) <= 15*time.Minute {
			return true
		}
		if e.seenInbound == nil {
			e.seenInbound = make(map[string]time.Time)
		}
		for k, ts := range e.seenInbound {
			if now.Sub(ts) > 10*time.Minute {
				delete(e.seenInbound, k)
			}
		}
		if _, dup := e.seenInbound[msgID]; dup {
			return true
		}
	}
	fp := outboundTextFingerprint(recipient, text)
	if ts, ok := e.sentTexts[fp]; ok && now.Sub(ts) <= 3*time.Minute {
		if msgID != "" {
			e.seenInbound[msgID] = now
		}
		return true
	}
	if msgID != "" {
		e.seenInbound[msgID] = now
	}
	return false
}

func (e *EvolutionProvider) DriverName() string { return "evolution-v2" }

// GroupInfo describes a WhatsApp group returned by Evolution API v2.
type GroupInfo struct {
	ID   string `json:"id"`
	Name string `json:"subject"`
	Size int    `json:"size"`
}

// GroupMessage is a normalized message extracted from an Evolution webhook or history query.
type GroupMessage struct {
	ID        string
	ChatID    string // full JID, e.g. 120363...@g.us or 55...@s.whatsapp.net
	Author    string
	Text      string
	IsDM      bool
	FromMe    bool
	Timestamp int64
}

type evolutionMessageBody struct {
	Conversation        string `json:"conversation"`
	ExtendedTextMessage struct {
		Text string `json:"text"`
	} `json:"extendedTextMessage"`
	ImageMessage struct {
		Caption string `json:"caption"`
	} `json:"imageMessage"`
	VideoMessage struct {
		Caption string `json:"caption"`
	} `json:"videoMessage"`
	DocumentMessage struct {
		Caption string `json:"caption"`
	} `json:"documentMessage"`
	DocumentWithCaptionMessage struct {
		Message struct {
			DocumentMessage struct {
				Caption string `json:"caption"`
			} `json:"documentMessage"`
		} `json:"message"`
	} `json:"documentWithCaptionMessage"`
}

func (m evolutionMessageBody) extractText() string {
	for _, candidate := range []string{
		m.Conversation,
		m.ExtendedTextMessage.Text,
		m.ImageMessage.Caption,
		m.VideoMessage.Caption,
		m.DocumentMessage.Caption,
		m.DocumentWithCaptionMessage.Message.DocumentMessage.Caption,
	} {
		if t := strings.TrimSpace(candidate); t != "" {
			return t
		}
	}
	return ""
}

func (e *EvolutionProvider) ParseWebhook(body []byte) (router.InboundMessage, bool, error) {
	obs, ok, err := e.ParseWebhookObserved(body)
	if err != nil || !ok {
		return router.InboundMessage{}, false, err
	}

	number := whatsappDigits(obs.ChatID)
	if number == "" {
		return router.InboundMessage{}, false, nil
	}

	if obs.FromMe {
		// Only permit self-authored messages inside the owner's own "Message Yourself" DM chat.
		// Messages sent to friends/family or groups are strictly ignored.
		if !obs.IsDM {
			return router.InboundMessage{}, false, nil
		}
		e.mu.Lock()
		owner := e.ownerNumber
		e.mu.Unlock()
		if owner == "" || !sameWhatsAppNumber(number, owner) {
			return router.InboundMessage{}, false, nil
		}
	}

	// 3-layer anti-loop & dedup check (blocks Aegys's own outbound alerts/replies and webhook retries).
	if e.isBotEchoOrDuplicate(obs.ID, number, obs.Text) {
		return router.InboundMessage{}, false, nil
	}

	return router.InboundMessage{
		Platform: "whatsapp",
		UserID:   number,
		ChatID:   number,
		Text:     obs.Text,
		IsDM:     obs.IsDM,
	}, true, nil
}

// ParseWebhookObserved extracts normalized text (including media captions) and metadata
// from an Evolution API v2 webhook payload for passive Watchlist observation.
func (e *EvolutionProvider) ParseWebhookObserved(body []byte) (GroupMessage, bool, error) {
	var payload struct {
		Event  string `json:"event"`
		Sender string `json:"sender"`
		Data   struct {
			Key struct {
				ID             string `json:"id"`
				RemoteJID      string `json:"remoteJid"`
				RemoteJIDAlt   string `json:"remoteJidAlt"`
				Participant    string `json:"participant"`
				ParticipantAlt string `json:"participantAlt"`
				FromMe         bool   `json:"fromMe"`
			} `json:"key"`
			PushName         string               `json:"pushName"`
			MessageTimestamp int64                `json:"messageTimestamp"`
			Message          evolutionMessageBody `json:"message"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return GroupMessage{}, false, err
	}
	if ev := strings.ToLower(strings.TrimSpace(payload.Event)); ev != "" && ev != "messages.upsert" {
		return GroupMessage{}, false, nil
	}
	if s := strings.TrimSpace(payload.Sender); s != "" {
		e.SetOwnerNumber(s)
	}
	jid := strings.TrimSpace(payload.Data.Key.RemoteJID)
	altJID := strings.TrimSpace(payload.Data.Key.RemoteJIDAlt)
	if strings.HasSuffix(jid, "@lid") && strings.HasSuffix(altJID, "@s.whatsapp.net") {
		jid = altJID
	}
	if jid == "" {
		return GroupMessage{}, false, nil
	}
	text := payload.Data.Message.extractText()
	if text == "" {
		return GroupMessage{}, false, nil
	}
	author := strings.TrimSpace(payload.Data.PushName)
	if author == "" {
		author = strings.TrimSpace(payload.Data.Key.ParticipantAlt)
	}
	if author == "" {
		author = strings.TrimSpace(payload.Data.Key.Participant)
	}
	return GroupMessage{
		ID:        strings.TrimSpace(payload.Data.Key.ID),
		ChatID:    jid,
		Author:    author,
		Text:      text,
		IsDM:      strings.HasSuffix(jid, "@s.whatsapp.net"),
		FromMe:    payload.Data.Key.FromMe,
		Timestamp: payload.Data.MessageTimestamp,
	}, true, nil
}

// ListGroups fetches all WhatsApp groups visible to the connected Evolution API instance.
func (e *EvolutionProvider) ListGroups(ctx context.Context) ([]GroupInfo, error) {
	if e.BaseURL == "" || e.Instance == "" {
		return nil, fmt.Errorf("evolution api url or instance not configured")
	}
	endpoint := fmt.Sprintf("%s/group/fetchAllGroups/%s?getParticipants=false", e.BaseURL, e.Instance)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if e.APIKey != "" {
		req.Header.Set("apikey", e.APIKey)
	}
	resp, err := e.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("evolution fetchAllGroups failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	var groups []GroupInfo
	if err := json.NewDecoder(resp.Body).Decode(&groups); err != nil {
		return nil, err
	}
	return groups, nil
}

// FetchGroupMessages retrieves recent text/caption messages from a WhatsApp group via Evolution API v2.
func (e *EvolutionProvider) FetchGroupMessages(ctx context.Context, groupJID string, limit int) ([]GroupMessage, error) {
	if e.BaseURL == "" || e.Instance == "" {
		return nil, fmt.Errorf("evolution api url or instance not configured")
	}
	jid := strings.TrimSpace(groupJID)
	if jid == "" {
		return nil, fmt.Errorf("group JID is required")
	}
	if !strings.Contains(jid, "@") {
		jid += "@g.us"
	}
	if limit <= 0 {
		limit = 25
	}
	endpoint := fmt.Sprintf("%s/chat/findMessages/%s", e.BaseURL, e.Instance)
	rawReq, _ := json.Marshal(map[string]any{
		"where": map[string]any{
			"key": map[string]any{
				"remoteJid": jid,
			},
		},
		"limit": limit,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawReq))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if e.APIKey != "" {
		req.Header.Set("apikey", e.APIKey)
	}
	resp, err := e.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("evolution findMessages failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}

	type rawRecord struct {
		ID  string `json:"id"`
		Key struct {
			ID          string `json:"id"`
			RemoteJID   string `json:"remoteJid"`
			Participant string `json:"participant"`
			FromMe      bool   `json:"fromMe"`
		} `json:"key"`
		PushName         string               `json:"pushName"`
		MessageTimestamp int64                `json:"messageTimestamp"`
		Message          evolutionMessageBody `json:"message"`
	}

	var records []rawRecord
	var wrapped struct {
		Messages struct {
			Records []rawRecord `json:"records"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(rawBody, &wrapped); err == nil && len(wrapped.Messages.Records) > 0 {
		records = wrapped.Messages.Records
	} else {
		_ = json.Unmarshal(rawBody, &records)
	}

	out := make([]GroupMessage, 0, len(records))
	for _, r := range records {
		text := r.Message.extractText()
		if text == "" {
			continue
		}
		msgID := strings.TrimSpace(r.Key.ID)
		if msgID == "" {
			msgID = strings.TrimSpace(r.ID)
		}
		author := strings.TrimSpace(r.PushName)
		if author == "" {
			author = strings.TrimSpace(r.Key.Participant)
		}
		chatID := strings.TrimSpace(r.Key.RemoteJID)
		if chatID == "" {
			chatID = jid
		}
		out = append(out, GroupMessage{
			ID:        msgID,
			ChatID:    chatID,
			Author:    author,
			Text:      text,
			IsDM:      strings.HasSuffix(chatID, "@s.whatsapp.net"),
			FromMe:    r.Key.FromMe,
			Timestamp: r.MessageTimestamp,
		})
	}
	return out, nil
}

func (e *EvolutionProvider) SendText(ctx context.Context, recipient, text string) error {
	if e.BaseURL == "" || e.Instance == "" {
		return fmt.Errorf("evolution api url or instance not configured")
	}
	endpoint := fmt.Sprintf("%s/message/sendText/%s", e.BaseURL, e.Instance)
	formatted := format.ForChannel("whatsapp", text)
	for _, chunk := range format.SplitChunks(formatted, 3500) {
		e.recordOutboundText(recipient, chunk)
		raw, _ := json.Marshal(map[string]any{
			"number": recipient,
			"text":   chunk,
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		if e.APIKey != "" {
			req.Header.Set("apikey", e.APIKey)
		}
		resp, err := e.Client.Do(req)
		if err != nil {
			return err
		}
		if resp.StatusCode >= 300 {
			errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			resp.Body.Close()
			return fmt.Errorf("evolution sendText failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
		}
		var sent struct {
			Key struct {
				ID string `json:"id"`
			} `json:"key"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&sent)
		resp.Body.Close()
		e.recordOutboundID(sent.Key.ID)
	}
	return nil
}

func (e *EvolutionProvider) SendMedia(ctx context.Context, recipient string, file channels.FileAttachment) error {
	if e.BaseURL == "" || e.Instance == "" {
		return fmt.Errorf("evolution api url or instance not configured")
	}
	mediaType := "document"
	if strings.HasPrefix(strings.ToLower(file.MimeType), "image/") && !strings.Contains(strings.ToLower(file.MimeType), "svg") {
		mediaType = "image"
	}
	mimeType := strings.TrimSpace(file.MimeType)
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	caption := format.ForChannel("whatsapp", file.Caption)
	if caption != "" {
		e.recordOutboundText(recipient, caption)
	}
	endpoint := fmt.Sprintf("%s/message/sendMedia/%s", e.BaseURL, e.Instance)
	raw, err := json.Marshal(map[string]any{
		"number":    recipient,
		"mediatype": mediaType,
		"mimetype":  mimeType,
		"caption":   caption,
		"media":     base64.StdEncoding.EncodeToString(file.Data),
		"fileName":  file.Filename,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if e.APIKey != "" {
		req.Header.Set("apikey", e.APIKey)
	}
	resp, err := e.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("evolution sendMedia failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	var sent struct {
		Key struct {
			ID string `json:"id"`
		} `json:"key"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&sent)
	e.recordOutboundID(sent.Key.ID)
	return nil
}
