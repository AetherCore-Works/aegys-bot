package sentinel

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
)

// FeedItem is a normalized entry extracted from RSS, Atom, JSON, or HTML sources.
type FeedItem struct {
	ID       string
	Title    string
	Company  string
	Location string
	URL      string
	Summary  string
	Source   string
}

var (
	reScriptStyle = regexp.MustCompile(`(?is)<(script|style|noscript)[^>]*>.*?</(script|style|noscript)>`)
	reHTMLTags    = regexp.MustCompile(`(?s)<[^>]*>`)
	reSpaces      = regexp.MustCompile(`\s+`)
	reJSONLD      = regexp.MustCompile(`(?is)<script[^>]*type=["']application/ld\+json["'][^>]*>(.*?)</script>`)
	reMetaPrice   = regexp.MustCompile(`(?i)<meta[^>]+(?:property|name)=["'](?:product:price:amount|og:price:amount|price)["'][^>]+content=["']([^"']+)["']`)
	reMetaPriceRv = regexp.MustCompile(`(?i)<meta[^>]+content=["']([^"']+)["'][^>]+(?:property|name)=["'](?:product:price:amount|og:price:amount|price)["']`)
	rePriceToken  = regexp.MustCompile(`(?:R\$|US\$|\$|€|£)?\s*([0-9]+(?:[.,][0-9]+)*)`)
	reAnchorTag   = regexp.MustCompile(`(?is)<a\b[^>]*href=["']([^"']+)["'][^>]*>(.*?)</a>`)
)

// StripHTML removes script/style blocks and HTML tags, returning compact plain text.
func StripHTML(raw string) string {
	noScripts := reScriptStyle.ReplaceAllString(raw, " ")
	noTags := reHTMLTags.ReplaceAllString(noScripts, " ")
	unescaped := html.UnescapeString(noTags)
	return strings.TrimSpace(reSpaces.ReplaceAllString(unescaped, " "))
}

// ParsePrice extracts a numeric price from common BRL/USD/EUR formats such as
// "R$ 1.299,90", "$499.99", "2,499.50", "899,00", or "1299".
func ParsePrice(raw string) (float64, bool) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return 0, false
	}
	m := rePriceToken.FindStringSubmatch(cleaned)
	if len(m) < 2 {
		return 0, false
	}
	num := strings.TrimSpace(m[1])
	if num == "" {
		return 0, false
	}

	lastComma := strings.LastIndex(num, ",")
	lastDot := strings.LastIndex(num, ".")
	switch {
	case lastComma >= 0 && lastDot >= 0:
		if lastComma > lastDot {
			// European/BRL format: 1.299,90 -> 1299.90
			num = strings.ReplaceAll(num, ".", "")
			num = strings.ReplaceAll(num, ",", ".")
		} else {
			// US format: 1,299.90 -> 1299.90
			num = strings.ReplaceAll(num, ",", "")
		}
	case lastComma >= 0:
		after := num[lastComma+1:]
		if len(after) <= 2 {
			num = strings.ReplaceAll(num, ",", ".")
		} else {
			num = strings.ReplaceAll(num, ",", "")
		}
	case lastDot >= 0:
		after := num[lastDot+1:]
		if len(after) == 3 && strings.Count(num, ".") >= 1 {
			// Could be thousands separator like 1.299
			num = strings.ReplaceAll(num, ".", "")
		}
	}

	val, err := strconv.ParseFloat(num, 64)
	if err != nil || val <= 0 {
		return 0, false
	}
	return val, true
}

// LookupJSONPath resolves a dot-separated path (supporting array indices like "offers.0.price")
// within a decoded JSON document.
func LookupJSONPath(doc any, path string) (any, bool) {
	path = strings.TrimSpace(path)
	if path == "" {
		return doc, true
	}
	cur := doc
	for _, seg := range strings.Split(path, ".") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		switch typed := cur.(type) {
		case map[string]any:
			v, ok := typed[seg]
			if !ok {
				return nil, false
			}
			cur = v
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(typed) {
				return nil, false
			}
			cur = typed[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

func anyToString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(t)
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	default:
		b, _ := json.Marshal(t)
		return strings.TrimSpace(string(b))
	}
}

func anyToFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, t > 0
	case int:
		return float64(t), t > 0
	case string:
		return ParsePrice(t)
	default:
		return ParsePrice(anyToString(v))
	}
}

