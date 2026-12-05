package sentinel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	maxSeenPerJob   = 500
	maxDigestMemory = 100
)

// PriceState tracks the last observed price and notification state for a monitored product.
type PriceState struct {
	LastPrice         float64   `json:"last_price"`
	Currency          string    `json:"currency,omitempty"`
	InStock           bool      `json:"in_stock"`
	LastCheckedAt     time.Time `json:"last_checked_at"`
	LastNotifiedPrice float64   `json:"last_notified_price,omitempty"`
	LastNotifiedAt    time.Time `json:"last_notified_at,omitempty"`
}

// JobRunState tracks the last execution outcome for a job.
type JobRunState struct {
	LastRunAt   time.Time `json:"last_run_at"`
	LastStatus  string    `json:"last_status"`
	LastError   string    `json:"last_error,omitempty"`
	LastMatched int       `json:"last_matched"`
	LastSummary string    `json:"last_summary,omitempty"`
}

// DigestEntry stores a recent Sentinel highlight for Morning Briefing consolidation.
type DigestEntry struct {
	JobID   string    `json:"job_id"`
	Type    string    `json:"type"`
	Title   string    `json:"title"`
	Summary string    `json:"summary"`
	At      time.Time `json:"at"`
}

// BriefingSnapshot stores the most recently generated Morning Briefing.
type BriefingSnapshot struct {
	GeneratedAt time.Time `json:"generated_at"`
	Title       string    `json:"title,omitempty"`
	Text        string    `json:"text"`
}

// WatchRule defines a user-managed product price target or job stack filter.
type WatchRule struct {
	ID              string         `json:"id"`
	Kind            string         `json:"kind"` // "price" | "job"
	Name            string         `json:"name"`
	Keywords        []string       `json:"keywords"`
	Topics          []string       `json:"topics,omitempty"` // extra job/deal topics (e.g. "pleno", "clt", "pj", "pix")
	ExcludeKeywords []string       `json:"exclude_keywords,omitempty"`
	MaxPrice        float64        `json:"max_price,omitempty"`
	Currency        string         `json:"currency,omitempty"`
	RemoteOnly      bool           `json:"remote_only,omitempty"`
	SourceIDs       []string       `json:"source_ids,omitempty"`     // optional: restrict rule to specific WatchSource IDs (e.g. "discord:123")
	NotifyTargets   []NotifyTarget `json:"notify_targets,omitempty"` // optional: override DefaultNotify for this rule
	Enabled         bool           `json:"enabled"`
	CreatedAt       time.Time      `json:"created_at"`
}

// WatchSource identifies a passively monitored group or channel.
type WatchSource struct {
	ID        string    `json:"id"`
	Platform  string    `json:"platform"`        // whatsapp | discord | telegram | telegram-public
	Target    string    `json:"target"`          // group JID, channel ID, or @channel
	Name      string    `json:"name"`
	Focus     string    `json:"focus,omitempty"` // all | job | price
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
}

type persistedState struct {
	Prices         map[string]PriceState  `json:"prices"`
	SeenIDs        map[string][]string    `json:"seen_ids"`
	JobRuns        map[string]JobRunState `json:"job_runs"`
	RecentDigests  []DigestEntry          `json:"recent_digests"`
	LatestBriefing BriefingSnapshot       `json:"latest_briefing"`
	WatchRules     []WatchRule            `json:"watch_rules,omitempty"`
	WatchSources   []WatchSource          `json:"watch_sources,omitempty"`
	CustomJobs     []JobConfig            `json:"custom_jobs,omitempty"`
	DisabledJobs   map[string]bool        `json:"disabled_jobs,omitempty"`
}

// StateStore provides thread-safe deduplication and persistence for Sentinel pipelines.
type StateStore struct {
	mu   sync.RWMutex
	path string
	data persistedState
}

// NewStateStore loads existing state from path (if present) or initializes an empty store.
// When path is empty, the store operates in memory only.
func NewStateStore(path string) (*StateStore, error) {
	s := &StateStore{
		path: path,
		data: persistedState{
			Prices:  make(map[string]PriceState),
			SeenIDs: make(map[string][]string),
			JobRuns: make(map[string]JobRunState),
		},
	}
	if path == "" {
		return s, nil
	}
	raw, err := os.ReadFile(path)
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
	if s.data.Prices == nil {
		s.data.Prices = make(map[string]PriceState)
	}
	if s.data.SeenIDs == nil {
		s.data.SeenIDs = make(map[string][]string)
	}
	if s.data.JobRuns == nil {
		s.data.JobRuns = make(map[string]JobRunState)
	}
	if s.data.DisabledJobs == nil {
		s.data.DisabledJobs = make(map[string]bool)
	}
	return s, nil
}

func (s *StateStore) GetPrice(jobID string) (PriceState, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ps, ok := s.data.Prices[jobID]
	return ps, ok
}

func (s *StateStore) SetPrice(jobID string, ps PriceState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Prices[jobID] = ps
	return s.saveLocked()
}

