package sentinel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// WatchedGroup describes a discoverable group (e.g. from Evolution API v2).
type WatchedGroup struct {
	ID   string
	Name string
	Size int
}

// ObservedMessage is a passive read-only message observed from a watched group or channel.
type ObservedMessage struct {
	ID       string
	Platform string // whatsapp | discord | telegram | telegram-public
	SourceID string // group JID, Discord channel ID, Telegram chat ID, or @channel
	Source   string // optional display name
	Author   string
	Text     string
	URL      string
	At       time.Time
}

// WatchMatch records a WatchRule hit extracted from a watched source.
type WatchMatch struct {
	RuleID   string
	RuleName string
	Kind     string // price | job
	Source   string
	Author   string
	Price    float64
	Currency string
	Coupon   string
	URL      string
	Summary  string
}

// GroupHistoryFetcher optionally allows Sentinel to list WhatsApp groups and scan recent group history.
type GroupHistoryFetcher interface {
	ListWhatsAppGroups(ctx context.Context) ([]WatchedGroup, error)
	FetchWhatsAppMessages(ctx context.Context, groupJID string, limit int) ([]ObservedMessage, error)
}

// DiscordGuild represents a Discord server the bot belongs to.
type DiscordGuild struct {
	ID   string
	Name string
}

// DiscordChannel represents a channel inside a Discord server.
type DiscordChannel struct {
	ID      string
	GuildID string
	Name    string
	Type    int
}

// DiscordFetcher optionally allows Sentinel to resolve Discord servers/channels by name and scan channel history.
type DiscordFetcher interface {
	ListDiscordGuilds(ctx context.Context) ([]DiscordGuild, error)
	ListDiscordChannels(ctx context.Context, guildID string) ([]DiscordChannel, error)
	FetchDiscordMessages(ctx context.Context, channelID string, limit int) ([]ObservedMessage, error)
}

var (
	reURL            = regexp.MustCompile(`https?://[^\s<>)"']+`)
	reCurrencyPrice  = regexp.MustCompile(`(?i)(R\$|US\$|\$|€|£)\s*([0-9]+(?:[.,][0-9]+)*)`)
	rePorPrice       = regexp.MustCompile(`(?i)\b(?:por|no\s+pix|pix|a\s+vista|à\s+vista|saindo\s+por|apenas|s[oó])\b\s*(?:R\$|US\$|\$|€|£)?\s*([0-9]+(?:[.,][0-9]+)*)`)
	reCoupon         = regexp.MustCompile(`(?i)(?:cupom|coupon|codigo|código)\s*[:\-]?\s*([A-Z0-9][A-Z0-9_-]{2,24})`)
	reTgPostBlock    = regexp.MustCompile(`(?is)data-post="([^"]+)"(.*?)<div class="tgme_widget_message_text[^"]*"[^>]*>(.*?)</div>`)
	reSlugNonAlnum   = regexp.MustCompile(`[^a-z0-9]+`)
)

// AddWatchPrice creates or updates a product price-target watch rule.
func (e *Engine) AddWatchPrice(name string, maxPrice float64, currency string, keywords, exclude []string) (WatchRule, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return WatchRule{}, fmt.Errorf("product name is required")
	}
	if maxPrice <= 0 {
		return WatchRule{}, fmt.Errorf("max price must be greater than 0")
	}
	if strings.TrimSpace(currency) == "" {
		currency = "BRL"
	}
	if len(keywords) == 0 {
		keywords = extractKeywordsFromName(name)
	}
	rule := WatchRule{
		ID:              "price-" + slugify(name),
		Kind:            TypePrice,
		Name:            name,
		Keywords:        cleanKeywords(keywords),
		ExcludeKeywords: cleanKeywords(exclude),
		MaxPrice:        maxPrice,
		Currency:        strings.ToUpper(strings.TrimSpace(currency)),
		Enabled:         true,
		CreatedAt:       e.now(),
	}
	if err := e.State.UpsertWatchRule(rule); err != nil {
		return WatchRule{}, err
	}
	return rule, nil
}

// AddWatchJobWithTopics creates or updates a job-stack watch rule with optional extra topic tags.
func (e *Engine) AddWatchJobWithTopics(name string, keywords, topics, exclude []string, remoteOnly bool) (WatchRule, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return WatchRule{}, fmt.Errorf("job watch name is required")
	}
	cleaned := cleanKeywords(keywords)
	if len(cleaned) == 0 {
		return WatchRule{}, fmt.Errorf("at least one stack keyword is required")
	}
	rule := WatchRule{
		ID:              "job-" + slugify(name),
		Kind:            "job",
		Name:            name,
		Keywords:        cleaned,
		Topics:          cleanKeywords(topics),
		ExcludeKeywords: cleanKeywords(exclude),
		RemoteOnly:      remoteOnly,
		Enabled:         true,
		CreatedAt:       e.now(),
	}
	if err := e.State.UpsertWatchRule(rule); err != nil {
		return WatchRule{}, err
	}
	return rule, nil
}

