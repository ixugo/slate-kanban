package kanban_test

import (
	"fmt"
	"slate-kanban/internal/core/kanban"
	"testing"
)

// TestDecisionGate 在真实交接事务中确认跨卡、越权、漏答和伪造文本都不能跳过决策。
func TestDecisionGate(t *testing.T) {
	ctx := t.Context()
	e := newClaimEnv(t)
	c := e.card(t, colDoing, "决策")
	other := e.card(t, colDoing, "其他")
	source, err := e.core.AddComment(ctx, testActor, c.ID, "保留默认值")
	if err != nil {
		t.Fatal(err)
	}
	act := kanban.DecisionAction{Action: "confirm", Ref: source.Comment.ID}
	if _, err = e.core.Decide(ctx, testActor, other.ID, "同步帮助", act); err == nil {
		t.Fatal("允许跨卡")
	}
	if _, err = e.core.ClaimCard(ctx, testAgent, c.ID, kanban.ClaimCardInput{}); err != nil {
		t.Fatal(err)
	}
	if _, err = e.core.Decide(ctx, testAgent, c.ID, "同步帮助", act); err == nil {
		t.Fatal("允许研发伪造确认")
	}
	decision, err := e.core.Decide(ctx, testActor, c.ID, "同步帮助", act)
	if err != nil {
		t.Fatal(err)
	}
	id := decision.Comment.ID
	if err = e.core.DeleteComment(ctx, testActor, source.Comment.ID); err == nil {
		t.Fatal("允许删除依据")
	}
	if _, err = e.core.Decide(ctx, testAgent, c.ID, "不做", kanban.DecisionAction{Action: "revoke", Ref: id}); err == nil {
		t.Fatal("允许撤销")
	}
	line := fmt.Sprintf("Slate decision: D-%d 文档已更新，复测通过", id)
	for _, s := range []string{"完成", "~~~\n" + line + "\n~~~", line + "\n" + line} {
		if _, err = e.core.FinishCard(ctx, testAgent, c.ID, kanban.FinishCardInput{Summary: s}); err == nil {
			t.Fatal("错误通过", s)
		}
	}
	if _, err = e.core.MoveCard(ctx, testAgent, c.ID, kanban.MoveCardInput{ColumnID: e.col(colReview)}); err == nil {
		t.Fatal("直接移列绕过")
	}
	if _, err = e.core.FinishCard(ctx, testAgent, c.ID, kanban.FinishCardInput{Summary: line}); err != nil {
		t.Fatal(err)
	}
	if _, err = e.core.Decide(ctx, testActor, c.ID, "撤销", kanban.DecisionAction{Action: "revoke", Ref: id}); err == nil {
		t.Fatal("已完成不可覆盖")
	}
}
