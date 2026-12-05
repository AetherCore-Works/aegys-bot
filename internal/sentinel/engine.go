package sentinel

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/AetherCore-Works/aegys-bot/internal/channels"
)

// Engine orchestrates scheduled Sentinel pipelines, local Ollama summarization,
// persistent deduplication, passive Watchlist monitoring, and multi-channel outbound notifications.
type Engine struct {
	Jobs           []JobConfig
	DefaultNotify  []NotifyTarget
	Collector      Collector
	Summarizer     Summarizer
	State          *StateStore
	Registry       *channels.Registry
	HistoryFetcher GroupHistoryFetcher
	DiscordFetcher DiscordFetcher
	GitHubToken    string
	TickInterval   time.Duration
	Now            func() time.Time

	schedules map[string]Schedule

	mu              sync.Mutex
	running         map[string]bool
	lastPublicScan  time.Time
}

// EngineOptions groups dependencies required to initialize a Sentinel Engine.
type EngineOptions struct {
	Config         ConfigFile
	DefaultNotify  []NotifyTarget
	Collector      Collector
	Summarizer     Summarizer
	State          *StateStore
	Registry       *channels.Registry
	HistoryFetcher GroupHistoryFetcher
	DiscordFetcher DiscordFetcher
	GitHubToken    string
	TickInterval   time.Duration
}

// NewEngine validates job schedules and returns a ready-to-run Sentinel Engine.
func NewEngine(opts EngineOptions) (*Engine, error) {
	if opts.Collector == nil {
		opts.Collector = NewMultiCollector("", "", false)
	}
	if opts.Summarizer == nil {
		opts.Summarizer = NoopSummarizer{}
	}
	state := opts.State
	if state == nil {
		var err error
		state, err = NewStateStore("")
		if err != nil {
			return nil, err
		}
	}
	tick := opts.TickInterval
	if tick <= 0 {
		tick = 30 * time.Second
	}

	defaultNotify := opts.DefaultNotify
	if len(defaultNotify) == 0 {
		defaultNotify = opts.Config.DefaultNotify
	}

	mergedJobs := make([]JobConfig, 0, len(opts.Config.Jobs))
	jobIndex := make(map[string]int, len(opts.Config.Jobs))
	for _, j := range opts.Config.Jobs {
		if ov, ok := state.GetJobEnabledOverride(j.ID); ok {
			j.Enabled = ov
		}
		jobIndex[j.ID] = len(mergedJobs)
		mergedJobs = append(mergedJobs, j)
	}
	for _, cj := range state.ListCustomJobs() {
		if ov, ok := state.GetJobEnabledOverride(cj.ID); ok {
			cj.Enabled = ov
		}
		if idx, exists := jobIndex[cj.ID]; exists {
			mergedJobs[idx] = cj
		} else {
			jobIndex[cj.ID] = len(mergedJobs)
			mergedJobs = append(mergedJobs, cj)
		}
	}

	schedules := make(map[string]Schedule, len(mergedJobs))
	for _, j := range mergedJobs {
		if strings.TrimSpace(j.Schedule) == "" {
			continue
		}
		sched, err := ParseSchedule(j.Schedule)
		if err != nil {
			return nil, fmt.Errorf("sentinel job %q schedule error: %w", j.ID, err)
		}
		schedules[j.ID] = sched
	}

	return &Engine{
		Jobs:           mergedJobs,
		DefaultNotify:  defaultNotify,
		Collector:      opts.Collector,
		Summarizer:     opts.Summarizer,
		State:          state,
		Registry:       opts.Registry,
		HistoryFetcher: opts.HistoryFetcher,
		DiscordFetcher: opts.DiscordFetcher,
		GitHubToken:    opts.GitHubToken,
		TickInterval:   tick,
		Now:            time.Now,
		schedules:      schedules,
		running:        make(map[string]bool),
	}, nil
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// Start runs the lightweight Sentinel cron loop until ctx is canceled.
func (e *Engine) Start(ctx context.Context) {
	log.Printf("[sentinel] scheduler started (jobs=%d, worker=%s, tick=%s)",
		len(e.Jobs), e.Summarizer.Name(), e.TickInterval)

	// Perform an initial due check shortly after startup.
	e.Tick(ctx)

	ticker := time.NewTicker(e.TickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			log.Println("[sentinel] scheduler stopped")
			return
		case <-ticker.C:
			e.Tick(ctx)
		}
	}
}

