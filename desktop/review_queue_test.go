package desktop

import (
	"slate-kanban/internal/core/kanban"
	"testing"
)

// TestReviewPrecheck 实际创建分支，只有引用变化才重算，不写分支或接管卡片。
func TestReviewPrecheck(t *testing.T) {
	core, human, b, flow := setupMergeTest(t)
	c, dir := newMergeTestCard(t, core, human, b, flow)
	mergeTestCommit(t, dir, "field", "one")
	cache := reviewCache{}
	batch := map[string][]kanban.Card{b.ProjectPath: {*c}}
	cache = cache.scan(t.Context(), batch)
	first := cache[c.ID]
	if first == nil || first.State != "clean" {
		t.Fatal(first)
	}
	if cache.scan(t.Context(), batch)[c.ID] != first {
		t.Fatal("引用未变却再次预检")
	}
	tip := mergeTestCommit(t, b.ProjectPath, "field", "two")
	next := cache.scan(t.Context(), batch)[c.ID]
	if next == nil || next.State != "conflict" || next.Target != tip || len(next.Shared) != 1 {
		t.Fatal(next)
	}
	if mergeTestGit(t, b.ProjectPath, "rev-parse", "HEAD") != tip {
		t.Fatal("修改了目标")
	}
}

// TestReviewAge 验证等待时间优先于插队位置，但不能覆盖人工优先级。
func TestReviewAge(t *testing.T) {
	f := dispatchFlow{review: 3}
	a := &kanban.CardView{Card: &kanban.Card{ColumnID: 3, ColumnEnteredMS: 1, Position: 99}}
	b := &kanban.CardView{Card: &kanban.Card{ColumnID: 3, ColumnEnteredMS: 2}}
	if compareDispatchCards(a, f, b, f) >= 0 {
		t.Fatal("新任务插队")
	}
	b.Priority = 1
	if compareDispatchCards(a, f, b, f) <= 0 {
		t.Fatal("未尊重优先级")
	}
}

// TestReviewQueueStatus 从真实 Git 预检走到看板状态，检查有效租约、其他项目和失效分支不会显示本次风险。
func TestReviewQueueStatus(t *testing.T) {
	core, human, b, flow := setupMergeTest(t)
	c, dir := newMergeTestCard(t, core, human, b, flow)
	mergeTestCommit(t, dir, "a", "task")
	mergeTestCommit(t, b.ProjectPath, "a", "upstream")
	snap, err := core.BoardSnapshot(t.Context(), b.ID)
	if err != nil {
		t.Fatal(err)
	}
	s := dispatchSchedule{boards: []dispatchBoard{{snapshot: snap, flow: flow}}, flows: map[int64]dispatchFlow{b.ID: flow}, snapshots: map[int64]*kanban.Snapshot{b.ID: snap}}
	s.reviewRisks = reviewCache{}.scan(t.Context(), s.reviewBatch())
	run := dispatchRun{core: core}
	run.reportDispatch(&s)
	report, err := core.DispatchStatus(t.Context(), b.ID)
	if err != nil || len(report.Queue) != 1 || report.Queue[0].Risk == nil || report.Queue[0].Risk.State != "conflict" || report.Queue[0].WaitSeconds == nil {
		t.Fatal(report, err)
	}
	v := snap.Cards[0]
	v.Branch += "-missing"
	cache := s.reviewRisks.scan(t.Context(), s.reviewBatch())
	if cache[c.ID].State != "unknown" {
		t.Fatal("丢失的分支不能沿用旧结论")
	}
	v.ClaimActive = true
	if len(s.reviewBatch()) != 0 {
		t.Fatal("已领取的卡不应参与")
	}
	v.ClaimActive = false
	v.BoardID++
	if len(s.reviewBatch()) != 0 {
		t.Fatal("混入其他看板")
	}
}