// AddWatchJob creates or updates a job-stack watch rule.
func (e *Engine) AddWatchJob(name string, keywords, exclude []string, remoteOnly bool) (WatchRule, error) {
	return e.AddWatchJobWithTopics(name, keywords, nil, exclude, remoteOnly)
}

// UpsertCustomWatchRule saves a watch rule with optional source scoping (SourceIDs) and per-rule NotifyTargets.
func (e *Engine) UpsertCustomWatchRule(rule WatchRule) (WatchRule, error) {
	rule.Name = strings.TrimSpace(rule.Name)
	rule.Kind = strings.ToLower(strings.TrimSpace(rule.Kind))
	if rule.Name == "" {
		return WatchRule{}, fmt.Errorf("watch rule name is required")
	}
	if rule.Kind != TypePrice && rule.Kind != "job" {
		return WatchRule{}, fmt.Errorf("unsupported watch rule kind %q", rule.Kind)
	}
	if rule.Kind == TypePrice {
		if strings.TrimSpace(rule.Currency) == "" {
			rule.Currency = "BRL"
		}
		rule.Currency = strings.ToUpper(strings.TrimSpace(rule.Currency))
		if len(rule.Keywords) == 0 {
			rule.Keywords = extractKeywordsFromName(rule.Name)
		}
	}
	rule.Keywords = cleanKeywords(rule.Keywords)
	if len(rule.Keywords) == 0 {
		return WatchRule{}, fmt.Errorf("at least one keyword is required")
	}
	rule.Topics = cleanKeywords(rule.Topics)
	rule.ExcludeKeywords = cleanKeywords(rule.ExcludeKeywords)
	rule.SourceIDs = cleanKeywords(rule.SourceIDs)

	if strings.TrimSpace(rule.ID) == "" {
		prefix := "price-"
		if rule.Kind == "job" {
			prefix = "job-"
		}
		id := prefix + slugify(rule.Name)
		if len(rule.SourceIDs) > 0 {
			id += "-" + shortTextHash(strings.Join(rule.SourceIDs, ","))[:6]
		}
		rule.ID = id
	}
	rule.Enabled = true
	if rule.CreatedAt.IsZero() {
		rule.CreatedAt = e.now()
	}
	if err := e.State.UpsertWatchRule(rule); err != nil {
		return WatchRule{}, err
	}
	return rule, nil
}

// EnsureWatchSource adds a watch source or merges its Focus ("job" + "price" -> "all") if already watched.
func (e *Engine) EnsureWatchSource(platform, target, name, focus string) (WatchSource, error) {
	p := normalizeWatchPlatform(platform)
	t := normalizeWatchTarget(p, target)
	wantFocus := normalizeWatchFocus(focus)
	for _, existing := range e.State.ListWatchSources() {
		if existing.Platform == p && existing.Target == t {
			mergedFocus := existing.Focus
			if mergedFocus == "" {
				mergedFocus = "all"
			}
			if wantFocus == "all" || (mergedFocus != "all" && mergedFocus != wantFocus) {
				mergedFocus = "all"
			}
			displayName := strings.TrimSpace(name)
			if displayName == "" {
				displayName = existing.Name
			}
			return e.AddWatchSourceWithFocus(p, t, displayName, mergedFocus)
		}
	}
	return e.AddWatchSourceWithFocus(p, t, name, wantFocus)
}

func (e *Engine) RemoveWatchRule(id string) (bool, error) {
	return e.State.RemoveWatchRule(strings.TrimSpace(id))
}

func (e *Engine) ListWatchRules() []WatchRule {
	return e.State.ListWatchRules()
}

// AddWatchSourceWithFocus registers a group/channel with an optional topic focus ("all", "job", or "price").
func (e *Engine) AddWatchSourceWithFocus(platform, target, name, focus string) (WatchSource, error) {
	p := normalizeWatchPlatform(platform)
	if p == "" {
		return WatchSource{}, fmt.Errorf("unsupported source platform %q (use: whatsapp, discord, telegram, telegram-public)", platform)
	}
	t := normalizeWatchTarget(p, target)
	if t == "" {
		return WatchSource{}, fmt.Errorf("source target ID or @channel is required")
	}
	display := strings.TrimSpace(name)
	if display == "" {
		display = t
	}
	src := WatchSource{
		ID:        p + ":" + t,
		Platform:  p,
		Target:    t,
		Name:      display,
		Focus:     normalizeWatchFocus(focus),
		Enabled:   true,
		CreatedAt: e.now(),
	}
	if err := e.State.UpsertWatchSource(src); err != nil {
		return WatchSource{}, err
	}
	return src, nil
}

// AddWatchSource registers a WhatsApp group, Discord channel, Telegram group, or public Telegram channel (@handle)
// for silent read-only monitoring across all rule kinds.
func (e *Engine) AddWatchSource(platform, target, name string) (WatchSource, error) {
	return e.AddWatchSourceWithFocus(platform, target, name, "all")
}

