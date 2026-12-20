package desktop

import (
	"slate-kanban/internal/core/kanban"
	"testing"
)

// TestCorrectionDiff 用真实提交核对普通文档补正和代码、增删混入的回退。
func TestCorrectionDiff(t *testing.T) {
	core, human, b, flow := setupMergeTest(t)
	_, dir := newMergeTestCard(t, core, human, b, flow)
	base := mergeTestGit(t, dir, "rev-parse", "HEAD")
	old := mergeTestCommit(t, dir, "README.md", "old")
	doc := mergeTestCommit(t, dir, "README.md", "new")
	code := mergeTestCommit(t, dir, "app.go", "package main")
	if correctionDiff(t.Context(), dir, base, old) || !correctionDiff(t.Context(), dir, old, doc) || correctionDiff(t.Context(), dir, old, code) || correctionDiff(t.Context(), dir, doc, doc) {
		t.Fatal("补正分类错误")
	}
}

// TestCorrectionRound 经过真实退回、追加任务项、研发交审和预检，核实只有纯文档允许增量复审。
func TestCorrectionRound(t *testing.T) {
	ctx := t.Context()
	core, human, b, flow := setupMergeTest(t)
	card, dir := newMergeTestCard(t, core, human, b, flow)
	mergeTestCommit(t, dir, "README.md", "requirement")
	reviewer := kanban.Actor{Kind: kanban.ActorAgent, Name: "checker"}
	dev := kanban.Actor{Kind: kanban.ActorAgent, Name: "author"}
	_, err := core.ClaimCard(ctx, reviewer, card.ID, kanban.ClaimCardInput{EngineerID: b.Engineers[2].ID})
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := core.AddComment(ctx, reviewer, card.ID, "功能已验，补文档\n- [ ] R1-01 阻塞 补齐说明")
	if err != nil {
		t.Fatal(err)
	}
	local := localAgentTools(core, nil, nil)
	proof := local.Correction(ctx, reviewer, card.ID)
	if proof == nil {
		t.Fatal("缺少退回快照")
	}
	if _, err := core.MoveCard(ctx, reviewer, card.ID, kanban.MoveCardInput{ColumnID: flow.dev, ReturnReason: "correction", Correction: proof}); err != nil {
		t.Fatal(err)
	}
	held, err := core.ClaimCard(ctx, dev, card.ID, kanban.ClaimCardInput{EngineerID: b.Engineers[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	desc := held.Description + "\n\n## 任务项\n\n- [x] 更新说明"
	if _, err := core.UpdateCard(ctx, dev, card.ID, kanban.UpdateCardInput{Description: &desc}); err != nil {
		t.Fatal(err)
	}
	mergeTestCommit(t, dir, "README.md", "corrected")
	if _, err := core.FinishCard(ctx, dev, card.ID, kanban.FinishCardInput{Summary: "- [x] R1-01 已核对修改说明", ColumnID: flow.review}); err != nil {
		t.Fatal(err)
	}
	next, err := core.ClaimCard(ctx, reviewer, card.ID, kanban.ClaimCardInput{EngineerID: b.Engineers[2].ID})
	if err != nil {
		t.Fatal(err)
	}
	out, err := local.Preflight(ctx, reviewer, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	p := out.(preflightReport)
	if p.CorrectionEvidence != evidence.ID {
		t.Fatalf("无补正依据 %+v", p)
	}
	next.Description = "新要求" + next.Description
	if correctionReview(ctx, core, b.ProjectPath, next, p) != 0 {
		t.Fatal("需求已变化")
	}
	mergeTestCommit(t, b.ProjectPath, "new.txt", "advance")
	out, err = local.Preflight(ctx, reviewer, card.ID)
	if err != nil || out.(preflightReport).CorrectionEvidence != 0 {
		t.Fatal("目标已变化", err)
	}
}
