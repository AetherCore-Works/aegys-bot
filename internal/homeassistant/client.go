package homeassistant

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

// State represents a Home Assistant entity state payload.
type State struct {
	EntityID    string         `json:"entity_id"`
	State       string         `json:"state"`
	Attributes  map[string]any `json:"attributes,omitempty"`
	LastChanged string         `json:"last_changed,omitempty"`
}

// Client talks directly to the Home Assistant REST API.
type Client struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
}

// NewClient creates a Home Assistant REST API client.
func NewClient(baseURL, token string) *Client {
	return &Client{
		BaseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		Token:      strings.TrimSpace(token),
		HTTPClient: &http.Client{Timeout: 10 * time.Second},
	}
}

func (c *Client) httpClient() *http.Client {
	if c != nil && c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func (c *Client) do(ctx context.Context, method, path string, body any) ([]byte, error) {
	if c == nil || c.BaseURL == "" {
		return nil, fmt.Errorf("home assistant URL is not configured")
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("home assistant HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return raw, nil
}

// GetStates returns all entity states from Home Assistant.
func (c *Client) GetStates(ctx context.Context) ([]State, error) {
	raw, err := c.do(ctx, http.MethodGet, "/api/states", nil)
	if err != nil {
		return nil, err
	}
	var out []State
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetState returns the current state of a single entity_id.
func (c *Client) GetState(ctx context.Context, entityID string) (State, error) {
	id := strings.TrimSpace(entityID)
	if id == "" {
		return State{}, fmt.Errorf("entity_id is required")
	}
	raw, err := c.do(ctx, http.MethodGet, "/api/states/"+url.PathEscape(id), nil)
	if err != nil {
		return State{}, err
	}
	var out State
	if err := json.Unmarshal(raw, &out); err != nil {
		return State{}, err
	}
	return out, nil
}

// CallService invokes `/api/services/{domain}/{service}` with the given JSON payload.
func (c *Client) CallService(ctx context.Context, domain, service string, payload map[string]any) error {
	d := strings.TrimSpace(domain)
	s := strings.TrimSpace(service)
	if d == "" || s == "" {
		return fmt.Errorf("domain and service are required")
	}
	_, err := c.do(ctx, http.MethodPost, "/api/services/"+url.PathEscape(d)+"/"+url.PathEscape(s), payload)
	return err
}
