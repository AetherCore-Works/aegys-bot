package evolution

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// MemorySuggestion represents an improvement proposal returned by MCP ai-memory.
type MemorySuggestion struct {
	Kind           string `json:"kind"`
	Title          string `json:"title"`
	Rationale      string `json:"rationale"`
	RuleText       string `json:"rule_text,omitempty"`
	CommandName    string `json:"command_name,omitempty"`
	CommandDesc    string `json:"command_desc,omitempty"`
	PromptTemplate string `json:"prompt_template,omitempty"`
}

// MemorySyncResult summarizes an MCP ai-memory consolidation or auto-improve call.
type MemorySyncResult struct {
	Available    bool               `json:"available"`
	Consolidated bool               `json:"consolidated"`
	Improved     bool               `json:"improved"`
	Summary      string             `json:"summary,omitempty"`
	Suggestions  []MemorySuggestion `json:"suggestions,omitempty"`
}

// ConsolidateParams matches the MCP ai-memory `memory_consolidate` input schema.
type ConsolidateParams struct {
	SessionID    string `json:"session_id,omitempty"`
	MultiPage    *bool  `json:"multi_page,omitempty"`
	Instructions string `json:"instructions,omitempty"`
}

// AutoImproveParams matches the MCP ai-memory `memory_auto_improve` input schema.
type AutoImproveParams struct {
	SessionID     string   `json:"session_id,omitempty"`
	MinConfidence *float64 `json:"min_confidence,omitempty"`
}

