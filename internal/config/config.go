package config

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

// Settings holds all runtime configuration loaded from environment variables (and optional .env).
type Settings struct {
	Host             string
	Port             int
	BotName          string
	CommandsFile     string
	SessionStorePath string
	APISecret        string

	EnableMock bool

	// AI Backend selection: mock | agy-gateway | ollama | openai
	AIBackend        string
	AISystemPrompt   string
	AgyGatewayURL    string
	AgyGatewaySecret string
	OllamaURL        string
	OllamaModel      string
	OpenAIBaseURL    string
	OpenAIAPIKey     string
	OpenAIModel      string

	// RBAC
	AdminUserIDs       []string
	AllowedUserIDs     []string
	DMOnly             bool
	AllowGroupMentions bool

	// Discord
	EnableDiscord     bool
	DiscordBotToken   string
	DiscordAppID      string
	DiscordDevGuildID string

	// Telegram
	EnableTelegram        bool
	TelegramBotToken      string
	TelegramMode          string // polling | webhook
	TelegramWebhookSecret string

	// WhatsApp (Pluggable Provider)
	EnableWhatsApp         bool
	WhatsAppProvider       string // evolution | webhook
	WhatsAppWebhookSecret  string
	EvolutionAPIURL        string
	EvolutionInstance      string
	EvolutionAPIKey        string
	WhatsAppGenericSendURL string
	WhatsAppGenericAuthTok string

	// Optional Disbox integration
	DisboxURL      string
	DisboxAPIToken string

	// Optional DevHub (GitHub webhooks + /gh summary)
	EnableDevHub        bool
	DevHubWebhookSecret string
	DevHubNotifyTargets []string
	DevHubGitHubToken   string

	// Optional Generic UTCP Runtime
	EnableUTCP     bool
	UTCPManualsDir string

	// Optional Home Assistant IoT
	HomeAssistantURL          string
	HomeAssistantToken        string
	HomeAssistantEntitiesFile string

	// Sentinel & Scraping (Scheduled Intelligent Monitoring)
	EnableSentinel            bool
	SentinelConfigFile        string
	SentinelStateFile         string
	SentinelNotifyTargets     string
	SentinelAIMode            string // ollama | none | backend
	SentinelOllamaURL         string
	SentinelOllamaModel       string
	SentinelAllowScripts      bool
	SentinelAllowPrivateURLs  bool
	SentinelAllowedScriptCmds []string
	SentinelPlaywrightBin     string
	SentinelPlaywrightScript  string
	SentinelTickSeconds       int
	GitHubToken               string

	// Optional Self-Improving Evolution Loop (Telemetry + ai-memory MCP + local ollama-worker)
	EnableEvolution           bool
	EvolutionStateFile        string
	EvolutionNotifyTargets    string
	EvolutionOllamaURL        string
	EvolutionOllamaModel      string
	EvolutionAIMemoryURL      string
	EvolutionAIMemoryToken    string
	EvolutionConsolidateHour  int
	EvolutionMinPromptRepeats int

	// Optional Web Scraper & Link Reader (packages/scraper)
	EnableScraper           bool
	ScraperTimeoutSeconds   int
	ScraperMaxBodyBytes     int64
	ScraperMaxMarkdownChars int
	ScraperRateLimitPerMin  int
	ScraperRateLimitPerHost int
	ScraperEnableHeadless   bool
	ScraperHeadlessBin      string
	ScraperHeadlessScript   string
}

