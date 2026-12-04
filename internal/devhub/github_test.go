package devhub

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func signPayload(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestVerifySignatureAndParseWebhook(t *testing.T) {
	body := []byte(`{"action":"closed","pull_request":{"number":42,"title":"Add UTCP","merged":true,"html_url":"https://github.com/org/repo/pull/42","user":{"login":"dev1"}},"repository":{"full_name":"org/repo"}}`)
	sig := signPayload("topsecret", body)
	if !VerifySignature("topsecret", body, sig) {
		t.Fatal("expected valid signature")
	}
	if VerifySignature("topsecret", body, "sha256=deadbeef") {
		t.Fatal("expected invalid signature rejected")
	}

	notif, ok, err := ParseWebhook("pull_request", body)
	if err != nil || !ok || !strings.Contains(notif.Text, "PR #42 merged") {
		t.Fatalf("unexpected PR webhook parse: notif=%+v ok=%v err=%v", notif, ok, err)
	}

	// Success workflow_run is ignored; failure is notified
	okRun := []byte(`{"action":"completed","workflow_run":{"name":"CI","conclusion":"success","head_branch":"main"},"repository":{"full_name":"org/repo"}}`)
	if _, ok, err := ParseWebhook("workflow_run", okRun); err != nil || ok {
		t.Fatalf("expected passing workflow_run ignored, got ok=%v err=%v", ok, err)
	}
	failRun := []byte(`{"action":"completed","workflow_run":{"name":"CI","conclusion":"failure","head_branch":"main","html_url":"https://github.com/org/repo/actions/runs/1"},"repository":{"full_name":"org/repo"}}`)
	if n, ok, err := ParseWebhook("workflow_run", failRun); err != nil || !ok || !strings.Contains(n.Text, "CI failure") {
		t.Fatalf("expected failure workflow_run notified, got n=%+v ok=%v err=%v", n, ok, err)
	}

	pushBody := []byte(`{"ref":"refs/heads/main","compare":"https://github.com/org/repo/compare/a...b","pusher":{"name":"ryan"},"commits":[{"message":"feat: init"}],"repository":{"full_name":"org/repo"}}`)
	if n, ok, err := ParseWebhook("push", pushBody); err != nil || !ok || !strings.Contains(n.Text, "1 commit(s)") {
		t.Fatalf("unexpected push parse: n=%+v ok=%v err=%v", n, ok, err)
	}

	issueBody := []byte(`{"action":"opened","issue":{"number":7,"title":"Bug","html_url":"https://github.com/org/repo/issues/7","user":{"login":"gui"}},"repository":{"full_name":"org/repo"}}`)
	if n, ok, err := ParseWebhook("issues", issueBody); err != nil || !ok || !strings.Contains(n.Text, "Issue #7 opened") {
		t.Fatalf("unexpected issue parse: n=%+v ok=%v err=%v", n, ok, err)
	}
}

func TestGitHubClientSummaries(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/org/repo/pulls/42":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number": 42, "title": "Feat PR", "state": "open", "additions": 10, "deletions": 2, "changed_files": 3,
				"html_url": "https://github.com/org/repo/pull/42", "user": map[string]string{"login": "ryan"},
			})
		case "/repos/org/repo/issues/7":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number": 7, "title": "Bug report", "state": "open", "body": "Steps to reproduce",
				"html_url": "https://github.com/org/repo/issues/7", "user": map[string]string{"login": "gui"},
				"labels": []map[string]string{{"name": "bug"}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient("gh-tok")
	c.APIBase = srv.URL

	prOut, err := c.GetPRSummary(context.Background(), "org", "repo", 42)
	if err != nil || !strings.Contains(prOut, "PR #42 — Feat PR") || !strings.Contains(prOut, "+10 / -2") {
		t.Fatalf("GetPRSummary failed: out=%q err=%v", prOut, err)
	}
	issOut, err := c.GetIssueSummary(context.Background(), "org", "repo", 7)
	if err != nil || !strings.Contains(issOut, "Issue #7 — Bug report") || !strings.Contains(issOut, "bug") {
		t.Fatalf("GetIssueSummary failed: out=%q err=%v", issOut, err)
	}
}