// Tick inspects every enabled job and runs any job whose cron schedule is due.
func (e *Engine) Tick(ctx context.Context) {
	now := e.now()
	e.mu.Lock()
	jobsSnap := make([]JobConfig, len(e.Jobs))
	copy(jobsSnap, e.Jobs)
	schedSnap := make(map[string]Schedule, len(e.schedules))
	for k, v := range e.schedules {
		schedSnap[k] = v
	}
	e.mu.Unlock()

	for _, job := range jobsSnap {
		if !job.Enabled {
			continue
		}
		sched, ok := schedSnap[job.ID]
		if !ok {
			continue
		}
		var lastRun time.Time
		if prev, exists := e.State.GetJobRun(job.ID); exists {
			lastRun = prev.LastRunAt
		}
		if !sched.IsDue(now, lastRun) {
			continue
		}
		j := job
		go func() {
			res, err := e.RunJob(ctx, j.ID, true)
			if err != nil {
				log.Printf("[sentinel] job %q failed: %v", j.ID, err)
				return
			}
			log.Printf("[sentinel] job %q finished (matched=%d, notified=%v, delivered=%d)",
				j.ID, res.MatchedCount, res.ShouldNotify, len(res.DeliveredTo))
		}()
	}

	// Periodically poll public Telegram channels (t.me/s/<channel>) every 10 minutes if configured.
	e.mu.Lock()
	duePublic := e.lastPublicScan.IsZero() || now.Sub(e.lastPublicScan) >= 10*time.Minute
	hasPublic := false
	for _, s := range e.State.ListWatchSources() {
		if s.Enabled && s.Platform == "telegram-public" {
			hasPublic = true
			break
		}
	}
	if duePublic && hasPublic && len(e.State.ListWatchRules()) > 0 {
		e.lastPublicScan = now
		e.mu.Unlock()
		go func() {
			for _, s := range e.State.ListWatchSources() {
				if !s.Enabled || s.Platform != "telegram-public" {
					continue
				}
				msgs, err := e.fetchTelegramPublicChannel(ctx, s.Target, 20)
				if err != nil {
					log.Printf("[sentinel/watch] telegram-public %s failed: %v", s.Target, err)
					continue
				}
				for _, m := range msgs {
					m.Platform = "telegram-public"
					m.SourceID = s.Target
					m.Source = s.Name
					e.ObserveMessage(ctx, m, true)
				}
			}
		}()
	} else {
		e.mu.Unlock()
	}
}

// RunJob executes a configured Sentinel job by ID immediately.
// When notify is true and the job triggers an alert, results are sent to configured targets.
func (e *Engine) RunJob(ctx context.Context, jobID string, notify bool) (RunResult, error) {
	job, found := e.findJob(jobID)
	if !found {
		return RunResult{}, fmt.Errorf("sentinel job %q not found", jobID)
	}

	e.mu.Lock()
	if e.running[job.ID] {
		e.mu.Unlock()
		return RunResult{}, fmt.Errorf("sentinel job %q is already running", job.ID)
	}
	e.running[job.ID] = true
	e.mu.Unlock()

	defer func() {
		e.mu.Lock()
		delete(e.running, job.ID)
		e.mu.Unlock()
	}()

	start := e.now()
	jobCtx, cancel := context.WithTimeout(ctx, job.EffectiveTimeout())
	defer cancel()

	var (
		res RunResult
		err error
	)
	switch job.Type {
	case TypePrice:
		res, err = e.runPriceJob(jobCtx, job)
	case TypeJobs:
		res, err = e.runJobsRadar(jobCtx, job)
	case TypeGitHub:
		res, err = e.runGitHubRadar(jobCtx, job)
	case TypeBriefing:
		res, err = e.runBriefingJob(jobCtx, job)
	default:
		err = fmt.Errorf("unsupported sentinel job type %q", job.Type)
	}

	res.DurationMs = e.now().Sub(start).Milliseconds()
	if err != nil {
		res.Error = err.Error()
		_ = e.State.SetJobRun(job.ID, JobRunState{
			LastRunAt:  start,
			LastStatus: "error",
			LastError:  err.Error(),
		})
		return res, err
	}

	if notify && res.ShouldNotify && strings.TrimSpace(res.Summary) != "" {
		targets := job.Notify
		if len(targets) == 0 {
			targets = e.DefaultNotify
		}
		if e.Registry != nil {
			for _, t := range targets {
				if sendErr := e.Registry.Send(jobCtx, t.Platform, t.Recipient, res.Summary); sendErr != nil {
					log.Printf("[sentinel] notify %s:%s failed for job %q: %v", t.Platform, t.Recipient, job.ID, sendErr)
					continue
				}
				res.DeliveredTo = append(res.DeliveredTo, t.Platform+":"+t.Recipient)
			}
		}
	}

	status := "ok"
	if !res.ShouldNotify {
		status = "quiet"
	}
	_ = e.State.SetJobRun(job.ID, JobRunState{
		LastRunAt:   start,
		LastStatus:  status,
		LastMatched: res.MatchedCount,
		LastSummary: truncateText(res.Summary, 400),
	})
	return res, nil
}

