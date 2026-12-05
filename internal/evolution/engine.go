package evolution

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/AetherCore-Works/aegys-bot/internal/channels"
)

// EngineOptions configures the Self-Improving Companion evolution loop.
type EngineOptions struct {
	State            *StateStore
	Worker           Synthesizer
	AIMemory         AIMemoryClient
	Registry         *channels.Registry
	NotifyTargets    []NotifyTarget
	ConsolidateHour  int // 0..23 local hour for off-peak nightly consolidation (default 3)
	MinPromptRepeats int // repeated AI prompts threshold to propose a Fast-Path shortcut (default 3)
	TickInterval     time.Duration
}

// Engine orchestrates telemetry capture, off-peak consolidation (ollama-worker + MCP ai-memory),
// 1-click approval proposals, and live activation of learned rules & Fast-Path commands.
type Engine struct {
	State            *StateStore
	Worker           Synthesizer
	AIMemory         AIMemoryClient
	Registry         *channels.Registry
	NotifyTargets    []NotifyTarget
	ConsolidateHour  int
	MinPromptRepeats int
	TickInterval     time.Duration
	Now              func() time.Time

	OnCommandApproved func(cmd LearnedCommand)

	consolidateMu sync.Mutex
}

// NewEngine initializes an Evolution Engine with safe defaults.
func NewEngine(opts EngineOptions) (*Engine, error) {
	state := opts.State
	if state == nil {
		var err error
		state, err = NewStateStore("")
		if err != nil {
			return nil, err
		}
	}
	hour := opts.ConsolidateHour
	if hour < 0 || hour > 23 {
		hour = 3
	}
	minRepeats := opts.MinPromptRepeats
	if minRepeats <= 1 {
		minRepeats = 3
	}
	tick := opts.TickInterval
	if tick <= 0 {
		tick = 5 * time.Minute
	}
	return &Engine{
		State:            state,
		Worker:           opts.Worker,
		AIMemory:         opts.AIMemory,
		Registry:         opts.Registry,
		NotifyTargets:    opts.NotifyTargets,
		ConsolidateHour:  hour,
		MinPromptRepeats: minRepeats,
		TickInterval:     tick,
		Now:              time.Now,
	}, nil
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// RecordCommand captures slash command usage metrics and optional execution failure.
func (e *Engine) RecordCommand(platform, userID, cmd string, latency time.Duration, errMsg string) {
	cmd = normalizeSlashCommand(cmd)
	if cmd == "" {
		return
	}
	now := e.now()
	var fail *FailureEvent
	if trimmed := strings.TrimSpace(errMsg); trimmed != "" {
		fail = &FailureEvent{
			ID:        shortHash(fmt.Sprintf("%s:%s:%d", cmd, trimmed, now.UnixNano()))[:10],
			At:        now,
			Platform:  strings.ToLower(strings.TrimSpace(platform)),
			UserID:    strings.TrimSpace(userID),
			Command:   cmd,
			Path:      "fast",
			Error:     truncateText(trimmed, 220),
			LatencyMs: latency.Milliseconds(),
		}
	}
	if err := e.State.RecordCommand(cmd, latency.Milliseconds(), fail, now); err != nil {
		log.Printf("[evolution] record command warning: %v", err)
	}
}

// RecordAIPrompt captures AI-Path prompt frequency (for Fast-Path shortcut discovery) and execution errors.
func (e *Engine) RecordAIPrompt(platform, userID, prompt string, latency time.Duration, errMsg string) {
	cleanPrompt := strings.TrimSpace(prompt)
	now := e.now()
	fp := ""
	if len(cleanPrompt) >= 6 {
		fp = promptFingerprint(cleanPrompt)
	}
	var fail *FailureEvent
	if trimmed := strings.TrimSpace(errMsg); trimmed != "" {
		fail = &FailureEvent{
			ID:        shortHash(fmt.Sprintf("ai:%s:%d", trimmed, now.UnixNano()))[:10],
			At:        now,
			Platform:  strings.ToLower(strings.TrimSpace(platform)),
			UserID:    strings.TrimSpace(userID),
			Command:   "/ask",
			Path:      "ai",
			Error:     truncateText(trimmed, 220),
			LatencyMs: latency.Milliseconds(),
		}
	}
	if err := e.State.RecordPromptCluster(fp, truncateText(cleanPrompt, 180), strings.ToLower(strings.TrimSpace(platform)), fail, now); err != nil {
		log.Printf("[evolution] record prompt warning: %v", err)
	}
}

// RecordFeedback stores explicit thumbs-up/down ratings or user corrections.
func (e *Engine) RecordFeedback(platform, userID, convID, rating, correction string) (string, error) {
	rating = strings.ToLower(strings.TrimSpace(rating))
	correction = strings.TrimSpace(correction)
	if rating == "" && correction == "" {
		return "", fmt.Errorf("rating or correction is required")
	}
	kind := "feedback_correction"
	if rating == "up" {
		kind = "feedback_up"
	} else if rating == "down" {
		kind = "feedback_down"
	}
	now := e.now()
	ev := FeedbackEvent{
		ID:             "fb-" + shortHash(fmt.Sprintf("%s:%s:%s:%d", userID, rating, correction, now.UnixNano()))[:8],
		At:             now,
		Platform:       strings.ToLower(strings.TrimSpace(platform)),
		UserID:         strings.TrimSpace(userID),
		ConversationID: strings.TrimSpace(convID),
		Rating:         rating,
		Correction:     truncateText(correction, 320),
	}
	if err := e.State.AddFeedback(ev); err != nil {
		return "", err
	}
	return kind, nil
}

// PromptGuidance returns a concise active-rules block built from approved preferences/refinements.
// Returns "" when no learned rules are active so baseline prompts remain untouched.
func (e *Engine) PromptGuidance() string {
	snap := e.State.Snapshot()
	if len(snap.ActiveRules) == 0 {
		return ""
	}
	rules := snap.ActiveRules
	if len(rules) > 12 {
		rules = rules[len(rules)-12:]
	}
	var b strings.Builder
	b.WriteString("[Aegys Learned Preferences & Operational Rules]\n")
	for _, r := range rules {
		b.WriteString("- " + strings.TrimSpace(r.Text) + "\n")
	}
	return strings.TrimSpace(b.String())
}

// LearnedCommands returns all approved dynamic Fast-Path commands persisted in state.
func (e *Engine) LearnedCommands() []LearnedCommand {
	return e.State.Snapshot().LearnedCommands
}

// Start runs the lightweight off-peak nightly consolidation scheduler until ctx is canceled.
func (e *Engine) Start(ctx context.Context) {
	log.Printf("[evolution] off-peak scheduler started (hour=%02d:00, min_repeats=%d, ai_memory=%v)",
		e.ConsolidateHour, e.MinPromptRepeats, e.AIMemory != nil && e.AIMemory.Configured())

	ticker := time.NewTicker(e.TickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			log.Println("[evolution] scheduler stopped")
			return
		case <-ticker.C:
			e.Tick(ctx)
		}
	}
}

