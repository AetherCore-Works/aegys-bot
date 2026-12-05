package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AetherCore-Works/aegys-bot/internal/channels"
	"github.com/AetherCore-Works/aegys-bot/internal/format"
	"github.com/AetherCore-Works/aegys-bot/internal/router"
)

// Update models the Telegram Bot API update payload (messages, channel posts, and inline keyboard callbacks).
type Update struct {
	UpdateID int64 `json:"update_id"`
	Message  *struct {
		MessageID int64 `json:"message_id"`
		Chat      struct {
			ID    int64  `json:"id"`
			Type  string `json:"type"`
			Title string `json:"title"`
		} `json:"chat"`
		From struct {
			ID       int64  `json:"id"`
			Username string `json:"username"`
		} `json:"from"`
		ReplyToMessage *struct {
			From struct {
				ID       int64  `json:"id"`
				Username string `json:"username"`
			} `json:"from"`
		} `json:"reply_to_message"`
		Text    string `json:"text"`
		Caption string `json:"caption"`
	} `json:"message"`
	ChannelPost *struct {
		MessageID int64 `json:"message_id"`
		Chat      struct {
			ID    int64  `json:"id"`
			Type  string `json:"type"`
			Title string `json:"title"`
		} `json:"chat"`
		Text    string `json:"text"`
		Caption string `json:"caption"`
	} `json:"channel_post"`
	CallbackQuery *struct {
		ID   string `json:"id"`
		From struct {
			ID int64 `json:"id"`
		} `json:"from"`
		Data    string `json:"data"`
		Message *struct {
			Chat struct {
				ID   int64  `json:"id"`
				Type string `json:"type"`
			} `json:"chat"`
		} `json:"message"`
	} `json:"callback_query"`
}

// Adapter connects Aegys to the Telegram Bot API via long-polling or webhooks.
type Adapter struct {
	Token     string
	BaseURL   string
	Router    *router.Router
	Client    *http.Client
	OnObserve func(ctx context.Context, chatID, sourceName, author, msgID, text string)

	botMu       sync.RWMutex
	botID       int64
	botUsername string
}

// SetBotIdentity allows setting or caching the bot's Telegram ID and @username for @mention chatbot mode.
func (a *Adapter) SetBotIdentity(id int64, username string) {
	a.botMu.Lock()
	a.botID = id
	a.botUsername = strings.TrimPrefix(strings.TrimSpace(username), "@")
	a.botMu.Unlock()
}

func (a *Adapter) botIdentity() (int64, string) {
	a.botMu.RLock()
	defer a.botMu.RUnlock()
	return a.botID, a.botUsername
}

