package sentinel

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// Job types supported by the Sentinel intelligent monitoring engine.
const (
	TypePrice    = "price"
	TypeJobs     = "jobs"
	TypeGitHub   = "github"
	TypeBriefing = "briefing"
)

// Collector types supported for data acquisition.
const (
	CollectorHTTP       = "http"
	CollectorScript     = "script"
	CollectorPlaywright = "playwright"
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

// ConfigFile is the declarative JSON format for Sentinel scheduled pipelines.
type ConfigFile struct {
	DefaultNotify []NotifyTarget `json:"default_notify,omitempty"`
	Jobs          []JobConfig    `json:"jobs"`
}

// JobConfig defines a single scheduled Sentinel monitoring pipeline.
type JobConfig struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Type       string         `json:"type"`      // price | jobs | github | briefing
	Schedule   string         `json:"schedule"`  // 5-field cron or @every 4h / @hourly / @daily / @morning
	Enabled    bool           `json:"enabled"`
	Collector  string         `json:"collector,omitempty"` // http | script | playwright
	UseLocalAI *bool          `json:"use_local_ai,omitempty"`
	Notify     []NotifyTarget `json:"notify,omitempty"`
	TimeoutSec int            `json:"timeout_sec,omitempty"`

	Price    *PriceConfig    `json:"price,omitempty"`
	Jobs     *JobsConfig     `json:"jobs,omitempty"`
	GitHub   *GitHubConfig   `json:"github,omitempty"`
	Briefing *BriefingConfig `json:"briefing,omitempty"`
}

// ShouldUseLocalAI returns true unless explicitly disabled on the job.
func (j JobConfig) ShouldUseLocalAI() bool {
	if j.UseLocalAI == nil {
		return true
	}
	return *j.UseLocalAI
}

// EffectiveCollector returns the normalized collector mode for the job.
func (j JobConfig) EffectiveCollector() string {
	c := strings.ToLower(strings.TrimSpace(j.Collector))
	if c == "" {
		return CollectorHTTP
	}
	return c
}

// EffectiveTimeout returns the job timeout with a safe default.
func (j JobConfig) EffectiveTimeout() time.Duration {
	if j.TimeoutSec <= 0 {
		return 45 * time.Second
	}
	return time.Duration(j.TimeoutSec) * time.Second
}

// ScriptSpec configures a custom script or Playwright extraction step.
type ScriptSpec struct {
	Command         string   `json:"command,omitempty"`
	Args            []string `json:"args,omitempty"`
	WaitSelector    string   `json:"wait_selector,omitempty"`
	ExtractSelector string   `json:"extract_selector,omitempty"`
}

// PriceConfig configures a target price and stock monitor.
type PriceConfig struct {
	ProductName     string            `json:"product_name"`
	URL             string            `json:"url"`
	Headers         map[string]string `json:"headers,omitempty"`
	TargetPrice     float64           `json:"target_price"`
	Currency        string            `json:"currency,omitempty"`
	MinDropPercent  float64           `json:"min_drop_percent,omitempty"`
	NotifyOnRestock bool              `json:"notify_on_restock,omitempty"`
	PriceJSONPath   string            `json:"price_json_path,omitempty"`
	PriceRegex      string            `json:"price_regex,omitempty"`
	StockJSONPath   string            `json:"stock_json_path,omitempty"`
	InStockRegex    string            `json:"in_stock_regex,omitempty"`
	OutOfStockRegex string            `json:"out_of_stock_regex,omitempty"`
	Script          ScriptSpec        `json:"script,omitempty"`
}

// JobSource defines a feed, JSON API, or scraped page for the Jobs Radar.
type JobSource struct {
	Name        string            `json:"name"`
	URL         string            `json:"url"`
	Format      string            `json:"format,omitempty"` // rss | atom | json | html (auto-detected if empty)
	Collector   string            `json:"collector,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	ItemsPath   string            `json:"items_path,omitempty"`
	TitlePath   string            `json:"title_path,omitempty"`
	CompanyPath string            `json:"company_path,omitempty"`
	URLPath     string            `json:"url_path,omitempty"`
	SummaryPath string            `json:"summary_path,omitempty"`
	LocationPath string           `json:"location_path,omitempty"`
	Script      ScriptSpec        `json:"script,omitempty"`
}

// JobsConfig configures the stack-aware Jobs Radar pipeline.
type JobsConfig struct {
	Sources         []JobSource `json:"sources"`
	IncludeKeywords []string    `json:"include_keywords"`
	ExcludeKeywords []string    `json:"exclude_keywords,omitempty"`
	RemoteOnly      bool        `json:"remote_only,omitempty"`
	MaxItems        int         `json:"max_items,omitempty"`
	StackProfile    string      `json:"stack_profile,omitempty"`
}

// GitHubConfig configures the GitHub Releases, PRs, Issues, and CVE Radar.
type GitHubConfig struct {
	APIBaseURL           string   `json:"api_base_url,omitempty"` // defaults to https://api.github.com
	Repos                []string `json:"repos"`                  // e.g. ["golang/go", "AetherCore-Works/aegys-bot"]
	WatchReleases        bool     `json:"watch_releases"`
	WatchPRs             bool     `json:"watch_prs"`
	WatchIssues          bool     `json:"watch_issues"`
	WatchAdvisories      bool     `json:"watch_advisories"`
	IssueLabels          []string `json:"issue_labels,omitempty"`
	PRState              string   `json:"pr_state,omitempty"` // open | closed | all (default: open)
	AdvisoryEcosystems   []string `json:"advisory_ecosystems,omitempty"`
	AdvisoryMinSeverity  string   `json:"advisory_min_severity,omitempty"` // low | medium | high | critical
	MaxItemsPerRepo      int      `json:"max_items_per_repo,omitempty"`
}

// NewsSource defines a feed or JSON source for the Morning Briefing pipeline.
type NewsSource struct {
	Name        string            `json:"name"`
	URL         string            `json:"url"`
	Format      string            `json:"format,omitempty"` // rss | atom | json | html
	Collector   string            `json:"collector,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	ItemsPath   string            `json:"items_path,omitempty"`
	TitlePath   string            `json:"title_path,omitempty"`
	URLPath     string            `json:"url_path,omitempty"`
	SummaryPath string            `json:"summary_path,omitempty"`
	MaxItems    int               `json:"max_items,omitempty"`
	Script      ScriptSpec        `json:"script,omitempty"`
}