func normalizeWatchFocus(focus string) string {
	switch strings.ToLower(strings.TrimSpace(focus)) {
	case "job", "jobs", "vaga", "vagas":
		return "job"
	case "price", "prices", "produto", "produtos", "oferta", "ofertas", "deal", "deals":
		return TypePrice
	default:
		return "all"
	}
}

func sourceAllowsKind(focus, ruleKind string) bool {
	f := normalizeWatchFocus(focus)
	if f == "all" || f == "" {
		return true
	}
	return f == ruleKind
}

func (e *Engine) RemoveWatchSource(id string) (bool, error) {
	return e.State.RemoveWatchSource(strings.TrimSpace(id))
}

func (e *Engine) ListWatchSources() []WatchSource {
	return e.State.ListWatchSources()
}

func (e *Engine) ListWhatsAppGroups(ctx context.Context) ([]WatchedGroup, error) {
	if e.HistoryFetcher == nil {
		return nil, fmt.Errorf("WhatsApp group discovery is unavailable (enable Evolution API v2)")
	}
	return e.HistoryFetcher.ListWhatsAppGroups(ctx)
}

// ResolveWhatsAppGroup resolves a WhatsApp group by JID or fuzzy display name via Evolution API v2.
func (e *Engine) ResolveWhatsAppGroup(ctx context.Context, groupHint string) (WatchedGroup, error) {
	if e.HistoryFetcher == nil {
		return WatchedGroup{}, fmt.Errorf("Evolution API (WhatsApp) não está conectada para buscar grupos")
	}
	hint := strings.TrimSpace(groupHint)
	if hint == "" {
		return WatchedGroup{}, fmt.Errorf("informe o nome ou JID do grupo do WhatsApp")
	}
	groups, err := e.HistoryFetcher.ListWhatsAppGroups(ctx)
	if err != nil {
		return WatchedGroup{}, fmt.Errorf("erro ao listar grupos do WhatsApp na Evolution API: %w", err)
	}
	if len(groups) == 0 {
		return WatchedGroup{}, fmt.Errorf("nenhum grupo do WhatsApp encontrado na instância conectada da Evolution API")
	}

	bestScore := 0
	var best WatchedGroup
	for _, g := range groups {
		if strings.EqualFold(g.ID, hint) || strings.EqualFold(strings.TrimSuffix(g.ID, "@g.us"), hint) {
			return g, nil
		}
		sc := scoreNameMatch(g.Name, hint)
		if sc > bestScore {
			bestScore = sc
			best = g
		}
	}
	if bestScore >= 40 {
		return best, nil
	}

	limit := len(groups)
	if limit > 15 {
		limit = 15
	}
	names := make([]string, 0, limit)
	for _, g := range groups[:limit] {
		names = append(names, "`"+g.Name+"`")
	}
	more := ""
	if len(groups) > limit {
		more = fmt.Sprintf(" _(e mais %d)_", len(groups)-limit)
	}
	return WatchedGroup{}, fmt.Errorf("não encontrei o grupo `%s` no WhatsApp. Grupos disponíveis: %s%s", hint, strings.Join(names, ", "), more)
}

func ruleMatchesSource(rule WatchRule, src WatchSource) bool {
	if len(rule.SourceIDs) == 0 {
		return true
	}
	for _, id := range rule.SourceIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if strings.EqualFold(id, src.ID) || strings.EqualFold(id, src.Target) {
			return true
		}
	}
	return false
}

// ListDiscordGuilds returns the Discord servers the bot is currently a member of.
func (e *Engine) ListDiscordGuilds(ctx context.Context) ([]DiscordGuild, error) {
	if e.DiscordFetcher == nil {
		return nil, fmt.Errorf("Discord server discovery is unavailable (enable Discord bot)")
	}
	return e.DiscordFetcher.ListDiscordGuilds(ctx)
}

// ListDiscordChannels returns channels inside a Discord server.
func (e *Engine) ListDiscordChannels(ctx context.Context, guildID string) ([]DiscordChannel, error) {
	if e.DiscordFetcher == nil {
		return nil, fmt.Errorf("Discord channel discovery is unavailable (enable Discord bot)")
	}
	return e.DiscordFetcher.ListDiscordChannels(ctx, guildID)
}

var reDiscordChanMention = regexp.MustCompile(`<#(\d{15,22})>`)
var reDiscordSnowflake = regexp.MustCompile(`^\d{15,22}$`)

func isWatchableDiscordChannelType(chType int) bool {
	// 0=GuildText, 5=GuildAnnouncement, 10=AnnouncementThread, 11=PublicThread, 12=PrivateThread, 15=GuildForum
	switch chType {
	case 0, 5, 10, 11, 12, 15:
		return true
	default:
		return false
	}
}

