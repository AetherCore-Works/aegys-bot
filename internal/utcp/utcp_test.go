package utcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTempFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

func TestLoadDirWithEnvAndCatalog(t *testing.T) {
	dir := t.TempDir()
	writeTempFile(t, dir, "commands.example.json", `[{"name":"/ping"}]`)
	writeTempFile(t, dir, "utcp-active.json", `{
		"utcp_version": "0.1.0",
		"name": "plane",
		"description": "Plane API",
		"base_url": "${PLANE_URL}",
		"auth": {"type": "header", "header": "x-api-key", "token": "${PLANE_KEY}"},
		"tools": [
			{"name": "plane.list_issues", "description": "List issues", "method": "GET", "path": "/projects/{project_id}/issues/"}
		]
	}`)
	writeTempFile(t, dir, "utcp-inactive.json", `{
		"utcp_version": "0.1.0",
		"name": "disbox",
		"description": "Disbox API",
		"base_url": "${MISSING_URL}",
		"tools": [
			{"name": "disbox.history", "description": "History", "method": "GET", "path": "/v1/history"}
		]
	}`)

	env := map[string]string{
		"PLANE_URL": "https://plane.example.com",
		"PLANE_KEY": "secret-key",
	}
	reg, err := LoadDirWithEnv(dir, func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	})
	if err != nil {
		t.Fatalf("LoadDirWithEnv failed: %v", err)
	}

	if got := len(reg.Manuals()); got != 2 {
		t.Fatalf("expected 2 manuals, got %d", got)
	}
	if got := reg.ActiveToolCount(); got != 1 {
		t.Fatalf("expected 1 active tool, got %d", got)
	}
	cat := reg.CompactCatalog()
	if !strings.Contains(cat, "plane.list_issues") || strings.Contains(cat, "disbox.history") {
		t.Fatalf("unexpected catalog: %s", cat)
	}
	schema, err := reg.DescribeTool("plane.list_issues")
	if err != nil || !strings.Contains(schema, "/projects/{project_id}/issues/") {
		t.Fatalf("unexpected DescribeTool: %v %s", err, schema)
	}
}

func TestRegistryCallGETAndPOST(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/workspaces/ws1/projects/p1/issues/":
			if r.Header.Get("x-api-key") != "tok-123" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			if r.URL.Query().Get("state") != "open" {
				http.Error(w, "missing query", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`[{"id":"iss-1","name":"Fix bug"}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/workspaces/ws1/projects/p1/issues/":
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			if body["name"] != "New task" {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"iss-2","sequence_id":42}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	writeTempFile(t, dir, "utcp-plane.json", `{
		"utcp_version": "0.1.0",
		"name": "plane",
		"base_url": "${PLANE_URL}",
		"auth": {"type": "header", "header": "x-api-key", "token": "${PLANE_API_KEY}"},
		"tools": [
			{
				"name": "plane.list_issues",
				"description": "List project issues",
				"method": "GET",
				"path": "/api/v1/workspaces/${PLANE_WORKSPACE_SLUG}/projects/{project_id}/issues/",
				"query_params": ["state"]
			},
			{
				"name": "plane.create_issue",
				"description": "Create issue",
				"method": "POST",
				"path": "/api/v1/workspaces/${PLANE_WORKSPACE_SLUG}/projects/{project_id}/issues/"
			}
		]
	}`)

	env := map[string]string{
		"PLANE_URL":            srv.URL,
		"PLANE_API_KEY":        "tok-123",
		"PLANE_WORKSPACE_SLUG": "ws1",
	}
	reg, err := LoadDirWithEnv(dir, func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	})
	if err != nil {
		t.Fatalf("LoadDirWithEnv: %v", err)
	}

	got, err := reg.Call(context.Background(), "plane.list_issues", map[string]any{
		"project_id": "p1",
		"state":      "open",
	})
	if err != nil || !strings.Contains(got, "Fix bug") {
		t.Fatalf("GET call failed: %v %s", err, got)
	}

	gotPost, err := reg.Call(context.Background(), "plane.create_issue", map[string]any{
		"project_id": "p1",
		"name":       "New task",
	})
	if err != nil || !strings.Contains(gotPost, `"sequence_id":42`) {
		t.Fatalf("POST call failed: %v %s", err, gotPost)
	}

	if _, err := reg.Call(context.Background(), "plane.list_issues", map[string]any{}); err == nil {
		t.Fatalf("expected error for missing path param")
	}
}

func TestRunProgressiveLoopTwoStageDiscovery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/projects/p1/issues/" {
			_, _ = w.Write([]byte(`[{"sequence_id":30,"name":"UTCP Runtime"}]`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	dir := t.TempDir()
	writeTempFile(t, dir, "utcp-plane.json", `{
		"utcp_version": "0.1.0",
		"name": "plane",
		"base_url": "${PLANE_URL}",
		"tools": [
			{"name": "plane.list_issues", "description": "List issues", "method": "GET", "path": "/projects/{project_id}/issues/", "query_params": ["priority"]}
		]
	}`)
	reg, err := LoadDirWithEnv(dir, func(k string) (string, bool) {
		if k == "PLANE_URL" {
			return srv.URL, true
		}
		return "", false
	})
	if err != nil {
		t.Fatalf("LoadDirWithEnv: %v", err)
	}

	step := 0
	ask := func(_ context.Context, prompt string) (string, error) {
		step++
		switch step {
		case 1:
			if strings.Contains(prompt, "query_params") {
				t.Fatalf("Stage 1 prompt should not contain full schema")
			}
			return "```json\n{\"utcp_action\":\"describe\",\"tool\":\"plane.list_issues\"}\n```", nil
		case 2:
			if !strings.Contains(prompt, "query_params") {
				t.Fatalf("Stage 2 prompt should include described schema")
			}
			return `{"utcp_action":"call","tool":"plane.list_issues","args":{"project_id":"p1"}}`, nil
		case 3:
			if !strings.Contains(prompt, "UTCP Runtime") {
				t.Fatalf("Stage 3 prompt should contain tool result, got: %s", prompt)
			}
			return "Issue #30 is UTCP Runtime.", nil
		default:
			t.Fatalf("unexpected step %d", step)
			return "", nil
		}
	}

	out, err := reg.RunProgressiveLoop(context.Background(), "List issues in p1", ask, 4)
	if err != nil {
		t.Fatalf("RunProgressiveLoop failed: %v", err)
	}
	if out != "Issue #30 is UTCP Runtime." {
		t.Fatalf("unexpected final output: %q", out)
	}
}
