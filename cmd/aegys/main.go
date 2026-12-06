package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/AetherCore-Works/aegys-bot/internal/backend"
	"github.com/AetherCore-Works/aegys-bot/internal/channels"
	"github.com/AetherCore-Works/aegys-bot/internal/channels/discord"
	"github.com/AetherCore-Works/aegys-bot/internal/channels/mock"
	"github.com/AetherCore-Works/aegys-bot/internal/channels/telegram"
	"github.com/AetherCore-Works/aegys-bot/internal/channels/whatsapp"
	"github.com/AetherCore-Works/aegys-bot/internal/config"
	"github.com/AetherCore-Works/aegys-bot/internal/devhub"
	"github.com/AetherCore-Works/aegys-bot/internal/disbox"
	"github.com/AetherCore-Works/aegys-bot/internal/evolution"
	"github.com/AetherCore-Works/aegys-bot/internal/homeassistant"
	"github.com/AetherCore-Works/aegys-bot/internal/rbac"
	"github.com/AetherCore-Works/aegys-bot/internal/router"
	"github.com/AetherCore-Works/aegys-bot/internal/sentinel"
	"github.com/AetherCore-Works/aegys-bot/internal/server"
	"github.com/AetherCore-Works/aegys-bot/internal/utcp"
	"github.com/AetherCore-Works/aegys-bot/packages/scraper"
)