func foldDiscordName(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "#")
	s = foldText(s)
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastSpace = false
		} else if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func scoreNameMatch(candidate, query string) int {
	c := foldDiscordName(candidate)
	q := foldDiscordName(query)
	if c == "" || q == "" {
		return 0
	}
	if c == q {
		return 100
	}
	cCompact := strings.ReplaceAll(c, " ", "")
	qCompact := strings.ReplaceAll(q, " ", "")
	if cCompact == qCompact {
		return 95
	}
	if strings.HasPrefix(c, q) || strings.HasPrefix(cCompact, qCompact) {
		return 80
	}
	if strings.Contains(c, q) || strings.Contains(cCompact, qCompact) {
		return 70
	}
	if strings.Contains(q, c) && len(c) >= 3 {
		return 60
	}
	qTokens := strings.Fields(q)
	if len(qTokens) == 0 {
		return 0
	}
	hits := 0
	for _, qt := range qTokens {
		if len(qt) < 2 {
			continue
		}
		if strings.Contains(c, qt) {
			hits++
		}
	}
	if hits == 0 {
		return 0
	}
	return 30 + (hits*30)/len(qTokens)
}

// ResolveDiscordChannel resolves a Discord server + channel from natural-language names, #mentions, or raw IDs.
func (e *Engine) ResolveDiscordChannel(ctx context.Context, guildHint, channelHint, fallbackGuildID string) (string, DiscordChannel, error) {
	if e.DiscordFetcher == nil {
		return "", DiscordChannel{}, fmt.Errorf("Discord não está conectado para buscar servidores e canais")
	}
	guildHint = strings.TrimSpace(guildHint)
	channelHint = strings.TrimSpace(channelHint)

	directChanID := ""
	if m := reDiscordChanMention.FindStringSubmatch(channelHint); len(m) == 2 {
		directChanID = m[1]
	} else if reDiscordSnowflake.MatchString(channelHint) {
		directChanID = channelHint
	}

	guilds, err := e.DiscordFetcher.ListDiscordGuilds(ctx)
	if err != nil {
		return "", DiscordChannel{}, fmt.Errorf("erro ao listar servidores do Discord: %w", err)
	}
	if len(guilds) == 0 {
		if directChanID != "" {
			return "", DiscordChannel{ID: directChanID, Name: directChanID}, nil
		}
		return "", DiscordChannel{}, fmt.Errorf("o bot ainda não está em nenhum servidor do Discord. Convide o bot para o servidor desejado (ou crie um servidor privado e use Seguir/Follow em um canal de anúncios)")
	}

	// Select candidate guilds.
	var candidates []DiscordGuild
	if guildHint != "" {
		bestScore := 0
		var bestGuild DiscordGuild
		for _, g := range guilds {
			sc := scoreNameMatch(g.Name, guildHint)
			if g.ID == guildHint {
				sc = 100
			}
			if sc > bestScore {
				bestScore = sc
				bestGuild = g
			}
		}
		if bestScore < 40 {
			names := make([]string, 0, len(guilds))
			for _, g := range guilds {
				names = append(names, "`"+g.Name+"`")
			}
			return "", DiscordChannel{}, fmt.Errorf("não encontrei o servidor `%s`. Servidores em que estou conectado: %s.\n*(Se o servidor não estiver na lista, convide o bot para lá ou siga o canal de anúncios dele para um servidor onde eu já esteja.)*", guildHint, strings.Join(names, ", "))
		}
		candidates = []DiscordGuild{bestGuild}
	} else if fallbackGuildID != "" {
		// Prioritize the guild where the user sent the message, then check remaining guilds.
		for _, g := range guilds {
			if g.ID == fallbackGuildID {
				candidates = append([]DiscordGuild{g}, candidates...)
			} else {
				candidates = append(candidates, g)
			}
		}
	} else {
		candidates = guilds
	}

	bestScore := 0
	var bestGuildName string
	var bestChan DiscordChannel
	var availableInFirst []string

	for idx, g := range candidates {
		chans, chErr := e.DiscordFetcher.ListDiscordChannels(ctx, g.ID)
		if chErr != nil {
			continue
		}
		for _, ch := range chans {
			if !isWatchableDiscordChannelType(ch.Type) {
				continue
			}
			if idx == 0 && len(availableInFirst) < 15 {
				availableInFirst = append(availableInFirst, "`#"+ch.Name+"`")
			}
			if directChanID != "" && ch.ID == directChanID {
				ch.GuildID = g.ID
				return g.Name, ch, nil
			}
			sc := scoreNameMatch(ch.Name, channelHint)
			if idx == 0 && fallbackGuildID != "" && g.ID == fallbackGuildID && sc > 0 {
				sc += 5 // mild preference for current guild on tie
			}
			if sc > bestScore {
				bestScore = sc
				bestGuildName = g.Name
				bestChan = ch
				bestChan.GuildID = g.ID
			}
		}
	}

	if directChanID != "" {
		return bestGuildName, DiscordChannel{ID: directChanID, Name: directChanID}, nil
	}
	if bestScore >= 40 {
		return bestGuildName, bestChan, nil
	}

	if len(candidates) == 1 {
		if len(availableInFirst) > 0 {
			return "", DiscordChannel{}, fmt.Errorf("não encontrei o canal `%s` no servidor **%s**. Canais de texto disponíveis lá: %s", channelHint, candidates[0].Name, strings.Join(availableInFirst, ", "))
		}
		return "", DiscordChannel{}, fmt.Errorf("não encontrei o canal `%s` no servidor **%s** (verifique se o bot tem permissão para ver o canal)", channelHint, candidates[0].Name)
	}
	return "", DiscordChannel{}, fmt.Errorf("não encontrei o canal `%s` em nenhum servidor conectado. Diga o nome do servidor ou mencione o canal com `#nome-do-canal`", channelHint)
}
// ObserveMessage silently inspects a message from any platform against configured WatchSources and WatchRules.
// It NEVER replies back to the watched group/channel — matching alerts are sent to rule.NotifyTargets or DefaultNotify.
func (e *Engine) ObserveMessage(ctx context.Context, msg ObservedMessage, notify bool) []WatchMatch {
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return nil
	}
	src, matchedSource := e.matchWatchSource(msg.Platform, msg.SourceID)
	if !matchedSource {
		return nil
	}
	sourceLabel := src.Name
	if sourceLabel == "" {
		sourceLabel = msg.Source
	}
	if sourceLabel == "" {
		sourceLabel = src.ID
	}

	rules := e.State.ListWatchRules()
	if len(rules) == 0 {
		return nil
	}

	folded := foldText(text)
	contentHash := shortTextHash(folded)
	foundURL := msg.URL
	if foundURL == "" {
		foundURL = firstURL(text)
	}
	now := e.now()

	var matches []WatchMatch
	for _, rule := range rules {
		if !rule.Enabled || !sourceAllowsKind(src.Focus, rule.Kind) || !ruleMatchesSource(rule, src) {
			continue
		}
		dedupKey := fmt.Sprintf("watch:%s:%s", rule.ID, contentHash)
		if e.State.HasSeen("watchlist", dedupKey) {
			continue
		}
		if msg.ID != "" {
			msgKey := fmt.Sprintf("watch-msg:%s:%s", rule.ID, msg.ID)
			if e.State.HasSeen("watchlist", msgKey) {
				continue
			}
		}

		match, ok := e.evaluateRule(ctx, rule, text, folded, sourceLabel, msg.Author, foundURL)
		if !ok {
			continue
		}

		keys := []string{dedupKey}
		if msg.ID != "" {
			keys = append(keys, fmt.Sprintf("watch-msg:%s:%s", rule.ID, msg.ID))
		}
		_ = e.State.MarkSeen("watchlist", keys...)

		_ = e.State.AddDigest(DigestEntry{
			JobID:   rule.ID,
			Type:    rule.Kind,
			Title:   fmt.Sprintf("%s (%s)", rule.Name, sourceLabel),
			Summary: truncateText(StripHTML(match.Summary), 180),
			At:      now,
		})

		if notify && e.Registry != nil {
			targets := rule.NotifyTargets
			if len(targets) == 0 {
				targets = e.DefaultNotify
			}
			for _, t := range targets {
				if err := e.Registry.Send(ctx, t.Platform, t.Recipient, match.Summary); err != nil {
					log.Printf("[sentinel/watch] notify %s:%s failed: %v", t.Platform, t.Recipient, err)
				}
			}
		}

		matches = append(matches, match)
	}
	return matches
}

