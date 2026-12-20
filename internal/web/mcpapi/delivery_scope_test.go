package mcpapi_test

import "testing"

// TestDeliveryScope 覆盖真实入口、持久化、关系继承和拒绝错误输入后继续交接。
func TestDeliveryScope(t *testing.T) {
	type args = map[string]any
	s := newStack(t)
	b := s.seed(t, "SCOPE")
	origin := s.card(t, b, b.doing, "原任务")
	other := s.seed(t, "OTHER")
	foreign := s.card(t, other, other.doing, "跨板")
	a := s.agent(t, "codex")
	create := args{"board_id": origin.BoardID, "column_id": b.doing, "title": "后续", "delivery_scope": args{"follow_up_of": []int64{origin.ID}}}
	c := ok(t, a, "create_card", create).Data
	id := c["id"]
	q := args{"card_id": id}
	ok(t, a, "claim_card", q)
	for _, bad := range []args{
		{"kind": "full", "verifies": []any{id}}, {"kind": "full", "regression_of": []int64{foreign.ID}},
		{"kind": "full", "verifies": []int64{origin.ID, origin.ID}}, {"kind": "invalid"},
		{"kind": "limited"}, {"kind": "integration", "unverified": []args{{"item": "兼容性", "owner": " "}}},
		{"kind": "full", "unverified": []args{{"item": "兼容性", "owner": "原任务"}}},
	} {
		fails(t, call(t, a, "finish_card", args{"card_id": id, "summary": "完成", "delivery_scope": bad}), "ErrInvalidInput")
	}
	scope := args{"kind": "prototype", "unverified": []args{{"item": "兼容性", "owner": "研发组"}}}
	ok(t, a, "finish_card", args{"card_id": id, "summary": "完成", "delivery_scope": scope})
	d := ok(t, a, "get_card", q).Data
	got := d["delivery_scope"].(args)
	if got["kind"] != "prototype" || len(got["follow_up_of"].([]any)) != 1 || len(got["unverified"].([]any)) != 1 || d["waiting"] == true {
		t.Fatal(d)
	}
}
