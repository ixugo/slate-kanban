package kanban_test

import (
	"errors"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestAcceptanceDescriptionPreparesStableCriteriaAndPreservesStructured(t *testing.T) {
	e := newCardEnv(t)
	ctx := t.Context()
	desc := "## 开发步骤\n- 不是验收断言\n## 验收标准\n- [ ] 登录后显示列表\n1. 权限不足拒绝读取\n\x60\x60\x60md\n- 示例不能成为断言\n\x60\x60\x60\n## 其他\n- 无关说明"
	card, err := e.core.CreateCard(ctx, testActor, e.board.ID, kanban.CreateCardInput{Title: "自动验收", Description: desc, ColumnID: e.col(colDoing)})
	if err != nil {
		t.Fatal(err)
	}
	first, err := e.core.GetAcceptanceMatrix(ctx, card.ID, nil)
	if err != nil || len(first.Items) != 2 {
		t.Fatalf("创建时即准备矩阵：%+v %v", first, err)
	}
	ids := map[string]string{}
	for _, item := range first.Items {
		ids[item.Assertion] = item.ID
		if item.Development.State != "unknown" || item.Review.State != "unknown" || !strings.HasPrefix(item.ID, "ac-") {
			t.Fatalf("没有实际证据，必须保持未知：%+v", item)
		}
	}
	if len(ids["登录后显示列表"]) == 0 || len(ids["权限不足拒绝读取"]) == 0 {
		t.Fatalf("不应从开发步骤或代码围栏推断断言: %v", ids)
	}
	manual := kanban.AcceptanceCriterion{ID: "existing", Assertion: "结构化断言仍保留"}
	if err := e.core.PutAcceptanceCriterion(ctx, testActor, card.ID, manual); err != nil {
		t.Fatal(err)
	}
	reordered := "## 验收标准\n1. 权限不足拒绝读取\n- 登录后显示列表\n## 方案\n- 保留独立断言"
	if _, err := e.core.UpdateCard(ctx, testActor, card.ID, kanban.UpdateCardInput{Description: &reordered}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{}); err != nil {
			t.Fatal(err)
		}
	}
	second, err := e.core.GetAcceptanceMatrix(ctx, card.ID, nil)
	if err != nil || len(second.Items) != 3 {
		t.Fatalf("重排/重复领取幂等：%+v %v", second, err)
	}
	for _, item := range second.Items {
		if old, ok := ids[item.Assertion]; ok && old != item.ID {
			t.Fatalf("编号因顺序变化而更新：%+v", item)
		}
	}
	comments, err := e.db.Comment().ListByCard(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	hidden := 0
	for _, comment := range comments {
		if strings.Contains(comment.Ext, "description_criterion") {
			hidden++
		}
	}
	if hidden != 2 {
		t.Fatalf("重复领取/重排产生了额外机器流水：%d", hidden)
	}
}

func TestAcceptanceDescriptionClaimPreparesLegacyAndUpdateInvalidatesOnlyChanged(t *testing.T) {
	e := newCardEnv(t)
	ctx := t.Context()
	card := e.card(t, colDoing, "既有老卡")
	// Simulate a card imported before deterministic initialization existed.
	card.Description = "## 验收标准\n- A 必须通过\n- B 必须通过"
	if err := e.db.Card().Save(ctx, card); err != nil {
		t.Fatal(err)
	}
	claim, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{})
	if err != nil {
		t.Fatal(err)
	}
	m, err := e.core.GetAcceptanceMatrix(ctx, card.ID, nil)
	if err != nil || len(m.Items) != 2 {
		t.Fatalf("既有卡领取前初始化：%+v %v", m, err)
	}
	target := kanban.AcceptanceTarget{Revision: strings.Repeat("a", 40), Environment: "isolated", Binary: "not-applicable", Parameters: "fixture"}
	fenced := kanban.WithAcceptanceFence(ctx, kanban.NewAcceptanceFence(claim, testAgent))
	var runs []kanban.AcceptanceBatchStart
	for i, item := range m.Items {
		scope := kanban.AcceptanceRunScope{CriterionID: item.ID, Assertion: item.Assertion, Target: target}
		runs = append(runs, kanban.AcceptanceBatchStart{RequestID: string(rune('a' + i)), Command: "suite", Scope: "fixture", Acceptance: scope})
	}
	started, err := e.core.StartAcceptanceBatch(fenced, testAgent, kanban.StartAcceptanceBatchInput{CardID: card.ID, Runs: runs})
	if err != nil {
		t.Fatal(err)
	}
	var done []kanban.AcceptanceBatchFinish
	for i, run := range started {
		done = append(done, kanban.AcceptanceBatchFinish{RunID: run.RunID, Scope: runs[i].Acceptance, Outcome: "passed", ExitCode: new(0)})
	}
	if _, err := e.core.FinishAcceptanceBatch(fenced, testAgent, kanban.FinishAcceptanceBatchInput{CardID: card.ID, Runs: done, SourceBody: "同一实际测试组的两个独立断言均通过"}); err != nil {
		t.Fatal(err)
	}
	changed := "## 验收标准\n- A 必须通过\n- B 改为必须有新字段"
	if _, err := e.core.UpdateCard(ctx, testAgent, card.ID, kanban.UpdateCardInput{Description: &changed}); !errors.Is(err, kanban.ErrHumanOnly) {
		t.Fatalf("agent 不得通过改描述删除旧断言：%v", err)
	}
	if _, err := e.core.ReleaseCard(ctx, testAgent, card.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.UpdateCard(ctx, testActor, card.ID, kanban.UpdateCardInput{Description: &changed}); err != nil {
		t.Fatal(err)
	}
	m, err = e.core.GetAcceptanceMatrix(ctx, card.ID, &target)
	if err != nil || len(m.Items) != 2 || len(m.History) != 2 {
		t.Fatalf("旧证据历史必须保留，新矩阵只保留有效定义：%+v %v", m, err)
	}
	for _, item := range m.Items {
		if item.Assertion == "A 必须通过" && item.Development.State != "valid" {
			t.Fatalf("未变化断言的同条件凭证有效：%+v", item)
		}
		if item.Assertion == "B 改为必须有新字段" && item.Development.State != "unknown" {
			t.Fatalf("修改断言未经实测必须未知：%+v", item)
		}
		if item.Review.State != "unknown" {
			t.Fatalf("独立审查不得继承研发结果：%+v", item)
		}
	}
	if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{}); err != nil {
		t.Fatal(err)
	}
	if err := e.core.PutAcceptanceCriterion(ctx, testAgent, card.ID, kanban.AcceptanceCriterion{ID: runs[1].Acceptance.CriterionID, Assertion: runs[1].Acceptance.Assertion}); err == nil {
		t.Fatal("已移除确定性编号不得被 Agent 重新注册")
	}
}

