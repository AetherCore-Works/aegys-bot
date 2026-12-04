package homeassistant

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

func testCatalog(t *testing.T) *Catalog {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "entities.json")
	content := `[
		{
			"entity_id": "light.bedroom",
			"name": "Bedroom Light",
			"domain": "light",
			"room": "bedroom",
			"aliases": ["luz do quarto", "abajur"],
			"default_for_users": ["telegram:ryan"]
		},
		{
			"entity_id": "light.guest_room",
			"name": "Guest Light",
			"domain": "light",
			"room": "guest",
			"aliases": ["luz do quarto", "quarto hospedes"]
		},
		{
			"entity_id": "climate.bedroom_ac",
			"name": "Bedroom AC",
			"domain": "climate",
			"aliases": ["ar condicionado", "ar do quarto"]
		}
	]`
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write catalog: %v", err)
	}
	cat, err := LoadCatalog(p)
	if err != nil {
		t.Fatalf("LoadCatalog: %v", err)
	}
	return cat
}

func TestCatalogResolveSenderAware(t *testing.T) {
	cat := testCatalog(t)
	ent, ok := cat.Resolve("luz do quarto", "telegram:ryan")
	if !ok || ent.EntityID != "light.bedroom" {
		t.Fatalf("expected light.bedroom for ryan, got ok=%v ent=%+v", ok, ent)
	}
}

func TestParseFastAndExecuteIntent(t *testing.T) {
	var calledPath string
	var calledBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ha-tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/services/"):
			calledPath = r.URL.Path
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &calledBody)
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/states/light.bedroom":
			_, _ = w.Write([]byte(`{"entity_id":"light.bedroom","state":"on"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cat := testCatalog(t)
	client := NewClient(srv.URL, "ha-tok")
	ctx := context.Background()

	intent, ok := ParseFast("ligar luz do quarto", "telegram:ryan", cat)
	if !ok || intent.Action != "turn_on" || intent.EntityID != "light.bedroom" {
		t.Fatalf("unexpected ParseFast result: ok=%v intent=%+v", ok, intent)
	}
	out, err := ExecuteIntent(ctx, client, cat, intent)
	if err != nil || !strings.Contains(out, "turn_on") {
		t.Fatalf("ExecuteIntent failed: %v %s", err, out)
	}
	if calledPath != "/api/services/light/turn_on" || calledBody["entity_id"] != "light.bedroom" {
		t.Fatalf("unexpected HA call: path=%s body=%+v", calledPath, calledBody)
	}

	tempIntent, ok := ParseFast("ajustar temperatura ar condicionado para 22 graus", "", cat)
	if !ok || tempIntent.Action != "set_temperature" || tempIntent.Value == nil || *tempIntent.Value != 22 {
		t.Fatalf("unexpected temperature ParseFast: ok=%v intent=%+v", ok, tempIntent)
	}
	outTemp, err := ExecuteIntent(ctx, client, cat, tempIntent)
	if err != nil || !strings.Contains(outTemp, "22°C") {
		t.Fatalf("ExecuteIntent temp failed: %v %s", err, outTemp)
	}

	stIntent, ok := ParseFast("status luz do quarto", "telegram:ryan", cat)
	if !ok {
		t.Fatalf("expected status fast parse")
	}
	outSt, err := ExecuteIntent(ctx, client, cat, stIntent)
	if err != nil || !strings.Contains(outSt, "**on**") {
		t.Fatalf("ExecuteIntent status failed: %v %s", err, outSt)
	}
}

func TestParseWithAI(t *testing.T) {
	cat := testCatalog(t)
	ask := func(_ context.Context, prompt string) (string, error) {
		if !strings.Contains(prompt, "light.bedroom") {
			t.Fatalf("expected compact catalog in prompt")
		}
		return "```json\n{\"action\":\"turn_off\",\"entity_id\":\"light.bedroom\",\"value\":null}\n```", nil
	}
	intent, err := ParseWithAI(context.Background(), "tá claro demais aqui", "telegram:ryan", cat, ask)
	if err != nil {
		t.Fatalf("ParseWithAI failed: %v", err)
	}
	if intent.Action != "turn_off" || intent.EntityID != "light.bedroom" || intent.Source != "llm" {
		t.Fatalf("unexpected AI intent: %+v", intent)
	}
}