// ListJobs returns status metadata for every configured Sentinel job.
func (e *Engine) ListJobs() []JobStatus {
	now := e.now()
	customSet := make(map[string]bool)
	for _, cj := range e.State.ListCustomJobs() {
		customSet[cj.ID] = true
	}

	e.mu.Lock()
	jobsSnap := make([]JobConfig, len(e.Jobs))
	copy(jobsSnap, e.Jobs)
	schedSnap := make(map[string]Schedule, len(e.schedules))
	for k, v := range e.schedules {
		schedSnap[k] = v
	}
	e.mu.Unlock()

	out := make([]JobStatus, 0, len(jobsSnap))
	for _, j := range jobsSnap {
		st := JobStatus{
			ID:            j.ID,
			Name:          j.Name,
			Type:          j.Type,
			Schedule:      j.Schedule,
			Enabled:       j.Enabled,
			Custom:        customSet[j.ID],
			Collector:     j.EffectiveCollector(),
			TargetSummary: summarizeJobTarget(j),
			LastStatus:    "never",
		}
		if run, ok := e.State.GetJobRun(j.ID); ok {
			t := run.LastRunAt
			st.LastRunAt = &t
			st.LastStatus = run.LastStatus
			st.LastError = run.LastError
			st.LastMatched = run.LastMatched
		}
		if sched, ok := schedSnap[j.ID]; ok && j.Enabled {
			next := sched.Next(now)
			if !next.IsZero() {
				st.NextRunAt = &next
			}
		}
		out = append(out, st)
	}
	return out
}

// AddOrUpdateJob validates, persists, and schedules a custom Sentinel pipeline at runtime.
func (e *Engine) AddOrUpdateJob(job JobConfig) (JobConfig, error) {
	job.Name = strings.TrimSpace(job.Name)
	job.Type = strings.ToLower(strings.TrimSpace(job.Type))
	job.Schedule = strings.TrimSpace(job.Schedule)
	job.Collector = strings.ToLower(strings.TrimSpace(job.Collector))
	if job.Schedule == "" {
		job.Schedule = "0 */4 * * *"
	}
	sched, err := ParseSchedule(job.Schedule)
	if err != nil {
		return JobConfig{}, fmt.Errorf("invalid schedule %q: %w", job.Schedule, err)
	}
	if job.Name == "" {
		return JobConfig{}, fmt.Errorf("pipeline name is required")
	}
	if strings.TrimSpace(job.ID) == "" {
		job.ID = job.Type + "-" + slugify(job.Name)
	} else {
		job.ID = slugify(job.ID)
	}
	switch job.Type {
	case TypePrice:
		if job.Price == nil || strings.TrimSpace(job.Price.URL) == "" {
			return JobConfig{}, fmt.Errorf("price pipeline requires a target URL")
		}
		if strings.TrimSpace(job.Price.ProductName) == "" {
			job.Price.ProductName = job.Name
		}
	case TypeJobs:
		if job.Jobs == nil || len(job.Jobs.Sources) == 0 {
			return JobConfig{}, fmt.Errorf("jobs pipeline requires at least one source URL")
		}
	case TypeGitHub:
		if job.GitHub == nil || (len(job.GitHub.Repos) == 0 && len(job.GitHub.AdvisoryEcosystems) == 0) {
			return JobConfig{}, fmt.Errorf("github pipeline requires at least one repo or advisory ecosystem")
		}
	case TypeBriefing:
		if job.Briefing == nil {
			job.Briefing = &BriefingConfig{Title: job.Name, Language: "pt-BR", IncludeSentinelLogs: true}
		}
	default:
		return JobConfig{}, fmt.Errorf("unsupported pipeline type %q (use: price, jobs, github, briefing)", job.Type)
	}

	if err := e.State.UpsertCustomJob(job); err != nil {
		return JobConfig{}, err
	}

	e.mu.Lock()
	updated := false
	for i := range e.Jobs {
		if e.Jobs[i].ID == job.ID {
			e.Jobs[i] = job
			updated = true
			break
		}
	}
	if !updated {
		e.Jobs = append(e.Jobs, job)
	}
	e.schedules[job.ID] = sched
	e.mu.Unlock()
	return job, nil
}

