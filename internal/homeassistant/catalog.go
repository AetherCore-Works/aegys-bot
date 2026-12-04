package homeassistant

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// EntityConfig describes a Home Assistant entity and its human-friendly aliases.
type EntityConfig struct {
	EntityID        string   `json:"entity_id"`
	Name            string   `json:"name"`
	Domain          string   `json:"domain,omitempty"`
	Room            string   `json:"room,omitempty"`
	Aliases         []string `json:"aliases,omitempty"`
	DefaultForUsers []string `json:"default_for_users,omitempty"`
}

// Catalog stores configured Home Assistant entities for fast alias and sender-aware resolution.
type Catalog struct {
	entities []EntityConfig
}

// LoadCatalog reads a JSON entity catalog from path. Missing files yield an empty catalog.
func LoadCatalog(path string) (*Catalog, error) {
	p := strings.TrimSpace(path)
	if p == "" {
		return &Catalog{}, nil
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return &Catalog{}, nil
		}
		return nil, err
	}
	var items []EntityConfig
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("parse entities catalog %s: %w", p, err)
	}
	for i := range items {
		if items[i].Domain == "" {
			if dom, _, ok := strings.Cut(items[i].EntityID, "."); ok {
				items[i].Domain = dom
			}
		}
	}
	return &Catalog{entities: items}, nil
}

// Entities returns a copy of all configured entities.
func (c *Catalog) Entities() []EntityConfig {
	if c == nil {
		return nil
	}
	out := make([]EntityConfig, len(c.entities))
	copy(out, c.entities)
	return out
}

// CompactSummary formats a 1-line-per-entity index for lightweight LLM prompts.
func (c *Catalog) CompactSummary() string {
	if c == nil || len(c.entities) == 0 {
		return ""
	}
	var b strings.Builder
	for _, e := range c.entities {
		aliases := strings.Join(e.Aliases, ", ")
		if aliases != "" {
			b.WriteString(fmt.Sprintf("- %s (%s): aliases=[%s]\n", e.EntityID, e.Name, aliases))
		} else {
			b.WriteString(fmt.Sprintf("- %s (%s)\n", e.EntityID, e.Name))
		}
	}
	return strings.TrimSpace(b.String())
}

// Resolve matches a user query against entity_id, name, room, and aliases,
// breaking ties using DefaultForUsers when userID is provided.
func (c *Catalog) Resolve(query, userID string) (EntityConfig, bool) {
	if c == nil || len(c.entities) == 0 {
		return EntityConfig{}, false
	}
	normQuery := normalizeText(query)
	if normQuery == "" {
		return EntityConfig{}, false
	}

	bestScore := 0
	var best EntityConfig
	for _, e := range c.entities {
		score := scoreEntity(e, normQuery, userID)
		if score > bestScore {
			bestScore = score
			best = e
		}
	}
	return best, bestScore > 0
}

func scoreEntity(e EntityConfig, normQuery, userID string) int {
	candidates := make([]string, 0, 2+len(e.Aliases))
	candidates = append(candidates, e.EntityID, e.Name)
	candidates = append(candidates, e.Aliases...)

	score := 0
	for _, cand := range candidates {
		nc := normalizeText(cand)
		if nc == "" {
			continue
		}
		switch {
		case nc == normQuery:
			score = maxInt(score, 100)
		case strings.Contains(normQuery, nc):
			score = maxInt(score, 60+len(nc))
		case strings.Contains(nc, normQuery):
			score = maxInt(score, 40+len(normQuery))
		}
	}
	if score > 0 && userID != "" {
		for _, u := range e.DefaultForUsers {
			if strings.EqualFold(strings.TrimSpace(u), strings.TrimSpace(userID)) {
				score += 15
				break
			}
		}
	}
	return score
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

var accentReplacer = strings.NewReplacer(
	"á", "a", "à", "a", "ã", "a", "â", "a",
	"é", "e", "ê", "e",
	"í", "i",
	"ó", "o", "õ", "o", "ô", "o",
	"ú", "u", "ü", "u",
	"ç", "c",
	"_", " ", "-", " ",
)

func normalizeText(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = accentReplacer.Replace(s)
	return strings.Join(strings.Fields(s), " ")
}
