package evolution

import (
	"strings"
	"time"
)

// Proposal kinds produced by the Aegys Self-Improving Companion loop.
const (
	KindFastPathShortcut = "fast_path_shortcut"
	KindPromptRefinement = "prompt_refinement"
	KindPreference       = "preference"
	KindErrorMitigation  = "error_mitigation"
)

// Proposal approval statuses.
const (
	StatusPending  = "pending"
	StatusApproved = "approved"
	StatusRejected = "rejected"
)

// NotifyTarget identifies an outbound channel recipient (e.g. discord:111111111111111111).
type NotifyTarget struct {
	Platform  string `json:"platform"`
	Recipient string `json:"recipient"`
}

// ParseNotifyTargets parses comma-separated "platform:recipient" targets.
func ParseNotifyTargets(raw string) []NotifyTarget {
	var out []NotifyTarget
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		platform, recipient, ok := strings.Cut(entry, ":")
		if !ok {
			continue
		}
		platform = strings.ToLower(strings.TrimSpace(platform))
		recipient = strings.TrimSpace(recipient)
		if platform == "" || recipient == "" {
			continue
		}
		out = append(out, NotifyTarget{
			Platform:  platform,
			Recipient: recipient,
		})
	}
	return out
}

// CommandMetric tracks usage frequency, error count, and cumulative latency for a slash command.
type CommandMetric struct {
	Name           string    `json:"name"`
	Count          int       `json:"count"`
	ErrorCount     int       `json:"error_count"`
	TotalLatencyMs int64     `json:"total_latency_ms"`
	LastUsedAt     time.Time `json:"last_used_at"`
}

// AvgLatencyMs returns the average execution latency in milliseconds.
func (m CommandMetric) AvgLatencyMs() int64 {
	if m.Count <= 0 {
		return 0
	}
	return m.TotalLatencyMs / int64(m.Count)
}

// PromptCluster tracks repeated AI-Path prompts as candidates for Fast-Path shortcut promotion.
type PromptCluster struct {
	Fingerprint string    `json:"fingerprint"`
	Sample      string    `json:"sample"`
	Count       int       `json:"count"`
	LastSeenAt  time.Time `json:"last_seen_at"`
	Platforms   []string  `json:"platforms,omitempty"`
}

// FailureEvent captures a command or AI execution error for telemetry analysis.
type FailureEvent struct {
	ID        string    `json:"id"`
	At        time.Time `json:"at"`
	Platform  string    `json:"platform"`
	UserID    string    `json:"user_id,omitempty"`
	Command   string    `json:"command,omitempty"`
	Path      string    `json:"path"` // fast | ai
	Error     string    `json:"error"`
	LatencyMs int64     `json:"latency_ms,omitempty"`
}

// FeedbackEvent captures explicit thumbs-up/down ratings or user corrections (/feedback).
type FeedbackEvent struct {
	ID             string    `json:"id"`
	At             time.Time `json:"at"`
	Platform       string    `json:"platform"`
	UserID         string    `json:"user_id,omitempty"`
	ConversationID string    `json:"conversation_id,omitempty"`
	Rating         string    `json:"rating,omitempty"` // up | down
	Correction     string    `json:"correction,omitempty"`
	Consumed       bool      `json:"consumed,omitempty"`
}

// Proposal represents a concrete self-improvement suggestion awaiting 1-click user approval.
type Proposal struct {
	ID             string     `json:"id"`
	Kind           string     `json:"kind"` // fast_path_shortcut | prompt_refinement | preference | error_mitigation
	Title          string     `json:"title"`
	Rationale      string     `json:"rationale"`
	Status         string     `json:"status"` // pending | approved | rejected
	Source         string     `json:"source"` // deterministic | ollama-worker | ai-memory
	CommandName    string     `json:"command_name,omitempty"`
	CommandDesc    string     `json:"command_desc,omitempty"`
	PromptTemplate string     `json:"prompt_template,omitempty"`
	AdminOnly      bool       `json:"admin_only,omitempty"`
	RuleText       string     `json:"rule_text,omitempty"`
	Fingerprint    string     `json:"fingerprint,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	DecidedAt      *time.Time `json:"decided_at,omitempty"`
}

// LearnedRule is an approved preference, prompt refinement, or error mitigation applied to AI prompts.
type LearnedRule struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	Text       string    `json:"text"`
	ApprovedAt time.Time `json:"approved_at"`
}

// LearnedCommand is an approved dynamic Fast-Path shortcut activated in the Hybrid Router.
type LearnedCommand struct {
	Name           string    `json:"name"`
	Description    string    `json:"description"`
	PromptTemplate string    `json:"prompt_template"`
	AdminOnly      bool      `json:"admin_only"`
	ApprovedAt     time.Time `json:"approved_at"`
}

// ConsolidationRun records the outcome of an off-peak or manual consolidation cycle.
type ConsolidationRun struct {
	At             time.Time `json:"at"`
	DurationMs     int64     `json:"duration_ms"`
	WorkerUsed     string    `json:"worker_used"`
	AIMemoryStatus string    `json:"ai_memory_status"`
	NewProposals   int       `json:"new_proposals"`
	Summary        string    `json:"summary"`
	Error          string    `json:"error,omitempty"`
}

// Report is the complete telemetry & evolution loop snapshot returned to chat and REST API consumers.
type Report struct {
	Enabled             bool               `json:"enabled"`
	PendingCount        int                `json:"pending_count"`
	ApprovedCount       int                `json:"approved_count"`
	RejectedCount       int                `json:"rejected_count"`
	TotalCommands       int                `json:"total_commands"`
	TotalFailures       int                `json:"total_failures"`
	FeedbackUp          int                `json:"feedback_up"`
	FeedbackDown        int                `json:"feedback_down"`
	FeedbackCorrections int                `json:"feedback_corrections"`
	TopCommands         []CommandMetric    `json:"top_commands,omitempty"`
	TopRepeatedPrompts  []PromptCluster    `json:"top_repeated_prompts,omitempty"`
	RecentFailures      []FailureEvent     `json:"recent_failures,omitempty"`
	ActiveRules         []LearnedRule      `json:"active_rules,omitempty"`
	LearnedCommands     []LearnedCommand   `json:"learned_commands,omitempty"`
	Proposals           []Proposal         `json:"proposals,omitempty"`
	LastRun             *ConsolidationRun  `json:"last_run,omitempty"`
	WorkerName          string             `json:"worker_name"`
	WorkerOnline        bool               `json:"worker_online"`
	AIMemoryConfigured  bool               `json:"ai_memory_configured"`
	ConsolidateHour     int                `json:"consolidate_hour"`
}
