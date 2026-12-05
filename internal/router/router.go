package router

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AetherCore-Works/aegys-bot/internal/backend"
	"github.com/AetherCore-Works/aegys-bot/internal/disbox"
	"github.com/AetherCore-Works/aegys-bot/internal/homeassistant"
	"github.com/AetherCore-Works/aegys-bot/internal/rbac"
	"github.com/AetherCore-Works/aegys-bot/internal/sentinel"
	"github.com/AetherCore-Works/aegys-bot/internal/utcp"
)

// SentinelController exposes scheduled Sentinel monitoring pipelines to Fast-Path commands.
type SentinelController interface {
	ListJobs() []sentinel.JobStatus
	RunJob(ctx context.Context, jobID string, notify bool) (sentinel.RunResult, error)
	LatestBriefing(ctx context.Context, refresh bool) (sentinel.BriefingSnapshot, error)
	Health(ctx context.Context) (string, error)
}

// WatchController is an optional Sentinel extension for interactive Watchlist & passive group radar management.
type WatchController interface {
	AddWatchPrice(name string, maxPrice float64, currency string, keywords, exclude []string) (sentinel.WatchRule, error)
	AddWatchJob(name string, keywords, exclude []string, remoteOnly bool) (sentinel.WatchRule, error)
	AddWatchJobWithTopics(name string, keywords, topics, exclude []string, remoteOnly bool) (sentinel.WatchRule, error)
	RemoveWatchRule(id string) (bool, error)
	ListWatchRules() []sentinel.WatchRule
	AddWatchSource(platform, target, name string) (sentinel.WatchSource, error)
	AddWatchSourceWithFocus(platform, target, name, focus string) (sentinel.WatchSource, error)
	RemoveWatchSource(id string) (bool, error)
	ListWatchSources() []sentinel.WatchSource
	ListWhatsAppGroups(ctx context.Context) ([]sentinel.WatchedGroup, error)
	ScanWatchSources(ctx context.Context, notify bool) ([]sentinel.WatchMatch, int, error)
}

// DisboxClient abstracts the optional Disbox REST integration for Fast-Path commands.
type DisboxClient interface {
	Queue(ctx context.Context) ([]disbox.QueueItem, error)
	History(ctx context.Context, limit int) ([]disbox.HistoryItem, error)
	AddTorrent(ctx context.Context, magnet string) (string, error)
	Search(ctx context.Context, query, searchType string) ([]disbox.SearchResult, error)
}

// InboundMessage is the channel-agnostic message envelope passed to the Hybrid Router.
type InboundMessage struct {
	Platform  string
	UserID    string
	ChatID    string
	GuildID   string
	Text      string
	IsDM      bool
	Mentioned bool
}

// ActionButton describes an optional interactive button rendered by Telegram/Discord adapters.
type ActionButton struct {
	Label   string `json:"label"`
	Command string `json:"command"`
	Row     int    `json:"row,omitempty"`
}

type pendingAction struct {
	ID        string
	Platform  string
	UserID    string
	ChatID    string
	Kind      string
	Summary   string
	ExpiresAt time.Time
}

// Response is returned by the Router and formatted by each channel adapter.
type Response struct {
	Allowed     bool           `json:"allowed"`
	Path        string         `json:"path"` // "fast" | "ai" | "denied"
	Role        string         `json:"role"`
	Text        string         `json:"text"`
	Buttons     []ActionButton `json:"buttons,omitempty"`
	OutboxFiles []string       `json:"outbox_files,omitempty"`
}

// DevHubClient abstracts GitHub REST lookups for /gh Fast-Path commands.
type DevHubClient interface {
	GetPRSummary(ctx context.Context, owner, repo string, number int) (string, error)
	GetIssueSummary(ctx context.Context, owner, repo string, number int) (string, error)
}

// Router implements Aegys's Hybrid Routing architecture (Fast-Path vs AI-Path) with RBAC.
type Router struct {
	botName   string
	startedAt time.Time
	guard     *rbac.Guard
	ai        backend.AIBackend
	sentinel  SentinelController
	custom    map[string]CustomCommand

	mu       sync.RWMutex
	sessions map[string]string // "platform:chatID" -> conversationID
	pending  map[string]pendingAction
	store    *SessionStore
	devhub   DevHubClient
	disbox   DisboxClient
	utcp     *utcp.Registry
	haClient *homeassistant.Client
	haCat    *homeassistant.Catalog
}

// SetHomeAssistant attaches an optional Home Assistant client and entity catalog for /casa and /ha.
func (r *Router) SetHomeAssistant(c *homeassistant.Client, cat *homeassistant.Catalog) {
	r.mu.Lock()
	r.haClient = c
	r.haCat = cat
	r.mu.Unlock()
}

func (r *Router) getHomeAssistant() (*homeassistant.Client, *homeassistant.Catalog) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.haClient, r.haCat
}

// SetDevHub attaches an optional DevHub GitHub client for /gh commands.
func (r *Router) SetDevHub(c DevHubClient) {
	r.mu.Lock()
	r.devhub = c
	r.mu.Unlock()
}

// SetDisbox attaches an optional Disbox REST client for Fast-Path media commands.
func (r *Router) SetDisbox(c DisboxClient) {
	r.mu.Lock()
	r.disbox = c
	r.mu.Unlock()
}

// SetSentinel attaches an optional Sentinel intelligent monitoring engine to the Router.
func (r *Router) SetSentinel(s SentinelController) {
	r.sentinel = s
}

// SetUTCP attaches an optional generic UTCP registry for Fast-Path /utcp and AI-Path progressive discovery.
func (r *Router) SetUTCP(reg *utcp.Registry) {
	r.mu.Lock()
	r.utcp = reg
	r.mu.Unlock()
}

func (r *Router) getUTCP() *utcp.Registry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.utcp
}

// New creates a Hybrid Router backed by an RBAC Guard, an AI backend, and optional custom commands.
func New(botName string, guard *rbac.Guard, ai backend.AIBackend, custom []CustomCommand) *Router {
	if strings.TrimSpace(botName) == "" {
		botName = "Aegys"
	}
	cm := make(map[string]CustomCommand, len(custom))
	for _, c := range custom {
		name := strings.ToLower(strings.TrimSpace(c.Name))
		if name != "" {
			if !strings.HasPrefix(name, "/") {
				name = "/" + name
			}
			c.Name = name
			cm[name] = c
		}
	}
	return &Router{
		botName:   botName,
		startedAt: time.Now(),
		guard:     guard,
		ai:        ai,
		custom:    cm,
		sessions:  make(map[string]string),
		pending:   make(map[string]pendingAction),
	}
}

