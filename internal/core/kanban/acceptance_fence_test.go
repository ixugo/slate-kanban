package kanban_test

import (
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestAcceptanceFencedClaimGeneration(t *testing.T) {
	ctx := t.Context()
	e := newCardEnv(t)
	card := e.card(t, colDoing, "正式派发绑定")
	claim := func() *kanban.CardDetail {
		t.Helper()
		detail, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{})
		if err != nil {
			t.Fatal(err)
		}
		return detail
	}
	detail := claim()
	old := kanban.WithAcceptanceFence(ctx, kanban.NewAcceptanceFence(detail, testAgent))
	criterion := kanban.AcceptanceCriterion{ID: "config", Assertion: "配置加载成功"}
	if err := e.core.PutAcceptanceCriterion(old, testAgent, card.ID, criterion); err != nil {
		t.Fatal(err)
	}
	target := kanban.AcceptanceTarget{Revision: strings.Repeat("a", 40), Environment: "isolated", Binary: "not-applicable", Parameters: "config"}
	scope := kanban.AcceptanceRunScope{CriterionID: criterion.ID, Assertion: criterion.Assertion, Target: target}
	start := kanban.StartTestInput{CardID: card.ID, RequestID: "same-key", Revision: target.Revision, Environment: target.Environment, Scope: "config", Command: "unit", Acceptance: &scope}
	run, err := e.core.StartTestRun(old, testAgent, start)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.core.ReleaseCard(ctx, testAgent, card.ID); err != nil {
		t.Fatal(err)
	}
	next := claim()
	fresh := kanban.WithAcceptanceFence(ctx, kanban.NewAcceptanceFence(next, testAgent))
	if detail.Version == next.Version {
		t.Fatal("reclaim should advance generation")
	}
	criterion2 := kanban.AcceptanceCriterion{ID: "stale", Assertion: "过时结果"}
	if err = e.core.PutAcceptanceCriterion(old, testAgent, card.ID, criterion2); err == nil {
		t.Fatal("过时 scope 不可新增验收项")
	}
	if _, err = e.core.StartTestRun(old, testAgent, start); err == nil {
		t.Fatal("过时 scope 不可开始测试")
	}
	in := kanban.FinishTestInput{CardID: card.ID, RunID: run.ID, ExitCode: new(0)}
	if _, err = e.core.FinishTestRun(old, testAgent, in); err == nil {
		t.Fatal("过时 scope 不可结束测试")
	}
	if _, err = e.core.FinishTestRun(fresh, testAgent, in); err == nil {
		t.Fatal("新 scope 不可结束旧领取的测试")
	}
	proof := kanban.AcceptanceEvidenceInput{Scope: scope, Outcome: "blocked"}
	if _, err = e.core.RecordAcceptanceEvidenceWithSource(old, testAgent, card.ID, []kanban.AcceptanceEvidenceInput{proof}, "阻塞"); err == nil {
		t.Fatal("过时 scope 不可写凭证")
	}
	second, err := e.core.StartTestRun(fresh, testAgent, start)
	if err != nil || second.ID == run.ID {
		t.Fatalf("同请求键的新领取必须使用新运行: %+v %v", second, err)
	}
	if _, err = e.core.FinishTestRun(fresh, testAgent, kanban.FinishTestInput{CardID: card.ID, RunID: second.ID, ExitCode: new(0)}); err != nil {
		t.Fatal(err)
	}
	proof.RunID, proof.Outcome = second.ID, "passed"
	if _, err = e.core.RecordAcceptanceEvidenceWithSource(fresh, testAgent, card.ID, []kanban.AcceptanceEvidenceInput{proof}, "实测配置加载成功"); err != nil {
		t.Fatal(err)
	}
	// Worker-authored progress is not external feedback, but a new human
	// instruction invalidates a still-active same-generation scope.
	if _, err = e.core.AddComment(ctx, testActor, card.ID, "请检查另一个配置"); err != nil {
		t.Fatal(err)
	}
	if err = e.core.PutAcceptanceCriterion(fresh, testAgent, card.ID, criterion2); err == nil {
		t.Fatal("已变更反馈的 scope 不可写")
	}
}

