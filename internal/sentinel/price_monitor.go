package sentinel

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
)

func (e *Engine) runPriceJob(ctx context.Context, job JobConfig) (RunResult, error) {
	now := e.now()
	res := RunResult{
		JobID:       job.ID,
		JobName:     job.Name,
		Type:        TypePrice,
		TriggeredAt: now,
	}
	if job.Price == nil {
		return res, fmt.Errorf("price job %q missing price configuration", job.ID)
	}
	cfg := job.Price
	productName := strings.TrimSpace(cfg.ProductName)
	if productName == "" {
		productName = job.Name
	}
	currency := strings.TrimSpace(cfg.Currency)
	if currency == "" {
		currency = "BRL"
	}

	fetched, err := e.Collector.Fetch(ctx, FetchRequest{
		Collector:       job.EffectiveCollector(),
		URL:             cfg.URL,
		Headers:         cfg.Headers,
		Command:         cfg.Script.Command,
		Args:            cfg.Script.Args,
		WaitSelector:    cfg.Script.WaitSelector,
		ExtractSelector: cfg.Script.ExtractSelector,
		Timeout:         job.EffectiveTimeout(),
	})
	if err != nil {
		return res, fmt.Errorf("fetch price target: %w", err)
	}

	price, inStock, err := extractPriceAndStock(fetched.Body, cfg)
	if err != nil {
		return res, err
	}

	prev, hasPrev := e.State.GetPrice(job.ID)

	var reasons []string
	if inStock && cfg.TargetPrice > 0 && price <= cfg.TargetPrice {
		// Suppress repeat alerts at the exact same or higher price unless product was previously out of stock.
		if prev.LastNotifiedPrice == 0 || price < prev.LastNotifiedPrice-0.01 || (hasPrev && !prev.InStock) {
			reasons = append(reasons, fmt.Sprintf("target reached (<= %s %.2f)", currency, cfg.TargetPrice))
		}
	}
	if cfg.NotifyOnRestock && hasPrev && !prev.InStock && inStock {
		reasons = append(reasons, "back in stock")
	}
	var dropPct float64
	if hasPrev && prev.LastPrice > 0 {
		dropPct = ((prev.LastPrice - price) / prev.LastPrice) * 100
		if inStock && cfg.MinDropPercent > 0 && dropPct >= cfg.MinDropPercent {
			reasons = append(reasons, fmt.Sprintf("price dropped %.1f%%", dropPct))
		}
	}

	shouldNotify := len(reasons) > 0
	nextState := PriceState{
		LastPrice:         price,
		Currency:          currency,
		InStock:           inStock,
		LastCheckedAt:     now,
		LastNotifiedPrice: prev.LastNotifiedPrice,
		LastNotifiedAt:    prev.LastNotifiedAt,
	}
	if shouldNotify {
		nextState.LastNotifiedPrice = price
		nextState.LastNotifiedAt = now
	}
	_ = e.State.SetPrice(job.ID, nextState)

	stockLabel := "In stock"
	if !inStock {
		stockLabel = "Out of stock"
	}

	if !shouldNotify {
		res.MatchedCount = 0
		res.ShouldNotify = false
		res.Summary = fmt.Sprintf("**%s**: `%s %.2f` (%s) — target `%s %.2f` not triggered.",
			productName, currency, price, stockLabel, currency, cfg.TargetPrice)
		return res, nil
	}

	res.MatchedCount = 1
	res.ShouldNotify = true

	var b strings.Builder
	b.WriteString(fmt.Sprintf("## Price Alert: %s\n", productName))
	b.WriteString(fmt.Sprintf("- **Current Price:** `%s %.2f`\n", currency, price))
	if cfg.TargetPrice > 0 {
		b.WriteString(fmt.Sprintf("- **Target Price:** `%s %.2f`\n", currency, cfg.TargetPrice))
	}
	if hasPrev && prev.LastPrice > 0 && math.Abs(prev.LastPrice-price) >= 0.01 {
		delta := price - prev.LastPrice
		b.WriteString(fmt.Sprintf("- **Previous Price:** `%s %.2f` (`%+.2f` / `%+.1f%%`)\n",
			currency, prev.LastPrice, delta, -dropPct))
	}
	b.WriteString(fmt.Sprintf("- **Stock:** %s\n", stockLabel))
	b.WriteString(fmt.Sprintf("- **Trigger:** %s\n", strings.Join(reasons, ", ")))
	if cfg.URL != "" {
		b.WriteString(fmt.Sprintf("- **Link:** %s\n", cfg.URL))
	}

	if job.ShouldUseLocalAI() && e.Summarizer != nil {
		sysPrompt := "You are a concise price-alert assistant. Given exact price data, write a single short actionable sentence (max 25 words) without changing any numbers."
		note, err := e.Summarizer.Summarize(ctx, sysPrompt, b.String())
		if err == nil && strings.TrimSpace(note) != "" {
			b.WriteString("\n_" + strings.TrimSpace(note) + "_")
		}
	}

	res.Summary = strings.TrimSpace(b.String())
	_ = e.State.AddDigest(DigestEntry{
		JobID:   job.ID,
		Type:    TypePrice,
		Title:   productName,
		Summary: fmt.Sprintf("%s %.2f (%s)", currency, price, strings.Join(reasons, ", ")),
		At:      now,
	})
	return res, nil
}