// Handle evaluates RBAC, dispatches Fast-Path deterministic commands, or routes AI-Path prompts.
func (r *Router) Handle(ctx context.Context, msg InboundMessage) Response {
	role := r.guard.RoleForMessage(msg.Platform, msg.UserID, msg.IsDM, msg.Mentioned)
	if role == rbac.RoleDenied {
		return Response{
			Allowed: false,
			Path:    "denied",
			Role:    role.String(),
			Text:    "Access denied. Your ID is not authorized for inbound commands on this channel.",
		}
	}

	text := strings.TrimSpace(msg.Text)
	if text == "" {
		if msg.Mentioned {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Oi! Sou o **%s**. Mande sua pergunta marcando meu nome ou digite `/help` para ver os comandos.", r.botName)}
		}
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Send a message or `/help` to list available commands."}
	}

	// Parse command prefix if present
	if strings.HasPrefix(text, "/") {
		fields := strings.Fields(text)
		cmd := strings.ToLower(fields[0])
		// Strip Telegram bot mention suffix (e.g. /status@aegys_core_bot)
		if before, _, ok := strings.Cut(cmd, "@"); ok {
			cmd = before
		}
		arg := strings.TrimSpace(strings.TrimPrefix(text, fields[0]))

		switch cmd {
		case "/start", "/help":
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: r.helpText(role)}
		case "/ping":
			uptime := time.Since(r.startedAt).Round(time.Second)
			return Response{
				Allowed: true,
				Path:    "fast",
				Role:    role.String(),
				Text:    fmt.Sprintf("**%s** is online (uptime: `%s`, backend: `%s`).", r.botName, uptime, r.ai.Name()),
			}
		case "/whoami":
			return Response{
				Allowed: true,
				Path:    "fast",
				Role:    role.String(),
				Text:    fmt.Sprintf("Platform: `%s`\nUser ID: `%s`\nRole: `%s`\nDM: `%v`", msg.Platform, msg.UserID, role.String(), msg.IsDM),
			}
		case "/reset", "/new":
			r.resetSession(msg.Platform, msg.ChatID)
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Conversation context reset. Your next message starts a fresh session."}
		case "/status":
			return r.handleStatus(ctx, role)
		case "/tasks":
			return r.handleTasks(ctx, role)
		case "/run":
			return r.handleRunTask(ctx, role, arg)
		case "/toggle":
			return r.handleToggleTask(ctx, role, arg)
		case "/tasklog":
			return r.handleTaskLog(ctx, role, arg)
		case "/newtask":
			return r.handleNewTask(ctx, role, arg)
		case "/wol":
			return r.handleWakeHost(ctx, msg, role)
		case "/confirm":
			return r.handleConfirm(ctx, msg, role, arg)
		case "/cancel":
			return r.handleCancel(msg, role, arg)
		case "/feedback":
			return r.handleFeedback(ctx, msg, role, arg)
		case "/evolution":
			return r.handleEvolution(ctx, role, arg)
		case "/sentinel":
			return r.handleSentinel(ctx, role, arg)
		case "/watch":
			return r.handleWatch(ctx, role, arg)
		case "/outbox":
			return r.handleOutbox(ctx, role, arg)
		case "/cockpit":
			return r.handleCockpit(ctx, role)
		case "/gh":
			return r.handleDevHub(ctx, role, arg)
		case "/fila":
			return r.handleDisboxQueue(ctx, role)
		case "/historico":
			return r.handleDisboxHistory(ctx, role, arg)
		case "/dl":
			return r.handleDisboxAddTorrent(ctx, role, arg)
		case "/buscar":
			return r.handleDisboxSearch(ctx, role, arg)
		case "/utcp":
			return r.handleUTCP(ctx, role, arg)
		case "/casa", "/ha":
			return r.handleHomeAssistant(ctx, msg, role, arg)
		case "/ask":
			if arg == "" {
				return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/ask <your prompt>`"}
			}
			return r.handleAI(ctx, msg, role, arg)
		default:
			if customCmd, ok := r.custom[cmd]; ok {
				if customCmd.AdminOnly && !rbac.CanExecute(role, rbac.RoleAdmin) {
					return r.adminRequired(role, cmd)
				}
				prompt := strings.ReplaceAll(customCmd.PromptTemplate, "{{input}}", arg)
				return r.handleAI(ctx, msg, role, strings.TrimSpace(prompt))
			}
			return Response{
				Allowed: true,
				Path:    "fast",
				Role:    role.String(),
				Text:    fmt.Sprintf("Unknown command `%s`. Type `/help` to view available commands.", cmd),
			}
		}
	}

	// Check natural-language watch/monitor requests on Discord (e.g. "no servidor X no chat Y procure por Z pelo preco 3800 me informe aqui")
	if resp, handled := r.tryHandleNaturalWatch(ctx, msg, role, text); handled {
		return resp
	}

	// Free text routes directly to AI-Path
	return r.handleAI(ctx, msg, role, text)
}

func (r *Router) handleStatus(ctx context.Context, role rbac.Role) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/status")
	}
	sentinelLine := ""
	if r.sentinel != nil {
		if sh, err := r.sentinel.Health(ctx); err == nil {
			sentinelLine = "\n- **Sentinel:** " + sh
		} else {
			sentinelLine = fmt.Sprintf("\n- **Sentinel:** degraded — `%v`", err)
		}
	}
	health, err := r.ai.Health(ctx)
	if err != nil {
		return Response{
			Allowed: true,
			Path:    "fast",
			Role:    role.String(),
			Text:    fmt.Sprintf("## %s Status\n- **Bot:** online (`%s`)\n- **Backend (`%s`):** degraded — `%v`%s", r.botName, time.Since(r.startedAt).Round(time.Second), r.ai.Name(), err, sentinelLine),
		}
	}
	return Response{
		Allowed: true,
		Path:    "fast",
		Role:    role.String(),
		Text:    fmt.Sprintf("## %s Status\n- **Bot:** online (`%s`)\n- **Backend:** %s%s", r.botName, time.Since(r.startedAt).Round(time.Second), health, sentinelLine),
	}
}

func (r *Router) handleTasks(ctx context.Context, role rbac.Role) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/tasks")
	}
	ops, ok := r.ai.(backend.OpsBackend)
	if !ok {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Backend `%s` does not expose scheduled tasks.", r.ai.Name())}
	}
	tasks, err := ops.ListTasks(ctx)
	if err != nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Failed to list tasks: %v", err)}
	}
	if len(tasks) == 0 {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "No scheduled tasks configured on the backend."}
	}

	var b strings.Builder
	b.WriteString("## Scheduled Tasks\n")
	buttons := make([]ActionButton, 0, min(len(tasks), 4)*3)
	for i, t := range tasks {
		state := "paused"
		if t.Enabled {
			state = "active"
		}
		extra := state
		if t.LastStatus != "" {
			extra += ", last: `" + t.LastStatus + "`"
		}
		b.WriteString(fmt.Sprintf("- `%s` — **%s** (`%s`, %s)\n", t.ID, t.Name, t.Schedule, extra))
		if i < 4 {
			row := i + 1
			toggleLabel := "▶ Ativar"
			toggleCmd := "/toggle " + t.ID + " on"
			if t.Enabled {
				toggleLabel = "⏸ Pausar"
				toggleCmd = "/toggle " + t.ID + " off"
			}
			buttons = append(buttons,
				ActionButton{Label: "▶ Rodar", Command: "/run " + t.ID, Row: row},
				ActionButton{Label: toggleLabel, Command: toggleCmd, Row: row},
				ActionButton{Label: "📄 Log", Command: "/tasklog " + t.ID, Row: row},
			)
		}
	}
	return Response{Allowed: true, Path: "fast", Role: role.String(), Text: strings.TrimSpace(b.String()), Buttons: buttons}
}

func (r *Router) handleToggleTask(ctx context.Context, role rbac.Role, arg string) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/toggle")
	}
	fields := strings.Fields(strings.TrimSpace(arg))
	if len(fields) != 2 {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/toggle <task-id> <on|off>`"}
	}
	var enabled bool
	switch strings.ToLower(fields[1]) {
	case "on", "enable", "true", "1":
		enabled = true
	case "off", "pause", "disable", "false", "0":
		enabled = false
	default:
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/toggle <task-id> <on|off>`"}
	}
	tm, ok := r.ai.(backend.TaskManagerBackend)
	if !ok {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Backend `%s` does not support toggling tasks.", r.ai.Name())}
	}
	msg, err := tm.ToggleTask(ctx, fields[0], enabled)
	if err != nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Task toggle failed: %v", err)}
	}
	return Response{Allowed: true, Path: "fast", Role: role.String(), Text: msg}
}

func (r *Router) handleTaskLog(ctx context.Context, role rbac.Role, arg string) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/tasklog")
	}
	taskID := strings.TrimSpace(arg)
	if taskID == "" {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/tasklog <task-id>`"}
	}
	ops, ok := r.ai.(backend.OpsBackend)
	if !ok {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Backend `%s` does not expose task logs.", r.ai.Name())}
	}
	tasks, err := ops.ListTasks(ctx)
	if err != nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Failed to load task log: %v", err)}
	}
	for _, t := range tasks {
		if t.ID != taskID {
			continue
		}
		state := "paused"
		if t.Enabled {
			state = "active"
		}
		var b strings.Builder
		b.WriteString(fmt.Sprintf("**Task `%s` — %s**\n", t.ID, t.Name))
		b.WriteString(fmt.Sprintf("- Schedule: `%s` (%s)\n", t.Schedule, state))
		if t.LastStatus != "" {
			b.WriteString(fmt.Sprintf("- Last Status: `%s`\n", t.LastStatus))
		}
		if t.LastRunAt != "" {
			b.WriteString(fmt.Sprintf("- Last Run: `%s`\n", t.LastRunAt))
		}
		if t.NextRunAt != "" {
			b.WriteString(fmt.Sprintf("- Next Run: `%s`\n", t.NextRunAt))
		}
		if strings.TrimSpace(t.LastSummary) != "" {
			b.WriteString(fmt.Sprintf("- Summary: %s\n", strings.TrimSpace(t.LastSummary)))
		} else {
			b.WriteString("- Summary: *(no run summary yet)*\n")
		}
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: strings.TrimSpace(b.String())}
	}
	return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Task `%s` not found.", taskID)}
}