// Tick checks whether the current local time is inside the off-peak consolidation window and due to run.
func (e *Engine) Tick(ctx context.Context) bool {
	now := e.now()
	if now.Hour() != e.ConsolidateHour {
		return false
	}
	snap := e.State.Snapshot()
	if !snap.LastConsolidatedAt.IsZero() && now.Sub(snap.LastConsolidatedAt) < 20*time.Hour {
		return false
	}
	runCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	run, added, err := e.Consolidate(runCtx, true)
	if err != nil {
		log.Printf("[evolution] off-peak consolidation warning: %v", err)
		return false
	}
	log.Printf("[evolution] off-peak consolidation done (worker=%s, ai_memory=%s, new_proposals=%d, duration=%dms)",
		run.WorkerUsed, run.AIMemoryStatus, len(added), run.DurationMs)
	return true
}

// Consolidate executes an off-peak or on-demand self-improvement cycle:
//  1. Aggregates telemetry (top commands, repeated AI prompts, recurring errors, user corrections).
//  2. Syncs with MCP ai-memory (memory_consolidate + memory_auto_improve) when configured.
//  3. Runs local ollama-worker synthesis (with deterministic fallback when Ollama is offline).
//  4. Persists deduplicated proposals and optionally delivers a 1-click Evolution Report to chat.
func (e *Engine) Consolidate(ctx context.Context, notify bool) (ConsolidationRun, []Proposal, error) {
	e.consolidateMu.Lock()
	defer e.consolidateMu.Unlock()

	started := e.now()
	snap := e.State.Snapshot()

	topCmds := sortedCommandMetrics(snap.CommandMetrics, 10)
	repeated := repeatedPromptClusters(snap.PromptClusters, e.MinPromptRepeats, 8)
	var unconsumedFeedback []FeedbackEvent
	consumedIDs := make(map[string]bool)
	for _, fb := range snap.Feedback {
		if !fb.Consumed {
			unconsumedFeedback = append(unconsumedFeedback, fb)
			consumedIDs[fb.ID] = true
		}
	}
	recentFailures := snap.Failures
	if len(recentFailures) > 20 {
		recentFailures = recentFailures[len(recentFailures)-20:]
	}

	var candidates []Proposal
	aiMemStatus := "not_configured"
	var aiMemSummary string

	// Step 1: MCP ai-memory (memory_consolidate + memory_auto_improve) using strict MCP tool schemas.
	if e.AIMemory != nil && e.AIMemory.Configured() {
		multiPage := false
		minConf := 0.7
		consRes, consErr := e.AIMemory.Consolidate(ctx, ConsolidateParams{
			MultiPage:    &multiPage,
			Instructions: buildConsolidationInstructions(topCmds, repeated, recentFailures, unconsumedFeedback),
		})
		impRes, impErr := e.AIMemory.AutoImprove(ctx, AutoImproveParams{
			MinConfidence: &minConf,
		})
		switch {
		case consErr == nil && impErr == nil:
			aiMemStatus = "consolidated+auto_improved"
			aiMemSummary = strings.TrimSpace(consRes.Summary + " " + impRes.Summary)
		case consErr == nil:
			aiMemStatus = "consolidated_only"
			aiMemSummary = consRes.Summary
		case impErr == nil:
			aiMemStatus = "auto_improved_only"
			aiMemSummary = impRes.Summary
		default:
			aiMemStatus = fmt.Sprintf("unreachable (%v)", consErr)
		}
		for _, sug := range append(consRes.Suggestions, impRes.Suggestions...) {
			if prop, ok := proposalFromMemorySuggestion(sug, started); ok {
				candidates = append(candidates, prop)
			}
		}
	}

	// Step 2: Local ollama-worker synthesis (zero cloud cost), falling back to deterministic heuristics.
	workerUsed := "deterministic"
	hasSignals := len(repeated) > 0 || len(unconsumedFeedback) > 0 || len(recentFailures) >= 2
	if hasSignals && e.Worker != nil {
		synthIn := SynthesisInput{
			TopCommands:      topCmds,
			RepeatedPrompts:  repeated,
			RecentFailures:   recentFailures,
			PendingFeedback:  unconsumedFeedback,
			ExistingRules:    snap.ActiveRules,
			ExistingCommands: snap.LearnedCommands,
		}
		if synthProps, err := e.Worker.Synthesize(ctx, synthIn); err == nil {
			workerUsed = e.Worker.Name()
			for _, sp := range synthProps {
				if prop, ok := proposalFromSynthesis(sp, workerUsed, started); ok {
					candidates = append(candidates, prop)
				}
			}
		} else {
			workerUsed = "deterministic (ollama fallback)"
		}
	}

	// Deterministic analyzer guarantees repeated prompts, user corrections, and recurring failures
	// always produce concrete proposals even when Ollama is offline or omitted an item.
	if hasSignals {
		candidates = append(candidates, e.deterministicProposals(repeated, unconsumedFeedback, recentFailures, snap.LearnedCommands, started)...)
	}

	run := ConsolidationRun{
		At:             started,
		DurationMs:     time.Since(started).Milliseconds(),
		WorkerUsed:     workerUsed,
		AIMemoryStatus: aiMemStatus,
	}

	added, err := e.State.AddProposals(candidates, consumedIDs, run)
	if err != nil {
		return run, nil, err
	}
	run.NewProposals = len(added)
	if len(added) > 0 {
		run.Summary = fmt.Sprintf("Generated %d new improvement proposal(s) via %s (ai-memory: %s).", len(added), workerUsed, aiMemStatus)
	} else {
		run.Summary = fmt.Sprintf("Consolidation complete via %s (ai-memory: %s); no new proposals needed.", workerUsed, aiMemStatus)
	}
	if aiMemSummary != "" {
		run.Summary += " " + truncateText(aiMemSummary, 160)
	}

	// Step 3: Proactively deliver 1-click Evolution Report when new proposals were created.
	if notify && len(added) > 0 && e.Registry != nil && len(e.NotifyTargets) > 0 {
		rep := e.Report(ctx)
		text, buttons := FormatReport(rep)
		for _, t := range e.NotifyTargets {
			if sendErr := e.Registry.SendWithButtons(ctx, t.Platform, t.Recipient, text, buttons); sendErr != nil {
				log.Printf("[evolution] notify %s:%s failed: %v", t.Platform, t.Recipient, sendErr)
			}
		}
	}

	return run, added, nil
}