// SetJobEnabled pauses or resumes any Sentinel job (persisted across restarts).
func (e *Engine) SetJobEnabled(jobID string, enabled bool) (bool, error) {
	id := strings.TrimSpace(jobID)
	e.mu.Lock()
	found := false
	for i := range e.Jobs {
		if e.Jobs[i].ID == id {
			e.Jobs[i].Enabled = enabled
			found = true
			break
		}
	}
	e.mu.Unlock()
	if !found {
		return false, nil
	}
	if err := e.State.SetJobEnabledOverride(id, enabled); err != nil {
		return false, err
	}
	return true, nil
}

// RemoveJob removes a dynamically created Sentinel pipeline.
func (e *Engine) RemoveJob(jobID string) (bool, error) {
	id := strings.TrimSpace(jobID)
	removed, err := e.State.RemoveCustomJob(id)
	if err != nil || !removed {
		return removed, err
	}
	e.mu.Lock()
	for i := range e.Jobs {
		if e.Jobs[i].ID == id {
			e.Jobs = append(e.Jobs[:i], e.Jobs[i+1:]...)
			break
		}
	}
	delete(e.schedules, id)
	e.mu.Unlock()
	return true, nil
}

// LatestBriefing returns the last generated Morning Briefing, optionally regenerating it.
func (e *Engine) LatestBriefing(ctx context.Context, refresh bool) (BriefingSnapshot, error) {
	if !refresh {
		snap := e.State.GetLatestBriefing()
		if strings.TrimSpace(snap.Text) != "" {
			return snap, nil
		}
	}
	e.mu.Lock()
	jobsSnap := make([]JobConfig, len(e.Jobs))
	copy(jobsSnap, e.Jobs)
	e.mu.Unlock()
	for _, j := range jobsSnap {
		if j.Type == TypeBriefing {
			if _, err := e.RunJob(ctx, j.ID, false); err != nil {
				return BriefingSnapshot{}, err
			}
			return e.State.GetLatestBriefing(), nil
		}
	}
	return BriefingSnapshot{}, fmt.Errorf("no briefing pipeline configured")
}

// Health returns a one-line health summary of the Sentinel engine and its local AI worker.
func (e *Engine) Health(ctx context.Context) (string, error) {
	e.mu.Lock()
	total := len(e.Jobs)
	enabledCount := 0
	for _, j := range e.Jobs {
		if j.Enabled {
			enabledCount++
		}
	}
	e.mu.Unlock()
	workerStatus := "disabled"
	if e.Summarizer != nil {
		if h, err := e.Summarizer.Health(ctx); err == nil {
			workerStatus = h
		} else {
			workerStatus = fmt.Sprintf("%s degraded (%v)", e.Summarizer.Name(), err)
		}
	}
	return fmt.Sprintf("sentinel active (%d/%d jobs enabled, worker=%s)", enabledCount, total, workerStatus), nil
}

// WorkerHealth returns a structured status for dashboard badges without leaking verbose dial traces.
func (e *Engine) WorkerHealth(ctx context.Context) (name string, online bool, detail string) {
	if e.Summarizer == nil {
		return "none", true, "deterministic mode"
	}
	name = e.Summarizer.Name()
	h, err := e.Summarizer.Health(ctx)
	if err != nil {
		return name, false, err.Error()
	}
	return name, true, h
}

func (e *Engine) findJob(id string) (JobConfig, bool) {
	target := strings.TrimSpace(id)
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, j := range e.Jobs {
		if j.ID == target {
			return j, true
		}
	}
	return JobConfig{}, false
}

func summarizeJobTarget(j JobConfig) string {
	switch j.Type {
	case TypePrice:
		if j.Price != nil {
			cur := j.Price.Currency
			if cur == "" {
				cur = "BRL"
			}
			return fmt.Sprintf("%s ≤ %.2f — %s", cur, j.Price.TargetPrice, j.Price.URL)
		}
	case TypeJobs:
		if j.Jobs != nil {
			urls := make([]string, 0, len(j.Jobs.Sources))
			for _, s := range j.Jobs.Sources {
				if s.URL != "" {
					urls = append(urls, s.URL)
				}
			}
			return strings.Join(urls, ", ")
		}
	case TypeGitHub:
		if j.GitHub != nil {
			return strings.Join(j.GitHub.Repos, ", ")
		}
	case TypeBriefing:
		if j.Briefing != nil {
			names := make([]string, 0, len(j.Briefing.Sources))
			for _, s := range j.Briefing.Sources {
				if s.Name != "" {
					names = append(names, s.Name)
				} else if s.URL != "" {
					names = append(names, s.URL)
				}
			}
			return strings.Join(names, ", ")
		}
	}
	return ""
}
