package kanban_test

import (
	"bytes"
	"image"
	"image/png"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

// 测试使用可解码的图片，避免把签名正确的损坏文件当成截图。
func runtimeShot(t *testing.T, e *imageEnv) string {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 64, 64))); err != nil {
		t.Fatal(err)
	}
	item, err := e.core.SaveAttachment(t.Context(), testAgent, e.board.ID, buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return "![](/api/v1/attachments/" + item.Token + ")"
}

// TestUIHandoff 验证文字、原型、历史图和伪造引用不会让交接进入审查。
func TestUIHandoff(t *testing.T) {
	ctx := t.Context()
	e := newImageEnv(t)
	c := e.card(t, colDoing, "聊天文件卡片点击打开预览窗口")
	if _, err := e.core.ClaimCard(ctx, testAgent, c.ID, kanban.ClaimCardInput{}); err != nil {
		t.Fatal(err)
	}
	old := runtimeShot(t, e)
	if _, err := e.core.AddComment(ctx, testActor, c.ID, old); err != nil {
		t.Fatal(err)
	}
	_, broken := e.upload(t)
	for _, body := range []string{"未提供", "[设计](https://www.figma.com/design/a)", old, broken, "![](/api/v1/attachments/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa)", "~~~\n" + runtimeShot(t, e) + "\n~~~"} {
		if _, err := e.core.FinishCard(ctx, testAgent, c.ID, kanban.FinishCardInput{Summary: uiReport + body}); err == nil || !strings.Contains(err.Error(), "截图") {
			t.Fatalf("无效预览 %q 没被拒绝 %v", body, err)
		}
	}
	if d, err := e.core.FinishCard(ctx, testAgent, c.ID, kanban.FinishCardInput{Summary: uiReport + runtimeShot(t, e)}); err != nil || d.Column != "审查" || len(d.Comments) != 2 {
		t.Fatalf("有效交接或回滚异常 %v %v", d, err)
	}
}

// 复用研发交付的预览段格式，审查只追加预览。
const uiPreview = "<!-- slate-delivery:preview -->\n运行截图\n"
const uiReport = "<!-- slate-delivery:result -->\n已实现\n" + uiPreview