// ExtractPriceFromJSONLD tries to pull price and availability from embedded schema.org JSON-LD blocks.
func ExtractPriceFromJSONLD(htmlBody string) (price float64, hasPrice bool, inStock *bool) {
	matches := reJSONLD.FindAllStringSubmatch(htmlBody, -1)
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		var doc any
		if err := json.Unmarshal([]byte(strings.TrimSpace(m[1])), &doc); err != nil {
			continue
		}
		if p, ok, stock := walkJSONLDForOffer(doc); ok {
			return p, true, stock
		}
	}
	return 0, false, nil
}

func walkJSONLDForOffer(node any) (float64, bool, *bool) {
	switch n := node.(type) {
	case []any:
		for _, child := range n {
			if p, ok, stock := walkJSONLDForOffer(child); ok {
				return p, true, stock
			}
		}
	case map[string]any:
		if offers, ok := n["offers"]; ok {
			if p, found, stock := walkJSONLDForOffer(offers); found {
				return p, true, stock
			}
		}
		if rawPrice, ok := n["price"]; ok {
			if p, valid := anyToFloat(rawPrice); valid {
				var stock *bool
				if avail := strings.ToLower(anyToString(n["availability"])); avail != "" {
					v := strings.Contains(avail, "instock") && !strings.Contains(avail, "outofstock")
					stock = &v
				}
				return p, true, stock
			}
		}
		if lowPrice, ok := n["lowPrice"]; ok {
			if p, valid := anyToFloat(lowPrice); valid {
				return p, true, nil
			}
		}
		if graph, ok := n["@graph"]; ok {
			if p, found, stock := walkJSONLDForOffer(graph); found {
				return p, true, stock
			}
		}
	}
	return 0, false, nil
}

// ExtractPriceFromMeta extracts price from OpenGraph / product meta tags.
func ExtractPriceFromMeta(htmlBody string) (float64, bool) {
	for _, re := range []*regexp.Regexp{reMetaPrice, reMetaPriceRv} {
		if m := re.FindStringSubmatch(htmlBody); len(m) >= 2 {
			if p, ok := ParsePrice(m[1]); ok {
				return p, true
			}
		}
	}
	return 0, false
}