// WritePageParams matches the MCP ai-memory `memory_write_page` input schema.
type WritePageParams struct {
	Workspace string `json:"workspace,omitempty"`
	Project   string `json:"project,omitempty"`
	Path      string `json:"path"`
	Body      string `json:"body"`
	Kind      string `json:"kind,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

// AIMemoryClient abstracts the MCP ai-memory integration
// (`memory_consolidate`, `memory_auto_improve`, and `memory_write_page`).
type AIMemoryClient interface {
	Name() string
	Configured() bool
	Consolidate(ctx context.Context, params ConsolidateParams) (MemorySyncResult, error)
	AutoImprove(ctx context.Context, params AutoImproveParams) (MemorySyncResult, error)
	WritePage(ctx context.Context, params WritePageParams) error
}

// MCPMemoryClient communicates with an ai-memory MCP server over Streamable HTTP (JSON-RPC 2.0).
type MCPMemoryClient struct {
	Endpoint  string
	Token     string
	Project   string
	Workspace string
	Client    *http.Client

	mu        sync.Mutex
	sessionID string
	reqID     atomic.Int64
}

// NewMCPMemoryClient creates an MCP JSON-RPC 2.0 client targeting an ai-memory HTTP endpoint.
func NewMCPMemoryClient(endpoint, token string) *MCPMemoryClient {
	return &MCPMemoryClient{
		Endpoint: strings.TrimSpace(endpoint),
		Token:    strings.TrimSpace(token),
		Project:  "aegys-bot",
		Client:   &http.Client{Timeout: 45 * time.Second},
	}
}

func (m *MCPMemoryClient) Name() string     { return "mcp:ai-memory" }
func (m *MCPMemoryClient) Configured() bool { return m != nil && m.Endpoint != "" }

// Consolidate invokes the MCP `memory_consolidate` tool using the server's schema
// (`session_id`, `multi_page`, `instructions`).
func (m *MCPMemoryClient) Consolidate(ctx context.Context, params ConsolidateParams) (MemorySyncResult, error) {
	if !m.Configured() {
		return MemorySyncResult{Available: false, Summary: "ai-memory not configured"}, nil
	}
	args := make(map[string]any)
	if sid := strings.TrimSpace(params.SessionID); sid != "" {
		args["session_id"] = sid
	}
	if params.MultiPage != nil {
		args["multi_page"] = *params.MultiPage
	}
	if instr := strings.TrimSpace(params.Instructions); instr != "" {
		args["instructions"] = instr
	}

	text, err := m.callTool(ctx, "memory_consolidate", args)
	if err != nil {
		return MemorySyncResult{Available: false}, err
	}
	res := MemorySyncResult{
		Available:    true,
		Consolidated: true,
		Summary:      truncateText(text, 240),
	}
	res.Suggestions = parseMemorySuggestions(text)
	return res, nil
}

// AutoImprove invokes the MCP `memory_auto_improve` tool using the server's schema
// (`session_id`, `min_confidence`).
func (m *MCPMemoryClient) AutoImprove(ctx context.Context, params AutoImproveParams) (MemorySyncResult, error) {
	if !m.Configured() {
		return MemorySyncResult{Available: false, Summary: "ai-memory not configured"}, nil
	}
	args := make(map[string]any)
	if sid := strings.TrimSpace(params.SessionID); sid != "" {
		args["session_id"] = sid
	}
	if params.MinConfidence != nil && *params.MinConfidence > 0 {
		args["min_confidence"] = *params.MinConfidence
	}

	text, err := m.callTool(ctx, "memory_auto_improve", args)
	if err != nil {
		return MemorySyncResult{Available: false}, err
	}
	res := MemorySyncResult{
		Available: true,
		Improved:  true,
		Summary:   truncateText(text, 240),
	}
	res.Suggestions = parseMemorySuggestions(text)
	return res, nil
}

// WritePage persists an approved rule, preference, or operational note into the ai-memory wiki
// via the `memory_write_page` MCP tool (`path`, `body`, optional `workspace`, `project`, `tags`, `expires_at`).
func (m *MCPMemoryClient) WritePage(ctx context.Context, params WritePageParams) error {
	if !m.Configured() {
		return nil
	}
	pagePath := strings.TrimSpace(params.Path)
	body := strings.TrimSpace(params.Body)
	if pagePath == "" || body == "" {
		return fmt.Errorf("ai-memory memory_write_page requires non-empty path and body")
	}

	args := map[string]any{
		"path": pagePath,
		"body": body,
	}
	if ws := strings.TrimSpace(params.Workspace); ws != "" {
		args["workspace"] = ws
	} else if ws := strings.TrimSpace(m.Workspace); ws != "" {
		args["workspace"] = ws
	}
	if proj := strings.TrimSpace(params.Project); proj != "" {
		args["project"] = proj
	} else if proj := strings.TrimSpace(m.Project); proj != "" {
		args["project"] = proj
	}
	if kind := strings.TrimSpace(params.Kind); kind != "" {
		if len(kind) > 64 {
			kind = kind[:64]
		}
		args["tags"] = []string{kind}
	}
	if exp := strings.TrimSpace(params.ExpiresAt); exp != "" {
		args["expires_at"] = exp
	}

	_, err := m.callTool(ctx, "memory_write_page", args)
	return err
}

func (m *MCPMemoryClient) ensureSession(ctx context.Context) {
	m.mu.Lock()
	hasSess := m.sessionID != ""
	m.mu.Unlock()
	if hasSess {
		return
	}
	initReq := map[string]any{
		"jsonrpc": "2.0",
		"id":      m.reqID.Add(1),
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]string{"name": "aegys-bot", "version": "1.0.0"},
		},
	}
	_, _ = m.rpc(ctx, initReq)
}

func (m *MCPMemoryClient) callTool(ctx context.Context, toolName string, args map[string]any) (string, error) {
	m.ensureSession(ctx)
	if args == nil {
		args = map[string]any{}
	}
	rpcReq := map[string]any{
		"jsonrpc": "2.0",
		"id":      m.reqID.Add(1),
		"method":  "tools/call",
		"params": map[string]any{
			"name":      toolName,
			"arguments": args,
		},
	}
	rawResult, err := m.rpc(ctx, rpcReq)
	if err != nil {
		return "", fmt.Errorf("ai-memory %s failed: %w", toolName, err)
	}

	var toolResp struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StructuredContent any  `json:"structuredContent,omitempty"`
		IsError           bool `json:"isError"`
	}
	if err := json.Unmarshal(rawResult, &toolResp); err != nil {
		return strings.TrimSpace(string(rawResult)), nil
	}

	var parts []string
	for _, c := range toolResp.Content {
		if t := strings.TrimSpace(c.Text); t != "" {
			parts = append(parts, t)
		}
	}
	joined := strings.Join(parts, "\n")
	if joined == "" && toolResp.StructuredContent != nil {
		if b, err := json.Marshal(toolResp.StructuredContent); err == nil {
			joined = string(b)
		}
	}
	if toolResp.IsError {
		if joined == "" {
			joined = "MCP tool returned isError=true"
		}
		return "", fmt.Errorf("ai-memory %s error: %s", toolName, joined)
	}
	return joined, nil
}

func (m *MCPMemoryClient) rpc(ctx context.Context, payload map[string]any) (json.RawMessage, error) {
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.Endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if m.Token != "" {
		req.Header.Set("Authorization", "Bearer "+m.Token)
	}
	m.mu.Lock()
	if m.sessionID != "" {
		req.Header.Set("Mcp-Session-Id", m.sessionID)
	}
	m.mu.Unlock()

	resp, err := m.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if sid := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); sid != "" {
		m.mu.Lock()
		m.sessionID = sid
		m.mu.Unlock()
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/event-stream") {
		body = extractLastSSEData(body)
	}

	var env struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return body, nil
	}
	if env.Error != nil {
		return nil, fmt.Errorf("MCP error (%d): %s", env.Error.Code, env.Error.Message)
	}
	return env.Result, nil
}

func extractLastSSEData(raw []byte) []byte {
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	var last []byte
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if after, ok := strings.CutPrefix(line, "data:"); ok {
			trimmed := strings.TrimSpace(after)
			if trimmed != "" && trimmed != "[DONE]" {
				last = []byte(trimmed)
			}
		}
	}
	if len(last) > 0 {
		return last
	}
	return raw
}

func parseMemorySuggestions(raw string) []MemorySuggestion {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	start := strings.Index(trimmed, "{")
	end := strings.LastIndex(trimmed, "}")
	if start >= 0 && end > start {
		var wrapped struct {
			Suggestions []MemorySuggestion `json:"suggestions"`
			Proposals   []MemorySuggestion `json:"proposals"`
		}
		if err := json.Unmarshal([]byte(trimmed[start:end+1]), &wrapped); err == nil {
			if len(wrapped.Suggestions) > 0 {
				return wrapped.Suggestions
			}
			if len(wrapped.Proposals) > 0 {
				return wrapped.Proposals
			}
		}
	}
	startArr := strings.Index(trimmed, "[")
	endArr := strings.LastIndex(trimmed, "]")
	if startArr >= 0 && endArr > startArr {
		var list []MemorySuggestion
		if err := json.Unmarshal([]byte(trimmed[startArr:endArr+1]), &list); err == nil {
			return list
		}
	}
	return nil
}
