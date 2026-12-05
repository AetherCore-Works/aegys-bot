package sentinel

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

type githubEvent struct {
	UniqueID string
	Kind     string // release | cve | pr | issue
	Repo     string
	Title    string
	Meta     string
	URL      string
	Body     string
}

func (e *Engine) runGitHubRadar(ctx context.Context, job JobConfig) (RunResult, error) {
	now := e.now()
	res := RunResult{
		JobID:       job.ID,
		JobName:     job.Name,
		Type:        TypeGitHub,
		TriggeredAt: now,
	}
	if job.GitHub == nil {
		return res, fmt.Errorf("github radar %q missing github configuration", job.ID)
	}
	cfg := job.GitHub
	if len(cfg.Repos) == 0 && len(cfg.AdvisoryEcosystems) == 0 {
		return res, fmt.Errorf("github radar %q has no repos or advisory_ecosystems configured", job.ID)
	}

	baseURL := strings.TrimRight(strings.TrimSpace(cfg.APIBaseURL), "/")
	if baseURL == "" {
		baseURL = "https://api.github.com"
	}
	limit := cfg.MaxItemsPerRepo
	if limit <= 0 {
		limit = 5
	}
	prState := strings.TrimSpace(cfg.PRState)
	if prState == "" {
		prState = "open"
	}

	headers := map[string]string{
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
	}
	if strings.TrimSpace(e.GitHubToken) != "" {
		headers["Authorization"] = "Bearer " + strings.TrimSpace(e.GitHubToken)
	}

	var events []githubEvent
	var fetchErrs []string
	totalChecks := 0

	for _, repo := range cfg.Repos {
		repo = strings.TrimSpace(repo)
		if repo == "" || !strings.Contains(repo, "/") {
			continue
		}

		if cfg.WatchReleases {
			totalChecks++
			endpoint := fmt.Sprintf("%s/repos/%s/releases?per_page=%d", baseURL, repo, limit)
			fetched, err := e.Collector.Fetch(ctx, FetchRequest{
				Collector: CollectorHTTP,
				URL:       endpoint,
				Headers:   headers,
				Timeout:   job.EffectiveTimeout(),
			})
			if err != nil {
				fetchErrs = append(fetchErrs, fmt.Sprintf("%s releases: %v", repo, err))
			} else {
				var rels []struct {
					ID          int64  `json:"id"`
					TagName     string `json:"tag_name"`
					Name        string `json:"name"`
					HTMLURL     string `json:"html_url"`
					Body        string `json:"body"`
					Draft       bool   `json:"draft"`
					Prerelease  bool   `json:"prerelease"`
					PublishedAt string `json:"published_at"`
				}
				if err := json.Unmarshal(fetched.Body, &rels); err == nil {
					for _, rel := range rels {
						if rel.Draft {
							continue
						}
						uid := fmt.Sprintf("release:%s:%s", repo, rel.TagName)
						if e.State.HasSeen(job.ID, uid) {
							continue
						}
						title := strings.TrimSpace(rel.Name)
						if title == "" {
							title = rel.TagName
						}
						meta := rel.TagName
						if rel.Prerelease {
							meta += " (pre-release)"
						}
						events = append(events, githubEvent{
							UniqueID: uid,
							Kind:     "release",
							Repo:     repo,
							Title:    title,
							Meta:     meta,
							URL:      rel.HTMLURL,
							Body:     truncateText(StripHTML(rel.Body), 280),
						})
					}
				}
			}
		}

		if cfg.WatchPRs {
			totalChecks++
			endpoint := fmt.Sprintf("%s/repos/%s/pulls?state=%s&sort=updated&direction=desc&per_page=%d",
				baseURL, repo, url.QueryEscape(prState), limit)
			fetched, err := e.Collector.Fetch(ctx, FetchRequest{
				Collector: CollectorHTTP,
				URL:       endpoint,
				Headers:   headers,
				Timeout:   job.EffectiveTimeout(),
			})
			if err != nil {
				fetchErrs = append(fetchErrs, fmt.Sprintf("%s pulls: %v", repo, err))
			} else {
				var prs []struct {
					Number  int    `json:"number"`
					Title   string `json:"title"`
					State   string `json:"state"`
					HTMLURL string `json:"html_url"`
					Body    string `json:"body"`
					User    struct {
						Login string `json:"login"`
					} `json:"user"`
				}
				if err := json.Unmarshal(fetched.Body, &prs); err == nil {
					for _, pr := range prs {
						uid := fmt.Sprintf("pr:%s:#%d:%s", repo, pr.Number, pr.State)
						if e.State.HasSeen(job.ID, uid) {
							continue
						}
						events = append(events, githubEvent{
							UniqueID: uid,
							Kind:     "pr",
							Repo:     repo,
							Title:    fmt.Sprintf("#%d %s", pr.Number, pr.Title),
							Meta:     fmt.Sprintf("%s by @%s", pr.State, pr.User.Login),
							URL:      pr.HTMLURL,
							Body:     truncateText(StripHTML(pr.Body), 220),
						})
					}
				}
			}
		}

		if cfg.WatchIssues {
			totalChecks++
			endpoint := fmt.Sprintf("%s/repos/%s/issues?state=open&per_page=%d", baseURL, repo, limit)
			if len(cfg.IssueLabels) > 0 {
				endpoint += "&labels=" + url.QueryEscape(strings.Join(cfg.IssueLabels, ","))
			}
			fetched, err := e.Collector.Fetch(ctx, FetchRequest{
				Collector: CollectorHTTP,
				URL:       endpoint,
				Headers:   headers,
				Timeout:   job.EffectiveTimeout(),
			})
			if err != nil {
				fetchErrs = append(fetchErrs, fmt.Sprintf("%s issues: %v", repo, err))
			} else {
				var issues []struct {
					Number      int    `json:"number"`
					Title       string `json:"title"`
					HTMLURL     string `json:"html_url"`
					Body        string `json:"body"`
					PullRequest any    `json:"pull_request"`
					Labels      []struct {
						Name string `json:"name"`
					} `json:"labels"`
				}
				if err := json.Unmarshal(fetched.Body, &issues); err == nil {
					for _, iss := range issues {
						if iss.PullRequest != nil {
							continue // PRs are handled by WatchPRs
						}
						uid := fmt.Sprintf("issue:%s:#%d", repo, iss.Number)
						if e.State.HasSeen(job.ID, uid) {
							continue
						}
						var lbls []string
						for _, l := range iss.Labels {
							if l.Name != "" {
								lbls = append(lbls, l.Name)
							}
						}
						events = append(events, githubEvent{
							UniqueID: uid,
							Kind:     "issue",
							Repo:     repo,
							Title:    fmt.Sprintf("#%d %s", iss.Number, iss.Title),
							Meta:     strings.Join(lbls, ", "),
							URL:      iss.HTMLURL,
							Body:     truncateText(StripHTML(iss.Body), 220),
						})
					}
				}
			}
		}

		if cfg.WatchAdvisories {
			totalChecks++
			endpoint := fmt.Sprintf("%s/repos/%s/security-advisories?per_page=%d", baseURL, repo, limit)
			fetched, err := e.Collector.Fetch(ctx, FetchRequest{
				Collector: CollectorHTTP,
				URL:       endpoint,
				Headers:   headers,
				Timeout:   job.EffectiveTimeout(),
			})
			if err != nil {
				fetchErrs = append(fetchErrs, fmt.Sprintf("%s advisories: %v", repo, err))
			} else {
				events = append(events, parseGitHubAdvisories(fetched.Body, repo, job.ID, cfg.AdvisoryMinSeverity, e.State)...)
			}
		}
	}

	if cfg.WatchAdvisories && len(cfg.AdvisoryEcosystems) > 0 {
		for _, eco := range cfg.AdvisoryEcosystems {
			eco = strings.TrimSpace(eco)
			if eco == "" {
				continue
			}
			totalChecks++
			endpoint := fmt.Sprintf("%s/advisories?ecosystem=%s&per_page=%d", baseURL, url.QueryEscape(eco), limit)
			if sev := strings.ToLower(strings.TrimSpace(cfg.AdvisoryMinSeverity)); sev != "" {
				endpoint += "&severity=" + url.QueryEscape(sev)
			}
			fetched, err := e.Collector.Fetch(ctx, FetchRequest{
				Collector: CollectorHTTP,
				URL:       endpoint,
				Headers:   headers,
				Timeout:   job.EffectiveTimeout(),
			})
			if err != nil {
				fetchErrs = append(fetchErrs, fmt.Sprintf("ecosystem %s advisories: %v", eco, err))
			} else {
				events = append(events, parseGitHubAdvisories(fetched.Body, "ecosystem:"+eco, job.ID, cfg.AdvisoryMinSeverity, e.State)...)
			}
		}
	}

	if len(events) == 0 && totalChecks > 0 && len(fetchErrs) == totalChecks {
		return res, fmt.Errorf("all github requests failed: %s", strings.Join(fetchErrs, "; "))
	}

	seenIDs := make([]string, 0, len(events))
	for _, ev := range events {
		seenIDs = append(seenIDs, ev.UniqueID)
	}
	if len(seenIDs) > 0 {
		_ = e.State.MarkSeen(job.ID, seenIDs...)
	}

	res.MatchedCount = len(events)
	if len(events) == 0 {
		res.ShouldNotify = false
		res.Summary = fmt.Sprintf("**%s**: no new releases, PRs, issues, or CVEs.", job.Name)
		return res, nil
	}

	res.ShouldNotify = true
	deterministic := formatGitHubDeterministic(job.Name, events)
	summary := deterministic

	if job.ShouldUseLocalAI() && e.Summarizer != nil {
		sysPrompt := "You are Aegys GitHub & CVE Radar. Summarize these new GitHub releases, security advisories/CVEs, PRs, and issues into concise, high-signal Markdown bullets. Highlight CVEs and breaking changes first, and always keep exact repository names, version/CVE IDs, and links."
		aiOut, err := e.Summarizer.Summarize(ctx, sysPrompt, buildGitHubPromptInput(events))
		if err == nil && strings.TrimSpace(aiOut) != "" {
			summary = fmt.Sprintf("## %s (%d updates)\n%s", job.Name, len(events), strings.TrimSpace(aiOut))
		}
	}

	res.Summary = summary
	_ = e.State.AddDigest(DigestEntry{
		JobID:   job.ID,
		Type:    TypeGitHub,
		Title:   job.Name,
		Summary: fmt.Sprintf("%d GitHub/CVE updates (latest: [%s] %s)", len(events), events[0].Repo, events[0].Title),
		At:      now,
	})
	return res, nil
}