func (e *Engine) deterministicProposals(
	repeated []PromptCluster,
	feedback []FeedbackEvent,
	failures []FailureEvent,
	existingCmds []LearnedCommand,
	now time.Time,
) []Proposal {
	var out []Proposal
	existingCmdMap := make(map[string]bool, len(existingCmds))
	for _, c := range existingCmds {
		existingCmdMap[strings.ToLower(c.Name)] = true
	}

	// 1. Repeated AI prompts -> Fast-Path shortcut proposals
	for _, cl := range repeated {
		slug := suggestSlashCommand(cl.Sample)
		if existingCmdMap[strings.ToLower(slug)] {
			continue
		}
		fp := "shortcut:" + cl.Fingerprint
		if e.State.HasProposalFingerprint(fp) {
			continue
		}
		out = append(out, Proposal{
			ID:             "evo-" + shortHash(fp)[:8],
			Kind:           KindFastPathShortcut,
			Title:          fmt.Sprintf("Atalho %s (%dx repetido)", slug, cl.Count),
			Rationale:      fmt.Sprintf("Prompt repetido %d vezes: %q", cl.Count, truncateText(cl.Sample, 90)),
			Status:         StatusPending,
			Source:         "deterministic",
			CommandName:    slug,
			CommandDesc:    truncateText(cl.Sample, 72),
			PromptTemplate: strings.TrimSpace(cl.Sample) + " {{input}}",
			Fingerprint:    fp,
			CreatedAt:      now,
		})
	}

	// 2. Explicit user corrections -> preference / prompt refinement proposals
	for _, fb := range feedback {
		corr := strings.TrimSpace(fb.Correction)
		if corr == "" {
			continue
		}
		fp := "correction:" + promptFingerprint(corr)
		if e.State.HasProposalFingerprint(fp) {
			continue
		}
		kind := KindPromptRefinement
		lower := strings.ToLower(corr)
		if strings.Contains(lower, "prefer") || strings.Contains(lower, "sempre") ||
			strings.Contains(lower, "always") || strings.Contains(lower, "portugu") ||
			strings.Contains(lower, "concis") || strings.Contains(lower, "curt") {
			kind = KindPreference
		}
		out = append(out, Proposal{
			ID:          "evo-" + shortHash(fp)[:8],
			Kind:        kind,
			Title:       truncateText("Regra: "+corr, 64),
			Rationale:   "Sugerido a partir de correção direta via /feedback.",
			Status:      StatusPending,
			Source:      "deterministic",
			RuleText:    truncateText(corr, 200),
			Fingerprint: fp,
			CreatedAt:   now,
		})
	}

	// 3. Recurring execution failures (>= 2 similar errors) -> error mitigation proposals
	errCounts := make(map[string]int)
	errSamples := make(map[string]FailureEvent)
	for _, f := range failures {
		key := strings.ToLower(f.Command) + "|" + promptFingerprint(f.Error)
		errCounts[key]++
		errSamples[key] = f
	}
	for key, count := range errCounts {
		if count < 2 {
			continue
		}
		sample := errSamples[key]
		fp := "err:" + shortHash(key)[:12]
		if e.State.HasProposalFingerprint(fp) {
			continue
		}
		cmdLabel := sample.Command
		if cmdLabel == "" {
			cmdLabel = sample.Path
		}
		out = append(out, Proposal{
			ID:          "evo-" + shortHash(fp)[:8],
			Kind:        KindErrorMitigation,
			Title:       truncateText(fmt.Sprintf("Mitigar erro em %s (%dx)", cmdLabel, count), 64),
			Rationale:   fmt.Sprintf("Erro recorrente (%dx): %s", count, truncateText(sample.Error, 120)),
			Status:      StatusPending,
			Source:      "deterministic",
			RuleText:    fmt.Sprintf("When handling %s, guard against recurring error: %s", cmdLabel, truncateText(sample.Error, 120)),
			Fingerprint: fp,
			CreatedAt:   now,
		})
	}
	return out
}

