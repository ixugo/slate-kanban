package kanban_test

import (
	"slate-kanban/internal/core/kanban"
	"strings"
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

func TestDeliveryScopePreflightRetainsAtomicGuard(t *testing.T) {
	ctx := t.Context()
	e := newCardEnv(t)
	target := e.card(t, colDone, "Related")
	c := e.card(t, colDoing, "Fixture")
	detail, err := e.core.GetCardDetail(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	scope := &kanban.DeliveryScope{Kind: "full", Verifies: []int64{target.ID}}
	if err = e.core.ValidateDeliveryScopeLinks(ctx, detail, scope); err != nil {
		t.Fatal(err)
	}
	// Target archived between receipt validation and the authoritative write.
	if _, err = e.core.ArchiveCard(ctx, testActor, target.ID); err != nil {
		t.Fatal(err)
	}
	if err = e.core.ValidateDeliveryScopeLinks(ctx, detail, scope); err == nil || !strings.Contains(err.Error(), "delivery_scope.verifies[0]") {
		t.Fatalf("archive not rejected: %v", err)
	}
	if _, err = e.core.FinishCard(ctx, testActor, c.ID, kanban.FinishCardInput{Summary: "Fixture", DeliveryScope: scope}); err == nil || !strings.Contains(err.Error(), "delivery_scope.verifies[0]") {
		t.Fatalf("atomic guard bypass: %v", err)
	}
	latest, err := e.core.GetCardDetail(ctx, c.ID)
	if err != nil || latest.ColumnID != detail.ColumnID || latest.DeliveryScope != nil || len(latest.Comments) != 0 {
		t.Fatalf("failed transaction wrote state: %v %v", latest, err)
	}
}
