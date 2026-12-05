package router

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/AetherCore-Works/aegys-bot/internal/backend"
	"github.com/AetherCore-Works/aegys-bot/internal/channels"
	"github.com/AetherCore-Works/aegys-bot/internal/evolution"
	"github.com/AetherCore-Works/aegys-bot/internal/rbac"
)

// EvolutionController abstracts the local Self-Improving Companion loop (internal/evolution.Engine).
type EvolutionController interface {
	RecordCommand(platform, userID, cmd string, latency time.Duration, errMsg string)
	RecordAIPrompt(platform, userID, prompt string, latency time.Duration, errMsg string)
	RecordFeedback(platform, userID, convID, rating, correction string) (string, error)
	PromptGuidance() string
	LearnedCommands() []evolution.LearnedCommand
	Consolidate(ctx context.Context, notify bool) (evolution.ConsolidationRun, []evolution.Proposal, error)
	DecideProposal(ctx context.Context, id string, approve bool) (string, bool, error)
	Report(ctx context.Context) evolution.Report
}

// SetEvolution attaches the local Evolution Engine, hydrates previously approved dynamic Fast-Path commands,
// and wires live registration so newly approved shortcuts activate immediately without restart.
func (r *Router) SetEvolution(e EvolutionController) {
	r.mu.Lock()
	r.evolution = e
	r.mu.Unlock()
	if e == nil {
		return
	}
	for _, lc := range e.LearnedCommands() {
		r.RegisterCustomCommand(CustomCommand{
			Name:           lc.Name,
			Description:    lc.Description,
			PromptTemplate: lc.PromptTemplate,
			AdminOnly:      lc.AdminOnly,
		})
	}
	if eng, ok := e.(*evolution.Engine); ok {
		eng.OnCommandApproved = func(lc evolution.LearnedCommand) {
			r.RegisterCustomCommand(CustomCommand{
				Name:           lc.Name,
				Description:    lc.Description,
				PromptTemplate: lc.PromptTemplate,
				AdminOnly:      lc.AdminOnly,
			})
		}
	}
}

func (r *Router) getEvolution() EvolutionController {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.evolution
}

// RegisterCustomCommand dynamically registers or updates a declarative slash command at runtime.
func (r *Router) RegisterCustomCommand(cmd CustomCommand) {
	name := strings.ToLower(strings.TrimSpace(cmd.Name))
	if name == "" {
		return
	}
	if !strings.HasPrefix(name, "/") {
		name = "/" + name
	}
	cmd.Name = name
	r.mu.Lock()
	if r.custom == nil {
		r.custom = make(map[string]CustomCommand)
	}
	r.custom[name] = cmd
	r.mu.Unlock()
}

func (r *Router) lookupCustomCommand(cmd string) (CustomCommand, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.custom[cmd]
	return c, ok
}

func (r *Router) snapshotCustomCommands() []CustomCommand {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]CustomCommand, 0, len(r.custom))
	for _, c := range r.custom {
		out = append(out, c)
	}
	return out
}

func detectResponseFailure(res Response) string {
	if !res.Allowed || res.Path == "denied" {
		return ""
	}
	lower := strings.ToLower(strings.TrimSpace(res.Text))
	if lower == "" {
		return ""
	}
	for _, cue := range []string{
		"ai backend error:",
		"failed to ",
		"error:",
		"unavailable:",
		"task toggle failed:",
		"task trigger failed:",
		"task creation failed:",
		"utcp call error:",
		"home assistant error:",
	} {
		if strings.Contains(lower, cue) {
			return res.Text
		}
	}
	return ""
}

func convertChannelButtons(in []channels.ActionButton) []ActionButton {
	if len(in) == 0 {
		return nil
	}
	out := make([]ActionButton, 0, len(in))
	for _, b := range in {
		out = append(out, ActionButton{
			Label:   b.Label,
			Command: b.Command,
			Row:     b.Row,
		})
	}
	return out
}