func proposalFromSynthesis(sp SynthesizedProposal, source string, now time.Time) (Proposal, bool) {
	kind := normalizeProposalKind(sp.Kind)
	title := strings.TrimSpace(sp.Title)
	if kind == "" || title == "" {
		return Proposal{}, false
	}
	p := Proposal{
		Kind:           kind,
		Title:          truncateText(title, 72),
		Rationale:      truncateText(strings.TrimSpace(sp.Rationale), 220),
		Status:         StatusPending,
		Source:         source,
		CommandName:    normalizeSlashCommand(sp.CommandName),
		CommandDesc:    truncateText(strings.TrimSpace(sp.CommandDesc), 90),
		PromptTemplate: strings.TrimSpace(sp.PromptTemplate),
		RuleText:       truncateText(strings.TrimSpace(sp.RuleText), 220),
		CreatedAt:      now,
	}
	if kind == KindFastPathShortcut {
		if p.CommandName == "" || p.PromptTemplate == "" {
			return Proposal{}, false
		}
		p.Fingerprint = "shortcut-cmd:" + strings.ToLower(p.CommandName)
	} else {
		if p.RuleText == "" {
			p.RuleText = p.Title
		}
		p.Fingerprint = kind + ":" + promptFingerprint(p.RuleText)
	}
	p.ID = "evo-" + shortHash(p.Fingerprint)[:8]
	return p, true
}