func (s *StateStore) HasSeen(jobID, itemID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, existing := range s.data.SeenIDs[jobID] {
		if existing == itemID {
			return true
		}
	}
	return false
}

func (s *StateStore) MarkSeen(jobID string, itemIDs ...string) error {
	if len(itemIDs) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	list := s.data.SeenIDs[jobID]
	seen := make(map[string]struct{}, len(list))
	for _, id := range list {
		seen[id] = struct{}{}
	}
	for _, id := range itemIDs {
		if id == "" {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		list = append(list, id)
	}
	if len(list) > maxSeenPerJob {
		list = list[len(list)-maxSeenPerJob:]
	}
	s.data.SeenIDs[jobID] = list
	return s.saveLocked()
}

func (s *StateStore) GetJobRun(jobID string) (JobRunState, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.data.JobRuns[jobID]
	return st, ok
}

func (s *StateStore) SetJobRun(jobID string, st JobRunState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.JobRuns[jobID] = st
	return s.saveLocked()
}

func (s *StateStore) AddDigest(entry DigestEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.RecentDigests = append(s.data.RecentDigests, entry)
	if len(s.data.RecentDigests) > maxDigestMemory {
		s.data.RecentDigests = s.data.RecentDigests[len(s.data.RecentDigests)-maxDigestMemory:]
	}
	return s.saveLocked()
}

func (s *StateStore) RecentDigestsSince(cutoff time.Time) []DigestEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []DigestEntry
	for _, d := range s.data.RecentDigests {
		if !d.At.Before(cutoff) {
			out = append(out, d)
		}
	}
	return out
}

func (s *StateStore) SetLatestBriefing(snap BriefingSnapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.LatestBriefing = snap
	return s.saveLocked()
}

func (s *StateStore) GetLatestBriefing() BriefingSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.LatestBriefing
}

func (s *StateStore) ListWatchRules() []WatchRule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]WatchRule, len(s.data.WatchRules))
	copy(out, s.data.WatchRules)
	return out
}

func (s *StateStore) UpsertWatchRule(rule WatchRule) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.data.WatchRules {
		if s.data.WatchRules[i].ID == rule.ID {
			s.data.WatchRules[i] = rule
			return s.saveLocked()
		}
	}
	s.data.WatchRules = append(s.data.WatchRules, rule)
	return s.saveLocked()
}

func (s *StateStore) RemoveWatchRule(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.data.WatchRules {
		if s.data.WatchRules[i].ID == id {
			s.data.WatchRules = append(s.data.WatchRules[:i], s.data.WatchRules[i+1:]...)
			return true, s.saveLocked()
		}
	}
	return false, nil
}

func (s *StateStore) ListWatchSources() []WatchSource {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]WatchSource, len(s.data.WatchSources))
	copy(out, s.data.WatchSources)
	return out
}

func (s *StateStore) UpsertWatchSource(src WatchSource) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.data.WatchSources {
		if s.data.WatchSources[i].ID == src.ID {
			s.data.WatchSources[i] = src
			return s.saveLocked()
		}
	}
	s.data.WatchSources = append(s.data.WatchSources, src)
	return s.saveLocked()
}

func (s *StateStore) RemoveWatchSource(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.data.WatchSources {
		if s.data.WatchSources[i].ID == id || s.data.WatchSources[i].Target == id {
			s.data.WatchSources = append(s.data.WatchSources[:i], s.data.WatchSources[i+1:]...)
			return true, s.saveLocked()
		}
	}
	return false, nil
}

func (s *StateStore) ListCustomJobs() []JobConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]JobConfig, len(s.data.CustomJobs))
	copy(out, s.data.CustomJobs)
	return out
}

func (s *StateStore) UpsertCustomJob(job JobConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.DisabledJobs != nil {
		delete(s.data.DisabledJobs, job.ID)
	}
	for i := range s.data.CustomJobs {
		if s.data.CustomJobs[i].ID == job.ID {
			s.data.CustomJobs[i] = job
			return s.saveLocked()
		}
	}
	s.data.CustomJobs = append(s.data.CustomJobs, job)
	return s.saveLocked()
}

func (s *StateStore) RemoveCustomJob(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.data.CustomJobs {
		if s.data.CustomJobs[i].ID == id {
			s.data.CustomJobs = append(s.data.CustomJobs[:i], s.data.CustomJobs[i+1:]...)
			return true, s.saveLocked()
		}
	}
	return false, nil
}

func (s *StateStore) SetJobEnabledOverride(id string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.DisabledJobs == nil {
		s.data.DisabledJobs = make(map[string]bool)
	}
	s.data.DisabledJobs[id] = !enabled
	return s.saveLocked()
}

func (s *StateStore) GetJobEnabledOverride(id string) (enabled bool, hasOverride bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.data.DisabledJobs == nil {
		return false, false
	}
	disabled, ok := s.data.DisabledJobs[id]
	if !ok {
		return false, false
	}
	return !disabled, true
}

func (s *StateStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if dir := filepath.Dir(s.path); dir != "" && dir != "." {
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