func (r *Router) handleNewTask(ctx context.Context, role rbac.Role, arg string) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/newtask")
	}
	cronExpr, prompt, ok := parseNewTaskSpec(arg)
	if !ok {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/newtask <5-field-cron> | <prompt>` (e.g. `/newtask 0 8 * * * | Morning briefing`)"}
	}
	tm, ok := r.ai.(backend.TaskManagerBackend)
	if !ok {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Backend `%s` does not support creating tasks.", r.ai.Name())}
	}
	created, err := tm.CreateTask(ctx, cronExpr, prompt)
	if err != nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Failed to create task: %v", err)}
	}
	return Response{
		Allowed: true,
		Path:    "fast",
		Role:    role.String(),
		Text:    fmt.Sprintf("Task `%s` (**%s**) created with schedule `%s`.", created.ID, created.Name, created.Schedule),
	}
}

func parseNewTaskSpec(raw string) (cronExpr, prompt string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", false
	}
	if left, right, hasPipe := strings.Cut(trimmed, "|"); hasPipe {
		cronFields := strings.Fields(strings.TrimSpace(left))
		p := strings.TrimSpace(right)
		if len(cronFields) != 5 || p == "" {
			return "", "", false
		}
		return strings.Join(cronFields, " "), p, true
	}
	fields := strings.Fields(trimmed)
	if len(fields) < 6 {
		return "", "", false
	}
	return strings.Join(fields[:5], " "), strings.Join(fields[5:], " "), true
}

func (r *Router) handleRunTask(ctx context.Context, role rbac.Role, taskID string) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/run")
	}
	if taskID == "" {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/run <task-id>` (see `/tasks`)."}
	}
	ops, ok := r.ai.(backend.OpsBackend)
	if !ok {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Backend `%s` does not support remote task execution.", r.ai.Name())}
	}
	msg, err := ops.RunTask(ctx, taskID)
	if err != nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Task trigger failed: %v", err)}
	}
	return Response{Allowed: true, Path: "fast", Role: role.String(), Text: msg}
}

func (r *Router) handleWakeHost(_ context.Context, msg InboundMessage, role rbac.Role) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/wol")
	}
	if _, ok := r.ai.(backend.OpsBackend); !ok {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Backend `%s` does not support Wake-on-LAN.", r.ai.Name())}
	}
	act := r.createPendingAction(msg, "wol", "Send Wake-on-LAN magic packet to target host")
	return Response{
		Allowed: true,
		Path:    "fast",
		Role:    role.String(),
		Text:    fmt.Sprintf("**Confirm Action (`%s`)**\n%s\nExpires in 5 minutes.", act.ID, act.Summary),
		Buttons: []ActionButton{
			{Label: "✅ Aprovar", Command: "/confirm " + act.ID, Row: 1},
			{Label: "❌ Cancelar", Command: "/cancel " + act.ID, Row: 1},
		},
	}
}

func (r *Router) createPendingAction(msg InboundMessage, kind, summary string) pendingAction {
	var raw [3]byte
	_, _ = rand.Read(raw[:])
	id := hex.EncodeToString(raw[:])
	now := time.Now()
	act := pendingAction{
		ID:        id,
		Platform:  strings.ToLower(strings.TrimSpace(msg.Platform)),
		UserID:    strings.TrimSpace(msg.UserID),
		ChatID:    strings.TrimSpace(msg.ChatID),
		Kind:      kind,
		Summary:   summary,
		ExpiresAt: now.Add(5 * time.Minute),
	}
	r.mu.Lock()
	for k, v := range r.pending {
		if now.After(v.ExpiresAt) {
			delete(r.pending, k)
		}
	}
	r.pending[id] = act
	r.mu.Unlock()
	return act
}

func (r *Router) popPendingAction(msg InboundMessage, id string) (pendingAction, string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return pendingAction{}, "Missing confirmation ID."
	}
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	act, ok := r.pending[id]
	if !ok {
		return pendingAction{}, fmt.Sprintf("Pending action `%s` not found or already resolved.", id)
	}
	if now.After(act.ExpiresAt) {
		delete(r.pending, id)
		return pendingAction{}, fmt.Sprintf("Pending action `%s` expired.", id)
	}
	if act.Platform != strings.ToLower(strings.TrimSpace(msg.Platform)) || act.UserID != strings.TrimSpace(msg.UserID) {
		return pendingAction{}, "Only the requester can confirm or cancel this action."
	}
	delete(r.pending, id)
	return act, ""
}

func (r *Router) handleConfirm(ctx context.Context, msg InboundMessage, role rbac.Role, arg string) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/confirm")
	}
	act, errMsg := r.popPendingAction(msg, arg)
	if errMsg != "" {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: errMsg}
	}
	switch act.Kind {
	case "wol":
		ops, ok := r.ai.(backend.OpsBackend)
		if !ok {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Backend `%s` does not support Wake-on-LAN.", r.ai.Name())}
		}
		out, err := ops.WakeHost(ctx)
		if err != nil {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Wake-on-LAN failed: %v", err)}
		}
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: out}
	default:
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Unknown pending action kind `%s`.", act.Kind)}
	}
}

func (r *Router) handleCancel(msg InboundMessage, role rbac.Role, arg string) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/cancel")
	}
	_, errMsg := r.popPendingAction(msg, arg)
	if errMsg != "" {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: errMsg}
	}
	return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Action cancelled."}
}

