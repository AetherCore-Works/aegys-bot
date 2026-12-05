package rbac

import (
	"strings"
)

// Role represents a sender's authorization tier in Aegys.
type Role int

const (
	// RoleDenied blocks all inbound commands and prompts.
	RoleDenied Role = iota
	// RoleUser grants access to safe Fast-Path commands and AI prompts.
	RoleUser
	// RoleAdmin grants full system control (/tasks, /run, /wol, admin commands).
	RoleAdmin
)

func (r Role) String() string {
	switch r {
	case RoleAdmin:
		return "admin"
	case RoleUser:
		return "user"
	default:
		return "denied"
	}
}

// Guard evaluates inbound sender permissions across channels.
type Guard struct {
	admins             map[string]struct{}
	users              map[string]struct{}
	dmOnly             bool
	allowGroupMentions bool
}

// New builds an RBAC Guard from platform-scoped ("discord:123") or plain ("123") IDs.
// When dmOnly is true, allowGroupMentions defaults to false (secure-by-default); callers must
// explicitly opt in via SetAllowGroupMentions(true) to allow @mention commands in groups/servers.
func New(adminIDs, allowedIDs []string, dmOnly bool) *Guard {
	g := &Guard{
		admins:             make(map[string]struct{}, len(adminIDs)),
		users:              make(map[string]struct{}, len(allowedIDs)),
		dmOnly:             dmOnly,
		allowGroupMentions: !dmOnly,
	}
	for _, id := range adminIDs {
		if norm := normalizeEntry(id); norm != "" {
			g.admins[norm] = struct{}{}
		}
	}
	for _, id := range allowedIDs {
		if norm := normalizeEntry(id); norm != "" {
			g.users[norm] = struct{}{}
		}
	}
	return g
}

// SetAllowGroupMentions controls whether authorized users can invoke the bot via @mention
// or slash commands in servers/groups even when DMOnly is true.
func (g *Guard) SetAllowGroupMentions(allow bool) {
	if g != nil {
		g.allowGroupMentions = allow
	}
}

// RoleFor resolves the effective Role for a sender on a given platform.
// If DMOnly is enabled and isDM is false, RoleDenied is always returned.
func (g *Guard) RoleFor(platform, userID string, isDM bool) Role {
	return g.RoleForMessage(platform, userID, isDM, false)
}

// RoleForMessage resolves the effective Role, permitting authorized users who explicitly
// @mention or invoke the bot in servers/groups when AllowGroupMentions is enabled.
func (g *Guard) RoleForMessage(platform, userID string, isDM, mentioned bool) Role {
	if g == nil {
		return RoleDenied
	}
	if g.dmOnly && !isDM && !(g.allowGroupMentions && mentioned) {
		return RoleDenied
	}

	p := strings.ToLower(strings.TrimSpace(platform))
	u := normalizeID(p, userID)
	if u == "" {
		return RoleDenied
	}

	candidates := []string{u}
	if p == "whatsapp" {
		if alt := whatsappBRAlt(u); alt != "" {
			candidates = append(candidates, alt)
		}
	}

	for _, cand := range candidates {
		scoped := p + ":" + cand
		if _, ok := g.admins[scoped]; ok {
			return RoleAdmin
		}
		if _, ok := g.admins[cand]; ok {
			return RoleAdmin
		}
	}
	for _, cand := range candidates {
		scoped := p + ":" + cand
		if _, ok := g.users[scoped]; ok {
			return RoleUser
		}
		if _, ok := g.users[cand]; ok {
			return RoleUser
		}
	}
	return RoleDenied
}

// whatsappBRAlt returns the alternate 12/13-digit Brazilian mobile representation
// (WhatsApp JIDs sometimes omit the 9th digit after country+DDD, e.g. 550099990000 vs 5500999990000).
func whatsappBRAlt(digits string) string {
	if !strings.HasPrefix(digits, "55") {
		return ""
	}
	if len(digits) == 13 && digits[4] == '9' {
		return digits[:4] + digits[5:]
	}
	if len(digits) == 12 {
		return digits[:4] + "9" + digits[4:]
	}
	return ""
}

// CanExecute reports whether role meets the minimum required tier.
func CanExecute(role, required Role) bool {
	return role >= required && role != RoleDenied
}

func normalizeEntry(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if p, id, ok := strings.Cut(trimmed, ":"); ok {
		p = strings.ToLower(strings.TrimSpace(p))
		id = normalizeID(p, id)
		if p == "" || id == "" {
			return ""
		}
		return p + ":" + id
	}
	return strings.TrimSpace(trimmed)
}

func normalizeID(platform, raw string) string {
	s := strings.TrimSpace(raw)
	if platform == "whatsapp" {
		if before, _, ok := strings.Cut(s, "@"); ok {
			s = before
		}
		var digits strings.Builder
		for _, r := range s {
			if r >= '0' && r <= '9' {
				digits.WriteRune(r)
			}
		}
		return digits.String()
	}
	return s
}
