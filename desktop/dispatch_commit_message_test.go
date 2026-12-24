package desktop

import (
	"encoding/json"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestStructuredDevelopmentCommitMessage(t *testing.T) {
	card := &kanban.CardDetail{CardView: &kanban.CardView{Card: &kanban.Card{Key: "IM-18", Title: "成员字段配置"}}}
	result := map[string]any{"outcome": "ready", "task_items": []taskCheck{{Text: "Verified", Done: true}}, "replies": nil, "delivery_scope": map[string]any{"kind": "full", "unverified": nil, "follow_up_of": nil, "regression_of": nil, "verifies": nil}, "decision_replies": nil, "runtime_screenshot_deferral": nil}
	current := map[string]any{"summary": "Observed actual outcome", "solution": "", "evidence": "Verified behavior", "risks": "", "preview": "", "screenshots": nil, "tests": nil, "result": result}
	for _, tc := range []struct {
		label string
		round int
		value any
		want  string
		omit  bool
	}{
		{"first", 0, "feat: 增加字段分组", "feat: 增加字段分组", false},
		{"rework", 1, "fix: 修复旧昵称缓存", "fix: 修复旧昵称缓存", false},
		{"same title", 2, "feat: 成员字段配置", "fix: 第2轮返工：成员字段配置", false},
		{"missing", 1, nil, "fix: 第1轮返工：成员字段配置", true},
		{"null", 0, nil, "feat: 成员字段配置", false},
		{"empty", 1, "", "fix: 第1轮返工：成员字段配置", false},
		{"multiline", 2, "fix: one\nsecond", "fix: 第2轮返工：成员字段配置", false},
		{"control", 1, "fix: one\x00", "fix: 第1轮返工：成员字段配置", false},
		{"too long", 1, "fix: " + strings.Repeat("长", 100), "fix: 第1轮返工：成员字段配置", false},
		{"non conventional", 0, "--amend", "feat: 成员字段配置", false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			card.Comments = nil
			if tc.round > 0 {
				raw, _ := json.Marshal(map[string]int{"failed_review_round": tc.round})
				card.Comments = []*kanban.Comment{{ID: 1, AuthorKind: "agent", Body: "Observed defect", Ext: string(raw)}}
			}
			delete(result, "commit_message")
			if !tc.omit {
				result["commit_message"] = tc.value
			}
			raw, _ := json.Marshal(current)
			reply, err := parseStructuredReceipt(raw, false)
			if err != nil {
				t.Fatal(err)
			}
			if got := dispatchHandoffCommitMessage(card, reply); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
			if strings.Contains(reply.Summary, "commit_message") {
				t.Fatal("machine field leaked to comment")
			}
		})
	}
	if strings.Contains(string(structuredReceiptSchema(true)), `"commit_message"`) {
		t.Fatal("review schema exposes a development-only commit field")
	}
}