func proposalFromMemorySuggestion(ms MemorySuggestion, now time.Time) (Proposal, bool) {
	return proposalFromSynthesis(SynthesizedProposal{
		Kind:           ms.Kind,
		Title:          ms.Title,
		Rationale:      ms.Rationale,
		CommandName:    ms.CommandName,
		CommandDesc:    ms.CommandDesc,
		PromptTemplate: ms.PromptTemplate,
		RuleText:       ms.RuleText,
	}, "ai-memory", now)
}

// DecideProposal approves or rejects a local proposal, immediately applying approved commands/rules.
func (e *Engine) DecideProposal(ctx context.Context, id string, approve bool) (string, bool, error) {
	prop, found, err := e.State.DecideProposal(id, approve, e.now())
	if err != nil || !found {
		return "", found, err
	}
	if !approve {
		return fmt.Sprintf("Proposal `%s` rejected (%s).", prop.ID, prop.Title), true, nil
	}

	switch prop.Kind {
	case KindFastPathShortcut:
		cmd := LearnedCommand{
			Name:           normalizeSlashCommand(prop.CommandName),
			Description:    prop.CommandDesc,
			PromptTemplate: prop.PromptTemplate,
			AdminOnly:      prop.AdminOnly,
			ApprovedAt:     e.now(),
		}
		if cmd.Description == "" {
			cmd.Description = prop.Title
		}
		if e.OnCommandApproved != nil && cmd.Name != "" {
			e.OnCommandApproved(cmd)
		}
		return fmt.Sprintf("Proposal `%s` approved! Activated Fast-Path command `%s` (%s).", prop.ID, cmd.Name, cmd.Description), true, nil

	default:
		ruleText := strings.TrimSpace(prop.RuleText)
		if ruleText == "" {
			ruleText = prop.Title
		}
		memNote := ""
		if e.AIMemory != nil && e.AIMemory.Configured() {
			page := buildEvolutionMemoryPage(prop, ruleText)
			if memErr := e.AIMemory.WritePage(ctx, page); memErr == nil {
				memNote = " (synced to ai-memory)"
			}
		}
		return fmt.Sprintf("Proposal `%s` approved! Active rule applied: _%s_%s.", prop.ID, truncateText(ruleText, 140), memNote), true, nil
	}
}

