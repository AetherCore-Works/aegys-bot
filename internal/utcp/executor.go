package utcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const maxResponseBytes = 16 * 1024

var pathParamPattern = regexp.MustCompile(`\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// Call executes a UTCP tool directly against its configured HTTP endpoint.
func (r *Registry) Call(ctx context.Context, toolName string, args map[string]any) (string, error) {
	if r == nil {
		return "", fmt.Errorf("utcp registry is not initialized")
	}
	bt, ok := r.tools[strings.TrimSpace(toolName)]
	if !ok {
		return "", fmt.Errorf("unknown or inactive UTCP tool %q", toolName)
	}
	if !bt.manual.configured {
		return "", fmt.Errorf("utcp manual %q is not configured", bt.manual.Name)
	}

	consumed := make(map[string]bool)
	resolvedPath, err := substitutePathParams(bt.tool.Path, args, consumed)
	if err != nil {
		return "", fmt.Errorf("utcp %s: %w", bt.tool.Name, err)
	}

	fullURL := strings.TrimRight(bt.manual.resolvedBaseURL, "/") + "/" + strings.TrimLeft(resolvedPath, "/")
	u, err := url.Parse(fullURL)
	if err != nil {
		return "", fmt.Errorf("utcp %s invalid URL: %w", bt.tool.Name, err)
	}

	q := u.Query()
	for _, qp := range bt.tool.QueryParams {
		if val, exists := args[qp]; exists && val != nil {
			s := strings.TrimSpace(fmt.Sprint(val))
			if s != "" {
				q.Set(qp, s)
			}
			consumed[qp] = true
		}
	}
	u.RawQuery = q.Encode()

	method := strings.ToUpper(strings.TrimSpace(bt.tool.Method))
	if method == "" {
		method = http.MethodGet
	}

	var bodyReader io.Reader
	hasJSONBody := false
	if method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch {
		var payload any
		if explicit, ok := args["body"]; ok && explicit != nil {
			payload = explicit
		} else if len(args) > 0 {
			remaining := make(map[string]any)
			for k, v := range args {
				if !consumed[k] {
					remaining[k] = v
				}
			}
			if len(remaining) > 0 {
				payload = remaining
			}
		}
		if payload != nil {
			raw, err := json.Marshal(payload)
			if err != nil {
				return "", fmt.Errorf("utcp %s encode body: %w", bt.tool.Name, err)
			}
			bodyReader = bytes.NewReader(raw)
			hasJSONBody = true
		}
	}

	req, err := http.NewRequestWithContext(ctx, method, u.String(), bodyReader)
	if err != nil {
		return "", fmt.Errorf("utcp %s build request: %w", bt.tool.Name, err)
	}
	if hasJSONBody {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range bt.manual.resolvedHeaders {
		if strings.TrimSpace(k) != "" && v != "" {
			req.Header.Set(k, v)
		}
	}
	applyAuth(req, bt.manual)

	client := r.Client
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("utcp %s request failed: %w", bt.tool.Name, err)
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return "", fmt.Errorf("utcp %s read response: %w", bt.tool.Name, err)
	}
	truncated := len(rawResp) > maxResponseBytes
	if truncated {
		rawResp = rawResp[:maxResponseBytes]
	}

	text := strings.TrimSpace(string(rawResp))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("utcp %s HTTP %d: %s", bt.tool.Name, resp.StatusCode, text)
	}
	if truncated {
		text += "\n... (truncated)"
	}
	if text == "" {
		return fmt.Sprintf("OK (HTTP %d)", resp.StatusCode), nil
	}
	return text, nil
}

func substitutePathParams(pathTmpl string, args map[string]any, consumed map[string]bool) (string, error) {
	var missing []string
	resolved := pathParamPattern.ReplaceAllStringFunc(pathTmpl, func(match string) string {
		sub := pathParamPattern.FindStringSubmatch(match)
		if len(sub) != 2 {
			return match
		}
		key := sub[1]
		val, ok := args[key]
		if !ok || val == nil || strings.TrimSpace(fmt.Sprint(val)) == "" {
			missing = append(missing, key)
			return match
		}
		consumed[key] = true
		return url.PathEscape(strings.TrimSpace(fmt.Sprint(val)))
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("missing required path parameter(s): %s", strings.Join(missing, ", "))
	}
	return resolved, nil
}

func applyAuth(req *http.Request, m *Manual) {
	if m.resolvedToken == "" {
		return
	}
	switch strings.ToLower(strings.TrimSpace(m.Auth.Type)) {
	case "bearer":
		req.Header.Set("Authorization", "Bearer "+m.resolvedToken)
	case "header", "api_key":
		headerName := strings.TrimSpace(m.Auth.Header)
		if headerName == "" {
			headerName = "X-API-Key"
		}
		req.Header.Set(headerName, m.resolvedToken)
	}
}
