package disbox

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDisboxClientEndpoints(t *testing.T) {
	var seenAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/v1/history":
			_ = json.NewEncoder(w).Encode([]HistoryItem{
				{ID: "h1", Name: "Ubuntu 24.04", Status: "downloading", LinkToken: "tok-1"},
				{ID: "h2", Name: "Arch ISO", Status: "completed", SizeHuman: "900 MB"},
			})
		case "/v1/progress":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tok-1": map[string]any{"progress": 64.5, "speed": "12 MB/s"},
			})
		case "/v1/add-torrent":
			var body struct {
				Link string `json:"link"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if !strings.HasPrefix(body.Link, "magnet:?") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "queue_id": "q-99", "message": "queued"})
		case "/v1/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": []SearchResult{{Title: "Inception", Year: "2010", Quality: "1080p"}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "disbox-tok")
	ctx := context.Background()

	hist, err := c.History(ctx, 5)
	if err != nil || len(hist) != 2 || seenAuth != "Bearer disbox-tok" {
		t.Fatalf("History failed: hist=%+v auth=%q err=%v", hist, seenAuth, err)
	}

	q, err := c.Queue(ctx)
	if err != nil || len(q) != 1 || q[0].Progress != 64.5 || q[0].Speed != "12 MB/s" {
		t.Fatalf("Queue failed: q=%+v err=%v", q, err)
	}

	msg, err := c.AddTorrent(ctx, "magnet:?xt=urn:btih:123456")
	if err != nil || !strings.Contains(msg, "q-99") {
		t.Fatalf("AddTorrent failed: msg=%q err=%v", msg, err)
	}

	res, err := c.Search(ctx, "Inception", "")
	if err != nil || len(res) != 1 || res[0].Title != "Inception" {
		t.Fatalf("Search failed: res=%+v err=%v", res, err)
	}
}