// Report returns the complete telemetry & evolution loop snapshot.
func (e *Engine) Report(ctx context.Context) Report {
	snap := e.State.Snapshot()
	rep := Report{
		Enabled:            true,
		TopCommands:        sortedCommandMetrics(snap.CommandMetrics, 8),
		TopRepeatedPrompts: repeatedPromptClusters(snap.PromptClusters, 2, 6),
		ActiveRules:        snap.ActiveRules,
		LearnedCommands:    snap.LearnedCommands,
		Proposals:          snap.Proposals,
		LastRun:            snap.LastRun,
		AIMemoryConfigured: e.AIMemory != nil && e.AIMemory.Configured(),
		ConsolidateHour:    e.ConsolidateHour,
	}
	for _, m := range snap.CommandMetrics {
		rep.TotalCommands += m.Count
	}
	rep.TotalFailures = len(snap.Failures)
	if len(snap.Failures) > 5 {
		rep.RecentFailures = snap.Failures[len(snap.Failures)-5:]
	} else {
		rep.RecentFailures = snap.Failures
	}
	for _, fb := range snap.Feedback {
		switch fb.Rating {
		case "up":
			rep.FeedbackUp++
		case "down":
			rep.FeedbackDown++
		}
		if strings.TrimSpace(fb.Correction) != "" {
			rep.FeedbackCorrections++
		}
	}
	for _, p := range snap.Proposals {
		switch p.Status {
		case StatusPending:
			rep.PendingCount++
		case StatusApproved:
			rep.ApprovedCount++
		case StatusRejected:
			rep.RejectedCount++
		}
	}
	if e.Worker != nil {
		rep.WorkerName = e.Worker.Name()
		rep.WorkerOnline, _ = e.Worker.Health(ctx)
	} else {
		rep.WorkerName = "deterministic"
	}
	return rep
}

