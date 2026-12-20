package mcpapi_test

import "testing"

// TestDispatchHeartbeat 用两个真实看板确认读状态不续心跳，跨板不共享信息。
func TestDispatchHeartbeat(t *testing.T) {
	s := newStack(t)
	b, other := s.seed(t, "PULSE"), s.seed(t, "DARK")
	c := s.card(t, b, b.todo, "check")
	a := s.agent(t, "worker")
	in := map[string]any{"board_id": b.ID}
	if got := ok(t, a, "get_dispatch_status", in).Data; got["mcp"] != "unknown" || got["eligible"] != float64(1) {
		t.Fatal(got)
	}
	fails(t, call(t, a, "dispatch_heartbeat", map[string]any{"board_id": 0}), "ErrInvalidInput")
	ok(t, a, "dispatch_heartbeat", in)
	ok(t, a, "claim_card", map[string]any{"card_id": c.ID})
	got := ok(t, a, "get_dispatch_status", in).Data
	if got["mcp"] != "online" || got["eligible"] != float64(0) || got["last_claim"] == nil || items(t, got, "queue")[0]["reason"] != "claimed" {
		t.Fatal(got)
	}
	if v := ok(t, a, "get_dispatch_status", map[string]any{"board_id": other.ID}).Data; v["mcp"] != "unknown" || v["last_claim"] != nil || len(items(t, v, "queue")) != 0 {
		t.Fatal(v)
	}
}