func (r *Router) handleAI(ctx context.Context, msg InboundMessage, role rbac.Role, prompt string) Response {
	convID := r.getSession(msg.Platform, msg.ChatID)
	var outboxFiles []string
	seenOutbox := make(map[string]struct{})
	askOnce := func(c context.Context, p string) (string, error) {
		res, err := r.ai.Ask(c, backend.AskRequest{
			Platform:       msg.Platform,
			UserID:         msg.UserID,
			ChatID:         msg.ChatID,
			ConversationID: convID,
			Prompt:         p,
		})
		if err != nil {
			return "", err
		}
		if res.ConversationID != "" {
			convID = res.ConversationID
			r.setSession(msg.Platform, msg.ChatID, res.ConversationID)
		}
		for _, f := range res.OutboxFiles {
			if _, ok := seenOutbox[f]; !ok {
				seenOutbox[f] = struct{}{}
				outboxFiles = append(outboxFiles, f)
			}
		}
		return res.Reply, nil
	}

	var reply string
	if reg := r.getUTCP(); reg != nil && reg.ActiveToolCount() > 0 && rbac.CanExecute(role, rbac.RoleAdmin) {
		var err error
		reply, err = reg.RunProgressiveLoop(ctx, prompt, askOnce, 4)
		if err != nil {
			return Response{Allowed: true, Path: "ai", Role: role.String(), Text: fmt.Sprintf("AI backend error: %v", err)}
		}
	} else {
		res, err := r.ai.Ask(ctx, backend.AskRequest{
			Platform:       msg.Platform,
			UserID:         msg.UserID,
			ChatID:         msg.ChatID,
			ConversationID: convID,
			Prompt:         prompt,
		})
		if err != nil {
			return Response{Allowed: true, Path: "ai", Role: role.String(), Text: fmt.Sprintf("AI backend error: %v", err)}
		}
		if res.ConversationID != "" {
			r.setSession(msg.Platform, msg.ChatID, res.ConversationID)
		}
		reply = res.Reply
		outboxFiles = res.OutboxFiles
	}

	reply = strings.TrimSpace(reply)
	if reply == "" {
		reply = "(empty response from AI backend)"
	}
	return Response{
		Allowed:     true,
		Path:        "ai",
		Role:        role.String(),
		Text:        reply,
		OutboxFiles: outboxFiles,
	}
}

// IsAllowed checks RBAC authorization without invoking any backend or mutating sessions.
// DownloadOutboxFile fetches an attachment from an OutboxBackend.
func (r *Router) DownloadOutboxFile(ctx context.Context, filename string) ([]byte, string, error) {
	ob, ok := r.ai.(backend.OutboxBackend)
	if !ok {
		return nil, "", fmt.Errorf("backend `%s` does not support outbox downloads", r.ai.Name())
	}
	return ob.DownloadOutboxFile(ctx, filename)
}

func (r *Router) handleOutbox(ctx context.Context, role rbac.Role, arg string) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/outbox")
	}
	ob, ok := r.ai.(backend.OutboxBackend)
	if !ok {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Outbox is not supported by backend `%s`.", r.ai.Name())}
	}

	filename := strings.TrimSpace(arg)
	if filename != "" {
		clean := filepath.Base(filename)
		if clean == "." || clean == ".." || clean != filename || strings.ContainsAny(filename, `/\`) {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Invalid outbox filename `%s`.", filename)}
		}
		return Response{
			Allowed:     true,
			Path:        "fast",
			Role:        role.String(),
			Text:        fmt.Sprintf("Sending outbox file `%s`...", clean),
			OutboxFiles: []string{clean},
		}
	}

	files, err := ob.ListOutbox(ctx)
	if err != nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Failed to list outbox: %v", err)}
	}
	if len(files) == 0 {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Outbox is empty."}
	}

	var b strings.Builder
	b.WriteString("**Outbox Files**\n")
	buttons := make([]ActionButton, 0, min(len(files), 6))
	for i, f := range files {
		b.WriteString(fmt.Sprintf("- `%s` (%s)\n", f.Name, formatBytes(f.Size)))
		if i < 6 {
			buttons = append(buttons, ActionButton{
				Label:   "📎 " + f.Name,
				Command: "/outbox " + f.Name,
			})
		}
	}
	return Response{Allowed: true, Path: "fast", Role: role.String(), Text: strings.TrimSpace(b.String()), Buttons: buttons}
}

func (r *Router) handleCockpit(ctx context.Context, role rbac.Role) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/cockpit")
	}
	cb, ok := r.ai.(backend.CockpitBackend)
	if !ok {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Cockpit is not supported by backend `%s`.", r.ai.Name())}
	}
	ov, err := cb.CockpitOverview(ctx)
	if err != nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Cockpit unavailable: %v", err)}
	}

	var b strings.Builder
	b.WriteString("**Host Cockpit Overview**\n")
	if host, ok := ov["host"].(string); ok && host != "" {
		b.WriteString(fmt.Sprintf("- Host: `%s`\n", host))
	}
	if cpu, ok := asFloat(ov["cpu_pct"]); ok {
		b.WriteString(fmt.Sprintf("- CPU: `%.1f%%`\n", cpu))
	}
	if ramUsed, okU := asFloat(ov["ram_used_mb"]); okU {
		if ramTotal, okT := asFloat(ov["ram_total_mb"]); okT && ramTotal > 0 {
			b.WriteString(fmt.Sprintf("- RAM: `%.0f / %.0f MB`\n", ramUsed, ramTotal))
		}
	}
	if gpuTemp, ok := asFloat(ov["gpu_temp_c"]); ok {
		line := fmt.Sprintf("- GPU: `%.0f°C`", gpuTemp)
		if vramUsed, okU := asFloat(ov["vram_used_mb"]); okU {
			if vramTotal, okT := asFloat(ov["vram_total_mb"]); okT && vramTotal > 0 {
				line += fmt.Sprintf(" (VRAM `%.0f / %.0f MB`)", vramUsed, vramTotal)
			}
		}
		b.WriteString(line + "\n")
	}
	if avail, ok := ov["docker_available"].(bool); ok {
		if !avail {
			b.WriteString("- Docker: `unavailable`\n")
		} else if containers, okC := ov["containers"].([]any); okC {
			b.WriteString(fmt.Sprintf("- Docker Containers: `%d`\n", len(containers)))
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "**Host Cockpit Overview**" {
		out += "\n- Status: `online` (no telemetry fields reported)"
	}
	return Response{Allowed: true, Path: "fast", Role: role.String(), Text: out}
}

func asFloat(v any) (float64, bool) {
	n, ok := v.(float64)
	return n, ok
}

func formatBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func (r *Router) handleDevHub(ctx context.Context, role rbac.Role, arg string) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/gh")
	}
	r.mu.RLock()
	dh := r.devhub
	r.mu.RUnlock()
	if dh == nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "DevHub is not enabled (`ENABLE_DEVHUB=true`)."}
	}
	fields := strings.Fields(strings.TrimSpace(arg))
	if len(fields) != 3 {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/gh <pr|issue> <owner/repo> <number>`"}
	}
	kind := strings.ToLower(fields[0])
	owner, repo, ok := strings.Cut(fields[1], "/")
	if !ok || owner == "" || repo == "" {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Invalid repository format. Use `owner/repo`."}
	}
	num, err := strconv.Atoi(fields[2])
	if err != nil || num <= 0 {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Invalid PR/issue number."}
	}
	var out string
	switch kind {
	case "pr", "pull":
		out, err = dh.GetPRSummary(ctx, owner, repo, num)
	case "issue":
		out, err = dh.GetIssueSummary(ctx, owner, repo, num)
	default:
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/gh <pr|issue> <owner/repo> <number>`"}
	}
	if err != nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("GitHub lookup failed: %v", err)}
	}
	return Response{Allowed: true, Path: "fast", Role: role.String(), Text: out}
}

func (r *Router) getDisbox() DisboxClient {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.disbox
}

func (r *Router) handleDisboxQueue(ctx context.Context, role rbac.Role) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/fila")
	}
	dc := r.getDisbox()
	if dc == nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Disbox integration is not configured (`DISBOX_URL`)."}
	}
	items, err := dc.Queue(ctx)
	if err != nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Disbox queue error: %v", err)}
	}
	if len(items) == 0 {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Disbox queue is empty."}
	}
	var b strings.Builder
	b.WriteString("**Disbox Active Queue**\n")
	for _, it := range items {
		line := fmt.Sprintf("- **%s** (`%s` · `%.0f%%`", it.Name, it.Status, it.Progress)
		if it.Speed != "" {
			line += " · `" + it.Speed + "`"
		}
		b.WriteString(line + ")\n")
	}
	return Response{Allowed: true, Path: "fast", Role: role.String(), Text: strings.TrimSpace(b.String())}
}

func (r *Router) handleDisboxHistory(ctx context.Context, role rbac.Role, arg string) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/historico")
	}
	dc := r.getDisbox()
	if dc == nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Disbox integration is not configured (`DISBOX_URL`)."}
	}
	limit := 8
	if s := strings.TrimSpace(arg); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			limit = min(n, 20)
		}
	}
	items, err := dc.History(ctx, limit)
	if err != nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Disbox history error: %v", err)}
	}
	if len(items) == 0 {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Disbox history is empty."}
	}
	var b strings.Builder
	b.WriteString("**Disbox Recent History**\n")
	for _, it := range items {
		meta := it.Status
		if it.SizeHuman != "" {
			meta += ", " + it.SizeHuman
		}
		b.WriteString(fmt.Sprintf("- **%s** (`%s`)\n", it.Name, meta))
	}
	return Response{Allowed: true, Path: "fast", Role: role.String(), Text: strings.TrimSpace(b.String())}
}

func (r *Router) handleDisboxAddTorrent(ctx context.Context, role rbac.Role, arg string) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/dl")
	}
	dc := r.getDisbox()
	if dc == nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Disbox integration is not configured (`DISBOX_URL`)."}
	}
	magnet := strings.TrimSpace(arg)
	if magnet == "" {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/dl <magnet-link>`"}
	}
	msg, err := dc.AddTorrent(ctx, magnet)
	if err != nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Disbox download error: %v", err)}
	}
	return Response{Allowed: true, Path: "fast", Role: role.String(), Text: msg}
}

