package mcpapi_test

import (
	"strings"
	"testing"
)

// TestCheckpoints 通过真实 MCP 验证非法输入拒绝、持有者权限、幂等恢复和交叠统计。
func TestCheckpoints(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	c := s.card(t, b, b.doing, "测试检查点")
	a := s.agent(t, "codex")
	q := map[string]any{"card_id": c.ID}
	ok(t, a, "claim_card", q)
	sha := strings.Repeat("a", 40)
	prefix := "Slate test: run1 " + sha + " mac go-test core 1700000000 "
	bad := prefix + "1700000020 passed 1 normal log1"
	fails(t, call(t, a, "comment_card", map[string]any{"card_id": c.ID, "body": bad}), "ErrInvalidInput")
	if got := ok(t, a, "get_test_runs", q).Data["runs"].([]any); len(got) != 0 {
		t.Fatal(got)
	}
	running := prefix + "0 running - normal log1"
	done := prefix + "1700000020 passed 0 normal log1"
	fails(t, call(t, s.agent(t, "other"), "comment_card", map[string]any{"card_id": c.ID, "body": running}), "ErrNotHolder")
	failed := strings.NewReplacer("run1", "run2", "1700000000", "1700000010", "1700000020", "1700000030", "passed 0", "failed 1").Replace(done)
	for _, line := range []string{running, done, done, failed} {
		r := ok(t, a, "comment_card", map[string]any{"card_id": c.ID, "body": line})
		if body := r.Data["body"].(string); strings.Contains(body, sha) || !strings.Contains(body, "测试统计") {
			t.Fatal(body)
		}
	}
	head := "<!-- slate-delivery:result -->\n原始说明 " + sha + "\n~~~\n" + done + "\n~~~\n"
	tail := "\nSlate review: aaaaaa..bbbbbb"
	body := ok(t, a, "comment_card", map[string]any{"card_id": c.ID, "body": head + done + tail}).Data["body"].(string)
	if !strings.HasPrefix(body, head) || !strings.HasSuffix(body, tail) || strings.Count(body, sha) != 2 {
		t.Fatal(body)
	}
	got := ok(t, a, "get_test_runs", q).Data
	if len(got["runs"].([]any)) != 2 || got["overlap_seconds"] != float64(10) || got["span_seconds"] != float64(30) || got["duplicate_rate"] != 0.5 {
		t.Fatal(got)
	}
}