// LoadBotIdentity fetches the bot's ID and username from Telegram's getMe endpoint.
func (a *Adapter) LoadBotIdentity(ctx context.Context) {
	if a.Token == "" {
		return
	}
	endpoint := fmt.Sprintf("%s/bot%s/getMe", strings.TrimRight(a.BaseURL, "/"), a.Token)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return
	}
	resp, err := a.Client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	var body struct {
		OK     bool `json:"ok"`
		Result struct {
			ID       int64  `json:"id"`
			Username string `json:"username"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err == nil && body.OK {
		a.SetBotIdentity(body.Result.ID, body.Result.Username)
	}
}

func NewAdapter(token string, r *router.Router) *Adapter {
	return &Adapter{
		Token:   token,
		BaseURL: "https://api.telegram.org",
		Router:  r,
		Client:  &http.Client{Timeout: 35 * time.Second},
	}
}

func (a *Adapter) Platform() string { return "telegram" }

// Send delivers a formatted outbound notification to a Telegram chat ID.
func (a *Adapter) Send(ctx context.Context, recipient, text string) error {
	return a.sendWithButtons(ctx, recipient, 0, text, nil)
}

// SendFile uploads an image (sendPhoto) or document (sendDocument) to a Telegram chat ID.
func (a *Adapter) SendFile(ctx context.Context, recipient string, file channels.FileAttachment) error {
	if a.Token == "" {
		return fmt.Errorf("TELEGRAM_BOT_TOKEN not configured")
	}
	method := "sendDocument"
	field := "document"
	lowerMime := strings.ToLower(file.MimeType)
	if strings.HasPrefix(lowerMime, "image/") && !strings.Contains(lowerMime, "svg") {
		method = "sendPhoto"
		field = "photo"
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("chat_id", recipient); err != nil {
		return err
	}
	if caption := strings.TrimSpace(file.Caption); caption != "" {
		if len(caption) > 1024 {
			caption = caption[:1024]
		}
		if err := mw.WriteField("caption", caption); err != nil {
			return err
		}
	}
	filename := strings.TrimSpace(file.Filename)
	if filename == "" {
		filename = "attachment.bin"
	}
	part, err := mw.CreateFormFile(field, filename)
	if err != nil {
		return err
	}
	if _, err := part.Write(file.Data); err != nil {
		return err
	}
	if err := mw.Close(); err != nil {
		return err
	}

	endpoint := fmt.Sprintf("%s/bot%s/%s", strings.TrimRight(a.BaseURL, "/"), a.Token, method)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := a.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("telegram %s failed (%d): %s", method, resp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	return nil
}

func (a *Adapter) SendWithButtons(ctx context.Context, recipient, text string, buttons []channels.ActionButton) error {
	rb := make([]router.ActionButton, 0, len(buttons))
	for _, b := range buttons {
		rb = append(rb, router.ActionButton{Label: b.Label, Command: b.Command, Row: b.Row})
	}
	return a.sendWithButtons(ctx, recipient, 0, text, rb)
}

func (a *Adapter) sendWithButtons(ctx context.Context, chatID string, replyToMsgID int64, text string, buttons []router.ActionButton) error {
	if a.Token == "" {
		return fmt.Errorf("TELEGRAM_BOT_TOKEN not configured")
	}
	formatted := format.ForChannel("telegram", text)
	chunks := format.SplitChunks(formatted, 4000)
	endpoint := fmt.Sprintf("%s/bot%s/sendMessage", strings.TrimRight(a.BaseURL, "/"), a.Token)

	for i, chunk := range chunks {
		payload := map[string]any{
			"chat_id":    chatID,
			"text":       chunk,
			"parse_mode": "Markdown",
		}
		if i == 0 && replyToMsgID > 0 {
			payload["reply_to_message_id"] = replyToMsgID
		}
		if i == len(chunks)-1 && len(buttons) > 0 {
			rows := buildTelegramKeyboardRows(buttons)
			payload["reply_markup"] = map[string]any{"inline_keyboard": rows}
		}

		status, errBody, err := a.postSendMessage(ctx, endpoint, payload)
		if err != nil {
			return err
		}
		if status == http.StatusBadRequest && payload["parse_mode"] != nil {
			// Fallback to plain text if Telegram rejects unescaped Markdown entities (common in LLM code/identifiers).
			delete(payload, "parse_mode")
			status, errBody, err = a.postSendMessage(ctx, endpoint, payload)
			if err != nil {
				return err
			}
		}
		if status >= 300 {
			return fmt.Errorf("telegram sendMessage failed (%d): %s", status, errBody)
		}
	}
	return nil
}

func buildTelegramKeyboardRows(buttons []router.ActionButton) [][]map[string]string {
	var rows [][]map[string]string
	rowIndexByGroup := make(map[int]int)
	for _, btn := range buttons {
		item := map[string]string{
			"text":          btn.Label,
			"callback_data": btn.Command,
		}
		if btn.Row > 0 {
			if idx, ok := rowIndexByGroup[btn.Row]; ok {
				rows[idx] = append(rows[idx], item)
				continue
			}
			rowIndexByGroup[btn.Row] = len(rows)
		}
		rows = append(rows, []map[string]string{item})
	}
	return rows
}

func (a *Adapter) postSendMessage(ctx context.Context, endpoint string, payload map[string]any) (int, string, error) {
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.Client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return resp.StatusCode, strings.TrimSpace(string(errBody)), nil
	}
	return resp.StatusCode, "", nil
}

func (a *Adapter) answerCallback(ctx context.Context, callbackID string) {
	if callbackID == "" || a.Token == "" {
		return
	}
	endpoint := fmt.Sprintf("%s/bot%s/answerCallbackQuery", strings.TrimRight(a.BaseURL, "/"), a.Token)
	raw, _ := json.Marshal(map[string]string{"callback_query_id": callbackID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if resp, err := a.Client.Do(req); err == nil {
		resp.Body.Close()
	}
}

func (a *Adapter) sendTyping(ctx context.Context, chatID string) {
	if a.Token == "" || chatID == "" {
		return
	}
	endpoint := fmt.Sprintf("%s/bot%s/sendChatAction", strings.TrimRight(a.BaseURL, "/"), a.Token)
	_, _, _ = a.postSendMessage(ctx, endpoint, map[string]any{
		"chat_id": chatID,
		"action":  "typing",
	})
}

func (a *Adapter) startTypingLoop(ctx context.Context, chatID string) func() {
	typingCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.sendTyping(typingCtx, chatID)
		ticker := time.NewTicker(4 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-typingCtx.Done():
				return
			case <-ticker.C:
				a.sendTyping(typingCtx, chatID)
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// HandleUpdate processes a single Telegram Update (from webhook or long-polling).
func (a *Adapter) HandleUpdate(ctx context.Context, u Update) error {
	// Passive silent observation for watched Telegram groups and channels.
	if a.OnObserve != nil {
		if u.Message != nil && u.Message.Chat.Type != "private" {
			text := strings.TrimSpace(u.Message.Text)
			if text == "" {
				text = strings.TrimSpace(u.Message.Caption)
			}
			if text != "" {
				author := u.Message.From.Username
				if author == "" {
					author = strconv.FormatInt(u.Message.From.ID, 10)
				}
				a.OnObserve(ctx, strconv.FormatInt(u.Message.Chat.ID, 10), u.Message.Chat.Title, author, strconv.FormatInt(u.Message.MessageID, 10), text)
			}
		} else if u.ChannelPost != nil {
			text := strings.TrimSpace(u.ChannelPost.Text)
			if text == "" {
				text = strings.TrimSpace(u.ChannelPost.Caption)
			}
			if text != "" {
				a.OnObserve(ctx, strconv.FormatInt(u.ChannelPost.Chat.ID, 10), u.ChannelPost.Chat.Title, u.ChannelPost.Chat.Title, strconv.FormatInt(u.ChannelPost.MessageID, 10), text)
			}
		}
	}

	var msg router.InboundMessage
	var replyToID int64
	switch {
	case u.Message != nil && strings.TrimSpace(u.Message.Text) != "":
		isDM := u.Message.Chat.Type == "private"
		text := strings.TrimSpace(u.Message.Text)
		mentioned := false
		botID, botUser := a.botIdentity()
		if botUser != "" {
			if stripped, hit := stripTelegramMention(text, botUser); hit {
				mentioned = true
				text = stripped
			}
		}
		if u.Message.ReplyToMessage != nil {
			if (botID > 0 && u.Message.ReplyToMessage.From.ID == botID) ||
				(botUser != "" && strings.EqualFold(u.Message.ReplyToMessage.From.Username, botUser)) {
				mentioned = true
			}
		}
		if !isDM && !mentioned && !strings.HasPrefix(text, "/") {
			return nil
		}
		if !isDM {
			replyToID = u.Message.MessageID
		}
		msg = router.InboundMessage{
			Platform:  "telegram",
			UserID:    strconv.FormatInt(u.Message.From.ID, 10),
			ChatID:    strconv.FormatInt(u.Message.Chat.ID, 10),
			Text:      text,
			IsDM:      isDM,
			Mentioned: mentioned,
		}
	case u.CallbackQuery != nil && u.CallbackQuery.Message != nil && strings.TrimSpace(u.CallbackQuery.Data) != "":
		a.answerCallback(ctx, u.CallbackQuery.ID)
		msg = router.InboundMessage{
			Platform:  "telegram",
			UserID:    strconv.FormatInt(u.CallbackQuery.From.ID, 10),
			ChatID:    strconv.FormatInt(u.CallbackQuery.Message.Chat.ID, 10),
			Text:      strings.TrimSpace(u.CallbackQuery.Data),
			IsDM:      u.CallbackQuery.Message.Chat.Type == "private",
			Mentioned: true,
		}
	default:
		return nil
	}

	if !a.Router.IsAllowedMessage(msg.Platform, msg.UserID, msg.IsDM, msg.Mentioned) {
		return nil
	}
	stopTyping := a.startTypingLoop(ctx, msg.ChatID)
	res := a.Router.Handle(ctx, msg)
	if stopTyping != nil {
		stopTyping()
	}
	if !res.Allowed {
		return nil
	}
	if err := a.sendWithButtons(ctx, msg.ChatID, replyToID, res.Text, res.Buttons); err != nil {
		return err
	}
	for _, name := range res.OutboxFiles {
		data, mimeType, err := a.Router.DownloadOutboxFile(ctx, name)
		if err != nil {
			log.Printf("[telegram] outbox download %q failed: %v", name, err)
			continue
		}
		if err := a.SendFile(ctx, msg.ChatID, channels.FileAttachment{
			Filename: name,
			MimeType: mimeType,
			Data:     data,
		}); err != nil {
			log.Printf("[telegram] outbox sendFile %q failed: %v", name, err)
		}
	}
	return nil
}

func stripTelegramMention(text, botUsername string) (string, bool) {
	needle := "@" + strings.ToLower(strings.TrimSpace(botUsername))
	if needle == "@" {
		return text, false
	}
	lower := strings.ToLower(text)
	idx := strings.Index(lower, needle)
	if idx < 0 {
		return text, false
	}
	// Strip all case-insensitive occurrences of @botUsername
	var b strings.Builder
	cur := 0
	for {
		pos := strings.Index(lower[cur:], needle)
		if pos < 0 {
			b.WriteString(text[cur:])
			break
		}
		b.WriteString(text[cur : cur+pos])
		cur += pos + len(needle)
	}
	return strings.TrimSpace(b.String()), true
}

// StartPolling runs a resilient Telegram getUpdates loop until ctx is cancelled.
func (a *Adapter) StartPolling(ctx context.Context) {
	a.LoadBotIdentity(ctx)
	var offset int64
	log.Println("[telegram] starting long-polling loop")
	for {
		if ctx.Err() != nil {
			return
		}
		endpoint := fmt.Sprintf("%s/bot%s/getUpdates?timeout=25&offset=%d", strings.TrimRight(a.BaseURL, "/"), a.Token, offset)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return
		}
		resp, err := a.Client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("[telegram] polling error: %v", err)
			time.Sleep(3 * time.Second)
			continue
		}

		var body struct {
			OK     bool     `json:"ok"`
			Result []Update `json:"result"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()

		for _, u := range body.Result {
			if u.UpdateID >= offset {
				offset = u.UpdateID + 1
			}
			go func(upd Update) {
				if err := a.HandleUpdate(ctx, upd); err != nil {
					log.Printf("[telegram] handle update error: %v", err)
				}
			}(u)
		}
	}
}