func (r *Router) handleDisboxSearch(ctx context.Context, role rbac.Role, arg string) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/buscar")
	}
	dc := r.getDisbox()
	if dc == nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Disbox integration is not configured (`DISBOX_URL`)."}
	}
	query := strings.TrimSpace(arg)
	if query == "" {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/buscar <term>`"}
	}
	results, err := dc.Search(ctx, query, "")
	if err != nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Disbox search error: %v", err)}
	}
	if len(results) == 0 {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("No Disbox results for `%s`.", query)}
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("**Disbox Search: `%s`**\n", query))
	for i, res := range results {
		if i >= 8 {
			break
		}
		name := res.Title
		if name == "" {
			name = res.Name
		}
		var extras []string
		if res.Year != "" {
			extras = append(extras, res.Year)
		}
		if res.Quality != "" {
			extras = append(extras, res.Quality)
		}
		if res.Size != "" {
			extras = append(extras, res.Size)
		}
		if len(extras) > 0 {
			b.WriteString(fmt.Sprintf("- **%s** (%s)\n", name, strings.Join(extras, " · ")))
		} else {
			b.WriteString(fmt.Sprintf("- **%s**\n", name))
		}
	}
	return Response{Allowed: true, Path: "fast", Role: role.String(), Text: strings.TrimSpace(b.String())}
}

func (r *Router) handleUTCP(ctx context.Context, role rbac.Role, arg string) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/utcp")
	}
	reg := r.getUTCP()
	if reg == nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "UTCP runtime is disabled (`ENABLE_UTCP=true`)."}
	}
	trimmed := strings.TrimSpace(arg)
	if trimmed == "" {
		manuals := reg.Manuals()
		if len(manuals) == 0 {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "No UTCP manuals found."}
		}
		var b strings.Builder
		b.WriteString(fmt.Sprintf("**UTCP Manuals** (%d active tools):\n", reg.ActiveToolCount()))
		for _, m := range manuals {
			state := "unconfigured"
			if m.Configured {
				state = "active"
			}
			b.WriteString(fmt.Sprintf("- `%s` (%s, %d tools) — %s\n", m.Name, state, m.ToolCount, m.Description))
		}
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: strings.TrimSpace(b.String())}
	}

	sub, rest, _ := strings.Cut(trimmed, " ")
	rest = strings.TrimSpace(rest)
	switch strings.ToLower(sub) {
	case "describe":
		if rest == "" {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/utcp describe <tool_name>`"}
		}
		schema, err := reg.DescribeTool(rest)
		if err != nil {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("UTCP describe error: %v", err)}
		}
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "```json\n" + schema + "\n```"}
	case "call":
		if rest == "" {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/utcp call <tool_name> [json_args]`"}
		}
		toolName, rawArgs, _ := strings.Cut(rest, " ")
		rawArgs = strings.TrimSpace(rawArgs)
		var args map[string]any
		if rawArgs != "" {
			if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
				return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Invalid JSON args: %v", err)}
			}
		}
		out, err := reg.Call(ctx, toolName, args)
		if err != nil {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("UTCP call error: %v", err)}
		}
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: out}
	default:
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/utcp` | `/utcp describe <tool>` | `/utcp call <tool> [json_args]`"}
	}
}

func (r *Router) handleHomeAssistant(ctx context.Context, msg InboundMessage, role rbac.Role, arg string) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/casa")
	}
	client, cat := r.getHomeAssistant()
	if client == nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Home Assistant is not configured (`HOMEASSISTANT_URL`)."}
	}
	trimmed := strings.TrimSpace(arg)
	if trimmed == "" || strings.EqualFold(trimmed, "list") || strings.EqualFold(trimmed, "listar") {
		summary := cat.CompactSummary()
		if summary == "" {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "No Home Assistant entities configured in catalog."}
		}
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "**Home Assistant Entities:**\n" + summary}
	}

	sender := msg.Platform + ":" + msg.UserID
	intent, ok := homeassistant.ParseFast(trimmed, sender, cat)
	path := "fast"
	if !ok {
		path = "ai"
		askFn := func(c context.Context, p string) (string, error) {
			res, err := r.ai.Ask(c, backend.AskRequest{
				Platform: msg.Platform,
				UserID:   msg.UserID,
				ChatID:   msg.ChatID,
				Prompt:   p,
			})
			if err != nil {
				return "", err
			}
			return res.Reply, nil
		}
		var err error
		intent, err = homeassistant.ParseWithAI(ctx, trimmed, sender, cat, askFn)
		if err != nil {
			return Response{Allowed: true, Path: path, Role: role.String(), Text: fmt.Sprintf("Could not understand IoT command: %v", err)}
		}
	}

	out, err := homeassistant.ExecuteIntent(ctx, client, cat, intent)
	if err != nil {
		return Response{Allowed: true, Path: path, Role: role.String(), Text: fmt.Sprintf("Home Assistant error: %v", err)}
	}
	return Response{Allowed: true, Path: path, Role: role.String(), Text: out}
}

func (r *Router) IsAllowed(platform, userID string, isDM bool) bool {
	return r.guard.RoleFor(platform, userID, isDM) != rbac.RoleDenied
}

// IsAllowedMessage checks RBAC authorization including explicit @mention or slash-command invocations in groups.
func (r *Router) IsAllowedMessage(platform, userID string, isDM, mentioned bool) bool {
	return r.guard.RoleForMessage(platform, userID, isDM, mentioned) != rbac.RoleDenied
}

func (r *Router) adminRequired(role rbac.Role, cmd string) Response {
	return Response{
		Allowed: true,
		Path:    "denied",
		Role:    role.String(),
		Text:    fmt.Sprintf("Command `%s` requires the `admin` role.", cmd),
	}
}

func (r *Router) handleFeedback(ctx context.Context, msg InboundMessage, role rbac.Role, arg string) Response {
	evo, ok := r.ai.(backend.EvolutionBackend)
	if !ok {
		return Response{
			Allowed: true,
			Path:    "fast",
			Role:    role.String(),
			Text:    fmt.Sprintf("Active backend `%s` does not support evolution feedback.", r.ai.Name()),
		}
	}
	raw := strings.TrimSpace(arg)
	if raw == "" {
		return Response{
			Allowed: true,
			Path:    "fast",
			Role:    role.String(),
			Text:    "Usage: `/feedback up|down|<correction text>`",
		}
	}
	rating := ""
	correction := ""
	switch strings.ToLower(raw) {
	case "up", "+1", "👍":
		rating = "up"
	case "down", "-1", "👎":
		rating = "down"
	default:
		correction = raw
	}
	convID := r.getSession(msg.Platform, msg.ChatID)
	kind, err := evo.SubmitFeedback(ctx, convID, rating, correction)
	if err != nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Failed to submit feedback: `%v`", err)}
	}
	return Response{
		Allowed: true,
		Path:    "fast",
		Role:    role.String(),
		Text:    fmt.Sprintf("Feedback recorded (`%s`).", kind),
	}
}

