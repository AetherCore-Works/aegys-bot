package evolution

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	maxFailures       = 100
	maxFeedback       = 200
	maxPromptClusters = 150
	maxProposals      = 100
	maxLearnedRules   = 40
)

type persistedState struct {
	CommandMetrics     map[string]CommandMetric `json:"command_metrics"`
	PromptClusters     map[string]PromptCluster `json:"prompt_clusters"`
	Failures           []FailureEvent           `json:"failures,omitempty"`
	Feedback           []FeedbackEvent          `json:"feedback,omitempty"`
	Proposals          []Proposal               `json:"proposals,omitempty"`
	ActiveRules        []LearnedRule            `json:"active_rules,omitempty"`
	LearnedCommands    []LearnedCommand         `json:"learned_commands,omitempty"`
	LastConsolidatedAt time.Time                `json:"last_consolidated_at,omitempty"`
	LastRun            *ConsolidationRun        `json:"last_run,omitempty"`
}

// StateStore manages thread-safe atomic persistence for evolution telemetry, proposals, and learned rules.
type StateStore struct {
	mu   sync.RWMutex
	path string
	data persistedState
}

// NewStateStore loads an existing JSON state file (if present) or initializes an empty store.
// When path is empty, the store operates in memory only.
func NewStateStore(path string) (*StateStore, error) {
	s := &StateStore{
		path: strings.TrimSpace(path),
		data: persistedState{
			CommandMetrics: make(map[string]CommandMetric),
			PromptClusters: make(map[string]PromptCluster),
		},
	}
	if s.path == "" {
		return s, nil
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	if len(raw) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(raw, &s.data); err != nil {
		return nil, err
	}
	if s.data.CommandMetrics == nil {
		s.data.CommandMetrics = make(map[string]CommandMetric)
	}
	if s.data.PromptClusters == nil {
		s.data.PromptClusters = make(map[string]PromptCluster)
	}
	return s, nil
}

func (s *StateStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	dir := filepath.Dir(s.path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	raw, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// RecordCommand increments usage metrics for a slash command and optionally logs a failure event.
func (s *StateStore) RecordCommand(cmd string, latencyMs int64, fail *FailureEvent, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.data.CommandMetrics[cmd]
	m.Name = cmd
	m.Count++
	m.TotalLatencyMs += latencyMs
	m.LastUsedAt = now
	if fail != nil {
		m.ErrorCount++
		s.appendFailureLocked(*fail)
	}
	s.data.CommandMetrics[cmd] = m
	return s.saveLocked()
}

// RecordPromptCluster increments a normalized AI prompt cluster and optionally logs a failure event.
func (s *StateStore) RecordPromptCluster(fp, sample, platform string, fail *FailureEvent, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fp != "" {
		cl := s.data.PromptClusters[fp]
		cl.Fingerprint = fp
		if cl.Sample == "" {
			cl.Sample = sample
		}
		cl.Count++
		cl.LastSeenAt = now
		if platform != "" && !containsString(cl.Platforms, platform) {
			cl.Platforms = append(cl.Platforms, platform)
		}
		s.data.PromptClusters[fp] = cl
		s.trimPromptClustersLocked()
	}
	if fail != nil {
		s.appendFailureLocked(*fail)
	}
	return s.saveLocked()
}

func (s *StateStore) trimPromptClustersLocked() {
	if len(s.data.PromptClusters) <= maxPromptClusters {
		return
	}
	list := make([]PromptCluster, 0, len(s.data.PromptClusters))
	for _, cl := range s.data.PromptClusters {
		list = append(list, cl)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Count != list[j].Count {
			return list[i].Count > list[j].Count
		}
		return list[i].LastSeenAt.After(list[j].LastSeenAt)
	})
	trimmed := make(map[string]PromptCluster, maxPromptClusters)
	for _, cl := range list[:maxPromptClusters] {
		trimmed[cl.Fingerprint] = cl
	}
	s.data.PromptClusters = trimmed
}

func (s *StateStore) appendFailureLocked(ev FailureEvent) {
	s.data.Failures = append(s.data.Failures, ev)
	if len(s.data.Failures) > maxFailures {
		s.data.Failures = s.data.Failures[len(s.data.Failures)-maxFailures:]
	}
}

// AddFeedback appends a user rating or correction event.
func (s *StateStore) AddFeedback(ev FeedbackEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Feedback = append(s.data.Feedback, ev)
	if len(s.data.Feedback) > maxFeedback {
		s.data.Feedback = s.data.Feedback[len(s.data.Feedback)-maxFeedback:]
	}
	return s.saveLocked()
}

// Snapshot returns a deep-enough read-only copy of persisted state for consolidation and reporting.
func (s *StateStore) Snapshot() persistedState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := persistedState{
		CommandMetrics:     make(map[string]CommandMetric, len(s.data.CommandMetrics)),
		PromptClusters:     make(map[string]PromptCluster, len(s.data.PromptClusters)),
		Failures:           append([]FailureEvent(nil), s.data.Failures...),
		Feedback:           append([]FeedbackEvent(nil), s.data.Feedback...),
		Proposals:          append([]Proposal(nil), s.data.Proposals...),
		ActiveRules:        append([]LearnedRule(nil), s.data.ActiveRules...),
		LearnedCommands:    append([]LearnedCommand(nil), s.data.LearnedCommands...),
		LastConsolidatedAt: s.data.LastConsolidatedAt,
	}
	for k, v := range s.data.CommandMetrics {
		out.CommandMetrics[k] = v
	}
	for k, v := range s.data.PromptClusters {
		v.Platforms = append([]string(nil), v.Platforms...)
		out.PromptClusters[k] = v
	}
	if s.data.LastRun != nil {
		cp := *s.data.LastRun
		out.LastRun = &cp
	}
	return out
}

// HasProposalFingerprint reports whether a proposal with the same dedup fingerprint already exists.
func (s *StateStore) HasProposalFingerprint(fp string) bool {
	if strings.TrimSpace(fp) == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.data.Proposals {
		if p.Fingerprint == fp {
			return true
		}
	}
	return false
}

// AddProposals persists newly synthesized proposals, marks feedback events as consumed, and records the run.
func (s *StateStore) AddProposals(newProps []Proposal, consumedFeedbackIDs map[string]bool, run ConsolidationRun) ([]Proposal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	existingFP := make(map[string]struct{}, len(s.data.Proposals))
	for _, p := range s.data.Proposals {
		if p.Fingerprint != "" {
			existingFP[p.Fingerprint] = struct{}{}
		}
	}

	var added []Proposal
	for _, p := range newProps {
		if p.Fingerprint != "" {
			if _, dup := existingFP[p.Fingerprint]; dup {
				continue
			}
			existingFP[p.Fingerprint] = struct{}{}
		}
		s.data.Proposals = append(s.data.Proposals, p)
		added = append(added, p)
	}
	if len(s.data.Proposals) > maxProposals {
		s.data.Proposals = s.data.Proposals[len(s.data.Proposals)-maxProposals:]
	}

	for i := range s.data.Feedback {
		if consumedFeedbackIDs[s.data.Feedback[i].ID] {
			s.data.Feedback[i].Consumed = true
		}
	}

	run.NewProposals = len(added)
	s.data.LastConsolidatedAt = run.At
	cp := run
	s.data.LastRun = &cp

	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return added, nil
}

// DecideProposal marks a proposal approved or rejected and activates learned rules/commands on approval.
func (s *StateStore) DecideProposal(id string, approve bool, now time.Time) (Proposal, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.data.Proposals {
		if strings.EqualFold(s.data.Proposals[i].ID, strings.TrimSpace(id)) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Proposal{}, false, nil
	}

	p := &s.data.Proposals[idx]
	decided := now
	p.DecidedAt = &decided
	if approve {
		p.Status = StatusApproved
		switch p.Kind {
		case KindFastPathShortcut:
			if strings.TrimSpace(p.CommandName) != "" && strings.TrimSpace(p.PromptTemplate) != "" {
				cmdName := normalizeSlashCommand(p.CommandName)
				cmd := LearnedCommand{
					Name:           cmdName,
					Description:    strings.TrimSpace(p.CommandDesc),
					PromptTemplate: strings.TrimSpace(p.PromptTemplate),
					AdminOnly:      p.AdminOnly,
					ApprovedAt:     now,
				}
				if cmd.Description == "" {
					cmd.Description = p.Title
				}
				s.upsertLearnedCommandLocked(cmd)
			}
		default:
			ruleText := strings.TrimSpace(p.RuleText)
			if ruleText == "" {
				ruleText = strings.TrimSpace(p.Title)
			}
			if ruleText != "" {
				s.upsertLearnedRuleLocked(LearnedRule{
					ID:         p.ID,
					Kind:       p.Kind,
					Text:       ruleText,
					ApprovedAt: now,
				})
			}
		}
	} else {
		p.Status = StatusRejected
	}

	res := *p
	if err := s.saveLocked(); err != nil {
		return Proposal{}, true, err
	}
	return res, true, nil
}

func (s *StateStore) upsertLearnedCommandLocked(cmd LearnedCommand) {
	for i := range s.data.LearnedCommands {
		if strings.EqualFold(s.data.LearnedCommands[i].Name, cmd.Name) {
			s.data.LearnedCommands[i] = cmd
			return
		}
	}
	s.data.LearnedCommands = append(s.data.LearnedCommands, cmd)
}

func (s *StateStore) upsertLearnedRuleLocked(rule LearnedRule) {
	for i := range s.data.ActiveRules {
		if strings.EqualFold(s.data.ActiveRules[i].ID, rule.ID) || strings.EqualFold(s.data.ActiveRules[i].Text, rule.Text) {
			s.data.ActiveRules[i] = rule
			return
		}
	}
	s.data.ActiveRules = append(s.data.ActiveRules, rule)
	if len(s.data.ActiveRules) > maxLearnedRules {
		s.data.ActiveRules = s.data.ActiveRules[len(s.data.ActiveRules)-maxLearnedRules:]
	}
}

func containsString(slice []string, item string) bool {
	for _, s := range slice {
		if strings.EqualFold(s, item) {
			return true
		}
	}
	return false
}
