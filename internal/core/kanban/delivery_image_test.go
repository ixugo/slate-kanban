package kanban_test

import (
	"bytes"
	"encoding/base64"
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
	if _, err := e.core.UpdateCard(ctx, testActor, c.ID, kanban.UpdateCardInput{EvidenceType: new("ui")}); err != nil {
		t.Fatal(err)
	}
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
	if _, err := e.core.UpdateCard(ctx, testActor, c.ID, kanban.UpdateCardInput{EvidenceType: new("ui")}); err != nil {
		t.Fatal(err)
	}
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

// TestVisualDeliveryRoutes 显式 UI 类型仍禁止通过直接移列绕开交接。
func TestVisualDeliveryRoutes(t *testing.T) {
	ctx := t.Context()
	e := newImageEnv(t)
	c := e.card(t, colDoing, "调整文件预览")
	tags := []string{"前端"}
	if _, err := e.core.UpdateCard(ctx, testActor, c.ID, kanban.UpdateCardInput{Tags: &tags, EvidenceType: new("ui")}); err != nil {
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

// TestNonVisualDelivery auto 的原型链接不触发截图硬门禁。
func TestNonVisualDelivery(t *testing.T) {
	ctx := t.Context()
	e := newClaimEnv(t)
	c := e.card(t, colDoing, "调整数据库索引")
	if _, err := e.core.ClaimCard(ctx, testAgent, c.ID, kanban.ClaimCardInput{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.FinishCard(ctx, testAgent, c.ID, kanban.FinishCardInput{Summary: uiPreview + "[原型](https://figma.site/x)", URL: "https://www.figma.com/design/a"}); err != nil {
		t.Fatal(err)
	}
}

// TestUIReportedResult auto 只建议截图，实际结果文字也不会升级硬门禁。
func TestUIReportedResult(t *testing.T) {
	e := newImageEnv(t)
	c := e.card(t, colDoing, "修复保存")
	ctx := t.Context()
	if _, err := e.core.ClaimCard(ctx, testAgent, c.ID, kanban.ClaimCardInput{}); err != nil {
		t.Fatal(err)
	}
	in := kanban.FinishCardInput{Summary: "<!-- slate-delivery:result -->\n调整保存按钮的颜色\n<!-- slate-delivery:preview -->\n未提供"}
	if _, err := e.core.FinishCard(ctx, testAgent, c.ID, in); err != nil {
		t.Fatalf("auto must not require screenshots from result text: %v", err)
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

// TestEvidenceType 只有明确前端类强制截图；非前端类型仍保留测试证据门禁。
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
		const evidence = "<!-- slate-delivery:result -->\n调整页面按钮\n<!-- slate-delivery:evidence -->\n核对输入输出与退出码 0\n"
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
	if _, err := e.core.UpdateCard(ctx, testActor, c.ID, kanban.UpdateCardInput{EvidenceType: new("ui")}); err != nil {
		t.Fatal(err)
	}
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

func TestAutoScreenshotNeverBlocksReviewOrMerge(t *testing.T) {
	ctx := t.Context()
	e := newImageEnv(t)
	dev, _, rev := e.twoDevOneReview(t)
	c, err := e.core.CreateCard(ctx, testActor, e.board.ID, kanban.CreateCardInput{Title: "UI 页面按钮", Description: "后续卡完成字段配置及填写界面", Tags: []string{"前端", "服务端"}, URL: "https://www.figma.com/design/a", EvidenceType: "auto", ColumnID: e.col(colDoing)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.core.ClaimCard(ctx, testAgent, c.ID, kanban.ClaimCardInput{EngineerID: dev.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err = e.core.FinishCard(ctx, testAgent, c.ID, kanban.FinishCardInput{Summary: uiReport + runtimeShot(t, e), Branch: "slate/tst-1-task"}); err != nil {
		t.Fatal(err)
	}
	d, err := e.core.ClaimCard(ctx, testAgent, c.ID, kanban.ClaimCardInput{EngineerID: rev.ID})
	if err != nil {
		t.Fatal(err)
	}
	proof, err := e.core.AddComment(ctx, testAgent, c.ID, "通过，无截图\nSlate review: 123456..abcdef")
	if err != nil {
		t.Fatal(err)
	}
	detail, err := e.core.GetCardDetail(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = kanban.CheckMergeScreenshots(detail, proof.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = e.core.FinishCard(ctx, testAgent, c.ID, kanban.FinishCardInput{Summary: "合入", MergedCommits: []string{"abcdef"}, Version: &d.Version}); err != nil {
		t.Fatal(err)
	}
}

func TestIMBackendFutureUIReferenceNoScreenshot(t *testing.T) {
	for _, kind := range []string{"auto", "backend", "ui", "interaction", "mixed"} {
		t.Run(kind, func(t *testing.T) {
			e := newImageEnv(t)
			ctx := t.Context()
			c, err := e.core.CreateCard(ctx, testActor, e.board.ID, kanban.CreateCardInput{Title: "成员资料新增独立昵称 nickname2（兼容旧姓名）", Description: "管理后台成员资料接口允许扩展，本卡不修改名片渲染。后续卡完成字段配置及填写界面。", EvidenceType: kind, Tags: []string{"需求", "服务端"}, ColumnID: e.col(colDoing)})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = e.core.ClaimCard(ctx, testAgent, c.ID, kanban.ClaimCardInput{}); err != nil {
				t.Fatal(err)
			}
			d, err := e.core.FinishCard(ctx, testAgent, c.ID, kanban.FinishCardInput{Summary: "<!-- slate-delivery:result -->\n新增 API 昵称字段及迁移\n<!-- slate-delivery:evidence -->\n引用原历史测试证据"})
			if kanban.RequiresRuntimeScreenshots(kind) {
				if err == nil || !strings.Contains(err.Error(), "截图") {
					t.Fatalf("explicit visual type unexpectedly accepted: %v", err)
				}
			} else if err != nil || d.Column != "审查" {
				t.Fatalf("backend handoff rejected: %v", err)
			}
		})
	}
}

// Actual VP8L lossless WebP generated from a synthetic 12x8 pixel pattern.
// Keep the fixture in source; tests have no external encoder dependency.
func TestRuntimeWebPAndPNGPreserveOriginalBytes(t *testing.T) {
	ctx := t.Context()
	e := newImageEnv(t)
	dev, _, rev := e.twoDevOneReview(t)
	c := e.card(t, colDoing, "Lossless runtime evidence")
	if _, err := e.core.UpdateCard(ctx, testActor, c.ID, kanban.UpdateCardInput{EvidenceType: new("ui")}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.ClaimCard(ctx, testAgent, c.ID, kanban.ClaimCardInput{EngineerID: dev.ID}); err != nil {
		t.Fatal(err)
	}
	webp, err := base64.StdEncoding.DecodeString("UklGRkAAAABXRUJQVlA4TDMAAAAvC8ABAM1lRP9jF1Hw/gcIs41qMn/Rex3ATBAEgsBssugmMY0QBJM01XYMtxqfaJW9nAAA")
	if err != nil {
		t.Fatal(err)
	}
	item, err := e.core.SaveAttachment(ctx, testAgent, e.board.ID, webp)
	if err != nil {
		t.Fatal(err)
	}
	if item.ContentType != "image/webp" {
		t.Fatal(item)
	}
	if _, err = e.core.FinishCard(ctx, testAgent, c.ID, kanban.FinishCardInput{Summary: uiReport + "![](/api/v1/attachments/" + item.Token + ")", Branch: "slate/tst-1-preview"}); err != nil {
		t.Fatal(err)
	}
	stored, body, err := e.core.GetAttachment(ctx, item.Token)
	if err != nil || stored.ContentType != "image/webp" || !bytes.Equal(body, webp) {
		t.Fatalf("WebP bytes changed: %v", err)
	}
	cfg, kind, err := image.DecodeConfig(bytes.NewReader(body))
	if err != nil || kind != "webp" || cfg.Width != 12 || cfg.Height != 8 {
		t.Fatalf("WebP dimensions changed: %+v %s %v", cfg, kind, err)
	}
	if _, err = e.core.ClaimCard(ctx, testAgent, c.ID, kanban.ClaimCardInput{EngineerID: rev.ID}); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err = png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 32, 16))); err != nil {
		t.Fatal(err)
	}
	old, err := e.core.SaveAttachment(ctx, testAgent, e.board.ID, buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.core.AddComment(ctx, testAgent, c.ID, uiPreview+"![](/api/v1/attachments/"+old.Token+")\nSlate review: 123456..abcdef"); err != nil {
		t.Fatal("PNG fallback no longer passes normal independent gate", err)
	}
	_, body, err = e.core.GetAttachment(ctx, old.Token)
	if err != nil || !bytes.Equal(body, buf.Bytes()) {
		t.Fatal("PNG original changed", err)
	}
}
