package router

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/AetherCore-Works/aegys-bot/internal/backend"
	"github.com/AetherCore-Works/aegys-bot/internal/rbac"
	"github.com/AetherCore-Works/aegys-bot/internal/sentinel"
)

// NaturalWatchController is an optional Sentinel extension for natural-language watch & pipeline setup
// across WhatsApp groups, Discord servers/channels, public Telegram channels, and scheduled websites.
type NaturalWatchController interface {
	WatchController
	ResolveDiscordChannel(ctx context.Context, guildHint, channelHint, fallbackGuildID string) (string, sentinel.DiscordChannel, error)
	ResolveWhatsAppGroup(ctx context.Context, groupHint string) (sentinel.WatchedGroup, error)
	ListDiscordGuilds(ctx context.Context) ([]sentinel.DiscordGuild, error)
	ListDiscordChannels(ctx context.Context, guildID string) ([]sentinel.DiscordChannel, error)
	EnsureWatchSource(platform, target, name, focus string) (sentinel.WatchSource, error)
	UpsertCustomWatchRule(rule sentinel.WatchRule) (sentinel.WatchRule, error)
	ScanWatchSource(ctx context.Context, sourceID string, notify bool) ([]sentinel.WatchMatch, int, error)
	AddOrUpdateJob(job sentinel.JobConfig) (sentinel.JobConfig, error)
	RunJob(ctx context.Context, jobID string, notify bool) (sentinel.RunResult, error)
}

type naturalWatchIntent struct {
	IsWatchRequest bool     `json:"is_watch_request"`
	SourcePlatform string   `json:"source_platform"` // "whatsapp" | "discord" | "telegram-public" | "site"
	Kind           string   `json:"kind"`            // "price" | "job"
	Server         string   `json:"server"`
	Channel        string   `json:"channel"`
	Group          string   `json:"group"`
	TelegramHandle string   `json:"telegram_handle"`
	SiteURL        string   `json:"site_url"`
	Schedule       string   `json:"schedule"`
	Product        string   `json:"product"`
	MaxPrice       float64  `json:"max_price"`
	Currency       string   `json:"currency"`
	Keywords       []string `json:"keywords"`
	Topics         []string `json:"topics"`
	RemoteOnly     bool     `json:"remote_only"`
	NotifyMode     string   `json:"notify_mode"` // "here" | "dm" | "default"
}

var (
	reNLChanMention   = regexp.MustCompile(`<#(\d{15,22})>`)
	reNLTelegramURL   = regexp.MustCompile(`(?i)https?://(?:t\.me|telegram\.me)/(?:s/)?([A-Za-z0-9_]{4,32})/?`)
	reNLTelegramAt    = regexp.MustCompile(`(?:^|[\s(])@([A-Za-z0-9_]{4,32})\b`)
	reNLWebURL        = regexp.MustCompile(`https?://[^\s<>)"']+`)
	reNLScheduleMins  = regexp.MustCompile(`(?i)\ba\s+cada\s+(\d+)\s*(?:min|mins|minuto|minutos)\b`)
	reNLScheduleHours = regexp.MustCompile(`(?i)\ba\s+cada\s+(\d+)\s*(?:h|hr|hrs|hora|horas)\b`)
	reNLNotifyClause  = regexp.MustCompile(`(?i)(?:[,;.]|\s+e)?\s*\b(?:me\s+(?:inform\w*|avis\w*|notifi\w*|mand\w*|envi\w*|fal\w*|cham\w*)|(?:informe|avise|notifique|mande|envie|joga|jogue)\s+(?:aqui|no|na|nesse|neste|por|em|o\s+aviso))\b.*$`)
	reNLPriceExplicit = regexp.MustCompile(`(?i)\b(?:pelo\s+pre[cç]o(?:\s+de)?|pelo\s+valor(?:\s+de)?|pre[cç]o(?:\s+m[aá]ximo)?(?:\s+de)?|valor(?:\s+m[aá]ximo)?(?:\s+de)?|por\s+at[eé]|at[eé](?:\s+por)?|abaixo\s+de|menos\s+de|no\s+m[aá]ximo|m[aá]ximo(?:\s+de)?)\s*\(?\s*(R\$|US\$|\$|€|£)?\s*([0-9]+(?:[.,][0-9]+)*)\s*(?:reais|conto|contos|brl|usd|d[oó]lares|euros)?\s*\)?`)
	reNLPriceCurrency = regexp.MustCompile(`(?i)(?:por\s+)?\(?\s*(R\$|US\$|€|£)\s*([0-9]+(?:[.,][0-9]+)*)\s*\)?`)
	reNLPricePorNum   = regexp.MustCompile(`(?i)\bpor\s+\(?\s*([0-9]+(?:[.,][0-9]+)*)\s*(?:reais|conto|contos|brl)?\s*\)?`)
	reNLWhitespace    = regexp.MustCompile(`\s+`)
)

func foldNL(s string) string {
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

func containsAnySubstr(s string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(s, n) {
			return true
		}
	}
	return false
}

