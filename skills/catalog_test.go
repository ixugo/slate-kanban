package skills

import (
	"strings"
	"testing"
)

// TestValidationPlan 检查共享方案进入两个按需资源，避免审查或研发漏掉验证边界。
func TestValidationPlan(t *testing.T) {
	for _, name := range []string{DevelopmentName, ReviewName} {
		doc, ok := Builtin(name)
		for _, rule := range []string{"共改路径", "真实调用方", "最终结果", "时间边界", "不可延期", "最终提交稳定", "被测进程", "横向检查", "基线已有", "首个确认阻塞", "独立复验"} {
			if !ok || !strings.Contains(doc.Body, rule) || !strings.Contains(SlateKanban(), rule) {
				t.Errorf("%s 缺少验证规则 %q", name, rule)
			}
		}
	}
}

// TestDeliverySolutionInSkills 核对按需加载的交付规则，避免研发或审查遗漏实际运行截图。
func TestDeliverySolutionInSkills(t *testing.T) {
	for _, name := range []string{DevelopmentName, WritingName, ReviewName} {
		doc, ok := Builtin(name)
		for _, rule := range []string{"运行截图", "Figma", "不得合并", "独立截图", "一项一句", "1. ", "Figma MCP"} {
			if !strings.Contains(doc.Body, rule) {
				t.Errorf("%s 缺少交付规则 %q", name, rule)
			}
		}
		if !ok || strings.Count(doc.Body, "<!-- slate-delivery:solution -->") != 1 || !strings.Contains(doc.Body, "编程专业术语") {
			t.Errorf("%s missing technical solution instructions", name)
		}
	}
}

func TestRegressionGuidanceOnlyInReview(t *testing.T) {
	for _, name := range []string{DevelopmentName, ReviewName, WritingName} {
		doc, ok := Builtin(name)
		if !ok || strings.Contains(doc.Body, "关联回归") != (name == ReviewName) {
			t.Errorf("unexpected regression guidance for %s", name)
		}
	}
}

// TestReviewAndDependencyRules 检查各入口实际下发的规则，防止按需加载时漏掉关键步骤。
func TestReviewAndDependencyRules(t *testing.T) {
	for name, rules := range map[string][]string{
		CoreName:        {"真实调用方", "最终结果", "时间边界", "不可延期", "互不相关的功能必须分卡", "最小可用链路", "数据正确性", "直接依赖", "联验", "不按技术层", "waits_on", "漏填"},
		WatchName:       {"dependencies", "漏填"},
		WritingName:     {"真实调用方", "最终结果", "时间边界", "不可延期", "互不相关的功能必须分卡", "最小可用链路", "数据正确性", "直接依赖", "联验", "不按技术层", "waits_on", "数字 ID"},
		DevelopmentName: {"修复前", "人工退回", "- [x] R1-01"},
		ReviewName:      {"先 Squash，再 Rebase", "先复验", "人工退回", "真实操作", "- [ ] R1-01 阻塞", "待确认"},
	} {
		doc, ok := Builtin(name)
		for _, rule := range rules {
			if !ok || !strings.Contains(doc.Body, rule) || !strings.Contains(SlateKanban(), rule) {
				t.Errorf("%s 缺少规则 %q", name, rule)
			}
		}
	}
}

func TestPlanningBeforeCreation(t *testing.T) {
	for _, name := range []string{CoreName, WritingName, DevelopmentName, ReviewName, WatchName} {
		doc, ok := Builtin(name)
		if !ok || strings.Contains(doc.Body, "等你确认方案已写入评论") || strings.Contains(doc.Body, "评论成功才通知原子 agent") {
			t.Fatal(name)
		}
		if name == CoreName || name == ReviewName {
			for _, rule := range []string{"defer_review", "保留已有人工依赖", "待办或等价可调度列"} {
				if !strings.Contains(doc.Body, rule) || !strings.Contains(SlateKanban(), rule) {
					t.Error(name, rule)
				}
			}
		}
		if name == WritingName || name == CoreName {
			for _, rule := range []string{"先规划再建卡", "实施方案", "可执行的验证项"} {
				if !strings.Contains(doc.Body, rule) || !strings.Contains(SlateKanban(), rule) {
					t.Error(name, rule)
				}
			}
		}
	}
}

func TestHumanDeliveryGuidanceInOnDemandSkills(t *testing.T) {
	for _, name := range []string{DevelopmentName, ReviewName, WritingName} {
		doc, ok := Builtin(name)
		for _, rule := range []string{"新增功能说明新增什么", "旧逻辑→新逻辑", "影响范围大小", "方法与路由、请求参数、响应参数和改动的字段/行为", "无变更不虚构", "缺少说明不阻交付", "不因补文字退回或重测"} {
			if !ok || strings.Count(doc.Body, rule) != 1 {
				t.Fatalf("%s expected one shared human delivery instruction %q", name, rule)
			}
		}
	}
}
