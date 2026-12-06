package router

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/AetherCore-Works/aegys-bot/internal/backend"
	"github.com/AetherCore-Works/aegys-bot/internal/rbac"
	"github.com/AetherCore-Works/aegys-bot/packages/scraper"
)

// ScraperClient abstracts the optional packages/scraper URL-to-Markdown extractor.
type ScraperClient interface {
	Fetch(ctx context.Context, rawURL string) (scraper.Result, error)
}

// SetScraper attaches an optional packages/scraper client for `/read <url>` commands.
func (r *Router) SetScraper(s ScraperClient) {
	r.mu.Lock()
	r.scraper = s
	r.mu.Unlock()
}

// AskDirect executes a prompt against the configured AI backend for Bearer-authenticated HTTP API routes.
func (r *Router) AskDirect(ctx context.Context, chatID, prompt string) (string, error) {
	res, err := r.ai.Ask(ctx, backend.AskRequest{
		Platform: "api",
		UserID:   "api",
		ChatID:   chatID,
		Prompt:   prompt,
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(res.Reply), nil
}

func (r *Router) getScraper() ScraperClient {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.scraper
}

func (r *Router) handleRead(ctx context.Context, msg InboundMessage, role rbac.Role, arg string) Response {
	sc := r.getScraper()
	if sc == nil {
		return Response{
			Allowed: true,
			Path:    "fast",
			Role:    role.String(),
			Text:    "Web reader is disabled. Enable the optional `packages/scraper` module with `ENABLE_SCRAPER=true`.",
		}
	}

	trimmed := strings.TrimSpace(arg)
	if trimmed == "" {
		return Response{
			Allowed: true,
			Path:    "fast",
			Role:    role.String(),
			Text:    "Usage: `/read <url> [optional question or instruction]`",
		}
	}

	rawURL, instruction, _ := strings.Cut(trimmed, " ")
	rawURL = strings.Trim(strings.TrimSpace(rawURL), "<>")
	instruction = strings.TrimSpace(instruction)

	res, err := sc.Fetch(ctx, rawURL)
	if err != nil {
		switch {
		case errors.Is(err, scraper.ErrSSRFBlocked):
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Blocked URL (SSRF protection): `%v`", err)}
		case errors.Is(err, scraper.ErrRateLimited):
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Rate limit reached: `%v`", err)}
		case errors.Is(err, scraper.ErrPayloadTooLarge):
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Page too large: `%v`", err)}
		case errors.Is(err, scraper.ErrTimeout):
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Page fetch timed out: `%v`", err)}
		default:
			return Response{Allowed: true, Path: "fast", Role: role.String(), Text: fmt.Sprintf("Failed to read URL: `%v`", err)}
		}
	}

	// If the user included a question/instruction after the URL, pass the cleaned Markdown as AI prompt context.
	if instruction != "" {
		promptWithContext := scraper.FormatForPrompt(res, 10000) + "\n\nUser instruction:\n" + instruction
		return r.handleAI(ctx, msg, role, promptWithContext)
	}

	// Otherwise return clean extracted Markdown directly on Fast-Path (zero LLM tokens).
	var b strings.Builder
	title := strings.TrimSpace(res.Title)
	if title == "" {
		title = res.FinalURL
	}
	b.WriteString(fmt.Sprintf("## %s\n", title))
	mode := "http"
	if res.UsedHeadless {
		mode = "headless"
	}
	b.WriteString(fmt.Sprintf("- **URL:** %s\n", res.FinalURL))
	if len(res.Images) > 0 {
		b.WriteString(fmt.Sprintf("- **Extracted:** `%d` words · `%d` images · `%dms` · mode: `%s`\n", res.WordCount, len(res.Images), res.DurationMs, mode))
	} else {
		b.WriteString(fmt.Sprintf("- **Extracted:** `%d` words · `%dms` · mode: `%s`\n", res.WordCount, res.DurationMs, mode))
	}
	if res.Description != "" {
		b.WriteString(fmt.Sprintf("- **Summary:** %s\n", res.Description))
	}

	body := strings.TrimSpace(res.Markdown)
	const maxChatMarkdown = 3200
	if len(body) > maxChatMarkdown {
		runes := []rune(body)
		if len(runes) > maxChatMarkdown {
			body = strings.TrimSpace(string(runes[:maxChatMarkdown])) + "\n\n_...truncated for chat view._"
		}
	}
	if body != "" {
		b.WriteString("\n" + body)
	} else {
		b.WriteString("\n_(No readable text content extracted from this page.)_")
	}
	b.WriteString("\n\n_Tip: use `/read <url> <question>` to send this page as context to the AI._")

	return Response{
		Allowed: true,
		Path:    "fast",
		Role:    role.String(),
		Text:    strings.TrimSpace(b.String()),
	}
}