// BriefingConfig configures the Morning Briefing / Daily News TL;DR pipeline.
type BriefingConfig struct {
	Title                string       `json:"title,omitempty"`
	Language             string       `json:"language,omitempty"` // e.g. "pt-BR" or "en"
	Sources              []NewsSource `json:"sources"`
	IncludeSentinelLogs  bool         `json:"include_sentinel_logs"`
	DigestWindowHours    int          `json:"digest_window_hours,omitempty"` // defaults to 24
	MaxItemsPerSource    int          `json:"max_items_per_source,omitempty"`
	IncludeKeywords      []string     `json:"include_keywords,omitempty"`
	ExcludeKeywords      []string     `json:"exclude_keywords,omitempty"`
}

// RunResult captures the outcome of a single pipeline execution.
type RunResult struct {
	JobID        string    `json:"job_id"`
	JobName      string    `json:"job_name"`
	Type         string    `json:"type"`
	TriggeredAt  time.Time `json:"triggered_at"`
	DurationMs   int64     `json:"duration_ms"`
	MatchedCount int       `json:"matched_count"`
	ShouldNotify bool      `json:"should_notify"`
	Summary      string    `json:"summary"`
	Error        string    `json:"error,omitempty"`
	DeliveredTo  []string  `json:"delivered_to,omitempty"`
}

// JobStatus provides a concise operational view of a configured Sentinel pipeline.
type JobStatus struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	Type          string     `json:"type"`
	Schedule      string     `json:"schedule"`
	Enabled       bool       `json:"enabled"`
	Custom        bool       `json:"custom,omitempty"`
	Collector     string     `json:"collector"`
	TargetSummary string     `json:"target_summary,omitempty"`
	LastRunAt     *time.Time `json:"last_run_at,omitempty"`
	LastStatus    string     `json:"last_status"`
	LastError     string     `json:"last_error,omitempty"`
	LastMatched   int        `json:"last_matched"`
	NextRunAt     *time.Time `json:"next_run_at,omitempty"`
}

// LoadConfigFile reads a declarative Sentinel JSON file.
// Missing files return an empty ConfigFile without error so minimal setups run out of the box.
func LoadConfigFile(path string) (ConfigFile, error) {
	if strings.TrimSpace(path) == "" {
		return ConfigFile{}, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return ConfigFile{}, nil
		}
		return ConfigFile{}, err
	}
	var cfg ConfigFile
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return ConfigFile{}, fmt.Errorf("parse sentinel config %q: %w", path, err)
	}
	seenIDs := make(map[string]struct{}, len(cfg.Jobs))
	for i := range cfg.Jobs {
		j := &cfg.Jobs[i]
		j.ID = strings.TrimSpace(j.ID)
		j.Name = strings.TrimSpace(j.Name)
		j.Type = strings.ToLower(strings.TrimSpace(j.Type))
		j.Schedule = strings.TrimSpace(j.Schedule)
		j.Collector = strings.ToLower(strings.TrimSpace(j.Collector))
		if j.ID == "" {
			return ConfigFile{}, fmt.Errorf("sentinel job at index %d missing id", i)
		}
		if _, dup := seenIDs[j.ID]; dup {
			return ConfigFile{}, fmt.Errorf("duplicate sentinel job id %q", j.ID)
		}
		seenIDs[j.ID] = struct{}{}
		if j.Name == "" {
			j.Name = j.ID
		}
		switch j.Type {
		case TypePrice, TypeJobs, TypeGitHub, TypeBriefing:
		default:
			return ConfigFile{}, fmt.Errorf("sentinel job %q has unsupported type %q", j.ID, j.Type)
		}
		if j.Schedule != "" {
			if _, err := ParseSchedule(j.Schedule); err != nil {
				return ConfigFile{}, fmt.Errorf("sentinel job %q invalid schedule %q: %w", j.ID, j.Schedule, err)
			}
		}
	}
	return cfg, nil
}