func (r *Router) handleFeedback(ctx context.Context, msg InboundMessage, role rbac.Role, arg string) Response {
	localEvo := r.getEvolution()
	remoteEvo, hasRemote := r.ai.(backend.EvolutionBackend)
	if localEvo == nil && !hasRemote {
		return Response{
			Allowed: true,
			Path:    "fast",
			Role:    role.String(),
			Text:    fmt.Sprintf("Active backend `%s` does not support evolution feedback (enable `ENABLE_EVOLUTION=true` for local telemetry).", r.ai.Name()),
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

	var kind string
	var localErr, remoteErr error
	if localEvo != nil {
		kind, localErr = localEvo.RecordFeedback(msg.Platform, msg.UserID, convID, rating, correction)
	}
	if hasRemote {
		rk, err := remoteEvo.SubmitFeedback(ctx, convID, rating, correction)
		if err != nil {
			remoteErr = err
		} else if rk != "" {
			kind = rk
		}
	}

	if localEvo == nil && remoteErr != nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Failed to submit feedback: `%v`", remoteErr)}
	}
	if localErr != nil && (!hasRemote || remoteErr != nil) {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Failed to record feedback: `%v`", localErr)}
	}
	if kind == "" {
		kind = "feedback"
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
	localEvo := r.getEvolution()
	remoteEvo, hasRemote := r.ai.(backend.EvolutionBackend)
	if localEvo == nil && !hasRemote {
		return Response{
			Allowed: true,
			Path:    "fast",
			Role:    role.String(),
			Text:    fmt.Sprintf("Active backend `%s` does not support the evolution loop (set `ENABLE_EVOLUTION=true` to enable local self-improvement).", r.ai.Name()),
		}
	}

	fields := strings.Fields(strings.TrimSpace(arg))
	if len(fields) >= 1 {
		sub := strings.ToLower(fields[0])
		switch sub {
		case "approve", "reject":
			if len(fields) < 2 {
				return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Usage: `/evolution %s <proposal-id>`", sub)}
			}
			id := strings.TrimSpace(fields[1])
			approve := sub == "approve"
			if localEvo != nil {
				msg, found, err := localEvo.DecideProposal(ctx, id, approve)
				if err != nil {
					return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Evolution action failed: `%v`", err)}
				}
				if found {
					return Response{Allowed: true, Path: "fast", Role: role.String(), Text: msg}
				}
			}
			if hasRemote {
				msg, err := remoteEvo.DecideProposal(ctx, id, approve)
				if err != nil {
					return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Evolution action failed: `%v`", err)}
				}
				return Response{Allowed: true, Path: "fast", Role: role.String(), Text: msg}
			}
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Proposal `%s` not found.", id)}

		case "consolidate", "run", "now":
			if localEvo == nil {
				return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Local consolidation requires `ENABLE_EVOLUTION=true`."}
			}
			run, added, err := localEvo.Consolidate(ctx, false)
			if err != nil {
				return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Consolidation failed: `%v`", err)}
			}
			rep := localEvo.Report(ctx)
			repText, chButtons := evolution.FormatReport(rep)
			var b strings.Builder
			b.WriteString(fmt.Sprintf("**Consolidation completed** (`%dms`, worker: `%s`, ai-memory: `%s`, new: `%d`)\n",
				run.DurationMs, run.WorkerUsed, run.AIMemoryStatus, len(added)))
			if run.Summary != "" {
				b.WriteString(run.Summary + "\n")
			}
			b.WriteString("\n" + repText)
			return Response{
				Allowed: true,
				Path:    "fast",
				Role:    role.String(),
				Text:    strings.TrimSpace(b.String()),
				Buttons: convertChannelButtons(chButtons),
			}

		case "stats", "telemetry":
			if localEvo == nil {
				return Response{Allowed: true, Path: "fast", Role: role.String(), Text: "Telemetry breakdown requires `ENABLE_EVOLUTION=true`."}
			}
			return r.formatEvolutionStats(ctx, localEvo, role)
		}
	}

	// Render report with 1-click Approve/Reject buttons.
	if localEvo != nil {
		rep := localEvo.Report(ctx)
		text, chButtons := evolution.FormatReport(rep)
		buttons := convertChannelButtons(chButtons)
		if hasRemote {
			if remoteRep, err := remoteEvo.EvolutionReport(ctx); err == nil && remoteRep.PendingCount > 0 {
				var extra strings.Builder
				extra.WriteString(text)
				extra.WriteString(fmt.Sprintf("\n\n**Gateway Proposals (pending: `%d`):**\n", remoteRep.PendingCount))
				for _, p := range remoteRep.Proposals {
					if !strings.EqualFold(p.Status, "pending") {
						continue
					}
					extra.WriteString(fmt.Sprintf("- `%s` [%s]: %s\n", p.ID, p.Kind, p.Title))
				}
				text = strings.TrimSpace(extra.String())
			}
		}
		return Response{
			Allowed: true,
			Path:    "fast",
			Role:    role.String(),
			Text:    text,
			Buttons: buttons,
		}
	}

	// Fallback: upstream backend.EvolutionBackend only (e.g. agy-gateway without local engine)
	report, err := remoteEvo.EvolutionReport(ctx)
	if err != nil {
		return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Failed to fetch evolution report: `%v`", err)}
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("## Evolution Loop (enabled: `%v`, pending: `%d`)\n", report.Enabled, report.PendingCount))
	var buttons []ActionButton
	shown := 0
	for _, p := range report.Proposals {
		if !strings.EqualFold(p.Status, "pending") {
			continue
		}
		b.WriteString(fmt.Sprintf("- `%s` [%s]: %s\n", p.ID, p.Kind, p.Title))
		if shown < 4 {
			row := shown + 1
			lbl := p.Title
			if len(lbl) > 24 {
				lbl = lbl[:24]
			}
			buttons = append(buttons,
				ActionButton{Label: "✅ Aprovar " + lbl, Command: "/evolution approve " + p.ID, Row: row},
				ActionButton{Label: "❌ Rejeitar", Command: "/evolution reject " + p.ID, Row: row},
			)
		}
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
	return Response{Allowed: true, Path: "fast", Role: role.String(), Text: strings.TrimSpace(b.String()), Buttons: buttons}
}

func (r *Router) formatEvolutionStats(ctx context.Context, evo EvolutionController, role rbac.Role) Response {
	rep := evo.Report(ctx)
	var b strings.Builder
	b.WriteString("## Evolution Telemetry\n")
	if len(rep.TopCommands) > 0 {
		b.WriteString("**Most Used Commands:**\n")
		for _, c := range rep.TopCommands {
			b.WriteString(fmt.Sprintf("- `%s`: `%d` runs (`%d` errors, avg `%dms`)\n", c.Name, c.Count, c.ErrorCount, c.AvgLatencyMs()))
		}
	} else {
		b.WriteString("- _No commands recorded yet._\n")
	}
	if len(rep.TopRepeatedPrompts) > 0 {
		b.WriteString("\n**Repeated AI Prompts (Fast-Path Candidates):**\n")
		for _, cl := range rep.TopRepeatedPrompts {
			b.WriteString(fmt.Sprintf("- `%dx` — %s\n", cl.Count, cl.Sample))
		}
	}
	if len(rep.RecentFailures) > 0 {
		b.WriteString("\n**Recent Execution Failures:**\n")
		for _, f := range rep.RecentFailures {
			b.WriteString(fmt.Sprintf("- `%s` (%s): %s\n", f.Command, f.Platform, f.Error))
		}
	}
	if len(rep.ActiveRules) > 0 {
		b.WriteString("\n**Active Learned Rules:**\n")
		for _, rule := range rep.ActiveRules {
			b.WriteString(fmt.Sprintf("- [%s] %s\n", rule.Kind, rule.Text))
		}
	}
	if len(rep.LearnedCommands) > 0 {
		b.WriteString("\n**Active Dynamic Fast-Path Shortcuts:**\n")
		for _, lc := range rep.LearnedCommands {
			b.WriteString(fmt.Sprintf("- `%s` — %s\n", lc.Name, lc.Description))
		}
	}
	return Response{
		Allowed: true,
		Path:    "fast",
		Role:    role.String(),
		Text:    strings.TrimSpace(b.String()),
		Buttons: []ActionButton{{Label: "▶ Consolidar Agora", Command: "/evolution consolidate", Row: 1}},
	}
}
