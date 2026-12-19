package mcpapi_test

import "testing"

// TestFreshClaim 确保同名会话新派发时跳过有效领取，旧客户端仍能恢复。
func TestFreshClaim(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	c := s.card(t, b, b.doing, "互斥派发")
	a, other := s.agent(t, "codex"), s.agent(t, "codex")
	first := map[string]any{"card_id": c.ID, "engineer_id": b.Engineers[0].ID, "fresh_only": true}
	ok(t, a, "claim_card", first)
	fails(t, call(t, other, "claim_card", first), "ErrCardClaimed")
	next := map[string]any{"board_id": b.ID, "column_id": b.doing, "engineer_id": b.Engineers[0].ID, "fresh_only": true}
	if got := ok(t, other, "next_card", next).Data["card"]; got != nil {
		t.Fatalf("重复派发 %v", got)
	}
	delete(next, "fresh_only")
	if got := ok(t, a, "next_card", next).Data["card"]; got == nil {
		t.Fatal("旧客户端不能恢复")
	}
	first["renew_only"] = true
	fails(t, call(t, a, "claim_card", first), "ErrInvalidInput")
	delete(first, "fresh_only")
	ok(t, a, "claim_card", first)
}
