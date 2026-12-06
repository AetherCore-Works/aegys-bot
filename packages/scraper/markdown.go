package scraper

import (
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var (
	reLangClass    = regexp.MustCompile(`(?i)(?:language|lang)-([a-z0-9_+#.-]+)`)
	reMultiBlank   = regexp.MustCompile(`\n{3,}`)
	reInlineSpaces = regexp.MustCompile(`[ \t]{2,}`)
)

// ImageInfo describes a meaningful image extracted from an HTML page.
type ImageInfo struct {
	URL    string `json:"url"`
	Alt    string `json:"alt,omitempty"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

// ExtractedDocument holds clean Readability metadata, Markdown, and extracted images produced from HTML.
type ExtractedDocument struct {
	Title       string
	Description string
	Markdown    string
	Images      []ImageInfo
}

type htmlNode struct {
	isText   bool
	tag      string
	attrs    map[string]string
	text     string
	children []*htmlNode
}

func (n *htmlNode) attr(key string) string {
	if n == nil || n.attrs == nil {
		return ""
	}
	return n.attrs[key]
}

func (n *htmlNode) hasAttr(key string) bool {
	if n == nil || n.attrs == nil {
		return false
	}
	_, ok := n.attrs[key]
	return ok
}

// ExtractHTMLToMarkdown isolates the main readable content (Readability-style) using a quote-aware
// HTML tokenizer (so attributes containing `>` like Wikipedia's `data-mw` JSON never leak as text)
// and converts it to clean Markdown while extracting meaningful images.
func ExtractHTMLToMarkdown(rawHTML string, baseURL *url.URL) ExtractedDocument {
	root := parseHTML(rawHTML)
	meta := extractPageMeta(root, baseURL)

	doc := ExtractedDocument{
		Title:       meta.title,
		Description: meta.description,
	}

	region := selectReadableNode(root)

	ctx := &renderCtx{
		baseURL:  baseURL,
		seenImgs: make(map[string]struct{}),
		maxImgs:  50,
	}
	var out strings.Builder
	ctx.renderChildren(region, &out, false)

	md := normalizeMarkdown(out.String())
	if doc.Title == "" && ctx.firstH1 != "" {
		doc.Title = ctx.firstH1
	}

	// Prepend og:image if present and not already included among extracted content images.
	images := ctx.images
	if meta.ogImage != "" {
		if _, exists := ctx.seenImgs[meta.ogImage]; !exists {
			og := ImageInfo{URL: meta.ogImage, Alt: doc.Title}
			images = append([]ImageInfo{og}, images...)
		}
	}

	doc.Markdown = md
	doc.Images = images
	return doc
}

type pageMeta struct {
	title       string
	description string
	ogImage     string
}

func extractPageMeta(root *htmlNode, baseURL *url.URL) pageMeta {
	var m pageMeta
	var fallbackTitle string

	var walk func(n *htmlNode)
	walk = func(n *htmlNode) {
		if n == nil || n.isText {
			return
		}
		switch n.tag {
		case "title":
			if fallbackTitle == "" {
				t := cleanInlineWhitespace(collectRawText(n))
				if t != "" {
					fallbackTitle = t
				}
			}
		case "meta":
			name := strings.ToLower(strings.TrimSpace(n.attr("name")))
			prop := strings.ToLower(strings.TrimSpace(n.attr("property")))
			content := strings.TrimSpace(n.attr("content"))
			if content == "" {
				break
			}
			key := prop
			if key == "" {
				key = name
			}
			switch key {
			case "og:title":
				if m.title == "" {
					m.title = cleanInlineWhitespace(content)
				}
			case "description", "og:description":
				if m.description == "" {
					m.description = cleanInlineWhitespace(content)
				}
			case "og:image":
				if m.ogImage == "" {
					if resolved := resolveMediaURL(content, baseURL); resolved != "" && !isJunkImageURL(resolved) {
						m.ogImage = resolved
					}
				}
			}
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	walk(root)

	if m.title == "" {
		m.title = fallbackTitle
	}
	return m
}

func selectReadableNode(root *htmlNode) *htmlNode {
	// 1. Prefer MediaWiki/Wikipedia main content container when present (keeps infobox + article, skips chrome).
	if mw := findBestNode(root, func(n *htmlNode) bool {
		return n.attr("id") == "mw-content-text" || hasClassToken(n.attr("class"), "mw-parser-output")
	}); mw != nil {
		return mw
	}
	// 2. Prefer <article> with substantial readable text.
	if art := findBestNode(root, func(n *htmlNode) bool { return n.tag == "article" }); art != nil {
		return art
	}
	// 3. Prefer <main> or role="main".
	if mainNode := findBestNode(root, func(n *htmlNode) bool {
		return n.tag == "main" || strings.EqualFold(strings.TrimSpace(n.attr("role")), "main")
	}); mainNode != nil {
		return mainNode
	}
	// 4. Fallback to <body>.
	if body := findFirstTag(root, "body"); body != nil {
		return body
	}
	return root
}

func findFirstTag(root *htmlNode, tag string) *htmlNode {
	if root == nil {
		return nil
	}
	if !root.isText && root.tag == tag {
		return root
	}
	for _, ch := range root.children {
		if hit := findFirstTag(ch, tag); hit != nil {
			return hit
		}
	}
	return nil
}

func findBestNode(root *htmlNode, match func(*htmlNode) bool) *htmlNode {
	var best *htmlNode
	bestScore := 0

	var walk func(n *htmlNode)
	walk = func(n *htmlNode) {
		if n == nil || n.isText || shouldSkipNode(n) {
			return
		}
		if match(n) {
			score := readableTextLength(n)
			if score > bestScore {
				bestScore = score
				best = n
			}
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	walk(root)

	if bestScore >= 120 {
		return best
	}
	return nil
}

func readableTextLength(n *htmlNode) int {
	if n == nil {
		return 0
	}
	if n.isText {
		return len(strings.TrimSpace(n.text))
	}
	if shouldSkipNode(n) {
		return 0
	}
	total := 0
	for _, ch := range n.children {
		total += readableTextLength(ch)
	}
	return total
}

func shouldSkipNode(n *htmlNode) bool {
	if n == nil || n.isText {
		return false
	}
	switch n.tag {
	case "script", "style", "noscript", "svg", "canvas", "iframe",
		"nav", "header", "footer", "aside", "form", "button",
		"template", "select", "dialog", "input", "textarea",
		"audio", "video", "object", "embed", "menu", "head":
		return true
	}
	if n.hasAttr("hidden") || strings.EqualFold(strings.TrimSpace(n.attr("aria-hidden")), "true") {
		return true
	}
	if st := strings.ToLower(strings.ReplaceAll(n.attr("style"), " ", "")); strings.Contains(st, "display:none") || strings.Contains(st, "visibility:hidden") {
		return true
	}
	cls := n.attr("class")
	if cls != "" {
		for _, tok := range strings.Fields(strings.ToLower(cls)) {
			switch tok {
			case "mw-editsection", "navbox", "vertical-navbox", "sistersitebox",
				"noprint", "mw-jump-link", "catlinks", "printfooter", "mw-indicators",
				"vector-header", "vector-column-start", "vector-column-end",
				"mw-cite-backlink", "cookie-banner", "cookie-consent", "sr-only":
				return true
			}
		}
	}
	return false
}

func hasClassToken(classAttr, want string) bool {
	if classAttr == "" {
		return false
	}
	for _, tok := range strings.Fields(strings.ToLower(classAttr)) {
		if tok == want {
			return true
		}
	}
	return false
}

type renderCtx struct {
	baseURL  *url.URL
	firstH1  string
	images   []ImageInfo
	seenImgs map[string]struct{}
	maxImgs  int
}

func (c *renderCtx) recordImage(n *htmlNode) (ImageInfo, bool) {
	rawSrc := pickImageSrc(n)
	if rawSrc == "" {
		return ImageInfo{}, false
	}
	resolved := resolveMediaURL(rawSrc, c.baseURL)
	if resolved == "" || isJunkImageURL(resolved) {
		return ImageInfo{}, false
	}
	w, _ := strconv.Atoi(strings.TrimSpace(n.attr("width")))
	h, _ := strconv.Atoi(strings.TrimSpace(n.attr("height")))
	if (w > 0 && w <= 24) || (h > 0 && h <= 24) {
		return ImageInfo{}, false
	}
	alt := cleanInlineWhitespace(n.attr("alt"))
	if alt == "" {
		alt = cleanInlineWhitespace(n.attr("title"))
	}
	info := ImageInfo{
		URL:    resolved,
		Alt:    alt,
		Width:  w,
		Height: h,
	}
	if _, seen := c.seenImgs[resolved]; !seen && len(c.images) < c.maxImgs {
		c.seenImgs[resolved] = struct{}{}
		c.images = append(c.images, info)
	}
	return info, true
}

func pickImageSrc(n *htmlNode) string {
	for _, attr := range []string{"src", "data-src", "data-original", "data-lazy-src"} {
		v := strings.TrimSpace(n.attr(attr))
		if v != "" && !strings.HasPrefix(strings.ToLower(v), "data:") {
			return v
		}
	}
	if srcset := strings.TrimSpace(n.attr("srcset")); srcset != "" {
		// Take first candidate URL from srcset (e.g. "//upload.wikimedia.org/... 1.5x, ...")
		parts := strings.Split(srcset, ",")
		for _, p := range parts {
			fields := strings.Fields(strings.TrimSpace(p))
			if len(fields) > 0 && !strings.HasPrefix(strings.ToLower(fields[0]), "data:") {
				return fields[0]
			}
		}
	}
	return ""
}

func resolveMediaURL(raw string, baseURL *url.URL) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "mailto:") {
		return ""
	}
	if baseURL != nil {
		if u, err := baseURL.Parse(raw); err == nil {
			if u.Scheme == "http" || u.Scheme == "https" {
				return u.String()
			}
			return ""
		}
	}
	if u, err := url.Parse(raw); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		return u.String()
	}
	return ""
}

func isJunkImageURL(u string) bool {
	lower := strings.ToLower(u)
	for _, noise := range []string{
		"/static/images/",
		"/w/extensions/",
		"wikimedia-button",
		"poweredby_mediawiki",
		"1x1.",
		"spacer.gif",
		"blank.gif",
		"pixel.gif",
	} {
		if strings.Contains(lower, noise) {
			return true
		}
	}
	return false
}

func (c *renderCtx) renderChildren(n *htmlNode, out *strings.Builder, inline bool) {
	if n == nil {
		return
	}
	for _, ch := range n.children {
		c.renderNode(ch, out, inline)
	}
}

func (c *renderCtx) renderNode(n *htmlNode, out *strings.Builder, inline bool) {
	if n == nil {
		return
	}
	if n.isText {
		txt := n.text
		if inline {
			txt = strings.ReplaceAll(txt, "\r", " ")
			txt = strings.ReplaceAll(txt, "\n", " ")
			txt = reInlineSpaces.ReplaceAllString(txt, " ")
		} else {
			txt = strings.ReplaceAll(txt, "\r\n", "\n")
			txt = strings.ReplaceAll(txt, "\r", "\n")
			txt = strings.ReplaceAll(txt, "\n", " ")
			txt = reInlineSpaces.ReplaceAllString(txt, " ")
		}
		out.WriteString(txt)
		return
	}
	if shouldSkipNode(n) {
		return
	}

	switch n.tag {
	case "br":
		if inline {
			out.WriteString(" ")
		} else {
			out.WriteString("\n")
		}
	case "hr":
		out.WriteString("\n\n---\n\n")
	case "img":
		if img, ok := c.recordImage(n); ok {
			alt := img.Alt
			if alt == "" {
				alt = "image"
			}
			alt = strings.ReplaceAll(alt, "]", "")
			out.WriteString(" ![" + alt + "](" + img.URL + ") ")
		}
	case "pre":
		lang := ""
		codeText := ""
		if codeChild := findFirstTag(n, "code"); codeChild != nil {
			if lm := reLangClass.FindStringSubmatch(codeChild.attr("class")); len(lm) >= 2 {
				lang = strings.ToLower(lm[1])
			}
			codeText = collectRawText(codeChild)
		} else {
			codeText = collectRawText(n)
		}
		codeText = strings.Trim(strings.ReplaceAll(codeText, "\r\n", "\n"), "\n")
		if strings.TrimSpace(codeText) != "" {
			out.WriteString("\n\n```" + lang + "\n" + codeText + "\n```\n\n")
		}
	case "code":
		inner := cleanInlineWhitespace(collectRawText(n))
		if inner != "" {
			out.WriteString("`" + inner + "`")
		}
	case "strong", "b":
		var tmp strings.Builder
		c.renderChildren(n, &tmp, true)
		inner := cleanInlineWhitespace(tmp.String())
		if inner != "" {
			out.WriteString("**" + inner + "**")
		}
	case "em", "i":
		var tmp strings.Builder
		c.renderChildren(n, &tmp, true)
		inner := cleanInlineWhitespace(tmp.String())
		if inner != "" {
			out.WriteString("*" + inner + "*")
		}
	case "a":
		var tmp strings.Builder
		c.renderChildren(n, &tmp, true)
		label := cleanInlineWhitespace(tmp.String())
		if label == "" {
			return
		}
		// Keep clean Markdown images without wrapping them in wiki File: anchor noise.
		if strings.HasPrefix(label, "![") && strings.HasSuffix(label, ")") {
			out.WriteString(" " + label + " ")
			return
		}
		href := strings.TrimSpace(n.attr("href"))
		lowerHref := strings.ToLower(href)
		if href == "" || strings.HasPrefix(lowerHref, "#") || strings.HasPrefix(lowerHref, "javascript:") || strings.HasPrefix(lowerHref, "mailto:") {
			out.WriteString(label)
			return
		}
		if c.baseURL != nil {
			if resolved, err := c.baseURL.Parse(href); err == nil {
				href = resolved.String()
			}
		}
		if label == href {
			out.WriteString(href)
		} else {
			out.WriteString("[" + label + "](" + href + ")")
		}
	case "h1", "h2", "h3", "h4", "h5", "h6":
		level := int(n.tag[1] - '0')
		var tmp strings.Builder
		c.renderChildren(n, &tmp, true)
		txt := cleanInlineWhitespace(tmp.String())
		if txt == "" {
			return
		}
		if level == 1 && c.firstH1 == "" {
			c.firstH1 = txt
		}
		out.WriteString("\n\n" + strings.Repeat("#", level) + " " + txt + "\n\n")
	case "blockquote":
		var tmp strings.Builder
		c.renderChildren(n, &tmp, false)
		txt := normalizeMarkdown(tmp.String())
		if txt == "" {
			return
		}
		lines := strings.Split(txt, "\n")
		for i := range lines {
			lines[i] = "> " + strings.TrimSpace(lines[i])
		}
		out.WriteString("\n\n" + strings.Join(lines, "\n") + "\n\n")
	case "li":
		var tmp strings.Builder
		c.renderChildren(n, &tmp, true)
		txt := cleanInlineWhitespace(tmp.String())
		if txt != "" {
			out.WriteString("\n- " + txt)
		}
	case "tr":
		var cols []string
		for _, ch := range n.children {
			if ch.isText || (ch.tag != "td" && ch.tag != "th") {
				continue
			}
			var cellBuf strings.Builder
			c.renderChildren(ch, &cellBuf, true)
			cellTxt := cleanInlineWhitespace(cellBuf.String())
			cols = append(cols, strings.ReplaceAll(cellTxt, "|", `\|`))
		}
		if len(cols) > 0 {
			hasContent := false
			for _, col := range cols {
				if col != "" {
					hasContent = true
					break
				}
			}
			if hasContent {
				out.WriteString("\n| " + strings.Join(cols, " | ") + " |\n")
			}
		}
	case "p", "div", "section", "article", "main", "ul", "ol", "table", "thead", "tbody", "tfoot", "dl", "dt", "dd", "figure", "figcaption":
		if !inline {
			out.WriteString("\n\n")
		}
		c.renderChildren(n, out, inline)
		if !inline {
			out.WriteString("\n\n")
		}
	default:
		c.renderChildren(n, out, inline)
	}
}

func collectRawText(n *htmlNode) string {
	if n == nil {
		return ""
	}
	if n.isText {
		return n.text
	}
	var b strings.Builder
	for _, ch := range n.children {
		b.WriteString(collectRawText(ch))
	}
	return b.String()
}

func cleanInlineWhitespace(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	return strings.TrimSpace(reInlineSpaces.ReplaceAllString(s, " "))
}

func normalizeMarkdown(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	inFence := false
	cleaned := make([]string, 0, len(lines))
	for _, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			cleaned = append(cleaned, trimmed)
			continue
		}
		if inFence {
			cleaned = append(cleaned, ln)
			continue
		}
		cleaned = append(cleaned, strings.TrimSpace(reInlineSpaces.ReplaceAllString(ln, " ")))
	}
	md := strings.Join(cleaned, "\n")
	md = reMultiBlank.ReplaceAllString(md, "\n\n")
	return strings.TrimSpace(md)
}

// looksLikeEmptySPA reports whether an HTML page appears to be an unrendered JS SPA shell
// that would benefit from the optional headless browser fallback.
func looksLikeEmptySPA(rawHTML, extractedMarkdown string) bool {
	if len(strings.TrimSpace(extractedMarkdown)) >= 240 {
		return false
	}
	lower := strings.ToLower(rawHTML)
	spaCues := []string{
		`id="root"`, `id='root'`,
		`id="__next"`, `id='__next'`,
		`id="app"`, `id='app'`,
		`id="__nuxt"`,
		`enable javascript`, `javascript is required`, `you need to enable javascript`,
		`data-reactroot`, `ng-app`,
	}
	for _, cue := range spaCues {
		if strings.Contains(lower, cue) {
			return true
		}
	}
	return false
}

// parseHTML builds a lightweight DOM tree with full quote-aware attribute scanning and raw-text tag handling.
func parseHTML(s string) *htmlNode {
	root := &htmlNode{tag: "document"}
	stack := []*htmlNode{root}
	n := len(s)
	i := 0

	appendText := func(raw string) {
		if raw == "" {
			return
		}
		parent := stack[len(stack)-1]
		parent.children = append(parent.children, &htmlNode{
			isText: true,
			text:   html.UnescapeString(raw),
		})
	}

	for i < n {
		lt := strings.IndexByte(s[i:], '<')
		if lt < 0 {
			appendText(s[i:])
			break
		}
		if lt > 0 {
			appendText(s[i : i+lt])
		}
		i += lt

		// Comment: <!-- ... -->
		if strings.HasPrefix(s[i:], "<!--") {
			end := strings.Index(s[i+4:], "-->")
			if end < 0 {
				break
			}
			i += 4 + end + 3
			continue
		}
		// CDATA: <![CDATA[ ... ]]>
		if strings.HasPrefix(s[i:], "<![CDATA[") {
			end := strings.Index(s[i+9:], "]]>")
			if end < 0 {
				break
			}
			i += 9 + end + 3
			continue
		}
		// DOCTYPE / XML declaration / processing instruction
		if i+1 < n && (s[i+1] == '!' || s[i+1] == '?') {
			i = advancePastTagEnd(s, i+2)
			continue
		}
		// Closing tag: </tag>
		if i+1 < n && s[i+1] == '/' {
			j := i + 2
			for j < n && isTagNameChar(s[j]) {
				j++
			}
			closeName := strings.ToLower(s[i+2 : j])
			i = advancePastTagEnd(s, j)
			if closeName != "" && len(stack) > 1 {
				// Search up to 32 levels so stray closing tags don't collapse the document root.
				minIdx := max(1, len(stack)-32)
				for k := len(stack) - 1; k >= minIdx; k-- {
					if stack[k].tag == closeName {
						stack = stack[:k]
						break
					}
				}
			}
			continue
		}
		// Opening tag must start with ASCII letter; otherwise '<' is literal text (e.g. "x < 5").
		if i+1 >= n || !isASCIILetter(s[i+1]) {
			appendText("<")
			i++
			continue
		}

		j := i + 1
		for j < n && isTagNameChar(s[j]) {
			j++
		}
		tagName := strings.ToLower(s[i+1 : j])
		attrs, nextIdx, selfClosing := parseTagAttrs(s, j)
		i = nextIdx

		node := &htmlNode{
			tag:   tagName,
			attrs: attrs,
		}
		parent := stack[len(stack)-1]
		parent.children = append(parent.children, node)

		// Raw-text elements: consume verbatim until matching </tag> so JS/CSS never breaks tokenization.
		if isRawTextTag(tagName) && !selfClosing {
			rawContent, afterClose := consumeRawElement(s, i, tagName)
			if rawContent != "" {
				node.children = append(node.children, &htmlNode{
					isText: true,
					text:   html.UnescapeString(rawContent),
				})
			}
			i = afterClose
			continue
		}

		if !selfClosing && !isVoidTag(tagName) && len(stack) < 256 {
			stack = append(stack, node)
		}
	}

	return root
}

func parseTagAttrs(s string, i int) (map[string]string, int, bool) {
	n := len(s)
	var attrs map[string]string
	selfClosing := false

	for i < n {
		for i < n && isHTMLSpace(s[i]) {
			i++
		}
		if i >= n {
			break
		}
		if s[i] == '>' {
			return attrs, i + 1, selfClosing
		}
		if s[i] == '/' {
			if i+1 < n && s[i+1] == '>' {
				return attrs, i + 2, true
			}
			selfClosing = true
			i++
			continue
		}

		// Read attribute name
		nameStart := i
		for i < n && !isHTMLSpace(s[i]) && s[i] != '=' && s[i] != '>' && s[i] != '/' {
			i++
		}
		name := strings.ToLower(s[nameStart:i])

		for i < n && isHTMLSpace(s[i]) {
			i++
		}

		val := ""
		if i < n && s[i] == '=' {
			i++
			for i < n && isHTMLSpace(s[i]) {
				i++
			}
			if i < n && (s[i] == '"' || s[i] == '\'') {
				quote := s[i]
				i++
				valStart := i
				for i < n && s[i] != quote {
					i++
				}
				val = s[valStart:i]
				if i < n && s[i] == quote {
					i++
				}
			} else {
				valStart := i
				for i < n && !isHTMLSpace(s[i]) && s[i] != '>' {
					i++
				}
				val = s[valStart:i]
			}
		}

		if name != "" {
			if attrs == nil {
				attrs = make(map[string]string, 4)
			}
			if _, exists := attrs[name]; !exists {
				attrs[name] = html.UnescapeString(val)
			}
		}
	}

	return attrs, i, selfClosing
}

func advancePastTagEnd(s string, i int) int {
	n := len(s)
	var quote byte
	for i < n {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
		} else {
			if c == '"' || c == '\'' {
				quote = c
			} else if c == '>' {
				return i + 1
			}
		}
		i++
	}
	return n
}

func consumeRawElement(s string, start int, tag string) (string, int) {
	needle := "</" + tag
	n := len(s)
	pos := start
	for pos < n {
		rel := strings.IndexByte(s[pos:], '<')
		if rel < 0 {
			return s[start:], n
		}
		idx := pos + rel
		if idx+len(needle) <= n && strings.EqualFold(s[idx:idx+len(needle)], needle) {
			after := idx + len(needle)
			if after == n || isHTMLSpace(s[after]) || s[after] == '>' || s[after] == '/' {
				end := advancePastTagEnd(s, after)
				return s[start:idx], end
			}
		}
		pos = idx + 1
	}
	return s[start:], n
}

func isRawTextTag(tag string) bool {
	switch tag {
	case "script", "style", "noscript", "template", "textarea", "title":
		return true
	}
	return false
}

func isVoidTag(tag string) bool {
	switch tag {
	case "area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "param", "source", "track", "wbr":
		return true
	}
	return false
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isTagNameChar(b byte) bool {
	return isASCIILetter(b) || (b >= '0' && b <= '9') || b == '-' || b == ':'
}

func isHTMLSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
}
