package disbox

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// HistoryItem models an entry returned by Disbox /v1/history.
type HistoryItem struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Token      string `json:"token"`
	LinkToken  string `json:"link_token"`
	Size       int64  `json:"size"`
	SizeHuman  string `json:"size_human"`
	MediaType  string `json:"media_type"`
	CreatedAt  string `json:"created_at"`
}

// QueueItem represents an active download enriched with optional progress info.
type QueueItem struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Status   string  `json:"status"`
	Progress float64 `json:"progress"`
	Speed    string  `json:"speed,omitempty"`
}

// SearchResult models a search hit returned by Disbox /v1/search.
type SearchResult struct {
	Title    string `json:"title"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Year     string `json:"year"`
	Quality  string `json:"quality"`
	Size     string `json:"size"`
	Magnet   string `json:"magnet"`
	URL      string `json:"url"`
}

// Client talks to Disbox's /v1 REST API with Bearer token authentication.
type Client struct {
	BaseURL    string
	APIToken   string
	HTTPClient *http.Client
}

// NewClient constructs a Disbox REST client.
func NewClient(baseURL, apiToken string) *Client {
	return &Client{
		BaseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		APIToken:   strings.TrimSpace(apiToken),
		HTTPClient: &http.Client{Timeout: 15 * time.Second},
	}
}

func (c *Client) doJSON(ctx context.Context, method, path string, payload any, out any) error {
	if c.BaseURL == "" {
		return fmt.Errorf("DISBOX_URL not configured")
	}
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.APIToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIToken)
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("disbox %s %s failed (%d): %s", method, path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return err
		}
	}
	return nil
}

// History fetches recent Disbox history items capped at limit (default 8).
func (c *Client) History(ctx context.Context, limit int) ([]HistoryItem, error) {
	if limit <= 0 {
		limit = 8
	}
	var items []HistoryItem
	if err := c.doJSON(ctx, http.MethodGet, "/v1/history", nil, &items); err != nil {
		return nil, err
	}
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

// Queue filters active items from /v1/history and enriches progress via /v1/progress.
func (c *Client) Queue(ctx context.Context) ([]QueueItem, error) {
	var items []HistoryItem
	if err := c.doJSON(ctx, http.MethodGet, "/v1/history", nil, &items); err != nil {
		return nil, err
	}
	var active []QueueItem
	var tokens []string
	tokenIdx := make(map[string]int)

	for _, it := range items {
		st := strings.ToLower(strings.TrimSpace(it.Status))
		switch st {
		case "queued", "downloading", "processing", "converting", "pending", "active":
			tok := strings.TrimSpace(it.LinkToken)
			if tok == "" {
				tok = strings.TrimSpace(it.Token)
			}
			if tok != "" {
				tokenIdx[tok] = len(active)
				tokens = append(tokens, tok)
			}
			active = append(active, QueueItem{
				ID:     it.ID,
				Name:   it.Name,
				Status: it.Status,
			})
		}
	}

	if len(tokens) > 0 {
		var progMap map[string]struct {
			Progress float64 `json:"progress"`
			Speed    string  `json:"speed"`
			Status   string  `json:"status"`
		}
		if err := c.doJSON(ctx, http.MethodGet, "/v1/progress?tokens="+url.QueryEscape(strings.Join(tokens, ",")), nil, &progMap); err == nil {
			for tok, p := range progMap {
				if idx, ok := tokenIdx[tok]; ok {
					active[idx].Progress = p.Progress
					active[idx].Speed = p.Speed
					if p.Status != "" {
						active[idx].Status = p.Status
					}
				}
			}
		}
	}
	return active, nil
}

// AddTorrent queues a magnet link via POST /v1/add-torrent.
func (c *Client) AddTorrent(ctx context.Context, magnet string) (string, error) {
	magnet = strings.TrimSpace(magnet)
	if magnet == "" {
		return "", fmt.Errorf("magnet link is required")
	}
	var res struct {
		Success bool   `json:"success"`
		QueueID string `json:"queue_id"`
		Message string `json:"message"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/v1/add-torrent", map[string]string{"link": magnet}, &res); err != nil {
		return "", err
	}
	if res.QueueID != "" {
		return fmt.Sprintf("Torrent queued on Disbox (`%s`).", res.QueueID), nil
	}
	if res.Message != "" {
		return res.Message, nil
	}
	return "Torrent queued on Disbox.", nil
}

// Search queries Disbox /v1/search and decodes either a JSON array or {"results": [...]}.
func (c *Client) Search(ctx context.Context, query, searchType string) ([]SearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, fmt.Errorf("search query is required")
	}
	path := "/v1/search?query=" + url.QueryEscape(query)
	if st := strings.TrimSpace(searchType); st != "" {
		path += "&type=" + url.QueryEscape(st)
	}
	var raw json.RawMessage
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &raw); err != nil {
		return nil, err
	}
	var list []SearchResult
	if err := json.Unmarshal(raw, &list); err == nil {
		return list, nil
	}
	var wrapped struct {
		Results []SearchResult `json:"results"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil {
		return wrapped.Results, nil
	}
	return nil, fmt.Errorf("unexpected disbox search response")
}
