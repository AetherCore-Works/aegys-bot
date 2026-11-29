package devhub

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Notification represents a formatted GitHub webhook event ready for channel delivery.
type Notification struct {
	Event string
	Title string
	Text  string
	URL   string
}

// VerifySignature validates GitHub's X-Hub-Signature-256 header ("sha256=<hex>").
func VerifySignature(secret string, body []byte, sigHeader string) bool {
	if secret == "" || !strings.HasPrefix(sigHeader, "sha256=") {
		return false
	}
	wantHex := strings.TrimPrefix(sigHeader, "sha256=")
	wantMAC, err := hex.DecodeString(strings.TrimSpace(wantHex))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(mac.Sum(nil), wantMAC)
}

// ParseWebhook converts supported GitHub webhook events into concise notifications.
// Unhandled or noisy events (such as ping or passing workflow runs) return ok=false.
func ParseWebhook(eventType string, body []byte) (Notification, bool, error) {
	ev := strings.ToLower(strings.TrimSpace(eventType))
	switch ev {
	case "ping":
		return Notification{}, false, nil
	case "pull_request":
		var p struct {
			Action      string `json:"action"`
			PullRequest struct {
				Number  int    `json:"number"`
				Title   string `json:"title"`
				HTMLURL string `json:"html_url"`
				Merged  bool   `json:"merged"`
				User    struct {
					Login string `json:"login"`
				} `json:"user"`
			} `json:"pull_request"`
			Repository struct {
				FullName string `json:"full_name"`
			} `json:"repository"`
		}
		if err := json.Unmarshal(body, &p); err != nil {
			return Notification{}, false, err
		}
		verb := ""
		switch p.Action {
		case "opened", "reopened", "ready_for_review":
			verb = p.Action
		case "closed":
			if p.PullRequest.Merged {
				verb = "merged"
			} else {
				verb = "closed"
			}
		default:
			return Notification{}, false, nil
		}
		title := fmt.Sprintf("PR #%d %s (%s)", p.PullRequest.Number, verb, p.Repository.FullName)
		text := fmt.Sprintf("**%s**\n%s (by `%s`)\n%s", title, p.PullRequest.Title, p.PullRequest.User.Login, p.PullRequest.HTMLURL)
		return Notification{Event: "pull_request", Title: title, Text: text, URL: p.PullRequest.HTMLURL}, true, nil

	case "push":
		var p struct {
			Ref     string `json:"ref"`
			Deleted bool   `json:"deleted"`
			Compare string `json:"compare"`
			Pusher  struct {
				Name string `json:"name"`
			} `json:"pusher"`
			Commits []struct {
				Message string `json:"message"`
			} `json:"commits"`
			Repository struct {
				FullName string `json:"full_name"`
			} `json:"repository"`
		}
		if err := json.Unmarshal(body, &p); err != nil {
			return Notification{}, false, err
		}
		if p.Deleted || len(p.Commits) == 0 {
			return Notification{}, false, nil
		}
		branch := strings.TrimPrefix(p.Ref, "refs/heads/")
		lastMsg := strings.SplitN(strings.TrimSpace(p.Commits[len(p.Commits)-1].Message), "\n", 2)[0]
		title := fmt.Sprintf("Push to %s (%s)", p.Repository.FullName, branch)
		text := fmt.Sprintf("**%s** — %d commit(s) by `%s`\nLatest: %s\n%s", title, len(p.Commits), p.Pusher.Name, lastMsg, p.Compare)
		return Notification{Event: "push", Title: title, Text: text, URL: p.Compare}, true, nil

	case "workflow_run":
		var p struct {
			Action      string `json:"action"`
			WorkflowRun struct {
				Name       string `json:"name"`
				Conclusion string `json:"conclusion"`
				HeadBranch string `json:"head_branch"`
				HTMLURL    string `json:"html_url"`
			} `json:"workflow_run"`
			Repository struct {
				FullName string `json:"full_name"`
			} `json:"repository"`
		}
		if err := json.Unmarshal(body, &p); err != nil {
			return Notification{}, false, err
		}
		if p.Action != "completed" {
			return Notification{}, false, nil
		}
		concl := strings.ToLower(strings.TrimSpace(p.WorkflowRun.Conclusion))
		if concl != "failure" && concl != "timed_out" {
			return Notification{}, false, nil
		}
		title := fmt.Sprintf("CI %s: %s (%s)", concl, p.WorkflowRun.Name, p.Repository.FullName)
		text := fmt.Sprintf("**%s**\nBranch: `%s`\n%s", title, p.WorkflowRun.HeadBranch, p.WorkflowRun.HTMLURL)
		return Notification{Event: "workflow_run", Title: title, Text: text, URL: p.WorkflowRun.HTMLURL}, true, nil

	case "issues":
		var p struct {
			Action string `json:"action"`
			Issue  struct {
				Number  int    `json:"number"`
				Title   string `json:"title"`
				HTMLURL string `json:"html_url"`
				User    struct {
					Login string `json:"login"`
				} `json:"user"`
			} `json:"issue"`
			Repository struct {
				FullName string `json:"full_name"`
			} `json:"repository"`
		}
		if err := json.Unmarshal(body, &p); err != nil {
			return Notification{}, false, err
		}
		if p.Action != "opened" && p.Action != "closed" {
			return Notification{}, false, nil
		}
		title := fmt.Sprintf("Issue #%d %s (%s)", p.Issue.Number, p.Action, p.Repository.FullName)
		text := fmt.Sprintf("**%s**\n%s (by `%s`)\n%s", title, p.Issue.Title, p.Issue.User.Login, p.Issue.HTMLURL)
		return Notification{Event: "issues", Title: title, Text: text, URL: p.Issue.HTMLURL}, true, nil

	default:
		return Notification{}, false, nil
	}
}

