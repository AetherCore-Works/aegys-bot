package homeassistant

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// AskFunc abstracts a single LLM completion call.
type AskFunc func(ctx context.Context, prompt string) (string, error)

// Intent represents a parsed IoT action targeting a Home Assistant entity.
type Intent struct {
	Action   string `json:"action"` // "turn_on" | "turn_off" | "toggle" | "status" | "set_temperature" | "set_brightness"
	EntityID string `json:"entity_id"`
	Domain   string `json:"domain,omitempty"`
	Value    *int   `json:"value,omitempty"`
	Source   string `json:"source,omitempty"` // "fast" | "llm"
}

var intPattern = regexp.MustCompile(`\b(\d{1,3})\b`)

// ParseFast attempts deterministic zero-LLM intent parsing for common PT-BR and EN IoT commands.
func ParseFast(text, userID string, cat *Catalog) (Intent, bool) {
	norm := normalizeText(text)
	if norm == "" {
		return Intent{}, false
	}

	action := detectFastAction(norm)
	if action == "" {
		return Intent{}, false
	}

	entity, ok := cat.Resolve(norm, userID)
	if !ok {
		return Intent{}, false
	}

	intent := Intent{
		Action:   action,
		EntityID: entity.EntityID,
		Domain:   entity.Domain,
		Source:   "fast",
	}
	if action == "set_temperature" || action == "set_brightness" {
		if m := intPattern.FindStringSubmatch(norm); len(m) == 2 {
			if v, err := strconv.Atoi(m[1]); err == nil {
				intent.Value = &v
			}
		}
		if intent.Value == nil {
			return Intent{}, false
		}
	}
	return intent, true
}

func detectFastAction(norm string) string {
	switch {
	case hasAnyPrefixOrWord(norm, "desligar", "desliga", "apagar", "apaga", "turn off", "switch off", "off"):
		return "turn_off"
	case hasAnyPrefixOrWord(norm, "ligar", "liga", "acender", "acende", "turn on", "switch on"):
		return "turn_on"
	case hasAnyPrefixOrWord(norm, "alternar", "alterna", "toggle"):
		return "toggle"
	case hasAnyPrefixOrWord(norm, "status", "estado", "checar", "check"):
		return "status"
	case strings.Contains(norm, "temperatura") || strings.Contains(norm, "graus") || strings.Contains(norm, "temp "):
		return "set_temperature"
	case strings.Contains(norm, "brilho") || strings.Contains(norm, "brightness") || strings.Contains(norm, "%"):
		return "set_brightness"
	default:
		return ""
	}
}

func hasAnyPrefixOrWord(norm string, keywords ...string) bool {
	for _, kw := range keywords {
		if norm == kw || strings.HasPrefix(norm, kw+" ") || strings.Contains(norm, " "+kw+" ") || strings.HasSuffix(norm, " "+kw) {
			return true
		}
	}
	return false
}

// ParseWithAI uses a compact entity catalog prompt to extract a structured Intent JSON from a lightweight LLM.
func ParseWithAI(ctx context.Context, text, userID string, cat *Catalog, ask AskFunc) (Intent, error) {
	if ask == nil {
		return Intent{}, fmt.Errorf("AI parser is not available")
	}
	summary := cat.CompactSummary()
	if summary == "" {
		return Intent{}, fmt.Errorf("home assistant entity catalog is empty")
	}

	prompt := fmt.Sprintf(
		"Extract the Home Assistant IoT intent from the user message.\n"+
			"Sender: %s\nEntities:\n%s\n\n"+
			"Respond ONLY with JSON matching: "+
			`{"action":"turn_on|turn_off|toggle|status|set_temperature|set_brightness","entity_id":"<entity_id>","value":null}`+
			"\nUser message: %s",
		userID, summary, text,
	)

	raw, err := ask(ctx, prompt)
	if err != nil {
		return Intent{}, err
	}
	clean := stripJSONFences(raw)
	var intent Intent
	if err := json.Unmarshal([]byte(clean), &intent); err != nil {
		return Intent{}, fmt.Errorf("invalid IoT intent JSON from AI: %w", err)
	}
	intent.Action = strings.ToLower(strings.TrimSpace(intent.Action))
	intent.EntityID = strings.TrimSpace(intent.EntityID)
	if intent.EntityID == "" || intent.Action == "" {
		return Intent{}, fmt.Errorf("incomplete IoT intent from AI")
	}
	if dom, _, ok := strings.Cut(intent.EntityID, "."); ok {
		intent.Domain = dom
	}
	intent.Source = "llm"
	return intent, nil
}

func stripJSONFences(s string) string {
	clean := strings.TrimSpace(s)
	if strings.HasPrefix(clean, "```") {
		lines := strings.Split(clean, "\n")
		if len(lines) >= 3 && strings.HasPrefix(strings.TrimSpace(lines[len(lines)-1]), "```") {
			clean = strings.TrimSpace(strings.Join(lines[1:len(lines)-1], "\n"))
		}
	}
	return clean
}

// ExecuteIntent runs a parsed Intent against the Home Assistant REST API and returns a multi-channel summary.
func ExecuteIntent(ctx context.Context, c *Client, cat *Catalog, intent Intent) (string, error) {
	if c == nil {
		return "", fmt.Errorf("home assistant client is not configured")
	}
	domain := intent.Domain
	if domain == "" {
		if dom, _, ok := strings.Cut(intent.EntityID, "."); ok {
			domain = dom
		}
	}
	label := intent.EntityID
	if cat != nil {
		for _, e := range cat.Entities() {
			if e.EntityID == intent.EntityID && e.Name != "" {
				label = fmt.Sprintf("%s (`%s`)", e.Name, e.EntityID)
				break
			}
		}
	}

	switch intent.Action {
	case "status":
		st, err := c.GetState(ctx, intent.EntityID)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Home Assistant: %s is **%s**.", label, st.State), nil
	case "turn_on", "turn_off", "toggle":
		if err := c.CallService(ctx, domain, intent.Action, map[string]any{"entity_id": intent.EntityID}); err != nil {
			return "", err
		}
		return fmt.Sprintf("Home Assistant (%s): `%s` -> **%s**.", intent.Source, label, intent.Action), nil
	case "set_temperature":
		if intent.Value == nil {
			return "", fmt.Errorf("temperature value is required")
		}
		if domain == "" {
			domain = "climate"
		}
		if err := c.CallService(ctx, domain, "set_temperature", map[string]any{
			"entity_id":   intent.EntityID,
			"temperature": *intent.Value,
		}); err != nil {
			return "", err
		}
		return fmt.Sprintf("Home Assistant (%s): %s set to **%d°C**.", intent.Source, label, *intent.Value), nil
	case "set_brightness":
		if intent.Value == nil {
			return "", fmt.Errorf("brightness value is required")
		}
		if domain == "" {
			domain = "light"
		}
		if err := c.CallService(ctx, domain, "turn_on", map[string]any{
			"entity_id":      intent.EntityID,
			"brightness_pct": *intent.Value,
		}); err != nil {
			return "", err
		}
		return fmt.Sprintf("Home Assistant (%s): %s brightness set to **%d%%**.", intent.Source, label, *intent.Value), nil
	default:
		return "", fmt.Errorf("unsupported IoT action %q", intent.Action)
	}
}
