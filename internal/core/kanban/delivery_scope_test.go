package kanban_test

import (
	"slate-kanban/internal/core/kanban"
	"testing"
)

// TestDeliveryScopeReopen 验证范围不改变依赖，重开清除旧结论，删除原卡后不留悬空关系。
func TestDeliveryScopeReopen(t *testing.T) {
	ctx := t.Context()
	e := newCardEnv(t)
	origin := e.card(t, colTodo, "原任务")
	c := e.card(t, colReview, "后续")
	scope := &kanban.DeliveryScope{Kind: "limited", FollowUpOf: []int64{origin.ID}, Unverified: []kanban.OpenCheck{{Item: "离线", Owner: "客户端"}}}
	d, err := e.core.FinishCard(ctx, testActor, c.ID, kanban.FinishCardInput{Summary: "交付", DeliveryScope: scope})
	if err != nil || !d.Done || d.Waiting || d.DeliveryScope == nil {
		t.Fatal(err, d)
	}
	if _, err := e.core.MoveCard(ctx, testActor, c.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing)}); err != nil {
		t.Fatal(err)
	}
	s := e.stored(t, c.ID).DeliveryScope
	if s == nil || s.Kind != "" || len(s.Unverified) != 0 || len(s.FollowUpOf) != 1 {
		t.Fatal(s)
	}
	if err := e.core.DeleteCard(ctx, testActor, origin.ID); err != nil {
		t.Fatal(err)
	}
	if s = e.stored(t, c.ID).DeliveryScope; s != nil && len(s.FollowUpOf) > 0 {
		t.Fatal(s)
	}
}
