package utcp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var envVarPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// AuthConfig describes authentication settings for a UTCP manual.
type AuthConfig struct {
	Type   string `json:"type"` // "bearer" | "header" | "api_key" | "none"
	Header string `json:"header,omitempty"`
	Token  string `json:"token,omitempty"`
	Value  string `json:"value,omitempty"`
}

// ToolDef describes a single callable endpoint in a UTCP manual.
type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Method      string         `json:"method"`
	Path        string         `json:"path"`
	QueryParams []string       `json:"query_params,omitempty"`
	BodySchema  map[string]any `json:"body_schema,omitempty"`
	AdminOnly   bool           `json:"admin_only,omitempty"`
}

// Manual represents a declarative UTCP manual loaded from JSON.
type Manual struct {
	ManualVersion string            `json:"manual_version"`
	UTCPVersion   string            `json:"utcp_version"`
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	BaseURL       string            `json:"base_url"`
	Auth          AuthConfig        `json:"auth"`
	Headers       map[string]string `json:"headers,omitempty"`
	OpenAPISpec   string            `json:"openapi_spec,omitempty"`
	Tools         []ToolDef         `json:"tools"`

	resolvedBaseURL string
	resolvedToken   string
	resolvedHeaders map[string]string
	configured      bool
	sourcePath      string
}

// ManualSummary is a lightweight status view of a loaded manual.
type ManualSummary struct {
	Name        string
	Description string
	Configured  bool
	ToolCount   int
	SourcePath  string
}

type boundTool struct {
	manual *Manual
	tool   ToolDef
}

// Registry holds loaded UTCP manuals and executes direct tool calls.
type Registry struct {
	Client  *http.Client
	manuals []*Manual
	tools   map[string]boundTool
	order   []string
}

// LoadDir scans dir for UTCP manuals (`utcp-*.json`, or all `*.json` when dir is named `utcp`)
// and resolves `${ENV_VAR}` placeholders using os.LookupEnv.
func LoadDir(dir string) (*Registry, error) {
	return LoadDirWithEnv(dir, os.LookupEnv)
}

// LoadDirWithEnv loads UTCP manuals from dir using a custom environment lookup function.
func LoadDirWithEnv(dir string, lookup func(string) (string, bool)) (*Registry, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	loadAllJSON := filepath.Base(filepath.Clean(dir)) == "utcp"
	reg := &Registry{
		Client: &http.Client{Timeout: 20 * time.Second},
		tools:  make(map[string]boundTool),
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		if !loadAllJSON && !strings.HasPrefix(name, "utcp-") {
			continue
		}

		fullPath := filepath.Join(dir, name)
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", fullPath, err)
		}

		var probe map[string]json.RawMessage
		if err := json.Unmarshal(raw, &probe); err != nil {
			return nil, fmt.Errorf("parse %s: %w", fullPath, err)
		}
		if _, hasUTCP := probe["utcp_version"]; !hasUTCP {
			if _, hasTools := probe["tools"]; !hasTools {
				continue
			}
		}

		var m Manual
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, fmt.Errorf("decode manual %s: %w", fullPath, err)
		}
		if strings.TrimSpace(m.Name) == "" {
			m.Name = strings.TrimSuffix(strings.TrimPrefix(name, "utcp-"), ".json")
		}
		m.sourcePath = fullPath
		resolveManual(&m, lookup)
		reg.manuals = append(reg.manuals, &m)

		if m.configured {
			for _, t := range m.Tools {
				if strings.TrimSpace(t.Name) == "" {
					continue
				}
				if _, exists := reg.tools[t.Name]; !exists {
					reg.order = append(reg.order, t.Name)
				}
				reg.tools[t.Name] = boundTool{manual: &m, tool: t}
			}
		}
	}
	sort.Strings(reg.order)
	return reg, nil
}