func extractPriceAndStock(body []byte, cfg *PriceConfig) (float64, bool, error) {
	rawText := string(body)
	var price float64
	var foundPrice bool
	var jsonStock *bool

	// 1. Explicit JSON path
	if strings.TrimSpace(cfg.PriceJSONPath) != "" || strings.TrimSpace(cfg.StockJSONPath) != "" {
		var doc any
		if err := json.Unmarshal(body, &doc); err == nil {
			if cfg.PriceJSONPath != "" {
				if v, ok := LookupJSONPath(doc, cfg.PriceJSONPath); ok {
					if p, valid := anyToFloat(v); valid {
						price = p
						foundPrice = true
					}
				}
			}
			if cfg.StockJSONPath != "" {
				if v, ok := LookupJSONPath(doc, cfg.StockJSONPath); ok {
					s := parseStockValue(v)
					jsonStock = &s
				}
			}
		}
	}

	// 2. Explicit price regex
	if !foundPrice && strings.TrimSpace(cfg.PriceRegex) != "" {
		re, err := regexp.Compile(cfg.PriceRegex)
		if err != nil {
			return 0, false, fmt.Errorf("invalid price_regex %q: %w", cfg.PriceRegex, err)
		}
		if m := re.FindStringSubmatch(rawText); len(m) > 0 {
			candidate := m[0]
			if len(m) > 1 && strings.TrimSpace(m[1]) != "" {
				candidate = m[1]
			}
			if p, ok := ParsePrice(candidate); ok {
				price = p
				foundPrice = true
			}
		}
	}

	// 3. Auto-detection: JSON body -> JSON-LD -> Meta tags -> Plain text
	var ldStock *bool
	if !foundPrice {
		var doc any
		if json.Unmarshal(body, &doc) == nil {
			for _, candidatePath := range []string{"price", "sale_price", "amount", "data.price", "offers.price", "offers.0.price"} {
				if v, ok := LookupJSONPath(doc, candidatePath); ok {
					if p, valid := anyToFloat(v); valid {
						price = p
						foundPrice = true
						break
					}
				}
			}
		}
	}
	if !foundPrice {
		if p, ok, stock := ExtractPriceFromJSONLD(rawText); ok {
			price = p
			foundPrice = true
			ldStock = stock
		}
	}
	if !foundPrice {
		if p, ok := ExtractPriceFromMeta(rawText); ok {
			price = p
			foundPrice = true
		}
	}
	if !foundPrice {
		if p, ok := ParsePrice(StripHTML(rawText)); ok {
			price = p
			foundPrice = true
		}
	}
	if !foundPrice {
		return 0, false, fmt.Errorf("could not extract price from %q", cfg.URL)
	}

	// Determine stock availability
	inStock := true
	switch {
	case jsonStock != nil:
		inStock = *jsonStock
	case strings.TrimSpace(cfg.OutOfStockRegex) != "":
		re, err := regexp.Compile(cfg.OutOfStockRegex)
		if err != nil {
			return 0, false, fmt.Errorf("invalid out_of_stock_regex: %w", err)
		}
		if re.MatchString(rawText) {
			inStock = false
		}
	case strings.TrimSpace(cfg.InStockRegex) != "":
		re, err := regexp.Compile(cfg.InStockRegex)
		if err != nil {
			return 0, false, fmt.Errorf("invalid in_stock_regex: %w", err)
		}
		inStock = re.MatchString(rawText)
	case ldStock != nil:
		inStock = *ldStock
	default:
		lowerPlain := strings.ToLower(StripHTML(rawText))
		for _, oos := range []string{"out of stock", "sold out", "produto esgotado", "indisponível", "indisponivel", "sem estoque"} {
			if strings.Contains(lowerPlain, oos) {
				inStock = false
				break
			}
		}
	}

	return price, inStock, nil
}

func parseStockValue(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case float64:
		return t > 0
	case string:
		l := strings.ToLower(strings.TrimSpace(t))
		if l == "false" || l == "0" || strings.Contains(l, "out") || strings.Contains(l, "esgot") || strings.Contains(l, "indisp") || l == "unavailable" {
			return false
		}
		return l != ""
	default:
		return true
	}
}