// Client queries GitHub REST API v3 for concise PR/issue summaries.
type Client struct {
	APIBase    string
	Token      string
	HTTPClient *http.Client
}

// NewClient constructs a GitHub REST API client.
func NewClient(token string) *Client {
	return &Client{
		APIBase:    "https://api.github.com",
		Token:      strings.TrimSpace(token),
		HTTPClient: &http.Client{Timeout: 15 * time.Second},
	}
}

func (c *Client) getJSON(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.APIBase, "/")+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "aegys-bot-devhub")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("github GET %s failed (%d): %s", path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// GetPRSummary fetches a concise summary of a GitHub pull request.
func (c *Client) GetPRSummary(ctx context.Context, owner, repo string, number int) (string, error) {
	var pr struct {
		Number       int    `json:"number"`
		Title        string `json:"title"`
		State        string `json:"state"`
		Merged       bool   `json:"merged"`
		HTMLURL      string `json:"html_url"`
		Additions    int    `json:"additions"`
		Deletions    int    `json:"deletions"`
		ChangedFiles int    `json:"changed_files"`
		User         struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d", url.PathEscape(owner), url.PathEscape(repo), number)
	if err := c.getJSON(ctx, path, &pr); err != nil {
		return "", err
	}
	state := pr.State
	if pr.Merged {
		state = "merged"
	}
	return fmt.Sprintf("**PR #%d — %s**\n- Repo: `%s/%s` | State: `%s` | Author: `%s`\n- Diff: `+%d / -%d` across `%d` file(s)\n- URL: %s",
		pr.Number, pr.Title, owner, repo, state, pr.User.Login, pr.Additions, pr.Deletions, pr.ChangedFiles, pr.HTMLURL), nil
}

// GetIssueSummary fetches a concise summary of a GitHub issue.
func (c *Client) GetIssueSummary(ctx context.Context, owner, repo string, number int) (string, error) {
	var iss struct {
		Number  int    `json:"number"`
		Title   string `json:"title"`
		State   string `json:"state"`
		HTMLURL string `json:"html_url"`
		Body    string `json:"body"`
		User    struct {
			Login string `json:"login"`
		} `json:"user"`
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
	}
	path := fmt.Sprintf("/repos/%s/%s/issues/%d", url.PathEscape(owner), url.PathEscape(repo), number)
	if err := c.getJSON(ctx, path, &iss); err != nil {
		return "", err
	}
	var labelNames []string
	for _, l := range iss.Labels {
		labelNames = append(labelNames, l.Name)
	}
	labels := "none"
	if len(labelNames) > 0 {
		labels = strings.Join(labelNames, ", ")
	}
	snippet := strings.TrimSpace(iss.Body)
	if len(snippet) > 300 {
		snippet = snippet[:297] + "..."
	}
	out := fmt.Sprintf("**Issue #%d — %s**\n- Repo: `%s/%s` | State: `%s` | Author: `%s`\n- Labels: `%s`\n- URL: %s",
		iss.Number, iss.Title, owner, repo, iss.State, iss.User.Login, labels, iss.HTMLURL)
	if snippet != "" {
		out += "\n> " + strings.ReplaceAll(snippet, "\n", " ")
	}
	return out, nil
}
