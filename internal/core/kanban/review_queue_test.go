package kanban_test

import (
	"slate-kanban/internal/core/kanban"
	"testing"
	"time"
)

// TestReviewQueue 验证重排不刷新年龄，退回再交审重新计时，恢复领取不改变历史顺序。
func TestReviewQueue(t *testing.T) {
	now := claimNow
	e := newCardEnv(t, kanban.WithClock(func() time.Time { return now }))
	a := e.card(t, colReview, "first")
	now = now.Add(time.Minute)
	b := e.card(t, colReview, "second")
	// 在列首重排或重新入列。
	move := func(id int64, col int) {
		t.Helper()
		if _, err := e.core.MoveCard(t.Context(), testActor, id, kanban.MoveCardInput{ColumnID: e.col(col), Top: true}); err != nil {
			t.Fatal(err)
		}
	}
	move(b.ID, colReview)
	// 读取后释放，下一步仍能检查同一组任务。
	next := func(fresh bool, want int64) {
		t.Helper()
		c, err := e.core.NextCard(t.Context(), testAgent, e.board.ID, kanban.NextCardInput{ColumnID: e.col(colReview), FreshOnly: fresh})
		if err != nil || c == nil || c.ID != want {
			t.Fatalf("want %d got %v %v", want, c, err)
		}
		if _, err := e.core.ReleaseCard(t.Context(), testAgent, c.ID); err != nil {
			t.Fatal(err)
		}
	}
	next(false, b.ID)
	next(true, a.ID)
	now = now.Add(time.Minute)
	move(a.ID, colDoing)
	move(a.ID, colReview)
	next(true, b.ID)
	e.holdUntil(t, b.ID, "other", now.Add(time.Hour))
	next(true, a.ID)
	if e.stored(t, a.ID).ColumnEnteredMS != now.UnixMilli() {
		t.Fatal("重入时间没有持久化")
	}
}
