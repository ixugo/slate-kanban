package kanban

import (
	"strings"
	"testing"
)

// 研发和测试各拼自己的三大原则，且用户写的提示词原样保留在最前面。
func TestEffectivePromptAppendsPrinciples(t *testing.T) {
	dev := &Engineer{Kind: EngineerFrontend, Prompt: "做前端"}
	got := dev.EffectivePrompt()
	if !strings.HasPrefix(got, "做前端\n\n") || !strings.Contains(got, devPrinciples) {
		t.Fatalf("研发提示词拼接不对: %q", got)
	}
	rev := &Engineer{Kind: EngineerReview, Prompt: "只验收"}
	if got := rev.EffectivePrompt(); !strings.Contains(got, reviewPrinciples) || strings.Contains(got, devPrinciples) {
		t.Fatalf("测试提示词拼接不对: %q", got)
	}
}

// 给调度 Agent 的副本带完整提示词，原对象仍是用户写的内容。
func TestWithEffectivePromptsDoesNotMutate(t *testing.T) {
	src := &BoardDetail{Board: &Board{Engineers: []*Engineer{{Kind: EngineerDev, Prompt: "x"}}}}
	out := WithEffectivePrompts(src)
	if src.Engineers[0].Prompt != "x" {
		t.Fatalf("原对象被修改: %q", src.Engineers[0].Prompt)
	}
	if !strings.Contains(out.Engineers[0].Prompt, devPrinciples) {
		t.Fatalf("副本缺少原则: %q", out.Engineers[0].Prompt)
	}
}

func TestHumanDeliveryGuidanceInEffectivePrompt(t *testing.T) {
	for _, kind := range []string{EngineerDev, EngineerBackend, EngineerFrontend} {
		engineer := &Engineer{Kind: kind, Prompt: "project guidance"}
		for _, want := range []string{"新增什么", "旧逻辑→新逻辑", "影响范围", "实际方法、路由、请求参数、响应参数及改动字段", "缺失不阻交付", "不重复测试记录"} {
			if !strings.Contains(engineer.EffectivePrompt(), want) {
				t.Fatalf("%s missing human delivery guidance %q", kind, want)
			}
		}
	}
	reviewer := (&Engineer{Kind: EngineerReview}).EffectivePrompt()
	if strings.Contains(reviewer, "缺失不阻交付") {
		t.Fatal("reviewer must not inherit the optional development delivery-writing guidance")
	}
}