// looksLikeNaturalWatchIntent detects natural-language monitoring requests from Discord, WhatsApp, or Telegram
// while remaining silent on ordinary conversational messages.
func looksLikeNaturalWatchIntent(platform, text string) bool {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "discord", "whatsapp", "telegram":
	default:
		return false
	}
	folded := foldNL(strings.TrimSpace(text))
	if folded == "" || strings.HasPrefix(folded, "/") {
		return false
	}
	hasAction := containsAnySubstr(folded,
		"procure", "procura", "procurar", "procurando",
		"busque", "busca", "buscar", "buscando",
		"vigie", "vigia", "vigiar", "vigiando",
		"monitore", "monitora", "monitorar", "monitorando",
		"acompanhe", "acompanha", "acompanhar",
		"fica de olho", "fique de olho",
		"olhe ", "olha ", "encontre", "ache ",
		"watch ", "monitor ", "track ",
	)
	if !hasAction {
		return false
	}
	hasScope := reNLChanMention.MatchString(text) ||
		reNLTelegramURL.MatchString(text) ||
		reNLWebURL.MatchString(text) ||
		containsAnySubstr(folded,
			"servidor", "server", "canal", "chat", "sala ",
			"grupo", "telegram", "site ",
		)
	if !hasScope {
		return false
	}
	hasTarget := containsAnySubstr(folded,
		"preco", "valor", "r$", "reais", "ate ", "abaixo de", "menos de", "maximo",
		"produto", "oferta", "promo", "por ",
		"vaga", "vagas", "emprego", "trampo", "stack", "job", "jobs",
	)
	return hasTarget
}

func detectNotifyMode(folded string) string {
	if containsAnySubstr(folded,
		"aqui no chat", "nesse chat", "neste chat", "este chat", "esse chat",
		"chat q estou", "chat que estou", "neste canal", "nesse canal",
		"aqui mesmo", "mesmo chat", "me informe aqui", "me informa aqui",
		"me avise aqui", "me avisa aqui", "avise aqui", "informe aqui",
		"mande aqui", "manda aqui", "joga aqui", "jogue aqui", "aqui no zap", "aqui",
	) {
		return "here"
	}
	if containsAnySubstr(folded,
		"no privado", "na dm", "por dm", "em dm", "no pv", "mensagem direta", "meu privado",
	) {
		return "dm"
	}
	return "default"
}

func stripWrappingPunct(s string) string {
	s = strings.TrimSpace(s)
	for {
		orig := s
		s = strings.Trim(s, " \t\r\n,.;:!?")
		if len(s) >= 2 && ((s[0] == '(' && s[len(s)-1] == ')') ||
			(s[0] == '"' && s[len(s)-1] == '"') ||
			(s[0] == '\'' && s[len(s)-1] == '\'') ||
			(s[0] == '[' && s[len(s)-1] == ']')) {
			s = strings.TrimSpace(s[1 : len(s)-1])
		}
		if s == orig {
			break
		}
	}
	return s
}

func isNLWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func extractClause(raw string, prefixes []string, stops []string) (value string, remainder string, found bool) {
	startByte, valStartByte, ok := findPrefixMatchBytes(raw, prefixes...)
	if !ok {
		return "", raw, false
	}
	tail := raw[valStartByte:]
	trimmedLeading := len(tail) - len(strings.TrimLeft(tail, " \t:"))
	valStartByte += trimmedLeading
	tail = raw[valStartByte:]

	endOffset := findEarliestStopBytes(tail, stops...)
	val := stripWrappingPunct(tail[:endOffset])
	if val == "" {
		return "", raw, false
	}
	rem := strings.TrimSpace(raw[:startByte] + " " + tail[endOffset:])
	return val, reNLWhitespace.ReplaceAllString(rem, " "), true
}

func foldWithByteMap(raw string) (folded string, byteOffsets []int) {
	var b strings.Builder
	b.Grow(len(raw))
	offsets := make([]int, 0, len(raw)+1)
	for i, r := range raw {
		var out rune
		switch unicode.ToLower(r) {
		case 'á', 'à', 'â', 'ã', 'ä':
			out = 'a'
		case 'é', 'è', 'ê', 'ë':
			out = 'e'
		case 'í', 'ì', 'î', 'ï':
			out = 'i'
		case 'ó', 'ò', 'ô', 'õ', 'ö':
			out = 'o'
		case 'ú', 'ù', 'û', 'ü':
			out = 'u'
		case 'ç':
			out = 'c'
		case 'ñ':
			out = 'n'
		default:
			out = unicode.ToLower(r)
		}
		prevLen := b.Len()
		b.WriteRune(out)
		for k := prevLen; k < b.Len(); k++ {
			offsets = append(offsets, i)
		}
	}
	offsets = append(offsets, len(raw))
	return b.String(), offsets
}

func findPrefixMatchBytes(raw string, prefixes ...string) (matchStart, valueStart int, ok bool) {
	folded, offsets := foldWithByteMap(raw)
	bestFoldStart := -1
	bestFoldEnd := -1
	for _, pref := range prefixes {
		idx := 0
		for {
			pos := strings.Index(folded[idx:], pref)
			if pos < 0 {
				break
			}
			abs := idx + pos
			leftOK := abs == 0 || !isNLWordByte(folded[abs-1])
			end := abs + len(pref)
			rightOK := end >= len(folded) || !isNLWordByte(folded[end])
			if leftOK && rightOK {
				if bestFoldStart < 0 || abs < bestFoldStart || (abs == bestFoldStart && end > bestFoldEnd) {
					bestFoldStart = abs
					bestFoldEnd = end
				}
				break
			}
			idx = abs + 1
		}
	}
	if bestFoldStart < 0 {
		return 0, 0, false
	}
	return offsets[bestFoldStart], offsets[bestFoldEnd], true
}

