package mcpapi_test

import (
	"fmt"
	"testing"
)

// TestMCPDecision 真实管理端确认后，研发只能提交证据，不能替人撤销。
func TestMCPDecision(t *testing.T) {
	type args = map[string]any
	s := newStack(t)
	b := s.seed(t, "DEC")
	c := s.card(t, b, b.doing, "关键决定")
	h, a := s.human(t), s.agent(t, "codex")
	q := args{"card_id": c.ID}
	source := ok(t, h, "comment_card", args{"card_id": c.ID, "body": "保留默认设置"}).Data
	confirm := args{"card_id": c.ID, "body": "更新文档", "decision": args{"action": "confirm", "ref": source["id"]}}
	decision := ok(t, h, "comment_card", confirm).Data
	ok(t, a, "claim_card", q)
	fails(t, call(t, a, "comment_card", confirm), "ErrInvalidInput")
	fails(t, call(t, a, "finish_card", args{"card_id": c.ID, "summary": "缺少依据"}), "ErrInvalidInput")
	proof := fmt.Sprintf("Slate decision: D-%.0f 文档已更新，保存后原值一致", decision["id"])
	ok(t, a, "finish_card", args{"card_id": c.ID, "summary": proof})
}
