package sentinel

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"
)

func (e *Engine) runBriefingJob(ctx context.Context, job JobConfig) (RunResult, error) {
	now := e.now()
	res := RunResult{
		JobID:       job.ID,
		JobName:     job.Name,
		Type:        TypeBriefing,
		TriggeredAt: now,
	}
	cfg := job.Briefing
	if cfg == nil {
		cfg = &BriefingConfig{IncludeSentinelLogs: true}
	}
	title := strings.TrimSpace(cfg.Title)
	if title == "" {
		title = "Aegys Morning Briefing"
	}
	lang := strings.TrimSpace(cfg.Language)
	if lang == "" {
		lang = "pt-BR"
	}
	defaultMax := cfg.MaxItemsPerSource
	if defaultMax <= 0 {
		defaultMax = 5
	}
	windowHours := cfg.DigestWindowHours
	if windowHours <= 0 {
		windowHours = 24
	}

	var newsItems []FeedItem
	seenLinks := make(map[string]struct{})
	var fetchErrs []string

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

		items, err := parseNewsSourceItems(fetched.Body, src)
		if err != nil {
			fetchErrs = append(fetchErrs, fmt.Sprintf("%s parse: %v", src.Name, err))
			continue
		}

		limit := src.MaxItems
		if limit <= 0 {
			limit = defaultMax
		}
		taken := 0
		for _, it := range items {
			if taken >= limit {
				break
			}
			if !matchesBriefingKeywords(it, cfg.IncludeKeywords, cfg.ExcludeKeywords) {
				continue
			}
			dedupKey := strings.ToLower(strings.TrimSpace(it.URL))
			if dedupKey == "" {
				dedupKey = strings.ToLower(strings.TrimSpace(it.Title))
			}
			if _, dup := seenLinks[dedupKey]; dup {
				continue
			}
			seenLinks[dedupKey] = struct{}{}
			newsItems = append(newsItems, it)
			taken++
		}
	}

	var sentinelDigests []DigestEntry
	if cfg.IncludeSentinelLogs {
		cutoff := now.Add(-time.Duration(windowHours) * time.Hour)
		sentinelDigests = e.State.RecentDigestsSince(cutoff)
	}

	totalItems := len(newsItems) + len(sentinelDigests)
	if totalItems == 0 && len(cfg.Sources) > 0 && len(fetchErrs) == len(cfg.Sources) {
		return res, fmt.Errorf("all briefing sources failed: %s", strings.Join(fetchErrs, "; "))
	}

	res.MatchedCount = totalItems
	if totalItems == 0 {
		res.ShouldNotify = false
		res.Summary = fmt.Sprintf("## %s\n_No news items or Sentinel alerts collected._", title)
		return res, nil
	}

	res.ShouldNotify = true
	deterministic := formatBriefingDeterministic(title, now, newsItems, sentinelDigests)
	summary := deterministic

	if job.ShouldUseLocalAI() && e.Summarizer != nil {
		sysPrompt := fmt.Sprintf(
			"You are Aegys Morning Briefing editor. Write a direct, zero-fluff TL;DR briefing in %s using crisp Markdown sections and bullet points. "+
				"Consolidate related stories, preserve key links, and include a dedicated Sentinel Highlights section if alerts are provided.",
			lang,
		)
		aiOut, err := e.Summarizer.Summarize(ctx, sysPrompt, buildBriefingPromptInput(newsItems, sentinelDigests))
		if err == nil && strings.TrimSpace(aiOut) != "" {
			summary = fmt.Sprintf("## %s (%s)\n%s", title, now.Format("2006-01-02"), strings.TrimSpace(aiOut))
		}
	}

	res.Summary = summary
	_ = e.State.SetLatestBriefing(BriefingSnapshot{
		GeneratedAt: now,
		Title:       title,
		Text:        summary,
	})
	return res, nil
}

func parseNewsSourceItems(body []byte, src NewsSource) ([]FeedItem, error) {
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
		return ParseJSONItems(body, src.Name, src.ItemsPath, src.TitlePath, "", src.URLPath, src.SummaryPath, "")
	case "rss", "atom":
		return ParseFeed(body, src.Name)
	case "html":
		return ParseHTMLAnchors(body, src.Name, 30), nil
	default:
		items, err := ParseFeed(body, src.Name)
		if err == nil {
			return items, nil
		}
		return ParseHTMLAnchors(body, src.Name, 30), nil
	}
}

func matchesBriefingKeywords(item FeedItem, include, exclude []string) bool {
	haystack := strings.ToLower(item.Title + " " + item.Summary)
	for _, ex := range exclude {
		kw := strings.ToLower(strings.TrimSpace(ex))
		if kw != "" && strings.Contains(haystack, kw) {
			return false
		}
	}
	if len(include) == 0 {
		return true
	}
	for _, inc := range include {
		kw := strings.ToLower(strings.TrimSpace(inc))
		if kw != "" && strings.Contains(haystack, kw) {
			return true
		}
	}
	return false
}

func formatBriefingDeterministic(title string, now time.Time, news []FeedItem, digests []DigestEntry) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("## %s (%s)\n", title, now.Format("2006-01-02")))

	if len(digests) > 0 {
		b.WriteString("\n**Sentinel Highlights:**\n")
		for _, d := range digests {
			b.WriteString(fmt.Sprintf("- **[%s] %s**: %s\n", strings.ToUpper(d.Type), d.Title, d.Summary))
		}
	}

	if len(news) > 0 {
		b.WriteString("\n**News TL;DR:**\n")
		for _, it := range news {
			line := "- "
			if it.Source != "" {
				line += fmt.Sprintf("[%s] ", it.Source)
			}
			line += fmt.Sprintf("**%s**", it.Title)
			if it.URL != "" {
				line += " — " + it.URL
			}
			b.WriteString(line + "\n")
		}
	}
	return strings.TrimSpace(b.String())
}

func buildBriefingPromptInput(news []FeedItem, digests []DigestEntry) string {
	var b strings.Builder
	if len(digests) > 0 {
		b.WriteString("SENTINEL ALERTS (LAST 24H):\n")
		for i, d := range digests {
			b.WriteString(fmt.Sprintf("%d. [%s] %s: %s\n", i+1, d.Type, d.Title, d.Summary))
		}
		b.WriteString("\n")
	}
	if len(news) > 0 {
		b.WriteString("HEADLINES & ARTICLES:\n")
		for i, it := range news {
			b.WriteString(fmt.Sprintf("%d. [%s] %s\n", i+1, it.Source, it.Title))
			if it.Summary != "" {
				b.WriteString(fmt.Sprintf("   Snippet: %s\n", it.Summary))
			}
			if it.URL != "" {
				b.WriteString(fmt.Sprintf("   URL: %s\n", it.URL))
			}
		}
	}
	return b.String()
}