func findEarliestStopBytes(s string, stops ...string) int {
	folded, offsets := foldWithByteMap(s)
	bestByte := len(s)
	if comma := strings.IndexAny(s, ",;\n"); comma >= 0 && comma < bestByte {
		bestByte = comma
	}
	if m := reNLChanMention.FindStringIndex(s); m != nil && m[0] > 0 && m[0] < bestByte {
		bestByte = m[0]
	}
	for _, st := range stops {
		idx := 0
		for {
			pos := strings.Index(folded[idx:], st)
			if pos < 0 {
				break
			}
			abs := idx + pos
			leftOK := abs == 0 || !isNLWordByte(folded[abs-1])
			end := abs + len(st)
			rightOK := end >= len(folded) || !isNLWordByte(folded[end])
			if leftOK && rightOK {
				rawPos := offsets[abs]
				if rawPos < bestByte {
					bestByte = rawPos
				}
				break
			}
			idx = abs + 1
		}
	}
	return bestByte
}

func extractNaturalSchedule(work string) (schedule string, cleaned string) {
	if loc := reNLScheduleMins.FindStringSubmatchIndex(work); loc != nil {
		if n, err := strconv.Atoi(work[loc[2]:loc[3]]); err == nil && n >= 1 && n <= 1440 {
			rem := strings.TrimSpace(work[:loc[0]] + " " + work[loc[1]:])
			return fmt.Sprintf("@every %dm", n), reNLWhitespace.ReplaceAllString(rem, " ")
		}
	}
	if loc := reNLScheduleHours.FindStringSubmatchIndex(work); loc != nil {
		if n, err := strconv.Atoi(work[loc[2]:loc[3]]); err == nil && n >= 1 && n <= 24 {
			rem := strings.TrimSpace(work[:loc[0]] + " " + work[loc[1]:])
			if n == 1 {
				return "0 * * * *", reNLWhitespace.ReplaceAllString(rem, " ")
			}
			return fmt.Sprintf("0 */%d * * *", n), reNLWhitespace.ReplaceAllString(rem, " ")
		}
	}
	return "", work
}