// ScanWatchSource scans recent messages from a single watched source (WhatsApp, Discord, or Telegram public channel).
func (e *Engine) ScanWatchSource(ctx context.Context, sourceID string, notify bool) ([]WatchMatch, int, error) {
	var target WatchSource
	found := false
	for _, s := range e.State.ListWatchSources() {
		if strings.EqualFold(s.ID, sourceID) || strings.EqualFold(s.Target, sourceID) {
			target = s
			found = true
			break
		}
	}
	if !found {
		return nil, 0, fmt.Errorf("watch source %q not found", sourceID)
	}
	return e.scanSingleSource(ctx, target, notify)
}

func (e *Engine) scanSingleSource(ctx context.Context, src WatchSource, notify bool) ([]WatchMatch, int, error) {
	var msgs []ObservedMessage
	var err error
	switch src.Platform {
	case "whatsapp":
		if e.HistoryFetcher == nil {
			return nil, 0, nil
		}
		msgs, err = e.HistoryFetcher.FetchWhatsAppMessages(ctx, src.Target, 25)
	case "discord":
		if e.DiscordFetcher == nil {
			return nil, 0, nil
		}
		msgs, err = e.DiscordFetcher.FetchDiscordMessages(ctx, src.Target, 50)
	case "telegram-public":
		msgs, err = e.fetchTelegramPublicChannel(ctx, src.Target, 20)
	default:
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	var matches []WatchMatch
	for _, m := range msgs {
		m.Platform = src.Platform
		m.SourceID = src.Target
		m.Source = src.Name
		matches = append(matches, e.ObserveMessage(ctx, m, notify)...)
	}
	return matches, len(msgs), nil
}

// ScanWatchSources actively polls recent messages from watched WhatsApp groups (via Evolution API),
// Discord guild channels (via Discord REST v10), and public Telegram channels (via https://t.me/s/<channel>).
func (e *Engine) ScanWatchSources(ctx context.Context, notify bool) ([]WatchMatch, int, error) {
	sources := e.State.ListWatchSources()
	if len(sources) == 0 {
		return nil, 0, fmt.Errorf("no watch sources configured (use `/watch source add ...`)")
	}
	if len(e.State.ListWatchRules()) == 0 {
		return nil, 0, fmt.Errorf("no watch rules configured (use `/watch price ...` or `/watch job ...`)")
	}

	var allMatches []WatchMatch
	scannedMessages := 0
	var errs []string

	for _, src := range sources {
		if !src.Enabled {
			continue
		}
		matches, count, err := e.scanSingleSource(ctx, src, notify)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", src.Name, err))
			continue
		}
		scannedMessages += count
		allMatches = append(allMatches, matches...)
	}

	if len(allMatches) == 0 && len(errs) > 0 && scannedMessages == 0 {
		return nil, 0, fmt.Errorf("watch scan failed: %s", strings.Join(errs, "; "))
	}
	return allMatches, scannedMessages, nil
}