// Load reads an optional .env file (without overriding existing OS env vars) and returns Settings.
func Load(dotenvPath string) Settings {
	if dotenvPath != "" {
		loadDotEnv(dotenvPath)
	}

	port, err := strconv.Atoi(envOr("AEGYS_PORT", "8090"))
	if err != nil || port <= 0 {
		port = 8090
	}
	consolidateHour, err := strconv.Atoi(envOr("EVOLUTION_CONSOLIDATE_HOUR", "3"))
	if err != nil || consolidateHour < 0 || consolidateHour > 23 {
		consolidateHour = 3
	}
	minPromptRepeats, err := strconv.Atoi(envOr("EVOLUTION_MIN_PROMPT_REPEATS", "3"))
	if err != nil || minPromptRepeats < 2 {
		minPromptRepeats = 3
	}
	sentinelTick, err := strconv.Atoi(envOr("SENTINEL_TICK_SECONDS", "30"))
	if err != nil || sentinelTick <= 0 {
		sentinelTick = 30
	}
	ollamaURL := strings.TrimRight(envOr("OLLAMA_URL", "http://127.0.0.1:11434"), "/")
	ollamaModel := envOr("OLLAMA_MODEL", "qwen3:8b")
	dmOnly := boolEnv("DM_ONLY", true)
	scraperTimeout, err := strconv.Atoi(envOr("SCRAPER_TIMEOUT_SECONDS", "12"))
	if err != nil || scraperTimeout <= 0 {
		scraperTimeout = 12
	}
	scraperMaxBody, err := strconv.ParseInt(envOr("SCRAPER_MAX_BODY_BYTES", "2097152"), 10, 64)
	if err != nil || scraperMaxBody <= 0 {
		scraperMaxBody = 2 << 20
	}
	scraperMaxMD, err := strconv.Atoi(envOr("SCRAPER_MAX_MARKDOWN_CHARS", "16000"))
	if err != nil || scraperMaxMD <= 0 {
		scraperMaxMD = 16000
	}
	scraperRateMin, err := strconv.Atoi(envOr("SCRAPER_RATE_LIMIT_PER_MIN", "20"))
	if err != nil || scraperRateMin <= 0 {
		scraperRateMin = 20
	}
	scraperRateHost, err := strconv.Atoi(envOr("SCRAPER_RATE_LIMIT_PER_HOST", "6"))
	if err != nil || scraperRateHost <= 0 {
		scraperRateHost = 6
	}

	return Settings{
		Host:             envOr("AEGYS_HOST", "127.0.0.1"),
		Port:             port,
		BotName:          envOr("AEGYS_BOT_NAME", "Aegys"),
		CommandsFile:     envOr("AEGYS_COMMANDS_FILE", "config/commands.example.json"),
		SessionStorePath: strings.TrimSpace(envOr("AEGYS_SESSION_STORE_PATH", "./data/sessions.json")),
		APISecret:        strings.TrimSpace(os.Getenv("AEGYS_API_SECRET")),

		EnableMock: boolEnv("ENABLE_MOCK", false),

		AIBackend:        strings.ToLower(envOr("AI_BACKEND", "mock")),
		AISystemPrompt:   envOr("AI_SYSTEM_PROMPT", "You are Aegys, a concise and reliable personal operations assistant."),
		AgyGatewayURL:    strings.TrimRight(envOr("AGY_GATEWAY_URL", "http://127.0.0.1:8088"), "/"),
		AgyGatewaySecret: strings.TrimSpace(os.Getenv("AGY_GATEWAY_SECRET")),
		OllamaURL:        ollamaURL,
		OllamaModel:      ollamaModel,
		OpenAIBaseURL:    strings.TrimRight(envOr("OPENAI_BASE_URL", "https://api.openai.com/v1"), "/"),
		OpenAIAPIKey:     strings.TrimSpace(os.Getenv("OPENAI_API_KEY")),
		OpenAIModel:      envOr("OPENAI_MODEL", "gpt-4o-mini"),

		AdminUserIDs:       splitCSV(os.Getenv("ADMIN_USER_IDS")),
		AllowedUserIDs:     splitCSV(os.Getenv("ALLOWED_USER_IDS")),
		DMOnly:             dmOnly,
		AllowGroupMentions: boolEnv("ALLOW_GROUP_MENTIONS", !dmOnly),

		EnableDiscord:     boolEnv("ENABLE_DISCORD", false),
		DiscordBotToken:   strings.TrimSpace(os.Getenv("DISCORD_BOT_TOKEN")),
		DiscordAppID:      strings.TrimSpace(os.Getenv("DISCORD_APP_ID")),
		DiscordDevGuildID: strings.TrimSpace(os.Getenv("DISCORD_DEV_GUILD_ID")),

		EnableTelegram:        boolEnv("ENABLE_TELEGRAM", false),
		TelegramBotToken:      strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN")),
		TelegramMode:          strings.ToLower(envOr("TELEGRAM_MODE", "polling")),
		TelegramWebhookSecret: strings.TrimSpace(os.Getenv("TELEGRAM_WEBHOOK_SECRET")),

		EnableWhatsApp:         boolEnv("ENABLE_WHATSAPP", false),
		WhatsAppProvider:       strings.ToLower(envOr("WHATSAPP_PROVIDER", "evolution")),
		WhatsAppWebhookSecret:  strings.TrimSpace(os.Getenv("WHATSAPP_WEBHOOK_SECRET")),
		EvolutionAPIURL:        strings.TrimRight(envOr("EVOLUTION_API_URL", "http://127.0.0.1:8085"), "/"),
		EvolutionInstance:      envOr("EVOLUTION_INSTANCE", "aegys"),
		EvolutionAPIKey:        strings.TrimSpace(os.Getenv("EVOLUTION_API_KEY")),
		WhatsAppGenericSendURL: strings.TrimRight(strings.TrimSpace(os.Getenv("WHATSAPP_GENERIC_SEND_URL")), "/"),
		WhatsAppGenericAuthTok: strings.TrimSpace(os.Getenv("WHATSAPP_GENERIC_AUTH_TOKEN")),

		DisboxURL:      strings.TrimRight(strings.TrimSpace(os.Getenv("DISBOX_URL")), "/"),
		DisboxAPIToken: strings.TrimSpace(os.Getenv("DISBOX_API_TOKEN")),

		EnableDevHub:        boolEnv("ENABLE_DEVHUB", false),
		DevHubWebhookSecret: strings.TrimSpace(os.Getenv("DEVHUB_GITHUB_WEBHOOK_SECRET")),
		DevHubNotifyTargets: splitCSV(os.Getenv("DEVHUB_NOTIFY_TARGETS")),
		DevHubGitHubToken:   strings.TrimSpace(os.Getenv("DEVHUB_GITHUB_TOKEN")),

		EnableUTCP:     boolEnv("ENABLE_UTCP", false),
		UTCPManualsDir: envOr("UTCP_MANUALS_DIR", "./config"),

		HomeAssistantURL:          strings.TrimRight(strings.TrimSpace(os.Getenv("HOMEASSISTANT_URL")), "/"),
		HomeAssistantToken:        strings.TrimSpace(os.Getenv("HOMEASSISTANT_TOKEN")),
		HomeAssistantEntitiesFile: envOr("HOMEASSISTANT_ENTITIES_FILE", "config/homeassistant.entities.example.json"),

		EnableSentinel:            boolEnv("ENABLE_SENTINEL", false),
		SentinelConfigFile:        envOr("SENTINEL_CONFIG_FILE", "config/sentinel.example.json"),
		SentinelStateFile:         envOr("SENTINEL_STATE_FILE", "data/sentinel-state.json"),
		SentinelNotifyTargets:     strings.TrimSpace(os.Getenv("SENTINEL_NOTIFY_TARGETS")),
		SentinelAIMode:            strings.ToLower(envOr("SENTINEL_AI_MODE", "ollama")),
		SentinelOllamaURL:         strings.TrimRight(envOr("SENTINEL_OLLAMA_URL", ollamaURL), "/"),
		SentinelOllamaModel:       envOr("SENTINEL_OLLAMA_MODEL", ollamaModel),
		SentinelAllowScripts:      boolEnv("SENTINEL_ALLOW_SCRIPTS", false),
		SentinelAllowPrivateURLs:  boolEnv("SENTINEL_ALLOW_PRIVATE_URLS", false),
		SentinelAllowedScriptCmds: splitCSV(os.Getenv("SENTINEL_ALLOWED_SCRIPT_COMMANDS")),
		SentinelPlaywrightBin:     envOr("SENTINEL_PLAYWRIGHT_BIN", "node"),
		SentinelPlaywrightScript:  envOr("SENTINEL_PLAYWRIGHT_SCRIPT", "scripts/sentinel-playwright.mjs"),
		SentinelTickSeconds:       sentinelTick,
		GitHubToken:               strings.TrimSpace(os.Getenv("GITHUB_TOKEN")),

		EnableEvolution:           boolEnv("ENABLE_EVOLUTION", false),
		EvolutionStateFile:        envOr("EVOLUTION_STATE_FILE", "data/evolution-state.json"),
		EvolutionNotifyTargets:    strings.TrimSpace(os.Getenv("EVOLUTION_NOTIFY_TARGETS")),
		EvolutionOllamaURL:        strings.TrimRight(envOr("EVOLUTION_OLLAMA_URL", ollamaURL), "/"),
		EvolutionOllamaModel:      envOr("EVOLUTION_OLLAMA_MODEL", ollamaModel),
		EvolutionAIMemoryURL:      strings.TrimSpace(os.Getenv("EVOLUTION_AI_MEMORY_URL")),
		EvolutionAIMemoryToken:    strings.TrimSpace(os.Getenv("EVOLUTION_AI_MEMORY_TOKEN")),
		EvolutionConsolidateHour:  consolidateHour,
		EvolutionMinPromptRepeats: minPromptRepeats,

		EnableScraper:           boolEnv("ENABLE_SCRAPER", false),
		ScraperTimeoutSeconds:   scraperTimeout,
		ScraperMaxBodyBytes:     scraperMaxBody,
		ScraperMaxMarkdownChars: scraperMaxMD,
		ScraperRateLimitPerMin:  scraperRateMin,
		ScraperRateLimitPerHost: scraperRateHost,
		ScraperEnableHeadless:   boolEnv("SCRAPER_ENABLE_HEADLESS", false),
		ScraperHeadlessBin:      envOr("SCRAPER_HEADLESS_BIN", "node"),
		ScraperHeadlessScript:   envOr("SCRAPER_HEADLESS_SCRIPT", "packages/scraper/headless.mjs"),
	}
}

func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if k == "" {
			continue
		}
		if _, exists := os.LookupEnv(k); !exists {
			_ = os.Setenv(k, v)
		}
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func boolEnv(key string, fallback bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	if v == "" {
		return fallback
	}
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

func splitCSV(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