func resolveManual(m *Manual, lookup func(string) (string, bool)) {
	base, baseOK := expandEnv(strings.TrimSpace(m.BaseURL), lookup)
	m.resolvedBaseURL = strings.TrimRight(base, "/")

	rawTok := m.Auth.Token
	if rawTok == "" {
		rawTok = m.Auth.Value
	}
	tok, _ := expandEnv(strings.TrimSpace(rawTok), lookup)
	m.resolvedToken = tok

	if len(m.Headers) > 0 {
		m.resolvedHeaders = make(map[string]string, len(m.Headers))
		for k, v := range m.Headers {
			expanded, _ := expandEnv(v, lookup)
			m.resolvedHeaders[k] = expanded
		}
	}

	pathsOK := true
	for i := range m.Tools {
		p, ok := expandEnv(m.Tools[i].Path, lookup)
		m.Tools[i].Path = p
		if !ok {
			pathsOK = false
		}
	}

	lowerBase := strings.ToLower(m.resolvedBaseURL)
	validScheme := strings.HasPrefix(lowerBase, "http://") || strings.HasPrefix(lowerBase, "https://")
	m.configured = baseOK && pathsOK && m.resolvedBaseURL != "" && validScheme
}

// expandEnv replaces ${VAR} placeholders while leaving single-brace {param} path tokens untouched.
func expandEnv(s string, lookup func(string) (string, bool)) (string, bool) {
	if s == "" {
		return "", true
	}
	allResolved := true
	out := envVarPattern.ReplaceAllStringFunc(s, func(match string) string {
		sub := envVarPattern.FindStringSubmatch(match)
		if len(sub) != 2 {
			allResolved = false
			return ""
		}
		val, ok := lookup(sub[1])
		val = strings.TrimSpace(val)
		if !ok || val == "" {
			allResolved = false
			return ""
		}
		return val
	})
	return out, allResolved
}

// Manuals returns a summary of all discovered manuals (active and unconfigured).
func (r *Registry) Manuals() []ManualSummary {
	if r == nil {
		return nil
	}
	out := make([]ManualSummary, 0, len(r.manuals))
	for _, m := range r.manuals {
		out = append(out, ManualSummary{
			Name:        m.Name,
			Description: m.Description,
			Configured:  m.configured,
			ToolCount:   len(m.Tools),
			SourcePath:  m.sourcePath,
		})
	}
	return out
}

// ActiveToolCount returns the number of callable tools across configured manuals.
func (r *Registry) ActiveToolCount() int {
	if r == nil {
		return 0
	}
	return len(r.order)
}

// CompactCatalog returns a Stage-1 lightweight index (name + 1-line description) for progressive discovery.
func (r *Registry) CompactCatalog() string {
	if r == nil || len(r.order) == 0 {
		return ""
	}
	var b strings.Builder
	for _, name := range r.order {
		bt := r.tools[name]
		desc := strings.TrimSpace(bt.tool.Description)
		if desc == "" {
			desc = fmt.Sprintf("%s %s", strings.ToUpper(bt.tool.Method), bt.tool.Path)
		}
		b.WriteString(fmt.Sprintf("- `%s`: %s\n", name, desc))
	}
	return strings.TrimSpace(b.String())
}

// DescribeTool returns the Stage-2 full schema for a single active tool.
func (r *Registry) DescribeTool(name string) (string, error) {
	if r == nil {
		return "", fmt.Errorf("utcp registry is not initialized")
	}
	bt, ok := r.tools[strings.TrimSpace(name)]
	if !ok {
		return "", fmt.Errorf("unknown or inactive UTCP tool %q", name)
	}

	method := strings.ToUpper(strings.TrimSpace(bt.tool.Method))
	if method == "" {
		method = http.MethodGet
	}
	doc := map[string]any{
		"tool":        bt.tool.Name,
		"manual":      bt.manual.Name,
		"description": bt.tool.Description,
		"method":      method,
		"path":        bt.tool.Path,
	}
	if len(bt.tool.QueryParams) > 0 {
		doc["query_params"] = bt.tool.QueryParams
	}
	if len(bt.tool.BodySchema) > 0 {
		doc["body_schema"] = bt.tool.BodySchema
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw), nil
}