func (r *Router) handleEvolution(ctx context.Context, role rbac.Role, arg string) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/evolution")
	}
	evo, ok := r.ai.(backend.EvolutionBackend)
	if !ok {
		return Response{
			Allowed: true,
			Path:    "fast",
			Role:    role.String(),
			Text:    fmt.Sprintf("Active backend `%s` does not support the evolution loop.", r.ai.Name()),
		}
	}

	fields := strings.Fields(strings.TrimSpace(arg))
	if len(fields) >= 2 {
		sub := strings.ToLower(fields[0])
		id := strings.TrimSpace(fields[1])
		if sub == "approve" || sub == "reject" {
			msg, err := evo.DecideProposal(ctx, id, sub == "approve")
			if err != nil {
				return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Evolution action failed: `%v`", err)}
			}
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: msg}
		}
	}

	report, err := evo.EvolutionReport(ctx)
	if err != nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Failed to fetch evolution report: `%v`", err)}
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("## Evolution Loop (enabled: `%v`, pending: `%d`)\n", report.Enabled, report.PendingCount))
	shown := 0
	for _, p := range report.Proposals {
		if !strings.EqualFold(p.Status, "pending") {
			continue
		}
		b.WriteString(fmt.Sprintf("- `%s` [%s]: %s\n", p.ID, p.Kind, p.Title))
		shown++
		if shown >= 10 {
			break
		}
	}
	if shown == 0 {
		b.WriteString("_No pending proposals._")
	} else {
		b.WriteString("\nUse `/evolution approve <id>` or `/evolution reject <id>`.")
	}
	return Response{Allowed: true, Path: "fast", Role: role.String(), Text: strings.TrimSpace(b.String())}
}

