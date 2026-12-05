package rbac

import "testing"

func TestGuardRolesAndDMOnly(t *testing.T) {
	g := New(
		[]string{"discord:111111111111111111", "whatsapp:5500999990000"},
		[]string{"telegram:222222222", "mock:user"},
		true,
	)

	if got := g.RoleFor("discord", "111111111111111111", false); got != RoleDenied {
		t.Fatalf("expected RoleDenied in non-DM when dmOnly=true, got %v", got)
	}
	if got := g.RoleFor("discord", "111111111111111111", true); got != RoleAdmin {
		t.Fatalf("expected RoleAdmin for scoped discord admin, got %v", got)
	}
	if got := g.RoleFor("whatsapp", "+55 (00) 99999-0000@s.whatsapp.net", true); got != RoleAdmin {
		t.Fatalf("expected RoleAdmin for normalized whatsapp JID, got %v", got)
	}
	// Brazilian 12-digit JID (omitting 9th digit) must match 13-digit configured admin number
	if got := g.RoleFor("whatsapp", "550099990000@s.whatsapp.net", true); got != RoleAdmin {
		t.Fatalf("expected RoleAdmin for BR 12-digit whatsapp JID variant, got %v", got)
	}
	if got := g.RoleFor("telegram", "222222222", true); got != RoleUser {
		t.Fatalf("expected RoleUser for scoped telegram user, got %v", got)
	}
	if got := g.RoleFor("telegram", "999999999", true); got != RoleDenied {
		t.Fatalf("expected RoleDenied for unknown user, got %v", got)
	}
	if CanExecute(RoleUser, RoleAdmin) {
		t.Fatal("RoleUser must not satisfy RoleAdmin requirement")
	}
	if !CanExecute(RoleAdmin, RoleUser) {
		t.Fatal("RoleAdmin must satisfy RoleUser requirement")
	}
	// Secure-by-default: when dmOnly=true, group @mentions are denied until explicitly opted in.
	if got := g.RoleForMessage("discord", "111111111111111111", false, true); got != RoleDenied {
		t.Fatalf("expected RoleDenied for group mention by default when dmOnly=true, got %v", got)
	}
	g.SetAllowGroupMentions(true)
	if got := g.RoleForMessage("discord", "111111111111111111", false, true); got != RoleAdmin {
		t.Fatalf("expected RoleAdmin for mentioned admin in group when opted in, got %v", got)
	}
	if got := g.RoleForMessage("discord", "999999999999999999", false, true); got != RoleDenied {
		t.Fatalf("expected RoleDenied for stranger even when mentioning bot, got %v", got)
	}
	g.SetAllowGroupMentions(false)
	if got := g.RoleForMessage("discord", "111111111111111111", false, true); got != RoleDenied {
		t.Fatalf("expected RoleDenied when AllowGroupMentions=false, got %v", got)
	}
}