func parseNaturalWatchIntent(text string) naturalWatchIntent {
	orig := strings.TrimSpace(text)
	foldedOrig := foldNL(orig)
	intent := naturalWatchIntent{
		IsWatchRequest: true,
		Kind:           sentinel.TypePrice,
		Currency:       "BRL",
		NotifyMode:     detectNotifyMode(foldedOrig),
	}

	// 1. Strip trailing notification instruction ("me informe aqui no chat q estou falando com vc")
	// so its words ("no chat ...") do not interfere with source channel/group extraction.
	work := strings.TrimSpace(reNLNotifyClause.ReplaceAllString(orig, ""))
	if work == "" {
		work = orig
	}

	// 1b. Optional schedule frequency (for website Cron pipelines).
	if sched, rem := extractNaturalSchedule(work); sched != "" {
		intent.Schedule = sched
		work = rem
	}

	// 2a. Check public Telegram channel URL (t.me/channel) or @handle when Telegram/canal is referenced.
	if loc := reNLTelegramURL.FindStringSubmatchIndex(work); loc != nil {
		intent.SourcePlatform = "telegram-public"
		intent.TelegramHandle = work[loc[2]:loc[3]]
		work = strings.TrimSpace(work[:loc[0]] + " " + work[loc[1]:])
		work = reNLWhitespace.ReplaceAllString(work, " ")
	} else if loc := reNLWebURL.FindStringIndex(work); loc != nil {
		// 2b. Check generic website URL for scheduled Sentinel Cron monitoring.
		rawURL := strings.TrimRight(work[loc[0]:loc[1]], ".,;:!?)")
		intent.SourcePlatform = "site"
		intent.SiteURL = rawURL
		work = strings.TrimSpace(work[:loc[0]] + " " + work[loc[1]:])
		work = reNLWhitespace.ReplaceAllString(work, " ")
	} else if containsAnySubstr(foldedOrig, "telegram", "canal") {
		if loc := reNLTelegramAt.FindStringSubmatchIndex(work); loc != nil {
			intent.SourcePlatform = "telegram-public"
			intent.TelegramHandle = work[loc[2]:loc[3]]
			work = strings.TrimSpace(work[:loc[0]] + " " + work[loc[1]:])
			work = reNLWhitespace.ReplaceAllString(work, " ")
		}
	}

	// 2c. Capture Discord <#channelID> mention directly if present.
	if intent.SourcePlatform == "" {
		if m := reNLChanMention.FindStringSubmatch(work); len(m) == 2 {
			intent.SourcePlatform = "discord"
			intent.Channel = m[0]
			work = strings.TrimSpace(strings.Replace(work, m[0], " ", 1))
			work = reNLWhitespace.ReplaceAllString(work, " ")
		}
	}

	// 3a. Extract WhatsApp group ("no grupo Empregos de TI", "grupo Ofertas Tech").
	if intent.SourcePlatform == "" {
		groupPrefixes := []string{
			"no grupo do whatsapp", "no grupo do zap", "no grupo", "do grupo", "o grupo", "grupo",
		}
		groupStops := []string{
			"do whatsapp", "no whatsapp", "do zap", "no zap",
			"procure", "procura", "procurar", "procurando", "busque", "busca", "buscar", "buscando",
			"vigie", "vigia", "vigiar", "monitore", "monitora", "monitorar", "acompanhe", "acompanha",
			"olhe", "olha", "fique de olho", "fica de olho", "encontre", "ache",
			"pelo preco", "pelo valor", "por", "ate",
		}
		if grp, rem, ok := extractClause(work, groupPrefixes, groupStops); ok {
			intent.SourcePlatform = "whatsapp"
			intent.Group = grp
			work = rem
		}
	}

	// 3b. Extract Discord server & channel unless already classified as WhatsApp/Telegram/Site.
	if intent.SourcePlatform == "" || intent.SourcePlatform == "discord" {
		serverPrefixes := []string{
			"no servidor", "do servidor", "na servidor", "o servidor", "servidor",
			"no server", "do server", "o server", "server",
		}
		serverStops := []string{
			"no chat", "no canal", "na sala", "do chat", "do canal", "o chat", "o canal", "chat", "canal", "sala",
			"procure", "procura", "procurar", "procurando", "busque", "busca", "buscar", "buscando",
			"vigie", "vigia", "vigiar", "monitore", "monitora", "monitorar", "acompanhe", "acompanha",
			"olhe", "olha", "fique de olho", "fica de olho", "encontre", "ache",
			"pelo preco", "pelo valor", "por", "ate",
		}
		if srv, rem, ok := extractClause(work, serverPrefixes, serverStops); ok {
			intent.SourcePlatform = "discord"
			intent.Server = srv
			work = rem
		}

		if intent.Channel == "" {
			chanPrefixes := []string{
				"no chat", "do chat", "o chat", "chat",
				"no canal", "do canal", "o canal", "canal",
				"na sala", "da sala", "a sala", "sala",
			}
			chanStops := []string{
				"no servidor", "do servidor", "no server", "do server", "servidor", "server",
				"procure", "procura", "procurar", "procurando", "busque", "busca", "buscar", "buscando",
				"vigie", "vigia", "vigiar", "monitore", "monitora", "monitorar", "acompanhe", "acompanha",
				"olhe", "olha", "fique de olho", "fica de olho", "encontre", "ache",
				"pelo preco", "pelo valor", "ate", "por",
			}
			if ch, rem, ok := extractClause(work, chanPrefixes, chanStops); ok {
				intent.SourcePlatform = "discord"
				intent.Channel = strings.TrimPrefix(ch, "#")
				work = rem
			}
		}
	}

	// 5. Extract target price (explicit price phrases first so model numbers like "RTX 4070" aren't confused with prices).
	if loc := reNLPriceExplicit.FindStringSubmatchIndex(work); loc != nil {
		if loc[2] >= 0 && loc[3] > loc[2] {
			intent.Currency = normalizeCurrencySymbol(work[loc[2]:loc[3]])
		}
		numStr := work[loc[4]:loc[5]]
		if p, ok := sentinel.ParsePrice(numStr); ok && p > 0 {
			intent.MaxPrice = p
			work = strings.TrimSpace(work[:loc[0]] + " " + work[loc[1]:])
		}
	} else if loc := reNLPriceCurrency.FindStringSubmatchIndex(work); loc != nil {
		intent.Currency = normalizeCurrencySymbol(work[loc[2]:loc[3]])
		numStr := work[loc[4]:loc[5]]
		if p, ok := sentinel.ParsePrice(numStr); ok && p > 0 {
			intent.MaxPrice = p
			work = strings.TrimSpace(work[:loc[0]] + " " + work[loc[1]:])
		}
	} else if loc := reNLPricePorNum.FindStringSubmatchIndex(work); loc != nil {
		before := foldNL(strings.TrimSpace(work[:loc[0]]))
		if !strings.HasSuffix(before, "procure") && !strings.HasSuffix(before, "procura") &&
			!strings.HasSuffix(before, "busque") && !strings.HasSuffix(before, "busca") {
			numStr := work[loc[2]:loc[3]]
			if p, ok := sentinel.ParsePrice(numStr); ok && p > 0 {
				intent.MaxPrice = p
				work = strings.TrimSpace(work[:loc[0]] + " " + work[loc[1]:])
			}
		}
	}

	// 6. Determine whether this is a job radar or a product price monitor, and extract item/keywords.
	work = cleanActionRemainder(work)
	foldedWork := foldNL(work)

	isJob := containsAnySubstr(foldedOrig, "vaga", "vagas", "emprego", "empregos", "trampo", "stack")
	if isJob && intent.MaxPrice == 0 {
		intent.Kind = "job"
		if containsAnySubstr(foldedWork, "remoto", "remote", "home office") {
			intent.RemoteOnly = true
		}
		jobText := stripJobFiller(work)
		kws, topics := splitJobStackAndTopics(jobText)
		intent.Keywords = kws
		intent.Topics = topics
		if len(kws) > 0 {
			intent.Product = "Vagas " + strings.Join(kws, ", ")
		}
	} else {
		intent.Kind = sentinel.TypePrice
		intent.Product = stripWrappingPunct(work)
	}

	return intent
}

