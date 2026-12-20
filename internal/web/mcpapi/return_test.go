package mcpapi_test

import "testing"

// TestReturnReasons 用真实工具检查退回计数，普通移动和伪造分类不能增加次数。
func TestReturnReasons(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	c := s.card(t, b, b.review, "补正")
	a := s.agent(t, "checker")
	args := map[string]any{"card_id": c.ID, "column_id": b.doing, "return_reason": "bad"}
	ok(t, a, "claim_card", map[string]any{"card_id": c.ID, "engineer_id": b.Engineers[1].ID})
	fails(t, call(t, a, "move_card", args), "ErrInvalidInput")
	args["return_reason"] = "correction"
	fails(t, call(t, a, "move_card", args), "ErrInvalidInput")
	args["return_reason"] = "defect"
	ok(t, a, "comment_card", map[string]any{"card_id": c.ID, "body": "- [ ] R1-01 阻塞 保存异常\n- [ ] R1-02 阻塞 显示异常"})
	ok(t, a, "move_card", args)
	ok(t, a, "move_card", map[string]any{"card_id": c.ID, "column_id": b.review})
	ok(t, a, "move_card", map[string]any{"card_id": c.ID, "column_id": b.doing})
	r, err := s.core.ReviewReturns(t.Context(), b.ID)
	if err != nil || len(r) != 2 || r[1].Reason != "defect" || r[0].Reason != "unknown" {
		t.Fatal(r, err)
	}
}