func parseGitHubAdvisories(raw []byte, scope, jobID, minSeverity string, state *StateStore) []githubEvent {
	var advs []struct {
		GHSAID   string `json:"ghsa_id"`
		CVEID    string `json:"cve_id"`
		Summary  string `json:"summary"`
		Severity string `json:"severity"`
		HTMLURL  string `json:"html_url"`
	}
	if err := json.Unmarshal(raw, &advs); err != nil {
		return nil
	}
	var out []githubEvent
	for _, a := range advs {
		if !severityAtLeast(a.Severity, minSeverity) {
			continue
		}
		idToken := a.CVEID
		if idToken == "" {
			idToken = a.GHSAID
		}
		if idToken == "" {
			continue
		}
		uid := fmt.Sprintf("cve:%s:%s", scope, idToken)
		if state.HasSeen(jobID, uid) {
			continue
		}
		out = append(out, githubEvent{
			UniqueID: uid,
			Kind:     "cve",
			Repo:     scope,
			Title:    fmt.Sprintf("%s — %s", idToken, a.Summary),
			Meta:     strings.ToUpper(strings.TrimSpace(a.Severity)),
			URL:      a.HTMLURL,
		})
	}
	return out
}

func severityRank(sev string) int {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "low":
		return 1
	case "medium", "moderate":
		return 2
	case "high":
		return 3
	case "critical":
		return 4
	default:
		return 0
	}
}

