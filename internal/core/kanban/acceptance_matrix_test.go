package kanban_test

import (
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestAcceptanceMatrixDurableIndependentProof(t *testing.T) {
	ctx := t.Context()
	e := newCardEnv(t)
	team := e.setEngineers(t, []member{{Name: "developer", Kind: kanban.EngineerDev, Prompt: "开发"}, {Name: "reviewer", Kind: kanban.EngineerReview, Prompt: "测试"}})
	card := e.card(t, colDoing, "验收矩阵")
	actor := testAgent
	if _, err := e.core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: team[0].ID}); err != nil {
		t.Fatal(err)
	}
	criterion := kanban.AcceptanceCriterion{ID: "fps", Assertion: "1000路推流保持帧率"}
	target := kanban.AcceptanceTarget{Revision: strings.Repeat("a", 40), Environment: "isolated", Binary: "sha256-123", Parameters: "1000-channels"}
	scope := kanban.AcceptanceRunScope{CriterionID: criterion.ID, Assertion: criterion.Assertion, Target: target}
	if err := e.core.PutAcceptanceCriterion(ctx, actor, card.ID, criterion); err != nil {
		t.Fatal(err)
	}
	if err := e.core.PutAcceptanceCriterion(ctx, actor, card.ID, criterion); err != nil {
		t.Fatal(err)
	}
	start := kanban.StartTestInput{CardID: card.ID, RequestID: "fps", Revision: target.Revision, Environment: target.Environment, Command: "benchmark", Scope: "fps", Acceptance: &scope}
	run, err := e.core.StartTestRun(ctx, actor, start)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.core.FinishTestRun(ctx, actor, kanban.FinishTestInput{CardID: card.ID, RunID: run.ID, ExitCode: new(0)}); err != nil {
		t.Fatal(err)
	}
	source, err := e.core.AddComment(ctx, actor, card.ID, "测得 1000 路，输入输出帧率满足断言")
	if err != nil {
		t.Fatal(err)
	}
	in := kanban.AcceptanceEvidenceInput{CardID: card.ID, Scope: scope, Outcome: "passed", RunID: run.ID, SourceCommentID: source.ID}
	proof, err := e.core.RecordAcceptanceEvidence(ctx, actor, in)
	if err != nil {
		t.Fatal(err)
	}
	duplicate, err := e.core.RecordAcceptanceEvidence(ctx, actor, in)
	if err != nil || duplicate.CommentID != proof.CommentID {
		t.Fatalf("重复回执没有幂等: %+v %v", duplicate, err)
	}
	// Restart a new core over the same test database and verify durable status.
	core := kanban.NewCore(e.db)
	report, err := core.GetAcceptanceMatrix(ctx, card.ID, &target)
	if err != nil || len(report.Items) != 1 || len(report.History) != 1 || report.Items[0].Development.State != "valid" || report.Items[0].Review.State != "unknown" {
		t.Fatalf("研发凭证不应替代独立审查: %+v %v", report, err)
	}
	changed := target
	changed.Binary = "different-binary"
	report, err = core.GetAcceptanceMatrix(ctx, card.ID, &changed)
	if err != nil || report.Items[0].Development.State != "invalid" {
		t.Fatalf("不同制品不得复用: %+v %v", report, err)
	}
	report, err = core.GetAcceptanceMatrix(ctx, card.ID, nil)
	if err != nil || report.Items[0].Development.State != "unknown" {
		t.Fatalf("无当前条件不得复用: %+v %v", report, err)
	}
	// Simulate reviewer claiming the next stage; the same agent token may
	// represent separate engineer seats, so identity must use the engineer ID.
	if _, err := core.ReleaseCard(ctx, actor, card.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := core.MoveCard(ctx, testActor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colReview)}); err != nil {
		t.Fatal(err)
	}
	if _, err := core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: team[1].ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := core.RecordAcceptanceEvidence(ctx, actor, in); err == nil {
		t.Fatal("研发运行不能冒充审查")
	}
	start.RequestID = "review"
	reviewRun, err := core.StartTestRun(ctx, actor, start)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.FinishTestRun(ctx, actor, kanban.FinishTestInput{CardID: card.ID, RunID: reviewRun.ID, ExitCode: new(0)}); err != nil {
		t.Fatal(err)
	}
	reviewSource, err := core.AddComment(ctx, actor, card.ID, "审查独立复测1000路，输入输出帧率满足断言")
	if err != nil {
		t.Fatal(err)
	}
	in.RunID, in.SourceCommentID = reviewRun.ID, reviewSource.ID
	if _, err = core.RecordAcceptanceEvidence(ctx, actor, in); err != nil {
		t.Fatal(err)
	}
	report, err = core.GetAcceptanceMatrix(ctx, card.ID, &target)
	if err != nil || report.Items[0].Development.State != "valid" || report.Items[0].Review.State != "valid" {
		t.Fatalf("双角色证据错误: %+v %v", report, err)
	}
	if err = core.DeleteComment(ctx, testActor, reviewSource.ID); err != nil {
		t.Fatal(err)
	}
	report, err = core.GetAcceptanceMatrix(ctx, card.ID, &target)
	if err != nil || report.Items[0].Review.State != "unknown" {
		t.Fatalf("原证据删除后不能继续判 valid: %+v %v", report, err)
	}
}

