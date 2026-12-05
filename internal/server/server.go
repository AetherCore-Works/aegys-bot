package server

import (
	"context"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/AetherCore-Works/aegys-bot/internal/channels"
	"github.com/AetherCore-Works/aegys-bot/internal/channels/telegram"
	"github.com/AetherCore-Works/aegys-bot/internal/channels/whatsapp"
	"github.com/AetherCore-Works/aegys-bot/internal/config"
	"github.com/AetherCore-Works/aegys-bot/internal/devhub"
	"github.com/AetherCore-Works/aegys-bot/internal/evolution"
	"github.com/AetherCore-Works/aegys-bot/internal/format"
	"github.com/AetherCore-Works/aegys-bot/internal/router"
	"github.com/AetherCore-Works/aegys-bot/internal/sentinel"
)

//go:embed dashboard.html
var dashboardHTML []byte

type sentinelObserver interface {
	ObserveMessage(ctx context.Context, msg sentinel.ObservedMessage, notify bool) []sentinel.WatchMatch
}

type sentinelWatchAPI interface {
	router.WatchController
	AddWatchJobWithTopics(name string, keywords, topics, exclude []string, remoteOnly bool) (sentinel.WatchRule, error)
	AddWatchSourceWithFocus(platform, target, name, focus string) (sentinel.WatchSource, error)
	AddOrUpdateJob(job sentinel.JobConfig) (sentinel.JobConfig, error)
	SetJobEnabled(jobID string, enabled bool) (bool, error)
	RemoveJob(jobID string) (bool, error)
	WorkerHealth(ctx context.Context) (name string, online bool, detail string)
}

type whatsappObservedParser interface {
	ParseWebhookObserved(body []byte) (whatsapp.GroupMessage, bool, error)
}

// Server exposes health, inbound webhooks, outbound notification API, sentinel, evolution, and dev simulator endpoints.
type Server struct {
	Cfg       config.Settings
	Router    *router.Router
	Registry  *channels.Registry
	Sentinel  router.SentinelController
	Evolution *evolution.Engine
	WhatsApp  *whatsapp.Adapter
	Telegram  *telegram.Adapter
}