// FormatReport renders a clean chat report with 1-click Approve/Reject buttons for pending proposals.
func FormatReport(rep Report) (string, []channels.ActionButton) {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("## Evolution Loop (pending: `%d`, approved: `%d`)\n", rep.PendingCount, rep.ApprovedCount))
	workerState := "deterministic"
	if rep.WorkerName != "" {
		if rep.WorkerOnline {
			workerState = rep.WorkerName + " online"
		} else {
			workerState = rep.WorkerName + " fallback"
		}
	}
	aiMemLabel := "off"
	if rep.AIMemoryConfigured {
		aiMemLabel = "mcp:ai-memory"
	}
	b.WriteString(fmt.Sprintf("- **Telemetry:** `%d` cmds · `%d` errors · feedback `+%d / -%d` (`%d` corrections)\n",
		rep.TotalCommands, rep.TotalFailures, rep.FeedbackUp, rep.FeedbackDown, rep.FeedbackCorrections))
	b.WriteString(fmt.Sprintf("- **Consolidation:** `%02d:00` off-peak · worker: `%s` · memory: `%s`\n",
		rep.ConsolidateHour, workerState, aiMemLabel))
	if len(rep.ActiveRules) > 0 || len(rep.LearnedCommands) > 0 {
		b.WriteString(fmt.Sprintf("- **Learned:** `%d` active rule(s) · `%d` dynamic shortcut(s)\n",
			len(rep.ActiveRules), len(rep.LearnedCommands)))
	}
	if rep.LastRun != nil {
		b.WriteString(fmt.Sprintf("- **Last run:** `%s` (%s)\n",
			rep.LastRun.At.Format("2006-01-02 15:04"), rep.LastRun.WorkerUsed))
	}

	var buttons []channels.ActionButton
	shown := 0
	for _, p := range rep.Proposals {
		if !strings.EqualFold(p.Status, StatusPending) {
			continue
		}
		if shown == 0 {
			b.WriteString("\n**Pending Proposals (1-click approval):**\n")
		}
		b.WriteString(fmt.Sprintf("- `%s` [%s]: **%s**\n", p.ID, p.Kind, p.Title))
		if p.Rationale != "" {
			b.WriteString(fmt.Sprintf("  _%s_\n", truncateText(p.Rationale, 120)))
		}
		if shown < 4 {
			row := shown + 1
			shortLbl := truncateText(p.Title, 24)
			buttons = append(buttons,
				channels.ActionButton{Label: "✅ Aprovar " + shortLbl, Command: "/evolution approve " + p.ID, Row: row},
				channels.ActionButton{Label: "❌ Rejeitar", Command: "/evolution reject " + p.ID, Row: row},
			)
		}
		shown++
		if shown >= 8 {
			break
		}
	}
	if shown == 0 {
		b.WriteString("\n_No pending proposals._ Use `/evolution consolidate` to analyze recent telemetry now.")
		buttons = append(buttons, channels.ActionButton{
			Label:   "▶ Consolidar Agora",
			Command: "/evolution consolidate",
			Row:     1,
		})
	} else {
		b.WriteString("\nClick a button below or run `/evolution approve <id>` / `/evolution reject <id>`.")
	}

	return strings.TrimSpace(b.String()), buttons
}

// --- Helpers ---

func buildConsolidationInstructions(
	topCmds []CommandMetric,
	repeated []PromptCluster,
	failures []FailureEvent,
	feedback []FeedbackEvent,
) string {
	var parts []string
	if len(topCmds) > 0 {
		names := make([]string, 0, min(len(topCmds), 5))
		for i := 0; i < len(topCmds) && i < 5; i++ {
			names = append(names, fmt.Sprintf("%s(%dx)", topCmds[i].Name, topCmds[i].Count))
		}
		parts = append(parts, "Top commands: "+strings.Join(names, ", "))
	}
	if len(repeated) > 0 {
		samples := make([]string, 0, min(len(repeated), 3))
		for i := 0; i < len(repeated) && i < 3; i++ {
			samples = append(samples, fmt.Sprintf("%q(%dx)", truncateText(repeated[i].Sample, 60), repeated[i].Count))
		}
		parts = append(parts, "Repeated prompts: "+strings.Join(samples, ", "))
	}
	if len(feedback) > 0 {
		var notes []string
		for _, fb := range feedback {
			if c := strings.TrimSpace(fb.Correction); c != "" {
				notes = append(notes, truncateText(c, 80))
				if len(notes) >= 3 {
					break
				}
			}
		}
		if len(notes) > 0 {
			parts = append(parts, "User feedback corrections: "+strings.Join(notes, "; "))
		}
	}
	if len(failures) > 0 {
		parts = append(parts, fmt.Sprintf("Recent execution failures recorded: %d", len(failures)))
	}
	if len(parts) == 0 {
		return "Consolidate recent Aegys Bot operational memory and preserve active preferences."
	}
	return "Focus consolidation on recent Aegys Bot telemetry signals: " + strings.Join(parts, ". ")
}

func buildEvolutionMemoryPage(prop Proposal, ruleText string) WritePageParams {
	title := strings.TrimSpace(prop.Title)
	if title == "" {
		title = "Aegys Learned Rule " + prop.ID
	}
	slug := strings.TrimPrefix(normalizeSlashCommand(prop.ID), "/")
	if slug == "" {
		slug = shortHash(ruleText)[:8]
	}
	var body strings.Builder
	body.WriteString("# " + title + "\n\n")
	body.WriteString("- **Source:** aegys-evolution-loop (`" + prop.ID + "`)\n")
	body.WriteString("- **Kind:** `" + prop.Kind + "`\n\n")
	body.WriteString("## Rule\n\n")
	body.WriteString(strings.TrimSpace(ruleText) + "\n")
	if rat := strings.TrimSpace(prop.Rationale); rat != "" {
		body.WriteString("\n## Rationale\n\n" + rat + "\n")
	}
	return WritePageParams{
		Path: "_rules/aegys-" + slug + ".md",
		Body: body.String(),
		Kind: prop.Kind,
	}
}