// ParseFeed parses RSS 2.0 or Atom XML feeds into normalized FeedItems.
func ParseFeed(raw []byte, sourceName string) ([]FeedItem, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}

	// Try RSS 2.0 first
	var rss struct {
		Channel struct {
			Items []struct {
				GUID        string `xml:"guid"`
				Title       string `xml:"title"`
				Link        string `xml:"link"`
				Description string `xml:"description"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	if err := xml.Unmarshal(trimmed, &rss); err == nil && len(rss.Channel.Items) > 0 {
		items := make([]FeedItem, 0, len(rss.Channel.Items))
		for _, it := range rss.Channel.Items {
			id := strings.TrimSpace(it.GUID)
			if id == "" {
				id = strings.TrimSpace(it.Link)
			}
			if id == "" {
				id = strings.TrimSpace(it.Title)
			}
			items = append(items, FeedItem{
				ID:      id,
				Title:   StripHTML(it.Title),
				URL:     strings.TrimSpace(it.Link),
				Summary: truncateText(StripHTML(it.Description), 320),
				Source:  sourceName,
			})
		}
		return items, nil
	}

	// Try Atom feed
	var atom struct {
		Entries []struct {
			ID      string `xml:"id"`
			Title   string `xml:"title"`
			Summary string `xml:"summary"`
			Content string `xml:"content"`
			Links   []struct {
				Href string `xml:"href,attr"`
				Rel  string `xml:"rel,attr"`
			} `xml:"link"`
		} `xml:"entry"`
	}
	if err := xml.Unmarshal(trimmed, &atom); err == nil && len(atom.Entries) > 0 {
		items := make([]FeedItem, 0, len(atom.Entries))
		for _, e := range atom.Entries {
			link := ""
			for _, l := range e.Links {
				if l.Rel == "" || l.Rel == "alternate" {
					link = strings.TrimSpace(l.Href)
					break
				}
			}
			if link == "" && len(e.Links) > 0 {
				link = strings.TrimSpace(e.Links[0].Href)
			}
			desc := e.Summary
			if strings.TrimSpace(desc) == "" {
				desc = e.Content
			}
			id := strings.TrimSpace(e.ID)
			if id == "" {
				id = link
			}
			if id == "" {
				id = strings.TrimSpace(e.Title)
			}
			items = append(items, FeedItem{
				ID:      id,
				Title:   StripHTML(e.Title),
				URL:     link,
				Summary: truncateText(StripHTML(desc), 320),
				Source:  sourceName,
			})
		}
		return items, nil
	}

	return nil, fmt.Errorf("payload is neither a valid RSS 2.0 nor Atom feed")
}

// ParseJSONItems extracts FeedItems from a JSON array or nested JSON path.
func ParseJSONItems(raw []byte, sourceName, itemsPath, titlePath, companyPath, urlPath, summaryPath, locationPath string) ([]FeedItem, error) {
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	node := doc
	if strings.TrimSpace(itemsPath) != "" {
		found, ok := LookupJSONPath(doc, itemsPath)
		if !ok {
			return nil, fmt.Errorf("json items path %q not found", itemsPath)
		}
		node = found
	}
	arr, ok := node.([]any)
	if !ok {
		return nil, fmt.Errorf("expected JSON array at path %q", itemsPath)
	}
	if titlePath == "" {
		titlePath = "title"
	}
	if urlPath == "" {
		urlPath = "url"
	}
	if summaryPath == "" {
		summaryPath = "description"
	}

	items := make([]FeedItem, 0, len(arr))
	for _, entry := range arr {
		title := lookupString(entry, titlePath)
		link := lookupString(entry, urlPath)
		if link == "" {
			link = lookupString(entry, "link")
		}
		if title == "" && link == "" {
			continue
		}
		id := lookupString(entry, "id")
		if id == "" {
			id = link
		}
		if id == "" {
			id = title
		}
		company := ""
		if companyPath != "" {
			company = lookupString(entry, companyPath)
		} else {
			company = lookupString(entry, "company_name")
			if company == "" {
				company = lookupString(entry, "company")
			}
		}
		location := ""
		if locationPath != "" {
			location = lookupString(entry, locationPath)
		} else {
			location = lookupString(entry, "candidate_required_location")
			if location == "" {
				location = lookupString(entry, "location")
			}
		}
		summary := lookupString(entry, summaryPath)
		if summary == "" {
			summary = lookupString(entry, "summary")
		}
		items = append(items, FeedItem{
			ID:       id,
			Title:    StripHTML(title),
			Company:  StripHTML(company),
			Location: StripHTML(location),
			URL:      link,
			Summary:  truncateText(StripHTML(summary), 320),
			Source:   sourceName,
		})
	}
	return items, nil
}

// ParseHTMLAnchors extracts readable links from HTML pages as a fallback when scraping non-feed pages.
func ParseHTMLAnchors(raw []byte, sourceName string, maxItems int) []FeedItem {
	if maxItems <= 0 {
		maxItems = 25
	}
	matches := reAnchorTag.FindAllStringSubmatch(string(raw), -1)
	seen := make(map[string]struct{})
	var items []FeedItem
	for _, m := range matches {
		if len(m) < 3 {
			continue
		}
		href := strings.TrimSpace(m[1])
		title := StripHTML(m[2])
		if len(title) < 8 || href == "" || strings.HasPrefix(href, "#") || strings.HasPrefix(strings.ToLower(href), "javascript:") {
			continue
		}
		if _, dup := seen[href]; dup {
			continue
		}
		seen[href] = struct{}{}
		items = append(items, FeedItem{
			ID:     href,
			Title:  truncateText(title, 180),
			URL:    href,
			Source: sourceName,
		})
		if len(items) >= maxItems {
			break
		}
	}
	return items
}

func lookupString(doc any, path string) string {
	v, ok := LookupJSONPath(doc, path)
	if !ok {
		return ""
	}
	return anyToString(v)
}

func truncateText(s string, maxLen int) string {
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return strings.TrimSpace(string(r[:maxLen])) + "..."
}