func main() {
	devCLI := flag.Bool("dev-cli", false, "Run interactive local CLI sandbox (zero tokens required)")
	envPath := flag.String("env", ".env", "Path to optional .env file")
	flag.Parse()

	cfg := config.Load(*envPath)

	if *devCLI {
		cfg.EnableMock = true
		if len(cfg.AdminUserIDs) == 0 {
			cfg.AdminUserIDs = []string{"mock:admin", "discord:admin", "telegram:admin", "whatsapp:admin"}
		}
		if len(cfg.AllowedUserIDs) == 0 {
			cfg.AllowedUserIDs = []string{"mock:user", "discord:user", "telegram:user", "whatsapp:user"}
		}
	}

	aiBackend, err := backend.NewFromConfig(cfg)
	if err != nil {
		log.Fatalf("[aegys] backend init failed: %v", err)
	}
	customCmds, err := router.LoadCustomCommands(cfg.CommandsFile)
	if err != nil {
		log.Fatalf("[aegys] failed to load commands file %q: %v", cfg.CommandsFile, err)
	}

	guard := rbac.New(cfg.AdminUserIDs, cfg.AllowedUserIDs, cfg.DMOnly)
	guard.SetAllowGroupMentions(cfg.AllowGroupMentions)
	rt := router.New(cfg.BotName, guard, aiBackend, customCmds)
	if cfg.SessionStorePath != "" {
		if err := rt.SetSessionStore(cfg.SessionStorePath); err != nil {
			log.Printf("[aegys] warning: session store init failed (%s): %v", cfg.SessionStorePath, err)
		}
	}
	if cfg.DisboxURL != "" {
		rt.SetDisbox(disbox.NewClient(cfg.DisboxURL, cfg.DisboxAPIToken))
	}
	if cfg.EnableDevHub {
		rt.SetDevHub(devhub.NewClient(cfg.DevHubGitHubToken))
	}
	if cfg.EnableUTCP {
		utcpReg, err := utcp.LoadDir(cfg.UTCPManualsDir)
		if err != nil {
			log.Printf("[aegys] warning: UTCP init failed (%s): %v", cfg.UTCPManualsDir, err)
		} else {
			rt.SetUTCP(utcpReg)
			log.Printf("[aegys] UTCP enabled: %d manual(s), %d active tool(s)", len(utcpReg.Manuals()), utcpReg.ActiveToolCount())
		}
	}
	if cfg.HomeAssistantURL != "" {
		haCat, err := homeassistant.LoadCatalog(cfg.HomeAssistantEntitiesFile)
		if err != nil {
			log.Printf("[aegys] warning: homeassistant entities load failed (%s): %v", cfg.HomeAssistantEntitiesFile, err)
			haCat = &homeassistant.Catalog{}
		}
		rt.SetHomeAssistant(homeassistant.NewClient(cfg.HomeAssistantURL, cfg.HomeAssistantToken), haCat)
	}

	var webScraper *scraper.Scraper
	if cfg.EnableScraper {
		webScraper = scraper.New(scraper.Config{
			Timeout:                   time.Duration(cfg.ScraperTimeoutSeconds) * time.Second,
			MaxBodyBytes:              cfg.ScraperMaxBodyBytes,
			MaxMarkdownChars:          cfg.ScraperMaxMarkdownChars,
			RateLimitPerMinute:        cfg.ScraperRateLimitPerMin,
			RateLimitPerHostPerMinute: cfg.ScraperRateLimitPerHost,
			EnableHeadless:            cfg.ScraperEnableHeadless,
			HeadlessBin:               cfg.ScraperHeadlessBin,
			HeadlessScript:            cfg.ScraperHeadlessScript,
		})
		rt.SetScraper(webScraper)
		log.Printf("[aegys] optional packages/scraper enabled (timeout=%ds, max_bytes=%d, headless=%v)",
			cfg.ScraperTimeoutSeconds, cfg.ScraperMaxBodyBytes, cfg.ScraperEnableHeadless)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *devCLI {
		if cfg.EnableEvolution {
			if evoEng, err := initEvolution(cfg, nil); err != nil {
				log.Printf("[evolution] init warning in dev-cli: %v", err)
			} else if evoEng != nil {
				rt.SetEvolution(evoEng)
			}
		}
		if cfg.EnableSentinel {
			if eng, err := initSentinel(cfg, aiBackend, nil, nil, nil); err != nil {
				log.Printf("[sentinel] init warning in dev-cli: %v", err)
			} else if eng != nil {
				rt.SetSentinel(eng)
			}
		}
		mock.RunCLI(ctx, rt, os.Stdin, os.Stdout)
		return
	}

	registry := channels.NewRegistry()
	if cfg.EnableMock {
		registry.Register(mock.NewAdapter())
		log.Println("[aegys] mock channel enabled (/api/v1/dev/simulate active)")
	}

	var waAdapter *whatsapp.Adapter
	if cfg.EnableWhatsApp {
		provider, err := whatsapp.NewProviderFromConfig(cfg)
		if err != nil {
			log.Fatalf("[aegys] whatsapp provider init failed: %v", err)
		}
		waAdapter = whatsapp.NewAdapter(provider, rt)
		registry.Register(waAdapter)
		if evo, ok := provider.(*whatsapp.EvolutionProvider); ok {
			go func() {
				idCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				_ = evo.LoadOwnerIdentity(idCtx)
			}()
		}
		log.Printf("[aegys] whatsapp channel enabled (provider=%s)", provider.DriverName())
	}

	var tgAdapter *telegram.Adapter
	if cfg.EnableTelegram {
		tgAdapter = telegram.NewAdapter(cfg.TelegramBotToken, rt)
		registry.Register(tgAdapter)
		if cfg.TelegramBotToken != "" {
			if cfg.TelegramMode == "polling" {
				go tgAdapter.StartPolling(ctx)
			} else {
				go tgAdapter.LoadBotIdentity(ctx)
			}
		}
		log.Printf("[aegys] telegram channel enabled (mode=%s)", cfg.TelegramMode)
	}

	var dcAdapter *discord.Adapter
	if cfg.EnableDiscord {
		dcAdapter = discord.NewAdapter(cfg.DiscordBotToken, cfg.DiscordAppID, cfg.DiscordDevGuildID, rt)
		registry.Register(dcAdapter)
		if cfg.DiscordBotToken != "" {
			go dcAdapter.StartGateway(ctx)
		}
		log.Println("[aegys] discord channel enabled (gateway v10)")
	}

	var evoEngine *evolution.Engine
	if cfg.EnableEvolution {
		var err error
		evoEngine, err = initEvolution(cfg, registry)
		if err != nil {
			log.Fatalf("[aegys] evolution loop init failed: %v", err)
		}
		rt.SetEvolution(evoEngine)
		go evoEngine.Start(ctx)
	}

	var sentinelEngine *sentinel.Engine
	if cfg.EnableSentinel {
		var err error
		sentinelEngine, err = initSentinel(cfg, aiBackend, registry, waAdapter, dcAdapter)
		if err != nil {
			log.Fatalf("[aegys] sentinel init failed: %v", err)
		}
		rt.SetSentinel(sentinelEngine)
		if dcAdapter != nil {
			dcAdapter.OnObserve = func(obsCtx context.Context, channelID, author, msgID, text string) {
				sentinelEngine.ObserveMessage(obsCtx, sentinel.ObservedMessage{
					ID:       msgID,
					Platform: "discord",
					SourceID: channelID,
					Author:   author,
					Text:     text,
				}, true)
			}
		}
		if tgAdapter != nil {
			tgAdapter.OnObserve = func(obsCtx context.Context, chatID, sourceName, author, msgID, text string) {
				sentinelEngine.ObserveMessage(obsCtx, sentinel.ObservedMessage{
					ID:       msgID,
					Platform: "telegram",
					SourceID: chatID,
					Source:   sourceName,
					Author:   author,
					Text:     text,
				}, true)
			}
		}
		go sentinelEngine.Start(ctx)
	}

	srv := &server.Server{
		Cfg:       cfg,
		Router:    rt,
		Registry:  registry,
		Sentinel:  sentinelEngine,
		Evolution: evoEngine,
		Scraper:   webScraper,
		WhatsApp:  waAdapter,
		Telegram:  tgAdapter,
	}

	addr := fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("[aegys] listening on http://%s (backend=%s, custom_commands=%d)", addr, aiBackend.Name(), len(customCmds))
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[aegys] HTTP server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("[aegys] shutting down gracefully...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
}

func initEvolution(cfg config.Settings, registry *channels.Registry) (*evolution.Engine, error) {
	store, err := evolution.NewStateStore(cfg.EvolutionStateFile)
	if err != nil {
		return nil, err
	}
	var aiMem evolution.AIMemoryClient
	if cfg.EvolutionAIMemoryURL != "" {
		aiMem = evolution.NewMCPMemoryClient(cfg.EvolutionAIMemoryURL, cfg.EvolutionAIMemoryToken)
	}
	return evolution.NewEngine(evolution.EngineOptions{
		State:            store,
		Worker:           evolution.NewOllamaWorker(cfg.EvolutionOllamaURL, cfg.EvolutionOllamaModel),
		AIMemory:         aiMem,
		Registry:         registry,
		NotifyTargets:    evolution.ParseNotifyTargets(cfg.EvolutionNotifyTargets),
		ConsolidateHour:  cfg.EvolutionConsolidateHour,
		MinPromptRepeats: cfg.EvolutionMinPromptRepeats,
	})
}

func initSentinel(cfg config.Settings, aiBackend backend.AIBackend, registry *channels.Registry, waAdapter *whatsapp.Adapter, dcAdapter *discord.Adapter) (*sentinel.Engine, error) {
	sCfg, err := sentinel.LoadConfigFile(cfg.SentinelConfigFile)
	if err != nil {
		return nil, err
	}
	stateStore, err := sentinel.NewStateStore(cfg.SentinelStateFile)
	if err != nil {
		return nil, err
	}

	var summarizer sentinel.Summarizer
	switch cfg.SentinelAIMode {
	case "none", "off", "disabled":
		summarizer = sentinel.NoopSummarizer{}
	case "backend":
		summarizer = &sentinel.BackendSummarizer{Backend: aiBackend}
	default:
		summarizer = sentinel.NewOllamaWorker(cfg.SentinelOllamaURL, cfg.SentinelOllamaModel)
	}

	collector := sentinel.NewMultiCollector(
		cfg.SentinelPlaywrightBin,
		cfg.SentinelPlaywrightScript,
		cfg.SentinelAllowScripts,
	)
	collector.AllowPrivateURLs = cfg.SentinelAllowPrivateURLs
	collector.AllowedScriptCommands = cfg.SentinelAllowedScriptCmds

	var historyFetcher sentinel.GroupHistoryFetcher
	if waAdapter != nil {
		if evo, ok := waAdapter.Provider.(*whatsapp.EvolutionProvider); ok {
			historyFetcher = &evolutionHistoryAdapter{evo: evo}
		}
	}
	var discordFetcher sentinel.DiscordFetcher
	if dcAdapter != nil && cfg.DiscordBotToken != "" {
		discordFetcher = &discordHistoryAdapter{dc: dcAdapter}
	}

	return sentinel.NewEngine(sentinel.EngineOptions{
		Config:         sCfg,
		DefaultNotify:  sentinel.ParseNotifyTargets(cfg.SentinelNotifyTargets),
		Collector:      collector,
		Summarizer:     summarizer,
		State:          stateStore,
		Registry:       registry,
		HistoryFetcher: historyFetcher,
		DiscordFetcher: discordFetcher,
		GitHubToken:    cfg.GitHubToken,
		TickInterval:   time.Duration(cfg.SentinelTickSeconds) * time.Second,
	})
}

type discordHistoryAdapter struct {
	dc *discord.Adapter
}

func (a *discordHistoryAdapter) ListDiscordGuilds(ctx context.Context) ([]sentinel.DiscordGuild, error) {
	guilds, err := a.dc.ListGuilds(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]sentinel.DiscordGuild, 0, len(guilds))
	for _, g := range guilds {
		out = append(out, sentinel.DiscordGuild{ID: g.ID, Name: g.Name})
	}
	return out, nil
}

func (a *discordHistoryAdapter) ListDiscordChannels(ctx context.Context, guildID string) ([]sentinel.DiscordChannel, error) {
	chans, err := a.dc.ListGuildChannels(ctx, guildID)
	if err != nil {
		return nil, err
	}
	out := make([]sentinel.DiscordChannel, 0, len(chans))
	for _, c := range chans {
		out = append(out, sentinel.DiscordChannel{ID: c.ID, GuildID: c.GuildID, Name: c.Name, Type: c.Type})
	}
	return out, nil
}

func (a *discordHistoryAdapter) FetchDiscordMessages(ctx context.Context, channelID string, limit int) ([]sentinel.ObservedMessage, error) {
	msgs, err := a.dc.FetchChannelMessages(ctx, channelID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]sentinel.ObservedMessage, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, sentinel.ObservedMessage{
			ID:       m.ID,
			Platform: "discord",
			SourceID: m.ChannelID,
			Author:   m.Author,
			Text:     m.Text,
			At:       m.Timestamp,
		})
	}
	return out, nil
}

type evolutionHistoryAdapter struct {
	evo *whatsapp.EvolutionProvider
}

func (a *evolutionHistoryAdapter) ListWhatsAppGroups(ctx context.Context) ([]sentinel.WatchedGroup, error) {
	groups, err := a.evo.ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]sentinel.WatchedGroup, 0, len(groups))
	for _, g := range groups {
		out = append(out, sentinel.WatchedGroup{
			ID:   g.ID,
			Name: g.Name,
			Size: g.Size,
		})
	}
	return out, nil
}

func (a *evolutionHistoryAdapter) FetchWhatsAppMessages(ctx context.Context, groupJID string, limit int) ([]sentinel.ObservedMessage, error) {
	msgs, err := a.evo.FetchGroupMessages(ctx, groupJID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]sentinel.ObservedMessage, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, sentinel.ObservedMessage{
			ID:       m.ID,
			Platform: "whatsapp",
			SourceID: m.ChatID,
			Author:   m.Author,
			Text:     m.Text,
			At:       time.Unix(m.Timestamp, 0),
		})
	}
	return out, nil
}