// TestUIReview 验证审查通过前须另外上传截图，合并回执可引用已核验的本轮审批。
func TestUIReview(t *testing.T) {
	ctx := t.Context()
	e := newImageEnv(t)
	dev, _, rev := e.twoDevOneReview(t)
	c := e.card(t, colDoing, "UI 调整")
	if _, err := e.core.ClaimCard(ctx, testAgent, c.ID, kanban.ClaimCardInput{EngineerID: dev.ID}); err != nil {
		t.Fatal(err)
	}
	shot := runtimeShot(t, e)
	if _, err := e.core.FinishCard(ctx, testAgent, c.ID, kanban.FinishCardInput{Summary: uiReport + shot, Branch: "slate/tst-1-preview"}); err != nil {
		t.Fatal(err)
	}
	d, err := e.core.ClaimCard(ctx, testAgent, c.ID, kanban.ClaimCardInput{EngineerID: rev.ID})
	if err != nil {
		t.Fatal(err)
	}
	in := kanban.FinishCardInput{Summary: "合入", MergedCommits: []string{"abcdef"}, Version: &d.Version}
	if _, err := e.core.FinishCard(ctx, testAgent, c.ID, in); err == nil || !strings.Contains(err.Error(), "截图") {
		t.Fatalf("无复审截图不应直接合入 %v", err)
	}
	const approval = "\nSlate review: 123456..abcdef"
	for _, body := range []string{"通过", uiPreview + shot} {
		if _, err := e.core.AddComment(ctx, testAgent, c.ID, body+approval); err == nil || !strings.Contains(err.Error(), "截图") {
			t.Fatalf("无独立截图不应批准 %v", err)
		}
	}
	proof, err := e.core.AddComment(ctx, testAgent, c.ID, uiPreview+runtimeShot(t, e)+approval)
	if err != nil {
		t.Fatal(err)
	}
	detail, err := e.core.GetCardDetail(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if kanban.CheckMergeScreenshots(detail, proof.ID-1) == nil {
		t.Fatal("不应接受旧审批")
	}
	if err := kanban.CheckMergeScreenshots(detail, proof.ID); err != nil {
		t.Fatal(err)
	}
	detail.Iteration++
	if kanban.CheckMergeScreenshots(detail, proof.ID) == nil {
		t.Fatal("返工后不能沿用审批")
	}
	if _, err := e.core.FinishCard(ctx, testAgent, c.ID, in); err != nil {
		t.Fatal(err)
	}
}

// TestVisualDeliveryRoutes 核对没有界面关键词的标签任务和普通后端任务，防止直接移列绕开交接。
func TestVisualDeliveryRoutes(t *testing.T) {
	ctx := t.Context()
	e := newImageEnv(t)
	c := e.card(t, colDoing, "调整文件预览")
	tags := []string{"前端"}
	if _, err := e.core.UpdateCard(ctx, testActor, c.ID, kanban.UpdateCardInput{Tags: &tags}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.ClaimCard(ctx, testAgent, c.ID, kanban.ClaimCardInput{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.FinishCard(ctx, testAgent, c.ID, kanban.FinishCardInput{Summary: "完成"}); err == nil {
		t.Fatal("前端标签任务缺图")
	}
	if _, err := e.core.MoveCard(ctx, testAgent, c.ID, kanban.MoveCardInput{ColumnID: e.col(colDone)}); err == nil {
		t.Fatal("直接移入完成列绕过了截图要求")
	}
}

// TestNonVisualDelivery 核对后端任务不用截图，设计原型也不能作为交付链接。
func TestNonVisualDelivery(t *testing.T) {
	ctx := t.Context()
	e := newClaimEnv(t)
	c := e.card(t, colDoing, "调整数据库索引")
	if _, err := e.core.ClaimCard(ctx, testAgent, c.ID, kanban.ClaimCardInput{}); err != nil {
		t.Fatal(err)
	}
	for _, in := range []kanban.FinishCardInput{{Summary: "完成", URL: "https://www.figma.com/design/a"}, {Summary: uiPreview + "[预览](https://figma.site/x)"}} {
		if _, err := e.core.FinishCard(ctx, testAgent, c.ID, in); err == nil {
			t.Fatal("不应提交 Figma")
		}
	}
	if _, err := e.core.FinishCard(ctx, testAgent, c.ID, kanban.FinishCardInput{Summary: "已用执行计划验证索引"}); err != nil {
		t.Fatal(err)
	}
}

// TestUIReportedResult 需求标题过于简短时，研发写明的实际界面变化也必须有图。
func TestUIReportedResult(t *testing.T) {
	e := newImageEnv(t)
	c := e.card(t, colDoing, "修复保存")
	ctx := t.Context()
	if _, err := e.core.ClaimCard(ctx, testAgent, c.ID, kanban.ClaimCardInput{}); err != nil {
		t.Fatal(err)
	}
	in := kanban.FinishCardInput{Summary: "<!-- slate-delivery:result -->\n调整保存按钮的颜色\n<!-- slate-delivery:preview -->\n未提供"}
	if _, err := e.core.FinishCard(ctx, testAgent, c.ID, in); err == nil {
		t.Fatal("实际结果涉及按钮但未附截图")
	}
}

// TestNonVisualWords 验证自动判断在需求和实际结果中都不会把抽象概念当成界面。
func TestNonVisualWords(t *testing.T) {
	for _, title := range []string{"缩短时间窗口", "调整观察窗口", "后端组件配置", "CLI 输出样式", "调整批次间距", "无页面改动", "命令行输出窗口大小参数", "滑动窗口大小"} {
		t.Run(title, func(t *testing.T) {
			e := newClaimEnv(t)
			c := e.card(t, colDoing, title)
			if _, err := e.core.ClaimCard(t.Context(), testAgent, c.ID, kanban.ClaimCardInput{}); err != nil {
				t.Fatal(err)
			}
			if _, err := e.core.FinishCard(t.Context(), testAgent, c.ID, kanban.FinishCardInput{Summary: "<!-- slate-delivery:result -->\n" + title}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestEvidenceType 由人工指定证据，单靠标签或非界面分类不能免除真实界面变化的截图。
func TestEvidenceType(t *testing.T) {
	ctx := t.Context()
	e := newImageEnv(t)
	for _, k := range []string{"ui", "interaction", "mixed", "backend", "config", "cli", "docs", "auto"} {
		c := e.card(t, colDoing, "验收")
		if _, err := e.core.UpdateCard(ctx, testActor, c.ID, kanban.UpdateCardInput{EvidenceType: &k}); err != nil {
			t.Fatal(err)
		}
		d, err := e.core.ClaimCard(ctx, testAgent, c.ID, kanban.ClaimCardInput{})
		if err != nil || d.EvidenceType != k {
			t.Fatal(k, err)
		}
		bad := "unrecognized"
		if _, err := e.core.UpdateCard(ctx, testActor, c.ID, kanban.UpdateCardInput{EvidenceType: &bad}); err == nil {
			t.Fatal("未知类型")
		}
		backend := "backend"
		if _, err := e.core.UpdateCard(ctx, testAgent, c.ID, kanban.UpdateCardInput{EvidenceType: &backend}); err == nil {
			t.Fatal("越权")
		}
		if _, err := e.core.FinishCard(ctx, testAgent, c.ID, kanban.FinishCardInput{Summary: "<!-- slate-delivery:result -->\n调整页面按钮"}); err == nil {
			t.Fatal("界面绕过", k)
		}
		const evidence = "<!-- slate-delivery:evidence -->\n核对输入输出与退出码 0\n"
		if k != "auto" {
			if _, err := e.core.FinishCard(ctx, testAgent, c.ID, kanban.FinishCardInput{Summary: "完成"}); err == nil {
				t.Fatal("缺失证据", k)
			}
		}
		_, err = e.core.FinishCard(ctx, testAgent, c.ID, kanban.FinishCardInput{Summary: evidence})
		if k == "ui" || k == "interaction" || k == "mixed" {
			if err == nil {
				t.Fatal(k)
			}
			if _, err = e.core.FinishCard(ctx, testAgent, c.ID, kanban.FinishCardInput{Summary: evidence + uiReport + runtimeShot(t, e)}); err != nil {
				t.Fatal(err)
			}
		} else if err != nil {
			t.Fatal(k, err)
		}
	}
}

func TestLimitedUIHandoffDefersOnlyRuntimeScreenshots(t *testing.T) {
	ctx := t.Context()
	e := newImageEnv(t)
	dev, _, rev := e.twoDevOneReview(t)
	c := e.card(t, colDoing, "UI preview")
	if _, err := e.core.ClaimCard(ctx, testAgent, c.ID, kanban.ClaimCardInput{EngineerID: dev.ID}); err != nil {
		t.Fatal(err)
	}
	const body = "<!-- slate-delivery:result -->\nImplemented preview\n<!-- slate-delivery:evidence -->\nUnit tests and renderer build passed\n<!-- slate-delivery:preview -->\nGUI unavailable"
	scope := &kanban.DeliveryScope{Kind: "limited", Unverified: []kanban.OpenCheck{{Item: "运行截图：缺隔离实机环境", Owner: "独立审查"}}}
	in := kanban.FinishCardInput{Summary: body, Branch: "slate/tst-1-preview", DeliveryScope: scope}
	for _, bad := range []*kanban.DeliveryScope{
		nil,
		{Kind: "full"},
		{Kind: "limited", Unverified: []kanban.OpenCheck{{Item: "Other check", Owner: "review"}}},
		{Kind: "limited", Unverified: []kanban.OpenCheck{{Item: "运行截图：缺隔离实机环境", Owner: ""}}},
	} {
		in.DeliveryScope = bad
		if _, err := e.core.FinishCard(ctx, testAgent, c.ID, in); err == nil {
			t.Fatal("missing screenshots without explicit review ownership accepted", bad)
		}
	}
	in.DeliveryScope = scope
	withoutEvidence := in
	withoutEvidence.Summary = "<!-- slate-delivery:result -->\nImplemented preview\n<!-- slate-delivery:preview -->\nGUI unavailable"
	if _, err := e.core.FinishCard(ctx, testAgent, c.ID, withoutEvidence); err == nil {
		t.Fatal("limited UI handoff must include actual development verification evidence")
	}
	d, err := e.core.FinishCard(ctx, testAgent, c.ID, in)
	if err != nil || d.Column != "审查" || d.ClaimActive || d.DeliveryScope == nil || len(d.DeliveryScope.Unverified) != 1 {
		t.Fatalf("limited UI handoff should wait for independent review: %v %v", d, err)
	}
	if kanban.CheckMergeScreenshots(d, 0) == nil {
		t.Fatal("deferred screenshot handoff must not authorize merge")
	}
	d, err = e.core.ClaimCard(ctx, testAgent, c.ID, kanban.ClaimCardInput{EngineerID: rev.ID})
	if err != nil {
		t.Fatal(err)
	}
	const approval = "\nSlate review: 123456..abcdef"
	if _, err := e.core.AddComment(ctx, testAgent, c.ID, "No screenshot"+approval); err == nil {
		t.Fatal("review may not approve without an independent fresh screenshot")
	}
	proof, err := e.core.AddComment(ctx, testAgent, c.ID, uiPreview+runtimeShot(t, e)+approval)
	if err != nil {
		t.Fatal(err)
	}
	detail, err := e.core.GetCardDetail(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := kanban.CheckMergeScreenshots(detail, proof.ID); err != nil {
		t.Fatal(err)
	}
}