func (e *Engine) evaluateRule(ctx context.Context, rule WatchRule, rawText, folded, sourceLabel, author, foundURL string) (WatchMatch, bool) {
	for _, ex := range rule.ExcludeKeywords {
		if k := foldText(ex); k != "" && strings.Contains(folded, k) {
			return WatchMatch{}, false
		}
	}

	switch rule.Kind {
	case TypePrice:
		// All product keywords must be present to avoid noisy false positives.
		for _, kw := range rule.Keywords {
			if k := foldText(kw); k != "" && !strings.Contains(folded, k) {
				return WatchMatch{}, false
			}
		}
		price, currency, hasPrice := ExtractOfferPrice(rawText)
		if rule.MaxPrice > 0 {
			if !hasPrice || price > rule.MaxPrice {
				return WatchMatch{}, false
			}
		}
		if currency == "" {
			currency = rule.Currency
		}
		if currency == "" {
			currency = "BRL"
		}
		coupon := extractCoupon(rawText)

		var b strings.Builder
		b.WriteString(fmt.Sprintf("## Deal Found: %s\n", rule.Name))
		if hasPrice {
			b.WriteString(fmt.Sprintf("- **Price:** `%s %.2f` (target: `<= %s %.2f`)\n", currency, price, rule.Currency, rule.MaxPrice))
		}
		if coupon != "" {
			b.WriteString(fmt.Sprintf("- **Coupon:** `%s`\n", coupon))
		}
		b.WriteString(fmt.Sprintf("- **Source:** %s\n", sourceLabel))
		if foundURL != "" {
			b.WriteString(fmt.Sprintf("- **Link:** %s\n", foundURL))
		}
		snippet := truncateText(strings.ReplaceAll(strings.TrimSpace(rawText), "\n", " "), 260)
		b.WriteString(fmt.Sprintf("- **Snippet:** %s", snippet))

		if e.Summarizer != nil {
			sys := "You are Aegys Deal Filter. Summarize this product deal in 1 concise line (max 25 words) confirming product, price, and coupon. Never invent numbers."
			if note, err := e.Summarizer.Summarize(ctx, sys, rawText); err == nil && strings.TrimSpace(note) != "" {
				b.WriteString("\n_" + strings.TrimSpace(note) + "_")
			}
		}

		return WatchMatch{
			RuleID:   rule.ID,
			RuleName: rule.Name,
			Kind:     TypePrice,
			Source:   sourceLabel,
			Author:   author,
			Price:    price,
			Currency: currency,
			Coupon:   coupon,
			URL:      foundURL,
			Summary:  strings.TrimSpace(b.String()),
		}, true

	case "job":
		if rule.RemoteOnly {
			remote := false
			for _, tok := range []string{"remote", "remoto", "home office", "anywhere", "worldwide", "trabalho remoto"} {
				if strings.Contains(folded, tok) {
					remote = true
					break
				}
			}
			if !remote {
				return WatchMatch{}, false
			}
		}
		var hits []string
		for _, kw := range rule.Keywords {
			if k := foldText(kw); k != "" && containsKeywordToken(folded, k) {
				hits = append(hits, kw)
			}
		}
		if len(hits) == 0 {
			return WatchMatch{}, false
		}
		var topicHits []string
		for _, tp := range rule.Topics {
			if k := foldText(tp); k != "" && containsKeywordToken(folded, k) {
				topicHits = append(topicHits, tp)
			}
		}

		var b strings.Builder
		b.WriteString(fmt.Sprintf("## Job Match: %s\n", rule.Name))
		b.WriteString(fmt.Sprintf("- **Matched Stack:** `%s`\n", strings.Join(hits, "`, `")))
		if len(topicHits) > 0 {
			b.WriteString(fmt.Sprintf("- **Topics:** `%s`\n", strings.Join(topicHits, "`, `")))
		}
		b.WriteString(fmt.Sprintf("- **Source:** %s\n", sourceLabel))
		if foundURL != "" {
			b.WriteString(fmt.Sprintf("- **Link:** %s\n", foundURL))
		}

		summaryBody := truncateText(strings.ReplaceAll(strings.TrimSpace(rawText), "\n", " "), 360)
		if e.Summarizer != nil {
			extra := ""
			if len(rule.Topics) > 0 {
				extra = " Pay special attention to these topics: " + strings.Join(rule.Topics, ", ") + "."
			}
			sys := "You are Aegys Jobs Radar. Extract a crisp, noise-free summary in pt-BR (Cargo, Empresa, Modalidade, Stack principal, Link/Como aplicar) in at most 4 short bullets." + extra + " Never invent information."
			if aiSummary, err := e.Summarizer.Summarize(ctx, sys, rawText); err == nil && strings.TrimSpace(aiSummary) != "" {
				b.WriteString("\n" + strings.TrimSpace(aiSummary))
				summaryBody = ""
			}
		}
		if summaryBody != "" {
			b.WriteString(fmt.Sprintf("- **Details:** %s", summaryBody))
		}

		return WatchMatch{
			RuleID:   rule.ID,
			RuleName: rule.Name,
			Kind:     "job",
			Source:   sourceLabel,
			Author:   author,
			URL:      foundURL,
			Summary:  strings.TrimSpace(b.String()),
		}, true
	}

	return WatchMatch{}, false
}

