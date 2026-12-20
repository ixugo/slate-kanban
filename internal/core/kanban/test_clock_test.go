package kanban_test

import (
	"strings"
	"sync"
	"testing"

	"slate-kanban/internal/core/kanban"
)

// TestClockRecovery 并发重试只计一次，重启后不能把待确认状态当作仍在运行或已成功。
func TestClockRecovery(t *testing.T) {
	e := newCardEnv(t)
	c := e.card(t, colDoing, "测试计时")
	actor := kanban.Actor{Name: "agent", Kind: kanban.ActorAgent}
	ctx := t.Context()
	if _, err := e.core.ClaimCard(ctx, actor, c.ID, kanban.ClaimCardInput{}); err != nil {
		t.Fatal(err)
	}
	in := kanban.StartTestInput{CardID: c.ID, RequestID: "one", Revision: strings.Repeat("b", 40), Command: "unit", Scope: "all", Environment: "local"}
	var wg sync.WaitGroup
	for range 6 {
		// 同一请求从多个客户端同时重试，必须共用运行编号。
		wg.Go(func() {
			if _, err := e.core.StartTestRun(ctx, actor, in); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	report, err := e.core.CardTestRuns(ctx, c.ID)
	if err != nil || len(report.Runs) != 1 || report.Runs[0].State != "running" {
		t.Fatal(report, err)
	}
	next := kanban.NewCore(e.db)
	restored, err := next.CardTestRuns(ctx, c.ID)
	if err != nil || restored.Runs[0].State != "unknown" {
		t.Fatal(restored, err)
	}
	end := kanban.FinishTestInput{CardID: c.ID, RunID: report.Runs[0].ID, Interrupted: true}
	if r, err := next.FinishTestRun(ctx, actor, end); err != nil || r.State != "interrupted" {
		t.Fatal(r, err)
	}
	if err := next.DeleteCard(ctx, testActor, c.ID); err != nil {
		t.Fatal(err)
	}
	if rows, err := e.db.TimedTest().ListByCard(ctx, c.ID); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}