func severityAtLeast(got, min string) bool {
	if strings.TrimSpace(min) == "" {
		return true
	}
	return severityRank(got) >= severityRank(min)
}

func formatGitHubDeterministic(jobName string, events []githubEvent) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("## %s (%d updates)\n", jobName, len(events)))
	for _, ev := range events {
		tag := strings.ToUpper(ev.Kind)
		line := fmt.Sprintf("- **[%s] `%s`** — %s", tag, ev.Repo, ev.Title)
		if ev.Meta != "" {
			line += fmt.Sprintf(" (`%s`)", ev.Meta)
		}
		if ev.URL != "" {
			line += " — " + ev.URL
		}
		b.WriteString(line + "\n")
	}
	return strings.TrimSpace(b.String())
}

func buildGitHubPromptInput(events []githubEvent) string {
	var b strings.Builder
	for i, ev := range events {
		b.WriteString(fmt.Sprintf("%d. [%s] %s: %s (%s)\n", i+1, strings.ToUpper(ev.Kind), ev.Repo, ev.Title, ev.Meta))
		if ev.Body != "" {
			b.WriteString(fmt.Sprintf("   Details: %s\n", ev.Body))
		}
		if ev.URL != "" {
			b.WriteString(fmt.Sprintf("   URL: %s\n", ev.URL))
		}
	}
	return b.String()
}