func normalizeCurrencySymbol(sym string) string {
	switch strings.ToUpper(strings.TrimSpace(sym)) {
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

func cleanActionRemainder(s string) string {
	s = reNLWhitespace.ReplaceAllString(strings.TrimSpace(s), " ")
	actionPrefixes := []string{
		"procure por", "procura por", "procurar por", "procurando por",
		"busque por", "busca por", "buscar por", "buscando por",
		"fique de olho em", "fica de olho em", "fique de olho por", "fica de olho por",
		"procure pelo", "procure pela", "procure o produto", "procure produto", "procure",
		"procura pelo", "procura pela", "procura o produto", "procura",
		"busque pelo", "busque pela", "busque o produto", "busque",
		"busca pelo", "busca pela", "busca",
		"monitore o preco de", "monitore o preço de", "monitore o produto", "monitore",
		"monitora o preco de", "monitora o preço de", "monitora",
		"vigie", "vigia", "acompanhe", "acompanha", "encontre", "ache", "olhe por", "olha por", "olhe", "olha",
	}
	if _, valStart, ok := findPrefixMatchBytes(s, actionPrefixes...); ok {
		tail := strings.TrimSpace(s[valStart:])
		if tail != "" {
			s = tail
		}
	}
	leadingFillers := []string{
		"do whatsapp ", "no whatsapp ", "do zap ", "no zap ", "do telegram ", "no telegram ", "no site ", "do site ",
		"por ", "pelo produto ", "pelo ", "pela ", "o produto ", "a produto ", "produto ",
		"ofertas de ", "oferta de ", "promocoes de ", "promocao de ", "promo de ",
		"se aparecer ", "se tiver ", "uma ", "um ", "de ", "em ", "no ", "na ",
	}
	for {
		orig := s
		s = stripWrappingPunct(s)
		folded := foldNL(s)
		for _, lf := range leadingFillers {
			if strings.HasPrefix(folded, lf) {
				_, offsets := foldWithByteMap(s)
				if len(lf) < len(offsets) {
					s = strings.TrimSpace(s[offsets[len(lf)]:])
					break
				}
			}
		}
		if s == orig {
			break
		}
	}
	trailingFillers := []string{
		" no site", " do site", " em", " pelo", " pela", " por", " ate", " até", " de", " no", " na", " e", " com",
	}
	for {
		orig := s
		s = stripWrappingPunct(s)
		folded := foldNL(s)
		for _, tf := range trailingFillers {
			if strings.HasSuffix(folded, tf) && len(s) > len(tf) {
				s = strings.TrimSpace(s[:len(s)-len(tf)])
				break
			}
		}
		if s == orig {
			break
		}
	}
	return stripWrappingPunct(s)
}

func stripJobFiller(s string) string {
	prefixes := []string{
		"vagas de ", "vagas para ", "vagas em ", "vagas ",
		"vaga de ", "vaga para ", "vaga em ", "vaga ",
		"empregos de ", "emprego de ", "trampos de ", "trampo de ",
		"stack de ", "stack ",
	}
	for {
		orig := s
		folded := foldNL(s)
		for _, p := range prefixes {
			if strings.HasPrefix(folded, p) {
				_, offsets := foldWithByteMap(s)
				if len(p) < len(offsets) {
					s = strings.TrimSpace(s[offsets[len(p)]:])
					break
				}
			}
		}
		if s == orig {
			break
		}
	}
	return s
}

var nlJobTopicTags = map[string]bool{
	"junior": true, "jr": true, "pleno": true, "senior": true, "sr": true,
	"estagio": true, "trainee": true, "clt": true, "pj": true,
	"hibrido": true, "presencial": true, "internacional": true, "gringa": true,
}

func splitJobStackAndTopics(raw string) (keywords, topics []string) {
	repl := strings.NewReplacer(",", "\n", "/", "\n", ";", "\n", " e ", "\n", " ou ", "\n")
	parts := strings.Split(repl.Replace(raw), "\n")
	seenK := map[string]bool{}
	seenT := map[string]bool{}
	for _, part := range parts {
		for _, tok := range strings.Fields(stripWrappingPunct(part)) {
			tok = strings.Trim(tok, ",.;:!?()[]{}\"'")
			f := foldNL(tok)
			if len(f) < 2 || f == "remoto" || f == "remote" || f == "home" || f == "office" || f == "de" || f == "para" || f == "com" || f == "vaga" || f == "vagas" {
				continue
			}
			if nlJobTopicTags[f] {
				if !seenT[f] {
					seenT[f] = true
					topics = append(topics, tok)
				}
				continue
			}
			if !seenK[f] {
				seenK[f] = true
				keywords = append(keywords, tok)
			}
		}
	}
	return keywords, topics
}

func (r *Router) extractWatchIntentWithAI(ctx context.Context, msg InboundMessage, text string) (naturalWatchIntent, bool) {
	if r.ai == nil || strings.EqualFold(r.ai.Name(), "mock") {
		return naturalWatchIntent{}, false
	}
	prompt := fmt.Sprintf(`Extraia o pedido de monitoramento do usuário abaixo em JSON PURO (sem markdown, sem explicações).
Campos obrigatórios:
{
  "is_watch_request": true/false,
  "source_platform": "whatsapp" | "discord" | "telegram-public" | "site",
  "kind": "price" ou "job",
  "group": "nome do grupo WhatsApp ou vazio",
  "server": "nome do servidor Discord ou vazio",
  "channel": "nome ou <#id> do canal Discord ou vazio",
  "telegram_handle": "@canal do Telegram ou vazio",
  "site_url": "URL https://... ou vazio",
  "schedule": "expressao cron opcional ou vazio",
  "product": "nome do produto (se kind=price) ou titulo da vaga (se kind=job)",
  "max_price": numero decimal (0 se nao informado),
  "currency": "BRL",
  "keywords": ["lista", "de", "palavras-chave"],
  "topics": ["pleno","pj"],
  "remote_only": true/false,
  "notify_mode": "here" | "dm" | "default"
}
Mensagem do usuário: %q`, text)

	resp, err := r.ai.Ask(ctx, backend.AskRequest{
		Platform: msg.Platform,
		UserID:   msg.UserID,
		ChatID:   msg.ChatID,
		Prompt:   prompt,
	})
	if err != nil {
		return naturalWatchIntent{}, false
	}
	raw := strings.TrimSpace(resp.Reply)
	start := strings.Index(raw, "{")
	end := strings.LastIndex(raw, "}")
	if start < 0 || end <= start {
		return naturalWatchIntent{}, false
	}
	var parsed naturalWatchIntent
	if err := json.Unmarshal([]byte(raw[start:end+1]), &parsed); err != nil {
		return naturalWatchIntent{}, false
	}
	if !parsed.IsWatchRequest {
		return naturalWatchIntent{}, false
	}
	return parsed, true
}

func resolveNotifyTargetsForNL(msg InboundMessage, notifyMode string) ([]sentinel.NotifyTarget, string) {
	switch notifyMode {
	case "here":
		switch strings.ToLower(msg.Platform) {
		case "whatsapp":
			return []sentinel.NotifyTarget{{Platform: "whatsapp", Recipient: msg.ChatID}}, "aqui no seu WhatsApp (Mensagens para mim)"
		case "telegram":
			return []sentinel.NotifyTarget{{Platform: "telegram", Recipient: msg.ChatID}}, "aqui neste chat do Telegram"
		default:
			if msg.IsDM {
				return []sentinel.NotifyTarget{{Platform: "discord", Recipient: msg.UserID}}, "aqui nesta DM do Discord"
			}
			return []sentinel.NotifyTarget{{Platform: "discord", Recipient: "channel:" + msg.ChatID}}, fmt.Sprintf("aqui neste chat (<#%s>)", msg.ChatID)
		}
	case "dm":
		switch strings.ToLower(msg.Platform) {
		case "whatsapp":
			return []sentinel.NotifyTarget{{Platform: "whatsapp", Recipient: msg.ChatID}}, "no seu WhatsApp privado"
		case "telegram":
			return []sentinel.NotifyTarget{{Platform: "telegram", Recipient: msg.UserID}}, "no seu Telegram privado"
		default:
			return []sentinel.NotifyTarget{{Platform: "discord", Recipient: msg.UserID}}, "na sua DM privada do Discord"
		}
	default:
		return nil, "seus canais padrão (DM do Discord / WhatsApp)"
	}
}

func (r *Router) tryHandleNaturalWatch(ctx context.Context, msg InboundMessage, role rbac.Role, text string) (Response, bool) {
	if !looksLikeNaturalWatchIntent(msg.Platform, text) {
		return Response{}, false
	}
	if r.sentinel == nil {
		return Response{}, false
	}
	nwc, ok := r.sentinel.(NaturalWatchController)
	if !ok {
		return Response{}, false
	}
	if !rbac.CanExecute(role, rbac.RoleAdmin) {
		return r.adminRequired(role, "/watch"), true
	}

	intent := parseNaturalWatchIntent(text)
	hasSourceTarget := (intent.SourcePlatform == "whatsapp" && intent.Group != "") ||
		(intent.SourcePlatform == "discord" && intent.Channel != "") ||
		(intent.SourcePlatform == "telegram-public" && intent.TelegramHandle != "") ||
		(intent.SourcePlatform == "site" && intent.SiteURL != "")

	needsFallback := !hasSourceTarget ||
		(intent.Kind == sentinel.TypePrice && intent.Product == "") ||
		(intent.Kind == "job" && len(intent.Keywords) == 0)

	if needsFallback {
		if aiIntent, okAI := r.extractWatchIntentWithAI(ctx, msg, text); okAI {
			if intent.SourcePlatform == "" && aiIntent.SourcePlatform != "" {
				intent.SourcePlatform = aiIntent.SourcePlatform
			}
			if intent.Group == "" {
				intent.Group = aiIntent.Group
			}
			if intent.Server == "" {
				intent.Server = aiIntent.Server
			}
			if intent.Channel == "" {
				intent.Channel = aiIntent.Channel
			}
			if intent.TelegramHandle == "" {
				intent.TelegramHandle = strings.TrimPrefix(aiIntent.TelegramHandle, "@")
			}
			if intent.SiteURL == "" {
				intent.SiteURL = aiIntent.SiteURL
			}
			if intent.Schedule == "" {
				intent.Schedule = aiIntent.Schedule
			}
			if intent.Kind == "" || (aiIntent.Kind == "job" && len(aiIntent.Keywords) > 0) {
				intent.Kind = aiIntent.Kind
			}
			if intent.Product == "" {
				intent.Product = aiIntent.Product
			}
			if intent.MaxPrice <= 0 && aiIntent.MaxPrice > 0 {
				intent.MaxPrice = aiIntent.MaxPrice
			}
			if len(intent.Keywords) == 0 && len(aiIntent.Keywords) > 0 {
				intent.Keywords = aiIntent.Keywords
			}
			if len(intent.Topics) == 0 && len(aiIntent.Topics) > 0 {
				intent.Topics = aiIntent.Topics
			}
			if aiIntent.RemoteOnly {
				intent.RemoteOnly = true
			}
			if intent.NotifyMode == "default" && aiIntent.NotifyMode != "" {
				intent.NotifyMode = aiIntent.NotifyMode
			}
		}
	}

	// Website URL -> create a real scheduled Sentinel Cron Pipeline (visible in /dashboard -> Pipelines Cron & Sites).
	if intent.SourcePlatform == "site" && intent.SiteURL != "" {
		return r.executeNaturalSitePipeline(ctx, nwc, msg, role, intent), true
	}

	// Validate source target.
	switch intent.SourcePlatform {
	case "whatsapp":
		if intent.Group == "" {
			return Response{
				Allowed: true, Path: "fast", Role: role.String(),
				Text: "Entendi que você quer vigiar um grupo do WhatsApp, mas não identifiquei o **nome do grupo**.\nExemplo: `no grupo Empregos de TI procure por vagas de Go, Docker remoto e me avise aqui`",
			}, true
		}
	case "telegram-public":
		if intent.TelegramHandle == "" {
			return Response{
				Allowed: true, Path: "fast", Role: role.String(),
				Text: "Informe o `@canal` ou link `t.me/canal` do Telegram que deseja vigiar.",
			}, true
		}
	default:
		if intent.Channel == "" {
			return Response{
				Allowed: true, Path: "fast", Role: role.String(),
				Text: "Não identifiquei o **grupo, canal ou site** para vigiar.\nExemplos:\n- `no grupo Empregos de TI procure por vagas de Go remoto e me avise aqui`\n- `no servidor Meu Server no chat ofertas procure por RTX 4070 pelo preco 3800 me informe aqui`\n- `no canal @ofertas_tech procure por SSD 1TB até 350`",
			}, true
		}
		intent.SourcePlatform = "discord"
	}

	if intent.Kind == sentinel.TypePrice && strings.TrimSpace(intent.Product) == "" {
		return Response{
			Allowed: true, Path: "fast", Role: role.String(),
			Text: "Entendi a origem, mas não consegui identificar o **nome do produto**.\nExemplo: `no grupo Ofertas procure por RTX 4070 pelo preco 3800 me avise aqui`",
		}, true
	}
	if intent.Kind == "job" && len(intent.Keywords) == 0 {
		return Response{
			Allowed: true, Path: "fast", Role: role.String(),
			Text: "Entendi a origem para vagas, mas faltou a **stack/tecnologia** (ex.: `vagas de Go, Docker remoto`).",
		}, true
	}

	focus := sentinel.TypePrice
	if intent.Kind == "job" {
		focus = "job"
	}

	// 1. Resolve source (WhatsApp group, Discord server/channel, or public Telegram channel).
	var src sentinel.WatchSource
	var sourceDisplay string
	var sourceRef string
	var err error

	switch intent.SourcePlatform {
	case "whatsapp":
		grp, gErr := nwc.ResolveWhatsAppGroup(ctx, intent.Group)
		if gErr != nil {
			return Response{
				Allowed: true, Path: "fast", Role: role.String(),
				Text: fmt.Sprintf("Não consegui configurar esse monitoramento:\n%v", gErr),
			}, true
		}
		sourceDisplay = grp.Name + " (WhatsApp)"
		sourceRef = "`" + grp.ID + "`"
		src, err = nwc.EnsureWatchSource("whatsapp", grp.ID, grp.Name, focus)

	case "telegram-public":
		handle := strings.TrimPrefix(strings.TrimSpace(intent.TelegramHandle), "@")
		sourceDisplay = "@" + handle + " (Telegram)"
		sourceRef = "https://t.me/" + handle
		src, err = nwc.EnsureWatchSource("telegram-public", handle, "@"+handle, focus)

	default: // discord
		guildName, ch, dErr := nwc.ResolveDiscordChannel(ctx, intent.Server, intent.Channel, msg.GuildID)
		if dErr != nil {
			return Response{
				Allowed: true, Path: "fast", Role: role.String(),
				Text: fmt.Sprintf("Não consegui configurar esse monitoramento:\n%v", dErr),
			}, true
		}
		sourceDisplay = "#" + ch.Name
		if guildName != "" {
			sourceDisplay = fmt.Sprintf("%s / #%s", guildName, ch.Name)
		}
		sourceRef = fmt.Sprintf("<#%s>", ch.ID)
		src, err = nwc.EnsureWatchSource("discord", ch.ID, sourceDisplay, focus)
	}

	if err != nil {
		return Response{
			Allowed: true, Path: "fast", Role: role.String(),
			Text: fmt.Sprintf("Erro ao registrar a fonte para monitoramento: %v", err),
		}, true
	}

	// 2. Determine notification target ("aqui" vs DM vs default).
	notifyTargets, notifyDesc := resolveNotifyTargetsForNL(msg, intent.NotifyMode)

	// 3. Save the scoped WatchRule (automatically persisted to sentinel-state.json & visible on /dashboard).
	rule, err := nwc.UpsertCustomWatchRule(sentinel.WatchRule{
		Kind:          intent.Kind,
		Name:          intent.Product,
		Keywords:      intent.Keywords,
		Topics:        intent.Topics,
		MaxPrice:      intent.MaxPrice,
		Currency:      intent.Currency,
		RemoteOnly:    intent.RemoteOnly,
		SourceIDs:     []string{src.ID},
		NotifyTargets: notifyTargets,
	})
	if err != nil {
		return Response{
			Allowed: true, Path: "fast", Role: role.String(),
			Text: fmt.Sprintf("Erro ao salvar regra de monitoramento: %v", err),
		}, true
	}

	// 4. Immediately scan recent messages from that source (without double-notifying).
	allMatches, scannedCount, scanErr := nwc.ScanWatchSource(ctx, src.ID, false)
	var ruleMatches []sentinel.WatchMatch
	for _, m := range allMatches {
		if m.RuleID == rule.ID {
			ruleMatches = append(ruleMatches, m)
		}
	}

	var b strings.Builder
	b.WriteString("**Monitoramento ativado e salvo no Painel do Sentinela!**\n")
	b.WriteString(fmt.Sprintf("- **Origem:** `%s` (%s)\n", sourceDisplay, sourceRef))
	if rule.Kind == sentinel.TypePrice {
		if rule.MaxPrice > 0 {
			b.WriteString(fmt.Sprintf("- **Produto:** **%s** · preço `<= %s %.2f`\n", rule.Name, rule.Currency, rule.MaxPrice))
		} else {
			b.WriteString(fmt.Sprintf("- **Produto:** **%s** (qualquer preço)\n", rule.Name))
		}
	} else {
		extra := ""
		if rule.RemoteOnly {
			extra += " · somente remoto"
		}
		if len(rule.Topics) > 0 {
			extra += " · tópicos: `" + strings.Join(rule.Topics, ", ") + "`"
		}
		b.WriteString(fmt.Sprintf("- **Vagas:** **%s** · stack: `%s`%s\n", rule.Name, strings.Join(rule.Keywords, ", "), extra))
	}
	b.WriteString(fmt.Sprintf("- **Avisar em:** %s\n", notifyDesc))
	b.WriteString(fmt.Sprintf("- **ID da regra:** `%s` *(já preenchido em `/dashboard` · para parar: `/watch del %s`)*\n", rule.ID, rule.ID))

	if scanErr != nil {
		b.WriteString(fmt.Sprintf("\n_Obs.: a vigilância em tempo real já está ativa, mas houve um aviso ao ler o histórico recente (%v)._", scanErr))
	} else if len(ruleMatches) > 0 {
		b.WriteString(fmt.Sprintf("\n**Já encontrei %d resultado(s) nas últimas %d mensagens:**\n", len(ruleMatches), scannedCount))
		limit := len(ruleMatches)
		if limit > 5 {
			limit = 5
		}
		for _, m := range ruleMatches[:limit] {
			b.WriteString("\n" + m.Summary + "\n")
		}
	} else {
		b.WriteString(fmt.Sprintf("\nVarri as últimas **%d mensagens** e ainda não apareceu nada dentro do critério. Continuo vigiando silenciosamente em tempo real e te aviso assim que surgir!", scannedCount))
	}

	return Response{
		Allowed: true,
		Path:    "fast",
		Role:    role.String(),
		Text:    strings.TrimSpace(b.String()),
	}, true
}

func (r *Router) executeNaturalSitePipeline(ctx context.Context, nwc NaturalWatchController, msg InboundMessage, role rbac.Role, intent naturalWatchIntent) Response {
	schedule := strings.TrimSpace(intent.Schedule)
	if schedule == "" {
		schedule = "0 */4 * * *"
	}
	notifyTargets, notifyDesc := resolveNotifyTargetsForNL(msg, intent.NotifyMode)

	parsedURL, _ := url.Parse(intent.SiteURL)
	hostLabel := intent.SiteURL
	if parsedURL != nil && parsedURL.Host != "" {
		hostLabel = parsedURL.Host
	}

	var job sentinel.JobConfig
	if intent.Kind == "job" {
		name := strings.TrimSpace(intent.Product)
		if name == "" {
			name = "Vagas " + hostLabel
		}
		if len(intent.Keywords) == 0 {
			return Response{
				Allowed: true, Path: "fast", Role: role.String(),
				Text: "Informe a stack/palavras-chave das vagas que deseja monitorar nesse site (ex.: `vagas de Go, Docker remoto`).",
			}
		}
		job = sentinel.JobConfig{
			Name:      name,
			Type:      sentinel.TypeJobs,
			Schedule:  schedule,
			Enabled:   true,
			Collector: sentinel.CollectorHTTP,
			Notify:    notifyTargets,
			Jobs: &sentinel.JobsConfig{
				Sources:         []sentinel.JobSource{{Name: hostLabel, URL: intent.SiteURL}},
				IncludeKeywords: intent.Keywords,
				RemoteOnly:      intent.RemoteOnly,
				MaxItems:        10,
			},
		}
	} else {
		name := strings.TrimSpace(intent.Product)
		if name == "" {
			name = "Monitor " + hostLabel
		}
		if intent.MaxPrice <= 0 {
			return Response{
				Allowed: true, Path: "fast", Role: role.String(),
				Text: "Informe o preço alvo para monitorar esse site (ex.: `pelo preco 3800`).",
			}
		}
		job = sentinel.JobConfig{
			Name:      name,
			Type:      sentinel.TypePrice,
			Schedule:  schedule,
			Enabled:   true,
			Collector: sentinel.CollectorHTTP,
			Notify:    notifyTargets,
			Price: &sentinel.PriceConfig{
				ProductName: name,
				URL:         intent.SiteURL,
				TargetPrice: intent.MaxPrice,
				Currency:    intent.Currency,
			},
		}
	}

	saved, err := nwc.AddOrUpdateJob(job)
	if err != nil {
		return Response{
			Allowed: true, Path: "fast", Role: role.String(),
			Text: fmt.Sprintf("Erro ao criar pipeline no Sentinela: %v", err),
		}
	}

	runRes, runErr := nwc.RunJob(ctx, saved.ID, false)

	var b strings.Builder
	b.WriteString("**Pipeline agendado criado e salvo no Painel do Sentinela!**\n")
	b.WriteString(fmt.Sprintf("- **Pipeline:** **%s** (`%s`)\n", saved.Name, saved.ID))
	b.WriteString(fmt.Sprintf("- **Site:** %s\n", intent.SiteURL))
	b.WriteString(fmt.Sprintf("- **Agenda:** `%s`\n", saved.Schedule))
	b.WriteString(fmt.Sprintf("- **Avisar em:** %s\n", notifyDesc))
	b.WriteString("- **Painel:** já preenchido na aba *Pipelines Cron & Sites* em `/dashboard`.\n")
	if runErr != nil {
		b.WriteString(fmt.Sprintf("\n_Checagem inicial: %v (o pipeline continuará rodando na agenda configurada)._", runErr))
	} else if strings.TrimSpace(runRes.Summary) != "" {
		b.WriteString("\n**Checagem inicial agora:**\n" + strings.TrimSpace(runRes.Summary))
	}
	return Response{
		Allowed: true,
		Path:    "fast",
		Role:    role.String(),
		Text:    strings.TrimSpace(b.String()),
	}
}