func TestAcceptanceMatrixRejectsUnprovedPass(t *testing.T) {
	ctx := t.Context()
	e := newCardEnv(t)
	card := e.card(t, colDoing, "断言")
	if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{}); err != nil {
		t.Fatal(err)
	}
	criterion := kanban.AcceptanceCriterion{ID: "one", Assertion: "只接受已存在的真实断言"}
	if err := e.core.PutAcceptanceCriterion(ctx, testAgent, card.ID, criterion); err != nil {
		t.Fatal(err)
	}
	target := kanban.AcceptanceTarget{Revision: strings.Repeat("a", 40), Environment: "local", Binary: "not-applicable", Parameters: "none"}
	scope := kanban.AcceptanceRunScope{CriterionID: criterion.ID, Assertion: criterion.Assertion, Target: target}
	start := kanban.StartTestInput{CardID: card.ID, RequestID: "one", Revision: target.Revision, Environment: target.Environment, Command: "unit", Scope: "all"}
	run, err := e.core.StartTestRun(ctx, testAgent, start)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.core.FinishTestRun(ctx, testAgent, kanban.FinishTestInput{CardID: card.ID, RunID: run.ID, ExitCode: new(0)}); err != nil {
		t.Fatal(err)
	}
	source, err := e.core.AddComment(ctx, testAgent, card.ID, "源观察")
	if err != nil {
		t.Fatal(err)
	}
	in := kanban.AcceptanceEvidenceInput{CardID: card.ID, Scope: scope, Outcome: "passed", RunID: run.ID, SourceCommentID: source.ID}
	if _, err = e.core.RecordAcceptanceEvidence(ctx, testAgent, in); err == nil {
		t.Fatal("退出码为零但未绑定验收条件，不得判通过")
	}
	in.RunID = ""
	in.Outcome = "blocked"
	if _, err = e.core.RecordAcceptanceEvidence(ctx, testAgent, in); err != nil {
		t.Fatal(err)
	}
	m, err := e.core.GetAcceptanceMatrix(ctx, card.ID, &target)
	if err != nil || len(m.History) != 1 || m.Items[0].Development.State != "blocked" {
		t.Fatalf("阻塞状态不正确: %+v %v", m, err)
	}
}

func TestAcceptanceMatrixBatchRollback(t *testing.T) {
	ctx := t.Context()
	e := newCardEnv(t)
	card := e.card(t, colDoing, "批量验收")
	if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{}); err != nil {
		t.Fatal(err)
	}
	criterion := kanban.AcceptanceCriterion{ID: "fixture", Assertion: "配置完整"}
	if err := e.core.PutAcceptanceCriterion(ctx, testAgent, card.ID, criterion); err != nil {
		t.Fatal(err)
	}
	target := kanban.AcceptanceTarget{Revision: strings.Repeat("a", 40), Environment: "test", Binary: "not-applicable", Parameters: "fixture-v1"}
	scope := kanban.AcceptanceRunScope{CriterionID: criterion.ID, Assertion: criterion.Assertion, Target: target}
	source, err := e.core.AddComment(ctx, testAgent, card.ID, "配置缺失，不能验证")
	if err != nil {
		t.Fatal(err)
	}
	valid := kanban.AcceptanceEvidenceInput{Scope: scope, Outcome: "blocked", SourceCommentID: source.ID}
	invalid := valid
	invalid.Outcome = "passed"
	if _, err = e.core.RecordAcceptanceEvidenceBatch(ctx, testAgent, card.ID, []kanban.AcceptanceEvidenceInput{valid, invalid}); err == nil {
		t.Fatal("批量部分不合法，必须失败")
	}
	matrix, err := e.core.GetAcceptanceMatrix(ctx, card.ID, &target)
	if err != nil || len(matrix.History) != 0 || matrix.Items[0].Development.State != "unknown" {
		t.Fatalf("部分失败必须整体回滚: %+v %v", matrix, err)
	}
	// A failed request which supplies the source inline must not leave even
	// the generated source comment behind.
	before, err := e.core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	valid.SourceCommentID, invalid.SourceCommentID = 0, 0
	if _, err = e.core.RecordAcceptanceEvidenceWithSource(ctx, testAgent, card.ID, []kanban.AcceptanceEvidenceInput{valid, invalid}, "配置不存在"); err == nil {
		t.Fatal("错误批次不允许写证据来源")
	}
	after, err := e.core.GetCardDetail(ctx, card.ID)
	if err != nil || len(after.Comments) != len(before.Comments) {
		t.Fatalf("证据评论未回滚: %+v %v", after, err)
	}
	results, err := e.core.RecordAcceptanceEvidenceWithSource(ctx, testAgent, card.ID, []kanban.AcceptanceEvidenceInput{valid, valid}, "配置不存在")
	if err != nil || len(results) != 2 || results[0].CommentID != results[1].CommentID {
		t.Fatalf("批量幂等错误: %+v %v", results, err)
	}
	retry, err := e.core.RecordAcceptanceEvidenceWithSource(ctx, testAgent, card.ID, []kanban.AcceptanceEvidenceInput{valid, valid}, "配置不存在")
	if err != nil || retry[0].CommentID != results[0].CommentID || retry[0].SourceCommentID != results[0].SourceCommentID {
		t.Fatalf("整个请求必须幂等: %+v %v", retry, err)
	}
}
