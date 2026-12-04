package utcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// AskFunc abstracts a single LLM turn so internal/utcp stays decoupled from internal/backend.
type AskFunc func(ctx context.Context, prompt string) (string, error)

type directive struct {
	Action string         `json:"utcp_action"` // "describe" | "call"
	Tool   string         `json:"tool"`
	Args   map[string]any `json:"args,omitempty"`
}

// RunProgressiveLoop orchestrates 2-stage progressive UTCP discovery over an LLM backend.
// Stage 1 sends only a compact catalog; Stage 2 injects the full schema only when requested.
func (r *Registry) RunProgressiveLoop(ctx context.Context, userPrompt string, ask AskFunc, maxSteps int) (string, error) {
	if r == nil || r.ActiveToolCount() == 0 {
		return ask(ctx, userPrompt)
	}
	if maxSteps <= 0 {
		maxSteps = 4
	}

	var transcript strings.Builder
	transcript.WriteString("You have access to external tools via UTCP.\n")
	transcript.WriteString("Available tools (compact catalog — names and 1-line summaries):\n")
	transcript.WriteString(r.CompactCatalog())
	transcript.WriteString("\n\nInstructions:\n")
	transcript.WriteString("- If you do NOT need any tool, answer the user directly in plain text.\n")
	transcript.WriteString("- To inspect a tool's full parameters before calling it, reply ONLY with JSON:\n")
	transcript.WriteString(`  {"utcp_action":"describe","tool":"<tool_name>"}` + "\n")
	transcript.WriteString("- To execute a tool directly, reply ONLY with JSON:\n")
	transcript.WriteString(`  {"utcp_action":"call","tool":"<tool_name>","args":{...}}` + "\n\n")
	transcript.WriteString("User request:\n")
	transcript.WriteString(userPrompt)

	var lastReply string
	for step := 0; step < maxSteps; step++ {
		reply, err := ask(ctx, transcript.String())
		if err != nil {
			return "", err
		}
		lastReply = strings.TrimSpace(reply)

		dir, ok := parseDirective(lastReply)
		if !ok {
			return lastReply, nil
		}

		switch strings.ToLower(strings.TrimSpace(dir.Action)) {
		case "describe":
			schema, err := r.DescribeTool(dir.Tool)
			if err != nil {
				transcript.WriteString(fmt.Sprintf("\n\n[UTCP describe error for %q]: %v\nRespond with a valid tool or answer the user directly.", dir.Tool, err))
			} else {
				transcript.WriteString(fmt.Sprintf("\n\n[UTCP schema for %q]:\n%s\nNow call the tool with JSON or answer the user.", dir.Tool, schema))
			}
		case "call":
			out, err := r.Call(ctx, dir.Tool, dir.Args)
			if err != nil {
				transcript.WriteString(fmt.Sprintf("\n\n[UTCP call error for %q]: %v\nExplain the error concisely or try another tool.", dir.Tool, err))
			} else {
				transcript.WriteString(fmt.Sprintf("\n\n[UTCP result from %q]:\n%s\nNow write a clear, concise final answer for the user.", dir.Tool, out))
			}
		default:
			return lastReply, nil
		}
	}

	if lastReply != "" {
		return lastReply, nil
	}
	return "UTCP loop reached maximum steps without a final answer.", nil
}

func parseDirective(text string) (directive, bool) {
	clean := strings.TrimSpace(text)
	if strings.HasPrefix(clean, "```") {
		lines := strings.Split(clean, "\n")
		if len(lines) >= 3 && strings.HasPrefix(strings.TrimSpace(lines[len(lines)-1]), "```") {
			clean = strings.TrimSpace(strings.Join(lines[1:len(lines)-1], "\n"))
		}
	}
	if !strings.HasPrefix(clean, "{") || !strings.HasSuffix(clean, "}") {
		return directive{}, false
	}
	var d directive
	if err := json.Unmarshal([]byte(clean), &d); err != nil {
		return directive{}, false
	}
	action := strings.ToLower(strings.TrimSpace(d.Action))
	if (action != "describe" && action != "call") || strings.TrimSpace(d.Tool) == "" {
		return directive{}, false
	}
	return d, true
}