func (s *Server) Routes() *http.ServeMux {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                true,
			"bot":               s.Cfg.BotName,
			"ai_backend":        s.Cfg.AIBackend,
			"channels":          s.Registry.EnabledPlatforms(),
			"sentinel_enabled":  s.Sentinel != nil,
			"evolution_enabled": s.Evolution != nil,
		})
	})

	// Outbound Notification API (Tier: NotifyOnly — sends alerts to any recipient without granting inbound access)
	mux.HandleFunc("POST /api/v1/notify", func(w http.ResponseWriter, r *http.Request) {
		if !verifyBearer(r.Header.Get("Authorization"), s.Cfg.APISecret) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or missing bearer token"})
			return
		}
		var body struct {
			Platform    string   `json:"platform"`
			Recipient   string   `json:"recipient"`
			Text        string   `json:"text"`
			OutboxFiles []string `json:"outbox_files,omitempty"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
			return
		}
		if strings.TrimSpace(body.Platform) == "" || strings.TrimSpace(body.Recipient) == "" || (strings.TrimSpace(body.Text) == "" && len(body.OutboxFiles) == 0) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "platform, recipient, and text or outbox_files are required"})
			return
		}
		if strings.TrimSpace(body.Text) != "" {
			if err := s.Registry.Send(r.Context(), body.Platform, body.Recipient, body.Text); err != nil {
				writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
				return
			}
		}
		filesSent := 0
		var fileErrors []string
		for _, name := range body.OutboxFiles {
			data, mimeType, err := s.Router.DownloadOutboxFile(r.Context(), name)
			if err != nil {
				fileErrors = append(fileErrors, fmt.Sprintf("%s: %v", name, err))
				continue
			}
			if err := s.Registry.SendFile(r.Context(), body.Platform, body.Recipient, channels.FileAttachment{
				Filename: name,
				MimeType: mimeType,
				Data:     data,
			}); err != nil {
				fileErrors = append(fileErrors, fmt.Sprintf("%s: %v", name, err))
				continue
			}
			filesSent++
		}
		resp := map[string]any{"ok": true, "files_sent": filesSent}
		if len(fileErrors) > 0 {
			resp["file_errors"] = fileErrors
		}
		writeJSON(w, http.StatusOK, resp)
	})

	// Sentinel Monitoring API (authenticated via AEGYS_API_SECRET for Cron/Gateway triggers)
	mux.HandleFunc("GET /api/v1/sentinel/jobs", func(w http.ResponseWriter, r *http.Request) {
		if !verifyBearer(r.Header.Get("Authorization"), s.Cfg.APISecret) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or missing bearer token"})
			return
		}
		if s.Sentinel == nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "sentinel is disabled (set ENABLE_SENTINEL=true)"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":   true,
			"jobs": s.Sentinel.ListJobs(),
		})
	})

	mux.HandleFunc("POST /api/v1/sentinel/jobs", func(w http.ResponseWriter, r *http.Request) {
		if !verifyBearer(r.Header.Get("Authorization"), s.Cfg.APISecret) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or missing bearer token"})
			return
		}
		wa, ok := s.Sentinel.(sentinelWatchAPI)
		if !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "sentinel is disabled"})
			return
		}
		var job sentinel.JobConfig
		if err := json.NewDecoder(io.LimitReader(r.Body, 512<<10)).Decode(&job); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
			return
		}
		saved, err := wa.AddOrUpdateJob(job)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "job": saved})
	})

	mux.HandleFunc("PATCH /api/v1/sentinel/jobs/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !verifyBearer(r.Header.Get("Authorization"), s.Cfg.APISecret) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or missing bearer token"})
			return
		}
		wa, ok := s.Sentinel.(sentinelWatchAPI)
		if !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "sentinel is disabled"})
			return
		}
		id, _ := url.PathUnescape(strings.TrimSpace(r.PathValue("id")))
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
			return
		}
		updated, err := wa.SetJobEnabled(id, body.Enabled)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if !updated {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "job not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "enabled": body.Enabled})
	})

	mux.HandleFunc("DELETE /api/v1/sentinel/jobs/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !verifyBearer(r.Header.Get("Authorization"), s.Cfg.APISecret) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or missing bearer token"})
			return
		}
		wa, ok := s.Sentinel.(sentinelWatchAPI)
		if !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "sentinel is disabled"})
			return
		}
		id, _ := url.PathUnescape(strings.TrimSpace(r.PathValue("id")))
		removed, err := wa.RemoveJob(id)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": removed})
	})

	mux.HandleFunc("POST /api/v1/sentinel/run/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !verifyBearer(r.Header.Get("Authorization"), s.Cfg.APISecret) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or missing bearer token"})
			return
		}
		if s.Sentinel == nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "sentinel is disabled (set ENABLE_SENTINEL=true)"})
			return
		}
		jobID := strings.TrimSpace(r.PathValue("id"))
		if jobID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "job id is required"})
			return
		}
		notify := true
		if r.Body != nil {
			var opts struct {
				Notify *bool `json:"notify"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&opts); err == nil && opts.Notify != nil {
				notify = *opts.Notify
			}
		}
		res, err := s.Sentinel.RunJob(r.Context(), jobID, notify)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error(), "result": res})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
	})

	mux.HandleFunc("GET /api/v1/sentinel/briefing", func(w http.ResponseWriter, r *http.Request) {
		if !verifyBearer(r.Header.Get("Authorization"), s.Cfg.APISecret) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or missing bearer token"})
			return
		}
		if s.Sentinel == nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "sentinel is disabled (set ENABLE_SENTINEL=true)"})
			return
		}
		refresh := strings.EqualFold(r.URL.Query().Get("refresh"), "true") || r.URL.Query().Get("refresh") == "1"
		snap, err := s.Sentinel.LatestBriefing(r.Context(), refresh)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "briefing": snap})
	})

	// Embedded Web Dashboard for managing WhatsApp groups, job stacks/topics, product prices, and Cron pipelines
	mux.HandleFunc("GET /dashboard", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(dashboardHTML)
	})

	// Watchlist & Passive Group Radar REST API (authenticated via AEGYS_API_SECRET)
	mux.HandleFunc("GET /api/v1/watch", func(w http.ResponseWriter, r *http.Request) {
		if !verifyBearer(r.Header.Get("Authorization"), s.Cfg.APISecret) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or missing bearer token"})
			return
		}
		wa, ok := s.Sentinel.(sentinelWatchAPI)
		if !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "sentinel watchlist is disabled (set ENABLE_SENTINEL=true)"})
			return
		}
		health, _ := s.Sentinel.Health(r.Context())
		workerName, workerOnline, workerDetail := wa.WorkerHealth(r.Context())
		evoMgr := ""
		if strings.TrimSpace(s.Cfg.EvolutionAPIURL) != "" {
			evoMgr = strings.TrimRight(s.Cfg.EvolutionAPIURL, "/") + "/manager"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"bot_name":      s.Cfg.BotName,
			"rules":         wa.ListWatchRules(),
			"sources":       wa.ListWatchSources(),
			"jobs":          s.Sentinel.ListJobs(),
			"health":        health,
			"worker":        map[string]any{"name": workerName, "online": workerOnline, "detail": workerDetail},
			"channels":      s.Registry.EnabledPlatforms(),
			"ai_backend":    s.Cfg.AIBackend,
			"evolution_url": evoMgr,
		})
	})

	mux.HandleFunc("GET /api/v1/watch/whatsapp/groups", func(w http.ResponseWriter, r *http.Request) {
		if !verifyBearer(r.Header.Get("Authorization"), s.Cfg.APISecret) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or missing bearer token"})
			return
		}
		wa, ok := s.Sentinel.(sentinelWatchAPI)
		if !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "sentinel watchlist is disabled"})
			return
		}
		groups, err := wa.ListWhatsAppGroups(r.Context())
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		type groupItem struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Size int    `json:"size"`
		}
		out := make([]groupItem, 0, len(groups))
		for _, g := range groups {
			out = append(out, groupItem{ID: g.ID, Name: g.Name, Size: g.Size})
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "groups": out})
	})

	mux.HandleFunc("POST /api/v1/watch/rules", func(w http.ResponseWriter, r *http.Request) {
		if !verifyBearer(r.Header.Get("Authorization"), s.Cfg.APISecret) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or missing bearer token"})
			return
		}
		wa, ok := s.Sentinel.(sentinelWatchAPI)
		if !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "sentinel watchlist is disabled"})
			return
		}
		var body struct {
			Kind            string   `json:"kind"`
			Name            string   `json:"name"`
			MaxPrice        float64  `json:"max_price"`
			Currency        string   `json:"currency"`
			Keywords        []string `json:"keywords"`
			Topics          []string `json:"topics"`
			ExcludeKeywords []string `json:"exclude_keywords"`
			RemoteOnly      bool     `json:"remote_only"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
			return
		}
		var (
			rule sentinel.WatchRule
			err  error
		)
		switch strings.ToLower(strings.TrimSpace(body.Kind)) {
		case sentinel.TypePrice:
			rule, err = wa.AddWatchPrice(body.Name, body.MaxPrice, body.Currency, body.Keywords, body.ExcludeKeywords)
		case "job", "jobs":
			rule, err = wa.AddWatchJobWithTopics(body.Name, body.Keywords, body.Topics, body.ExcludeKeywords, body.RemoteOnly)
		default:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "kind must be 'price' or 'job'"})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rule": rule})
	})

	mux.HandleFunc("DELETE /api/v1/watch/rules/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !verifyBearer(r.Header.Get("Authorization"), s.Cfg.APISecret) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or missing bearer token"})
			return
		}
		wa, ok := s.Sentinel.(sentinelWatchAPI)
		if !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "sentinel watchlist is disabled"})
			return
		}
		id, _ := url.PathUnescape(strings.TrimSpace(r.PathValue("id")))
		removed, err := wa.RemoveWatchRule(id)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": removed})
	})

	mux.HandleFunc("POST /api/v1/watch/sources", func(w http.ResponseWriter, r *http.Request) {
		if !verifyBearer(r.Header.Get("Authorization"), s.Cfg.APISecret) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or missing bearer token"})
			return
		}
		wa, ok := s.Sentinel.(sentinelWatchAPI)
		if !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "sentinel watchlist is disabled"})
			return
		}
		var body struct {
			Platform string `json:"platform"`
			Target   string `json:"target"`
			Name     string `json:"name"`
			Focus    string `json:"focus"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
			return
		}
		src, err := wa.AddWatchSourceWithFocus(body.Platform, body.Target, body.Name, body.Focus)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "source": src})
	})

	mux.HandleFunc("DELETE /api/v1/watch/sources/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !verifyBearer(r.Header.Get("Authorization"), s.Cfg.APISecret) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or missing bearer token"})
			return
		}
		wa, ok := s.Sentinel.(sentinelWatchAPI)
		if !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "sentinel watchlist is disabled"})
			return
		}
		id, _ := url.PathUnescape(strings.TrimSpace(r.PathValue("id")))
		removed, err := wa.RemoveWatchSource(id)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": removed})
	})

	mux.HandleFunc("POST /api/v1/watch/scan", func(w http.ResponseWriter, r *http.Request) {
		if !verifyBearer(r.Header.Get("Authorization"), s.Cfg.APISecret) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or missing bearer token"})
			return
		}
		wa, ok := s.Sentinel.(sentinelWatchAPI)
		if !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "sentinel watchlist is disabled"})
			return
		}
		notify := false
		if r.Body != nil {
			var opts struct {
				Notify bool `json:"notify"`
			}
			_ = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&opts)
			notify = opts.Notify
		}
		matches, scanned, err := wa.ScanWatchSources(r.Context(), notify)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"scanned": scanned,
			"matches": matches,
		})
	})

	// Inbound WhatsApp webhook (Evolution API v2 or generic provider)
	mux.HandleFunc("POST /webhooks/whatsapp", func(w http.ResponseWriter, r *http.Request) {
		if !s.Cfg.EnableWhatsApp || s.WhatsApp == nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "whatsapp channel is disabled"})
			return
		}
		if s.Cfg.WhatsAppWebhookSecret != "" {
			got := r.Header.Get("X-Webhook-Secret")
			if got == "" {
				got = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			}
			if !secureEquals(got, s.Cfg.WhatsAppWebhookSecret) {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid webhook secret"})
				return
			}
		}

		raw, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read request body"})
			return
		}

		// Passive silent Watchlist observation for WhatsApp groups (never replies in the group).
		if obs, ok := s.Sentinel.(sentinelObserver); ok {
			if parser, hasObs := s.WhatsApp.Provider.(whatsappObservedParser); hasObs {
				if gm, valid, parseErr := parser.ParseWebhookObserved(raw); parseErr == nil && valid && !gm.IsDM {
					go func(m whatsapp.GroupMessage) {
						obsCtx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
						defer cancel()
						obs.ObserveMessage(obsCtx, sentinel.ObservedMessage{
							ID:       m.ID,
							Platform: "whatsapp",
							SourceID: m.ChatID,
							Author:   m.Author,
							Text:     m.Text,
						}, true)
					}(gm)
				}
			}
		}

		msg, ok, err := s.WhatsApp.Provider.ParseWebhook(raw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid webhook payload"})
			return
		}
		if !ok {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ignored": true})
			return
		}

		res := s.Router.Handle(r.Context(), msg)
		if !res.Allowed {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ignored": true})
			return
		}
		if err := s.WhatsApp.Send(r.Context(), msg.ChatID, res.Text); err != nil {
			log.Printf("[whatsapp] send reply failed: %v", err)
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		for _, name := range res.OutboxFiles {
			data, mimeType, err := s.Router.DownloadOutboxFile(r.Context(), name)
			if err != nil {
				log.Printf("[whatsapp] outbox download %q failed: %v", name, err)
				continue
			}
			if err := s.Registry.SendFile(r.Context(), "whatsapp", msg.ChatID, channels.FileAttachment{
				Filename: name,
				MimeType: mimeType,
				Data:     data,
			}); err != nil {
				log.Printf("[whatsapp] outbox sendFile %q failed: %v", name, err)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": res.Path})
	})

	// Inbound Telegram webhook (when TELEGRAM_MODE=webhook)
	mux.HandleFunc("POST /webhooks/telegram", func(w http.ResponseWriter, r *http.Request) {
		if !s.Cfg.EnableTelegram || s.Telegram == nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "telegram channel is disabled"})
			return
		}
		if s.Cfg.TelegramWebhookSecret != "" {
			if !secureEquals(r.Header.Get("X-Telegram-Bot-Api-Secret-Token"), s.Cfg.TelegramWebhookSecret) {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid telegram secret token"})
				return
			}
		}
		var upd telegram.Update
		if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&upd); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid telegram update"})
			return
		}
		if err := s.Telegram.HandleUpdate(r.Context(), upd); err != nil {
			log.Printf("[telegram] webhook error: %v", err)
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	// Inbound GitHub webhook (active when ENABLE_DEVHUB=true)
	mux.HandleFunc("POST /webhooks/github", func(w http.ResponseWriter, r *http.Request) {
		if !s.Cfg.EnableDevHub {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "devhub is disabled (set ENABLE_DEVHUB=true)"})
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read request body"})
			return
		}
		if s.Cfg.DevHubWebhookSecret != "" {
			if !devhub.VerifySignature(s.Cfg.DevHubWebhookSecret, raw, r.Header.Get("X-Hub-Signature-256")) {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid github webhook signature"})
				return
			}
		}
		notif, ok, err := devhub.ParseWebhook(r.Header.Get("X-GitHub-Event"), raw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid github webhook payload"})
			return
		}
		if !ok {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ignored": true})
			return
		}
		sent := 0
		for _, entry := range s.Cfg.DevHubNotifyTargets {
			platform, recipient, valid := strings.Cut(strings.TrimSpace(entry), ":")
			platform = strings.TrimSpace(platform)
			recipient = strings.TrimSpace(recipient)
			if !valid || platform == "" || recipient == "" {
				continue
			}
			if err := s.Registry.Send(r.Context(), platform, recipient, notif.Text); err != nil {
				log.Printf("[devhub] notify %s:%s failed: %v", platform, recipient, err)
				continue
			}
			sent++
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "event": notif.Event, "sent": sent})
	})

	// Self-Improving Evolution Loop API (authenticated via AEGYS_API_SECRET)
	mux.HandleFunc("GET /api/v1/evolution/report", func(w http.ResponseWriter, r *http.Request) {
		if !verifyBearer(r.Header.Get("Authorization"), s.Cfg.APISecret) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or missing bearer token"})
			return
		}
		if s.Evolution == nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "evolution loop is disabled (set ENABLE_EVOLUTION=true)"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"report": s.Evolution.Report(r.Context()),
		})
	})

	mux.HandleFunc("POST /api/v1/evolution/consolidate", func(w http.ResponseWriter, r *http.Request) {
		if !verifyBearer(r.Header.Get("Authorization"), s.Cfg.APISecret) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or missing bearer token"})
			return
		}
		if s.Evolution == nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "evolution loop is disabled (set ENABLE_EVOLUTION=true)"})
			return
		}
		var body struct {
			Notify bool `json:"notify"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body)
		run, added, err := s.Evolution.Consolidate(r.Context(), body.Notify)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error(), "run": run})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"run":           run,
			"new_proposals": added,
		})
	})

	mux.HandleFunc("POST /api/v1/evolution/proposals/{id}/{action}", func(w http.ResponseWriter, r *http.Request) {
		if !verifyBearer(r.Header.Get("Authorization"), s.Cfg.APISecret) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or missing bearer token"})
			return
		}
		if s.Evolution == nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "evolution loop is disabled (set ENABLE_EVOLUTION=true)"})
			return
		}
		id := strings.TrimSpace(r.PathValue("id"))
		action := strings.ToLower(strings.TrimSpace(r.PathValue("action")))
		if id == "" || (action != "approve" && action != "reject") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "valid proposal id and action (approve|reject) are required"})
			return
		}
		msg, found, err := s.Evolution.DecideProposal(r.Context(), id, action == "approve")
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if !found {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "proposal not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": msg})
	})

	// Local Developer Simulator (active only when ENABLE_MOCK=true)
	mux.HandleFunc("POST /api/v1/dev/simulate", func(w http.ResponseWriter, r *http.Request) {
		if !s.Cfg.EnableMock {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "dev simulator disabled (set ENABLE_MOCK=true)"})
			return
		}
		var req struct {
			Platform string `json:"platform"`
			UserID   string `json:"user_id"`
			ChatID   string `json:"chat_id"`
			Text     string `json:"text"`
			IsDM     *bool  `json:"is_dm"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
			return
		}
		if req.Platform == "" {
			req.Platform = "mock"
		}
		if req.ChatID == "" {
			req.ChatID = "dev-chat"
		}
		isDM := true
		if req.IsDM != nil {
			isDM = *req.IsDM
		}

		res := s.Router.Handle(r.Context(), router.InboundMessage{
			Platform: req.Platform,
			UserID:   req.UserID,
			ChatID:   req.ChatID,
			Text:     req.Text,
			IsDM:     isDM,
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"allowed":   res.Allowed,
			"path":      res.Path,
			"role":      res.Role,
			"raw_text":  res.Text,
			"formatted": format.ForChannel(req.Platform, res.Text),
			"buttons":   res.Buttons,
		})
	})

	return mux
}

func verifyBearer(authHeader, secret string) bool {
	if strings.TrimSpace(secret) == "" {
		return false
	}
	const prefix = "Bearer "
	if !strings.HasPrefix(authHeader, prefix) {
		return false
	}
	return secureEquals(strings.TrimSpace(strings.TrimPrefix(authHeader, prefix)), strings.TrimSpace(secret))
}

func secureEquals(a, b string) bool {
	if len(a) != len(b) || len(a) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