var reNonSlug = regexp.MustCompile(`[^a-z0-9]+`)

func sortedCommandMetrics(m map[string]CommandMetric, limit int) []CommandMetric {
	out := make([]CommandMetric, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].LastUsedAt.After(out[j].LastUsedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func repeatedPromptClusters(m map[string]PromptCluster, minCount, limit int) []PromptCluster {
	var out []PromptCluster
	for _, cl := range m {
		if cl.Count >= minCount {
			out = append(out, cl)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].LastSeenAt.After(out[j].LastSeenAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func normalizeProposalKind(k string) string {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case KindFastPathShortcut, "shortcut", "command", "fast_path":
		return KindFastPathShortcut
	case KindPromptRefinement, "prompt", "rule", "refinement":
		return KindPromptRefinement
	case KindPreference, "pref", "user_preference":
		return KindPreference
	case KindErrorMitigation, "error", "mitigation", "fix":
		return KindErrorMitigation
	default:
		return ""
	}
}

func normalizeSlashCommand(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	if fields := strings.Fields(s); len(fields) > 0 {
		s = fields[0]
	}
	s = strings.TrimPrefix(s, "/")
	s = reNonSlug.ReplaceAllString(foldSimple(s), "-")
	s = strings.Trim(s, "-")
	if s == "" {
		return ""
	}
	if len(s) > 24 {
		s = strings.TrimRight(s[:24], "-")
	}
	return "/" + s
}

var shortcutStopWords = map[string]bool{
	"me": true, "de": true, "da": true, "do": true, "das": true, "dos": true,
	"para": true, "pra": true, "por": true, "favor": true, "com": true, "em": true,
	"no": true, "na": true, "os": true, "as": true, "um": true, "uma": true,
	"que": true, "qual": true, "como": true, "esta": true, "estao": true, "meu": true, "minha": true,
	"the": true, "for": true, "please": true, "show": true, "give": true, "check": true,
	"get": true, "my": true, "our": true, "and": true, "of": true, "to": true, "in": true, "on": true,
}

func suggestSlashCommand(sample string) string {
	folded := foldSimple(sample)
	var picked []string
	for _, tok := range strings.FieldsFunc(folded, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len(tok) < 3 || shortcutStopWords[tok] {
			continue
		}
		picked = append(picked, tok)
		if len(picked) >= 2 {
			break
		}
	}
	if len(picked) == 0 {
		return "/quick-" + shortHash(folded)[:5]
	}
	return normalizeSlashCommand(strings.Join(picked, "-"))
}

func promptFingerprint(s string) string {
	folded := foldSimple(s)
	var tokens []string
	for _, tok := range strings.FieldsFunc(folded, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len(tok) >= 2 {
			tokens = append(tokens, tok)
		}
	}
	norm := strings.Join(tokens, " ")
	if norm == "" {
		norm = strings.TrimSpace(folded)
	}
	return shortHash(norm)[:16]
}

func foldSimple(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		switch r {
		case 'á', 'à', 'â', 'ã', 'ä':
			b.WriteByte('a')
		case 'é', 'è', 'ê', 'ë':
			b.WriteByte('e')
		case 'í', 'ì', 'î', 'ï':
			b.WriteByte('i')
		case 'ó', 'ò', 'ô', 'õ', 'ö':
			b.WriteByte('o')
		case 'ú', 'ù', 'û', 'ü':
			b.WriteByte('u')
		case 'ç':
			b.WriteByte('c')
		case 'ñ':
			b.WriteByte('n')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func truncateText(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return strings.TrimSpace(string(runes[:maxLen-1])) + "…"
}