func (r *Router) handleSentinel(ctx context.Context, role rbac.Role, arg string) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/sentinel")
	}
	if r.sentinel == nil {
		return Response{
			Allowed: true,
			Path:    "fast",
			Role:    role.String(),
			Text:    "Sentinel monitoring is disabled. Set `ENABLE_SENTINEL=true` and configure `SENTINEL_CONFIG_FILE`.",
		}
	}

	fields := strings.Fields(strings.TrimSpace(arg))
	sub := "list"
	if len(fields) > 0 {
		sub = strings.ToLower(fields[0])
	}

	switch sub {
	case "status":
		health, err := r.sentinel.Health(ctx)
		if err != nil {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Sentinel status error: `%v`", err)}
		}
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "## Sentinel Status\n- " + health}

	case "briefing":
		refresh := len(fields) > 1 && (strings.EqualFold(fields[1], "now") || strings.EqualFold(fields[1], "refresh"))
		snap, err := r.sentinel.LatestBriefing(ctx, refresh)
		if err != nil {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Sentinel briefing failed: `%v`", err)}
		}
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: snap.Text}

	case "run":
		if len(fields) < 2 {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/sentinel run <job-id> [notify]`"}
		}
		jobID := fields[1]
		notify := len(fields) >= 3 && strings.EqualFold(fields[2], "notify")
		res, err := r.sentinel.RunJob(ctx, jobID, notify)
		if err != nil {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Sentinel job `%s` failed: `%v`", jobID, err)}
		}
		text := res.Summary
		if len(res.DeliveredTo) > 0 {
			text += fmt.Sprintf("\n\n_Delivered to: `%s`_", strings.Join(res.DeliveredTo, "`, `"))
		}
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: text}

	case "list":
		jobs := r.sentinel.ListJobs()
		if len(jobs) == 0 {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "No Sentinel pipelines configured."}
		}
		var b strings.Builder
		b.WriteString("## Sentinel Pipelines\n")
		buttons := make([]ActionButton, 0, len(jobs))
		for _, j := range jobs {
			state := "paused"
			if j.Enabled {
				state = "active"
			}
			line := fmt.Sprintf("- `%s` [%s] — **%s** (`%s`, %s, last: `%s`)",
				j.ID, j.Type, j.Name, j.Schedule, state, j.LastStatus)
			if j.NextRunAt != nil {
				line += fmt.Sprintf(" — next `%s`", j.NextRunAt.Format("15:04"))
			}
			b.WriteString(line + "\n")
			buttons = append(buttons, ActionButton{
				Label:   "Run " + j.ID,
				Command: "/sentinel run " + j.ID,
			})
		}
		b.WriteString("\nUse `/sentinel run <id>`, `/sentinel status`, or `/sentinel briefing [now]`.")
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: strings.TrimSpace(b.String()), Buttons: buttons}

	default:
		return Response{
			Allowed: true,
			Path:    "fast",
			Role:    role.String(),
			Text:    "Usage: `/sentinel [list | status | run <job-id> [notify] | briefing [now]]`",
		}
	}
}

func (r *Router) handleWatch(ctx context.Context, role rbac.Role, arg string) Response {
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/watch")
	}
	if r.sentinel == nil {
		return Response{
			Allowed: true,
			Path:    "fast",
			Role:    role.String(),
			Text:    "Sentinel monitoring is disabled. Set `ENABLE_SENTINEL=true` in `.env`.",
		}
	}
	w, ok := r.sentinel.(WatchController)
	if !ok {
		return Response{
			Allowed: true,
			Path:    "fast",
			Role:    role.String(),
			Text:    "Active Sentinel engine does not expose Watchlist management.",
		}
	}

	tokens := splitQuotedArgs(arg)
	sub := "list"
	if len(tokens) > 0 {
		sub = strings.ToLower(tokens[0])
	}

	switch sub {
	case "list":
		rules := w.ListWatchRules()
		sources := w.ListWatchSources()
		var b strings.Builder
		b.WriteString("## Watchlist & Passive Group Radar\n")
		if len(rules) == 0 {
			b.WriteString("\n**Rules:** _none yet._\n")
			b.WriteString("- Add product: `/watch price \"RTX 4070 Super\" 3800`\n")
			b.WriteString("- Add jobs: `/watch job \"Dev Go\" go,golang,backend,docker remote`\n")
		} else {
			b.WriteString("\n**Watched Products & Jobs:**\n")
			for _, rule := range rules {
				if rule.Kind == sentinel.TypePrice {
					line := fmt.Sprintf("- `%s` [PRICE] **%s** — max `%s %.2f`", rule.ID, rule.Name, rule.Currency, rule.MaxPrice)
					if len(rule.ExcludeKeywords) > 0 {
						line += fmt.Sprintf(" (exclude: `%s`)", strings.Join(rule.ExcludeKeywords, ", "))
					}
					b.WriteString(line + "\n")
				} else {
					line := fmt.Sprintf("- `%s` [JOB] **%s** — stack: `%s`", rule.ID, rule.Name, strings.Join(rule.Keywords, "`, `"))
					if len(rule.Topics) > 0 {
						line += fmt.Sprintf(" | topics: `%s`", strings.Join(rule.Topics, "`, `"))
					}
					if rule.RemoteOnly {
						line += " *(remote only)*"
					}
					if len(rule.ExcludeKeywords) > 0 {
						line += fmt.Sprintf(" (exclude: `%s`)", strings.Join(rule.ExcludeKeywords, ", "))
					}
					b.WriteString(line + "\n")
				}
			}
		}

		if len(sources) == 0 {
			b.WriteString("\n**Watched Groups/Channels:** _none yet._\n")
			b.WriteString("- List WhatsApp groups: `/watch groups`\n")
			b.WriteString("- Watch group/channel: `/watch source add whatsapp <group-jid> \"Group Name\" focus:job`\n")
			b.WriteString("- Watch public Telegram channel: `/watch source add telegram-public @channel \"Name\" focus:price`\n")
		} else {
			b.WriteString("\n**Watched Groups & Channels (Silent Mode):**\n")
			for _, s := range sources {
				focus := s.Focus
				if focus == "" {
					focus = "all"
				}
				b.WriteString(fmt.Sprintf("- `%s` — **%s** (`%s`, focus: `%s`)\n", s.ID, s.Name, s.Platform, focus))
			}
		}
		b.WriteString("\nCommands: `/watch price ...`, `/watch job ...`, `/watch groups`, `/watch source add ...`, `/watch scan`, `/watch del <id>`.")
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: strings.TrimSpace(b.String())}

	case "price":
		if len(tokens) < 3 {
			return Response{
				Allowed: true,
				Path:    "fast",
				Role:    role.String(),
				Text:    "Usage: `/watch price \"Product Name\" <max-price> [exclude:capinha,usado]`",
			}
		}
		var exclude []string
		var rest []string
		for _, tok := range tokens[1:] {
			lower := strings.ToLower(tok)
			if strings.HasPrefix(lower, "exclude:") {
				exclude = append(exclude, strings.Split(tok[len("exclude:"):], ",")...)
				continue
			}
			rest = append(rest, tok)
		}
		if len(rest) < 2 {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/watch price \"Product Name\" <max-price> [exclude:a,b]`"}
		}
		// Find the price token from the right so unquoted product names like `/watch price RTX 4070 3800` work smoothly.
		priceIdx := -1
		var maxPrice float64
		for i := len(rest) - 1; i >= 1; i-- {
			if p, ok := sentinel.ParsePrice(rest[i]); ok {
				priceIdx = i
				maxPrice = p
				break
			}
		}
		if priceIdx < 1 {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Could not parse `<max-price>`. Example: `/watch price \"RTX 4070 Super\" 3800`"}
		}
		productName := strings.Join(rest[:priceIdx], " ")
		rule, err := w.AddWatchPrice(productName, maxPrice, "BRL", nil, exclude)
		if err != nil {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Failed to add price watch: `%v`", err)}
		}
		return Response{
			Allowed: true,
			Path:    "fast",
			Role:    role.String(),
			Text:    fmt.Sprintf("Price watch saved: `%s` — **%s** (`<= %s %.2f`, keywords: `%s`).", rule.ID, rule.Name, rule.Currency, rule.MaxPrice, strings.Join(rule.Keywords, "`, `")),
		}

	case "job", "jobs", "vaga", "vagas":
		if len(tokens) < 3 {
			return Response{
				Allowed: true,
				Path:    "fast",
				Role:    role.String(),
				Text:    "Usage: `/watch job \"Backend Go\" go,golang,backend,docker [topics:pleno,pj] [exclude:estagio,php] [remote]`",
			}
		}
		var exclude []string
		var topics []string
		remoteOnly := false
		var positional []string
		for _, tok := range tokens[1:] {
			lower := strings.ToLower(tok)
			switch {
			case lower == "remote" || lower == "remoto" || lower == "--remote":
				remoteOnly = true
			case strings.HasPrefix(lower, "exclude:"):
				exclude = append(exclude, strings.Split(tok[len("exclude:"):], ",")...)
			case strings.HasPrefix(lower, "topics:"):
				topics = append(topics, strings.Split(tok[len("topics:"):], ",")...)
			case strings.HasPrefix(lower, "topicos:"):
				topics = append(topics, strings.Split(tok[len("topicos:"):], ",")...)
			default:
				positional = append(positional, tok)
			}
		}
		if len(positional) < 2 {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/watch job \"Name\" kw1,kw2,kw3 [topics:a,b] [exclude:a,b] [remote]`"}
		}
		name := positional[0]
		kwRaw := strings.Join(positional[1:], ",")
		keywords := strings.Split(kwRaw, ",")
		rule, err := w.AddWatchJobWithTopics(name, keywords, topics, exclude, remoteOnly)
		if err != nil {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Failed to add job watch: `%v`", err)}
		}
		extra := ""
		if len(rule.Topics) > 0 {
			extra = fmt.Sprintf(", topics: `%s`", strings.Join(rule.Topics, "`, `"))
		}
		return Response{
			Allowed: true,
			Path:    "fast",
			Role:    role.String(),
			Text:    fmt.Sprintf("Job watch saved: `%s` — **%s** (stack: `%s`%s, remote_only: `%v`).", rule.ID, rule.Name, strings.Join(rule.Keywords, "`, `"), extra, rule.RemoteOnly),
		}

	case "del", "rm", "remove":
		if len(tokens) < 2 {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/watch del <rule-id>`"}
		}
		removed, err := w.RemoveWatchRule(tokens[1])
		if err != nil {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Remove failed: `%v`", err)}
		}
		if !removed {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Rule `%s` not found (use `/watch list`).", tokens[1])}
		}
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Watch rule `%s` removed.", tokens[1])}

	case "servers", "servidores":
		nwc, ok := r.sentinel.(NaturalWatchController)
		if !ok {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Discord server listing is unavailable."}
		}
		guilds, err := nwc.ListDiscordGuilds(ctx)
		if err != nil {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Failed to list Discord servers: `%v`", err)}
		}
		if len(guilds) == 0 {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Não estou conectado em nenhum servidor do Discord ainda."}
		}
		var b strings.Builder
		b.WriteString(fmt.Sprintf("## Servidores Discord conectados (%d)\n", len(guilds)))
		for _, g := range guilds {
			chans, _ := nwc.ListDiscordChannels(ctx, g.ID)
			var textChans []string
			for _, c := range chans {
				if c.Type == 0 || c.Type == 5 || c.Type == 11 || c.Type == 12 {
					textChans = append(textChans, "`#"+c.Name+"`")
				}
				if len(textChans) >= 10 {
					break
				}
			}
			if len(textChans) > 0 {
				b.WriteString(fmt.Sprintf("- **%s** (`%s`): %s\n", g.Name, g.ID, strings.Join(textChans, ", ")))
			} else {
				b.WriteString(fmt.Sprintf("- **%s** (`%s`)\n", g.Name, g.ID))
			}
		}
		b.WriteString("\nVocê pode me pedir direto no chat: `no servidor <nome> no chat <canal> procure por <produto> pelo preco <valor> me informe aqui`")
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: strings.TrimSpace(b.String())}

	case "groups", "grupos":
		groups, err := w.ListWhatsAppGroups(ctx)
		if err != nil {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Failed to list WhatsApp groups: `%v`", err)}
		}
		if len(groups) == 0 {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "No WhatsApp groups found on the connected Evolution instance."}
		}
		var b strings.Builder
		b.WriteString(fmt.Sprintf("## WhatsApp Groups (%d)\n", len(groups)))
		shown := 0
		for _, g := range groups {
			b.WriteString(fmt.Sprintf("- **%s** (`%s`, %d members)\n", g.Name, g.ID, g.Size))
			shown++
			if shown >= 25 {
				b.WriteString(fmt.Sprintf("_...and %d more groups._\n", len(groups)-shown))
				break
			}
		}
		b.WriteString("\nTo watch a group silently: `/watch source add whatsapp <group-id> \"Group Name\"`")
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: strings.TrimSpace(b.String())}

	case "source", "sources", "fonte", "fontes":
		if len(tokens) < 2 {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/watch source add <whatsapp|discord|telegram|telegram-public> <id|@channel> [\"Name\"]` or `/watch source del <id>`"}
		}
		action := strings.ToLower(tokens[1])
		switch action {
		case "add":
			if len(tokens) < 4 {
				return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/watch source add <whatsapp|discord|telegram|telegram-public> <id|@channel> [\"Name\"] [focus:job|price|all]`"}
			}
			platform := tokens[2]
			target := tokens[3]
			focus := "all"
			var nameParts []string
			for _, tok := range tokens[4:] {
				lower := strings.ToLower(tok)
				if strings.HasPrefix(lower, "focus:") {
					focus = tok[len("focus:"):]
					continue
				}
				if strings.HasPrefix(lower, "foco:") {
					focus = tok[len("foco:"):]
					continue
				}
				nameParts = append(nameParts, tok)
			}
			name := strings.Join(nameParts, " ")
			src, err := w.AddWatchSourceWithFocus(platform, target, name, focus)
			if err != nil {
				return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Failed to add watch source: `%v`", err)}
			}
			return Response{
				Allowed: true,
				Path:    "fast",
				Role:    role.String(),
				Text:    fmt.Sprintf("Watch source added (silent read-only): `%s` — **%s** (focus: `%s`).", src.ID, src.Name, src.Focus),
			}
		case "del", "rm", "remove":
			if len(tokens) < 3 {
				return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/watch source del <source-id>`"}
			}
			removed, err := w.RemoveWatchSource(tokens[2])
			if err != nil {
				return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Failed to remove source: `%v`", err)}
			}
			if !removed {
				return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Source `%s` not found.", tokens[2])}
			}
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Watch source `%s` removed.", tokens[2])}
		default:
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Usage: `/watch source add ...` or `/watch source del <id>`"}
		}

	case "scan", "varrer":
		notify := len(tokens) >= 2 && strings.EqualFold(tokens[1], "notify")
		matches, scanned, err := w.ScanWatchSources(ctx, notify)
		if err != nil {
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Watch scan failed: `%v`", err)}
		}
		if len(matches) == 0 {
			return Response{
				Allowed: true,
				Path:    "fast",
				Role:    role.String(),
				Text:    fmt.Sprintf("Scanned `%d` recent messages across watched sources — no new matches.", scanned),
			}
		}
		var b strings.Builder
		b.WriteString(fmt.Sprintf("Scanned `%d` messages — **%d new match(es):**\n\n", scanned, len(matches)))
		limit := len(matches)
		if limit > 6 {
			limit = 6
		}
		for i := 0; i < limit; i++ {
			b.WriteString(matches[i].Summary + "\n\n")
		}
		if len(matches) > limit {
			b.WriteString(fmt.Sprintf("_...and %d more matches._", len(matches)-limit))
		}
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: strings.TrimSpace(b.String())}

	default:
		return Response{
			Allowed: true,
			Path:    "fast",
			Role:    role.String(),
			Text:    "Usage: `/watch [list | price \"Product\" <max> | job \"Name\" kw1,kw2 [remote] | groups | source add ... | scan | del <id>]`",
		}
	}
}

