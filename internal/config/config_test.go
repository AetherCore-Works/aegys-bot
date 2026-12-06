package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaultsAndDotEnv(t *testing.T) {
	dir := t.TempDir()
	envFile := filepath.Join(dir, ".env")
	content := "AEGYS_BOT_NAME=AegysTest\nAEGYS_PORT=9091\nEVOLUTION_INSTANCE=aegys\nADMIN_USER_IDS=discord:111,telegram:222\nENABLE_SENTINEL=true\nSENTINEL_OLLAMA_MODEL=llama3.2:3b\nSENTINEL_NOTIFY_TARGETS=discord:111\n"
	if err := os.WriteFile(envFile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("AEGYS_BOT_NAME", "")
	t.Setenv("AEGYS_PORT", "")
	t.Setenv("EVOLUTION_INSTANCE", "")
	t.Setenv("ADMIN_USER_IDS", "")
	t.Setenv("ENABLE_SENTINEL", "")
	t.Setenv("SENTINEL_OLLAMA_MODEL", "")
	t.Setenv("SENTINEL_NOTIFY_TARGETS", "")
	_ = os.Unsetenv("AEGYS_BOT_NAME")
	_ = os.Unsetenv("AEGYS_PORT")
	_ = os.Unsetenv("EVOLUTION_INSTANCE")
	_ = os.Unsetenv("ADMIN_USER_IDS")
	_ = os.Unsetenv("ENABLE_SENTINEL")
	_ = os.Unsetenv("SENTINEL_OLLAMA_MODEL")
	_ = os.Unsetenv("SENTINEL_NOTIFY_TARGETS")

	cfg := Load(envFile)
	if cfg.BotName != "AegysTest" || cfg.Port != 9091 {
		t.Fatalf("unexpected dotenv load: %+v", cfg)
	}
	if cfg.EvolutionInstance != "aegys" {
		t.Fatalf("expected default/dotenv instance aegys, got %q", cfg.EvolutionInstance)
	}
	if len(cfg.AdminUserIDs) != 2 {
		t.Fatalf("expected 2 admins, got %v", cfg.AdminUserIDs)
	}
	if !cfg.DMOnly {
		t.Fatal("DMOnly should default to true")
	}
	if cfg.EnableEvolution || cfg.EvolutionConsolidateHour != 3 || cfg.EvolutionMinPromptRepeats != 3 {
		t.Fatalf("unexpected evolution defaults: enabled=%v hour=%d minRepeats=%d",
			cfg.EnableEvolution, cfg.EvolutionConsolidateHour, cfg.EvolutionMinPromptRepeats)
	}
	if cfg.AllowGroupMentions {
		t.Fatal("AllowGroupMentions should default to false when DMOnly=true (secure-by-default)")
	}
	if cfg.SentinelAllowPrivateURLs || cfg.SentinelAllowScripts {
		t.Fatal("SentinelAllowPrivateURLs and SentinelAllowScripts must default to false")
	}
	if !cfg.EnableSentinel || cfg.SentinelOllamaModel != "llama3.2:3b" || cfg.SentinelNotifyTargets != "discord:111" {
		t.Fatalf("unexpected sentinel config load: %+v", cfg)
	}
	if cfg.EnableScraper || cfg.ScraperTimeoutSeconds != 12 || cfg.ScraperMaxBodyBytes != 2097152 || cfg.ScraperRateLimitPerMin != 20 || cfg.ScraperRateLimitPerHost != 6 {
		t.Fatalf("unexpected scraper defaults: enabled=%v timeout=%d maxBody=%d rate=%d/%d",
			cfg.EnableScraper, cfg.ScraperTimeoutSeconds, cfg.ScraperMaxBodyBytes, cfg.ScraperRateLimitPerMin, cfg.ScraperRateLimitPerHost)
	}
}
