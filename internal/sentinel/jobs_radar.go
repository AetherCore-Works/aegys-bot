package sentinel

import (
	"bytes"
	"context"
	"fmt"
	"strings"
)

type matchedJob struct {
	Item     FeedItem
	Keywords []string
}

func (e *Engine) runJobsRadar(ctx context.Context, job JobConfig) (RunResult, error) {
	now := e.now()
	res := RunResult{
		JobID:       job.ID,
		JobName:     job.Name,
		Type:        TypeJobs,
		TriggeredAt: now,
	}
	if job.Jobs == nil || len(job.Jobs.Sources) == 0 {
		return res, fmt.Errorf("jobs radar %q has no sources configured", job.ID)
	}
	cfg := job.Jobs
	maxItems := cfg.MaxItems
	if maxItems <= 0 {
		maxItems = 10
	}

	var matched []matchedJob
	var fetchErrs []string
	var seenBatch []string

	for _, src := range cfg.Sources {
		collectorMode := strings.TrimSpace(src.Collector)
		if collectorMode == "" {
			collectorMode = job.EffectiveCollector()
		}
		fetched, err := e.Collector.Fetch(ctx, FetchRequest{
			Collector:       collectorMode,
			URL:             src.URL,
			Headers:         src.Headers,
			Command:         src.Script.Command,
			Args:            src.Script.Args,
			WaitSelector:    src.Script.WaitSelector,
			ExtractSelector: src.Script.ExtractSelector,
			Timeout:         job.EffectiveTimeout(),
		})
		if err != nil {
			fetchErrs = append(fetchErrs, fmt.Sprintf("%s: %v", src.Name, err))
			continue
		}

		items, err := parseJobSourceItems(fetched.Body, src)
		if err != nil {
			fetchErrs = append(fetchErrs, fmt.Sprintf("%s parse: %v", src.Name, err))
			continue
		}

		for _, it := range items {
			if len(matched) >= maxItems {
				break
			}
			if it.ID == "" || e.State.HasSeen(job.ID, it.ID) {
				continue
			}
			ok, hits := matchesJobCriteria(it, cfg)
			if !ok {
				continue
			}
			matched = append(matched, matchedJob{Item: it, Keywords: hits})
			seenBatch = append(seenBatch, it.ID)
		}
	}

	if len(matched) == 0 && len(fetchErrs) == len(cfg.Sources) {
		return res, fmt.Errorf("all job sources failed: %s", strings.Join(fetchErrs, "; "))
	}

	if len(seenBatch) > 0 {
		_ = e.State.MarkSeen(job.ID, seenBatch...)
	}

	res.MatchedCount = len(matched)
	if len(matched) == 0 {
		res.ShouldNotify = false
		res.Summary = fmt.Sprintf("**%s**: no new jobs matching your stack.", job.Name)
		return res, nil
	}

	res.ShouldNotify = true
	deterministic := formatJobsDeterministic(job.Name, matched)
	summary := deterministic

	if job.ShouldUseLocalAI() && e.Summarizer != nil {
		sysPrompt := buildJobsSystemPrompt(cfg.StackProfile)
		aiOut, err := e.Summarizer.Summarize(ctx, sysPrompt, buildJobsPromptInput(matched))
		if err == nil && strings.TrimSpace(aiOut) != "" {
			summary = fmt.Sprintf("## %s (%d new)\n%s", job.Name, len(matched), strings.TrimSpace(aiOut))
		}
	}

	res.Summary = summary
	_ = e.State.AddDigest(DigestEntry{
		JobID:   job.ID,
		Type:    TypeJobs,
		Title:   job.Name,
		Summary: fmt.Sprintf("%d new matching jobs (top: %s)", len(matched), matched[0].Item.Title),
		At:      now,
	})
	return res, nil
}