func TestAcceptanceApprovalRejectsExplicitCurrentFailure(t *testing.T) {
	ctx := t.Context()
	e := newCardEnv(t)
	team := e.setEngineers(t, []member{{Name: "developer", Kind: kanban.EngineerDev, Prompt: "开发"}, {Name: "reviewer", Kind: kanban.EngineerReview, Prompt: "测试"}})
	card := e.card(t, colDoing, "校验数值")
	if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{EngineerID: team[0].ID}); err != nil {
		t.Fatal(err)
	}
	criterion := kanban.AcceptanceCriterion{ID: "fixture", Assertion: "数值为 10"}
	if err := e.core.PutAcceptanceCriterion(ctx, testAgent, card.ID, criterion); err != nil {
		t.Fatal(err)
	}
	if err := e.core.PutAcceptanceCriterion(ctx, testAgent, card.ID, kanban.AcceptanceCriterion{ID: "optional", Assertion: "可选历史检查"}); err != nil {
		t.Fatal(err)
	}
	head, base := strings.Repeat("a", 40), strings.Repeat("b", 40)
	target := kanban.AcceptanceTarget{Revision: head, Environment: "isolated", Binary: "not-applicable", Parameters: "fixture"}
	scope := kanban.AcceptanceRunScope{CriterionID: criterion.ID, Assertion: criterion.Assertion, Target: target}
	proof := kanban.AcceptanceEvidenceInput{Scope: scope, Outcome: "blocked"}
	if _, err := e.core.RecordAcceptanceEvidenceWithSource(ctx, testAgent, card.ID, []kanban.AcceptanceEvidenceInput{proof}, "输入设备未准备"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.ReleaseCard(ctx, testAgent, card.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.MoveCard(ctx, testActor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colReview)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{EngineerID: team[1].ID}); err != nil {
		t.Fatal(err)
	}
	approve := func(revision string) error {
		detail, err := e.core.GetCardDetail(ctx, card.ID)
		if err != nil {
			return err
		}
		_, err = e.core.AddFencedReviewApproval(ctx, testAgent, card.ID, "实测确认\nSlate review: "+base[:6]+".."+revision[:6], detail.Version, detail.ClaimEngineerID, kanban.DispatchFeedbackDigest(detail.Comments, testAgent.Name), base, revision, false)
		return err
	}
	if err := approve(head); err == nil {
		t.Fatal("当前精确版本的研发阻塞不可直接批准")
	}
	if err := approve(strings.Repeat("c", 40)); err != nil {
		t.Fatalf("其他版本的历史阻塞不得一概禁止: %v", err)
	}
	run, err := e.core.StartTestRun(ctx, testAgent, kanban.StartTestInput{CardID: card.ID, RequestID: "review", Revision: head, Environment: target.Environment, Scope: "fixture", Command: "unit", Acceptance: &scope})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.core.FinishTestRun(ctx, testAgent, kanban.FinishTestInput{CardID: card.ID, RunID: run.ID, ExitCode: new(0)}); err != nil {
		t.Fatal(err)
	}
	proof.Outcome, proof.RunID = "passed", run.ID
	if _, err = e.core.RecordAcceptanceEvidenceWithSource(ctx, testAgent, card.ID, []kanban.AcceptanceEvidenceInput{proof}, "独立复核数值为10"); err != nil {
		t.Fatal(err)
	}
	if err = approve(head); err != nil {
		t.Fatalf("独立审查同条件通过应消除研发阻塞，未知可选项不应成为全新门禁: %v", err)
	}
	proof.Outcome, proof.RunID = "blocked", ""
	if _, err = e.core.RecordAcceptanceEvidenceWithSource(ctx, testAgent, card.ID, []kanban.AcceptanceEvidenceInput{proof}, "环境现已停止，不能确认"); err != nil {
		t.Fatal(err)
	}
	if err = approve(head); err == nil {
		t.Fatal("审查当前阻塞不得批准")
	}
}
