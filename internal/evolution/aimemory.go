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

// MemorySuggestion represents an improvement proposal returned by MCP ai-memory (memory_auto_improve).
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

// AIMemoryClient abstracts the MCP ai-memory integration (memory_consolidate / memory_auto_improve).
type AIMemoryClient interface {
	Name() string
	Configured() bool
	Consolidate(ctx context.Context, payload map[string]any) (MemorySyncResult, error)
	AutoImprove(ctx context.Context, payload map[string]any) (MemorySyncResult, error)
	StorePreference(ctx context.Context, kind, text string) error
}

// MCPMemoryClient communicates with an ai-memory MCP server over Streamable HTTP (JSON-RPC 2.0).
type MCPMemoryClient struct {
	Endpoint string
	Token    string
	Client   *http.Client

	mu        sync.Mutex
	sessionID string
	reqID     atomic.Int64
}

// NewMCPMemoryClient creates an MCP JSON-RPC 2.0 client targeting an ai-memory HTTP endpoint.
func NewMCPMemoryClient(endpoint, token string) *MCPMemoryClient {
	return &MCPMemoryClient{
		Endpoint: strings.TrimSpace(endpoint),
		Token:    strings.TrimSpace(token),
		Client:   &http.Client{Timeout: 45 * time.Second},
	}
}

func (m *MCPMemoryClient) Name() string     { return "mcp:ai-memory" }
func (m *MCPMemoryClient) Configured() bool { return m != nil && m.Endpoint != "" }

// Consolidate invokes the MCP `memory_consolidate` tool on ai-memory.
func (m *MCPMemoryClient) Consolidate(ctx context.Context, payload map[string]any) (MemorySyncResult, error) {
	if !m.Configured() {
		return MemorySyncResult{Available: false, Summary: "ai-memory not configured"}, nil
	}
	text, err := m.callTool(ctx, "memory_consolidate", payload)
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

// AutoImprove invokes the MCP `memory_auto_improve` tool on ai-memory.
func (m *MCPMemoryClient) AutoImprove(ctx context.Context, payload map[string]any) (MemorySyncResult, error) {
	if !m.Configured() {
		return MemorySyncResult{Available: false, Summary: "ai-memory not configured"}, nil
	}
	text, err := m.callTool(ctx, "memory_auto_improve", payload)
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

// StorePreference persists an approved preference or rule to ai-memory via `memory_store`.
func (m *MCPMemoryClient) StorePreference(ctx context.Context, kind, text string) error {
	if !m.Configured() || strings.TrimSpace(text) == "" {
		return nil
	}
	_, err := m.callTool(ctx, "memory_store", map[string]any{
		"category": kind,
		"content":  strings.TrimSpace(text),
		"source":   "aegys-evolution-loop",
	})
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