func parseJobSourceItems(body []byte, src JobSource) ([]FeedItem, error) {
	format := strings.ToLower(strings.TrimSpace(src.Format))
	trimmed := bytes.TrimSpace(body)
	if format == "" {
		if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
			format = "json"
		} else {
			format = "auto-xml"
		}
	}

	switch format {
	case "json":
		return ParseJSONItems(body, src.Name, src.ItemsPath, src.TitlePath, src.CompanyPath, src.URLPath, src.SummaryPath, src.LocationPath)
	case "rss", "atom":
		return ParseFeed(body, src.Name)
	case "html":
		return ParseHTMLAnchors(body, src.Name, 40), nil
	default:
		items, err := ParseFeed(body, src.Name)
		if err == nil {
			return items, nil
		}
		return ParseHTMLAnchors(body, src.Name, 40), nil
	}
}

func matchesJobCriteria(item FeedItem, cfg *JobsConfig) (bool, []string) {
	haystack := strings.ToLower(strings.Join([]string{
		item.Title,
		item.Company,
		item.Location,
		item.Summary,
	}, " "))

	for _, ex := range cfg.ExcludeKeywords {
		kw := strings.ToLower(strings.TrimSpace(ex))
		if kw != "" && strings.Contains(haystack, kw) {
			return false, nil
		}
	}

	if cfg.RemoteOnly {
		isRemote := false
		for _, token := range []string{"remote", "remoto", "anywhere", "home office", "worldwide", "work from home"} {
			if strings.Contains(haystack, token) {
				isRemote = true
				break
			}
		}
		if !isRemote {
			return false, nil
		}
	}

	if len(cfg.IncludeKeywords) == 0 {
		return true, nil
	}

	var hits []string
	for _, inc := range cfg.IncludeKeywords {
		kw := strings.ToLower(strings.TrimSpace(inc))
		if kw != "" && strings.Contains(haystack, kw) {
			hits = append(hits, inc)
		}
	}
	return len(hits) > 0, hits
}

func formatJobsDeterministic(jobName string, matched []matchedJob) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("## %s (%d new)\n", jobName, len(matched)))
	for _, m := range matched {
		line := fmt.Sprintf("- **%s**", m.Item.Title)
		if m.Item.Company != "" {
			line += " — " + m.Item.Company
		}
		if m.Item.Location != "" {
			line += fmt.Sprintf(" (%s)", m.Item.Location)
		}
		if len(m.Keywords) > 0 {
			line += fmt.Sprintf(" [`%s`]", strings.Join(m.Keywords, "`, `"))
		}
		if m.Item.URL != "" {
			line += " — " + m.Item.URL
		}
		b.WriteString(line + "\n")
	}
	return strings.TrimSpace(b.String())
}

func buildJobsSystemPrompt(stackProfile string) string {
	profile := strings.TrimSpace(stackProfile)
	if profile == "" {
		profile = "software engineering"
	}
	return fmt.Sprintf(
		"You are Aegys Jobs Radar. Filter noise and summarize these newly matched jobs for a developer whose profile is: %s. "+
			"Output concise Markdown bullets (1-2 lines per role): **Role** @ Company — why it fits + exact URL. Never invent URLs or salaries.",
		profile,
	)
}

func buildJobsPromptInput(matched []matchedJob) string {
	var b strings.Builder
	for i, m := range matched {
		b.WriteString(fmt.Sprintf("%d. Title: %s\n", i+1, m.Item.Title))
		if m.Item.Company != "" {
			b.WriteString(fmt.Sprintf("   Company: %s\n", m.Item.Company))
		}
		if m.Item.Location != "" {
			b.WriteString(fmt.Sprintf("   Location: %s\n", m.Item.Location))
		}
		if len(m.Keywords) > 0 {
			b.WriteString(fmt.Sprintf("   Matched Stack: %s\n", strings.Join(m.Keywords, ", ")))
		}
		if m.Item.Summary != "" {
			b.WriteString(fmt.Sprintf("   Notes: %s\n", m.Item.Summary))
		}
		if m.Item.URL != "" {
			b.WriteString(fmt.Sprintf("   URL: %s\n", m.Item.URL))
		}
	}
	return b.String()
}