func (e *Engine) fetchTelegramPublicChannel(ctx context.Context, handle string, limit int) ([]ObservedMessage, error) {
	ch := strings.TrimPrefix(strings.TrimSpace(handle), "@")
	if ch == "" {
		return nil, fmt.Errorf("empty telegram channel handle")
	}
	url := "https://t.me/s/" + ch
	fetched, err := e.Collector.Fetch(ctx, FetchRequest{
		Collector: CollectorHTTP,
		URL:       url,
		Timeout:   25 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	return parseTelegramPublicHTML(string(fetched.Body), ch, limit), nil
}

func parseTelegramPublicHTML(htmlBody, channel string, limit int) []ObservedMessage {
	matches := reTgPostBlock.FindAllStringSubmatch(htmlBody, -1)
	if len(matches) == 0 {
		return nil
	}
	if limit > 0 && len(matches) > limit {
		matches = matches[len(matches)-limit:]
	}
	out := make([]ObservedMessage, 0, len(matches))
	for _, m := range matches {
		if len(m) < 4 {
			continue
		}
		postID := strings.TrimSpace(m[1])
		text := StripHTML(m[3])
		if text == "" {
			continue
		}
		postURL := "https://t.me/" + postID
		if u := firstURL(m[3]); u != "" {
			postURL = u
		}
		out = append(out, ObservedMessage{
			ID:       "tg:" + postID,
			Platform: "telegram-public",
			SourceID: channel,
			Source:   "@" + channel,
			Text:     text,
			URL:      postURL,
		})
	}
	return out
}

func (e *Engine) matchWatchSource(platform, sourceID string) (WatchSource, bool) {
	p := normalizeWatchPlatform(platform)
	t := normalizeWatchTarget(p, sourceID)
	if p == "" || t == "" {
		return WatchSource{}, false
	}
	for _, src := range e.State.ListWatchSources() {
		if !src.Enabled {
			continue
		}
		if src.Platform == p && normalizeWatchTarget(p, src.Target) == t {
			return src, true
		}
	}
	return WatchSource{}, false
}

// ExtractOfferPrice pulls the promotional price from noisy group/channel messages.
// For phrases like "De R$ 4.599 por R$ 3.699 no Pix", it prefers the promotional ("por") price.
func ExtractOfferPrice(raw string) (float64, string, bool) {
	if matches := rePorPrice.FindAllStringSubmatch(raw, -1); len(matches) > 0 {
		// Prefer the last promotional "por / pix / à vista" price in the message.
		last := matches[len(matches)-1]
		if len(last) >= 2 {
			if p, ok := ParsePrice(last[1]); ok {
				return p, detectCurrency(raw), true
			}
		}
	}
	if matches := reCurrencyPrice.FindAllStringSubmatch(raw, -1); len(matches) > 0 {
		// When multiple currency values appear ("De R$ 4599 R$ 3699"), pick the lowest positive price.
		best := 0.0
		cur := ""
		for _, m := range matches {
			if len(m) < 3 {
				continue
			}
			if p, ok := ParsePrice(m[2]); ok {
				if best == 0 || p < best {
					best = p
					cur = symbolToCurrency(m[1])
				}
			}
		}
		if best > 0 {
			return best, cur, true
		}
	}
	return 0, "", false
}

func detectCurrency(raw string) string {
	switch {
	case strings.Contains(raw, "R$"):
		return "BRL"
	case strings.Contains(raw, "US$"), strings.Contains(raw, "$"):
		return "USD"
	case strings.Contains(raw, "€"):
		return "EUR"
	case strings.Contains(raw, "£"):
		return "GBP"
	default:
		return "BRL"
	}
}

func symbolToCurrency(sym string) string {
	switch strings.ToUpper(strings.TrimSpace(sym)) {
	case "R$":
		return "BRL"
	case "US$", "$":
		return "USD"
	case "€":
		return "EUR"
	case "£":
		return "GBP"
	default:
		return "BRL"
	}
}

func extractCoupon(raw string) string {
	m := reCoupon.FindStringSubmatch(raw)
	if len(m) >= 2 {
		return strings.ToUpper(strings.TrimSpace(m[1]))
	}
	return ""
}

func firstURL(raw string) string {
	u := reURL.FindString(raw)
	return strings.TrimRight(u, ".,;:!?)")
}

func normalizeWatchPlatform(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "whatsapp", "zap", "wa":
		return "whatsapp"
	case "discord", "dc":
		return "discord"
	case "telegram", "tg":
		return "telegram"
	case "telegram-public", "tg-public", "tme", "canal":
		return "telegram-public"
	default:
		return ""
	}
}

func normalizeWatchTarget(platform, target string) string {
	t := strings.TrimSpace(target)
	switch platform {
	case "whatsapp":
		if before, _, ok := strings.Cut(t, "@"); ok {
			t = before
		}
		return t
	case "telegram-public":
		t = strings.TrimPrefix(t, "https://t.me/s/")
		t = strings.TrimPrefix(t, "https://t.me/")
		t = strings.TrimPrefix(t, "t.me/s/")
		t = strings.TrimPrefix(t, "t.me/")
		t = strings.TrimPrefix(t, "@")
		t = strings.Trim(t, "/")
		return strings.ToLower(t)
	default:
		return t
	}
}

func foldText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		switch r {
		case 'á', 'à', 'â', 'ã', 'ä':
			b.WriteByte('a')
		case 'é', 'è', 'ê', 'ë':
			b.WriteByte('e')
		case 'í', 'ì', 'î', 'ï':
			b.WriteByte('i')
		case 'ó', 'ò', 'ô', 'õ', 'ö':
			b.WriteByte('o')
		case 'ú', 'ù', 'û', 'ü':
			b.WriteByte('u')
		case 'ç':
			b.WriteByte('c')
		case 'ñ':
			b.WriteByte('n')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func containsKeywordToken(foldedText, foldedKeyword string) bool {
	// For very short keywords like "go" or "c#", enforce word boundaries so "go" does not match "cargo" or "vaga".
	if len(foldedKeyword) <= 3 {
		idx := 0
		for {
			pos := strings.Index(foldedText[idx:], foldedKeyword)
			if pos < 0 {
				return false
			}
			absStart := idx + pos
			absEnd := absStart + len(foldedKeyword)
			leftOK := absStart == 0 || !isWordChar(rune(foldedText[absStart-1]))
			rightOK := absEnd >= len(foldedText) || !isWordChar(rune(foldedText[absEnd]))
			if leftOK && rightOK {
				return true
			}
			idx = absStart + 1
		}
	}
	return strings.Contains(foldedText, foldedKeyword)
}

func isWordChar(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

var watchStopWords = map[string]bool{
	"de": true, "da": true, "do": true, "das": true, "dos": true,
	"para": true, "pra": true, "com": true, "sem": true, "em": true,
	"no": true, "na": true, "nos": true, "nas": true, "por": true,
	"um": true, "uma": true, "uns": true, "umas": true,
	"the": true, "for": true, "of": true, "with": true, "and": true,
}

func extractKeywordsFromName(name string) []string {
	var all, filtered []string
	for _, tok := range strings.Fields(foldText(name)) {
		tok = strings.Trim(tok, ",.;:!?()[]{}\"'")
		if len(tok) < 2 {
			continue
		}
		all = append(all, tok)
		if !watchStopWords[tok] {
			filtered = append(filtered, tok)
		}
	}
	if len(filtered) > 0 {
		return filtered
	}
	return all
}

func cleanKeywords(list []string) []string {
	seen := make(map[string]struct{}, len(list))
	var out []string
	for _, item := range list {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		k := strings.ToLower(trimmed)
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func slugify(s string) string {
	sl := reSlugNonAlnum.ReplaceAllString(foldText(s), "-")
	sl = strings.Trim(sl, "-")
	if sl == "" {
		return "item"
	}
	if len(sl) > 32 {
		sl = strings.TrimRight(sl[:32], "-")
	}
	return sl
}

func shortTextHash(s string) string {
	sum := sha256.Sum256([]byte(reSpaces.ReplaceAllString(strings.TrimSpace(s), " ")))
	return hex.EncodeToString(sum[:8])
}