func TestAcceptanceOldStartRegistersMissingAssertion(t *testing.T) {
	e := newCardEnv(t)
	ctx := t.Context()
	card := e.card(t, colDoing, "旧工具兼容")
	if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{}); err != nil {
		t.Fatal(err)
	}
	target := kanban.AcceptanceTarget{Revision: strings.Repeat("a", 40), Environment: "isolated", Binary: "not-applicable", Parameters: "fixture"}
	scope := kanban.AcceptanceRunScope{CriterionID: "new-assertion", Assertion: "运行验证实际结果", Target: target}
	run, err := e.core.StartTestRun(ctx, testAgent, kanban.StartTestInput{CardID: card.ID, Revision: target.Revision, Environment: target.Environment, Command: "unit", Scope: "fixture", RequestID: "new-run", Acceptance: &scope})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.FinishAcceptanceBatch(ctx, testAgent, kanban.FinishAcceptanceBatchInput{CardID: card.ID, SourceBody: "实际测试退出零", Runs: []kanban.AcceptanceBatchFinish{{RunID: run.ID, Scope: scope, ExitCode: new(0), Outcome: "passed"}}}); err != nil {
		t.Fatal(err)
	}
	m, err := e.core.GetAcceptanceMatrix(ctx, card.ID, &target)
	if err != nil || len(m.Items) != 1 || m.Items[0].Development.State != "valid" {
		t.Fatalf("旧工具启动后不应因漏登记而拒绝真实证据：%+v %v", m, err)
	}
}

func TestAcceptanceDescriptionCapacityDoesNotRetireReorderedItems(t *testing.T) {
	e := newCardEnv(t)
	ctx := t.Context()
	var bullets []string
	for i := range 33 {
		bullets = append(bullets, "- 断言 "+string(rune('A'+i)))
	}
	desc := "## 验收标准\n" + strings.Join(bullets, "\n") + "\n- " + strings.Repeat("长", 241)
	card, err := e.core.CreateCard(ctx, testActor, e.board.ID, kanban.CreateCardInput{Title: "矩阵容量", Description: desc, ColumnID: e.col(colDoing)})
	if err != nil {
		t.Fatal(err)
	}
	before, err := e.core.GetAcceptanceMatrix(ctx, card.ID, nil)
	if err != nil || len(before.Items) != 32 || before.UnpreparedDescriptionItems != 2 {
		t.Fatal(before, err)
	}
	reordered := "## 验收标准\n" + bullets[32] + "\n" + strings.Join(bullets[:32], "\n") + "\n- " + strings.Repeat("长", 241)
	if _, err = e.core.UpdateCard(ctx, testActor, card.ID, kanban.UpdateCardInput{Description: &reordered}); err != nil {
		t.Fatal(err)
	}
	after, err := e.core.GetAcceptanceMatrix(ctx, card.ID, nil)
	if err != nil || len(after.Items) != 32 || after.UnpreparedDescriptionItems != 2 {
		t.Fatal(after, err)
	}
	for i, item := range before.Items {
		if after.Items[i].ID != item.ID {
			t.Fatalf("容量边界重排不能淘汰已有断言 %s", item.ID)
		}
	}
}