func splitQuotedArgs(raw string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	for _, r := range strings.TrimSpace(raw) {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote = r
		case r == ' ' || r == '\t' || r == '\n':
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func (r *Router) helpText(role rbac.Role) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("## %s Commands\n", r.botName))
	b.WriteString("**Fast-Path (Instant):**\n")
	b.WriteString("- `/ping` — Check bot latency and uptime\n")
	b.WriteString("- `/whoami` — Show your platform ID and RBAC role\n")
	b.WriteString("- `/reset` — Start a new AI conversation session\n")
	b.WriteString("- `/feedback <up|down|note>` — Send feedback to evolution telemetry\n")
	if rbac.CanExecute(role, rbac.RoleAdmin) {
		b.WriteString("- `/status` — Backend & host health check *(admin)*\n")
		b.WriteString("- `/cockpit` — Host telemetry & container summary *(admin)*\n")
		b.WriteString("- `/outbox [file]` — List or download outbox attachments *(admin)*\n")
		b.WriteString("- `/tasks` — List scheduled backend automations *(admin)*\n")
		b.WriteString("- `/run <id>` — Trigger an automation immediately *(admin)*\n")
		b.WriteString("- `/toggle <id> <on|off>` — Pause or enable an automation *(admin)*\n")
		b.WriteString("- `/tasklog <id>` — Inspect automation last run & summary *(admin)*\n")
		b.WriteString("- `/newtask <cron> | <prompt>` — Create a scheduled automation *(admin)*\n")
		b.WriteString("- `/wol` — Request Wake-on-LAN (with confirmation card) *(admin)*\n")
		b.WriteString("- `/confirm <id>` / `/cancel <id>` — Resolve pending HITL confirmations *(admin)*\n")
		b.WriteString("- `/evolution [approve|reject <id>]` — Manage evolution proposals *(admin)*\n")
		b.WriteString("- `/sentinel [list|status|run <id>|briefing]` — Manage Sentinel scraping & briefing monitors *(admin)*\n")
		b.WriteString("- `/watch [list|price|job|groups|servers|source|scan]` — Passive deal & job watchlist for groups/channels *(admin)*\n")
		b.WriteString("- `/gh <pr|issue> <owner/repo> <number>` — Fetch GitHub PR/issue summary *(admin)*\n")
		b.WriteString("- `/fila` / `/historico [n]` / `/dl <magnet>` / `/buscar <query>` — Disbox Fast-Path *(admin)*\n")
		b.WriteString("- `/utcp [describe <tool> | call <tool> [json]]` — Inspect or run UTCP tools *(admin)*\n")
		b.WriteString("- `/casa <action|list>` (`/ha`) — Control Home Assistant devices *(admin)*\n")
	}
	b.WriteString("\n**AI-Path:**\n")
	b.WriteString("- `/ask <prompt>` or any plain text message — Route to `" + r.ai.Name() + "`\n")

	if len(r.custom) > 0 {
		names := make([]string, 0, len(r.custom))
		for k := range r.custom {
			names = append(names, k)
		}
		sort.Strings(names)
		b.WriteString("\n**Custom Commands:**\n")
		for _, k := range names {
			c := r.custom[k]
			if c.AdminOnly && !rbac.CanExecute(role, rbac.RoleAdmin) {
				continue
			}
			b.WriteString(fmt.Sprintf("- `%s` — %s\n", c.Name, c.Description))
		}
	}
	return strings.TrimSpace(b.String())
}

func sessionKey(platform, chatID string) string {
	return strings.ToLower(strings.TrimSpace(platform)) + ":" + strings.TrimSpace(chatID)
}

func (r *Router) getSession(platform, chatID string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.sessions[sessionKey(platform, chatID)]
}

// SetSessionStore attaches an atomic JSON SessionStore and loads existing sessions from disk.
func (r *Router) SetSessionStore(path string) error {
	st := NewSessionStore(strings.TrimSpace(path))
	loaded, err := st.Load()
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.store = st
	maps.Copy(r.sessions, loaded)
	r.mu.Unlock()
	return nil
}

func (r *Router) setSession(platform, chatID, convID string) {
	r.mu.Lock()
	r.sessions[sessionKey(platform, chatID)] = convID
	st := r.store
	var snapshot map[string]string
	if st != nil {
		snapshot = make(map[string]string, len(r.sessions))
		maps.Copy(snapshot, r.sessions)
	}
	r.mu.Unlock()
	if st != nil {
		if err := st.Save(snapshot); err != nil {
			log.Printf("[router] session store save failed: %v", err)
		}
	}
}

func (r *Router) resetSession(platform, chatID string) {
	r.mu.Lock()
	delete(r.sessions, sessionKey(platform, chatID))
	st := r.store
	var snapshot map[string]string
	if st != nil {
		snapshot = make(map[string]string, len(r.sessions))
		maps.Copy(snapshot, r.sessions)
	}
	r.mu.Unlock()
	if st != nil {
		if err := st.Save(snapshot); err != nil {
			log.Printf("[router] session store save failed: %v", err)
		}
	}
}
