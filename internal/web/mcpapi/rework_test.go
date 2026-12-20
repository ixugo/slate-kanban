package mcpapi_test

import (
	"strings"
	"testing"
)

// TestStructuredRework 经过实际工具入口，核对不合格的回应不能改变任务状态。
func TestStructuredRework(t *testing.T) {
	type args = map[string]any
	s := newStack(t)
	b := s.seed(t, "SLATE")
	c := s.card(t, b, b.review, "返工")
	a := s.agent(t, "codex")
	q := args{"card_id": c.ID}
	ok(t, a, "claim_card", q)
	item := args{"id": "R1-01", "text": "保存失败"}
	req := args{"card_id": c.ID, "body": "请修正", "blockers": []any{item}}
	fails(t, call(t, s.agent(t, "other"), "comment_card", req), "ErrNotHolder")
	for _, bad := range []any{[]any{}, []any{item, item}, []any{args{"id": "R1-1", "text": "错误"}}, []any{args{"id": "R1-01", "text": "\n"}}} {
		fails(t, call(t, a, "comment_card", args{"card_id": c.ID, "body": "问题", "blockers": bad}), "ErrInvalidInput")
	}
	r := ok(t, a, "comment_card", req).Data
	if !strings.Contains(r["body"].(string), "- [ ] R1-01 阻塞 保存失败") || !strings.Contains(r["ext"].(string), "R1-01") {
		t.Fatal(r)
	}
	ok(t, a, "move_card", args{"card_id": c.ID, "column_id": b.doing})
	ok(t, a, "claim_card", q)
	fails(t, call(t, a, "comment_card", req), "ErrInvalidInput")
	ans := args{"id": "R1-01", "text": "修正保存，重试 3 次成功"}
	for _, bad := range []any{[]any{ans, ans}, []any{args{"id": "R2-01", "text": "成功"}}, []any{}} {
		fails(t, call(t, a, "finish_card", args{"card_id": c.ID, "summary": "完成", "replies": bad}), "ErrInvalidInput")
	}
	ok(t, a, "finish_card", args{"card_id": c.ID, "summary": "完成", "replies": []any{ans}})
	d := ok(t, a, "get_card", q).Data
	comments := d["comments"].([]any)
	last := comments[len(comments)-1].(map[string]any)
	if !strings.Contains(last["body"].(string), "R1-01 修正保存") || !strings.Contains(last["ext"].(string), "R1-01") {
		t.Fatal(last)
	}
}
