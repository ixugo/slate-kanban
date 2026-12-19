package desktop

import (
	"context"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

// TestDesktopTestRuns 验证桌面宿主通过正式交付回执写入统计，同时保留已有的恢复标记。
func TestDesktopTestRuns(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "回归统计", ColumnID: flow.todo})
	if err != nil {
		t.Fatal(err)
	}
	sha, err := gitOutput(ctx, board.ProjectPath, "rev-parse", "main")
	if err != nil {
		t.Fatal(err)
	}
	run := dispatchRun{core: core, sessions: t.TempDir(), text: func() desktopText { return desktopTexts["zh-CN"] }}
	run.host = func(_ context.Context, _ dispatchProfile, _, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if readOnly {
			return dispatchReply{Outcome: "plan", Summary: "测试"}, nil
		}
		if !strings.Contains(prompt, "Slate test:") {
			t.Fatal("正式提示未提供协议")
		}
		return dispatchReply{Outcome: "reported", Summary: "Slate test: a " + sha + " arm test package 100 110 passed 0 normal evidence", Items: "- [x] 输出验证结果"}, nil
	}
	job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, job, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	if lastDesktopMarker(got) != completedDevelopment || !strings.Contains(lastDesktopComment(got), "test 10s") {
		t.Fatal(got)
	}
	report, err := core.CardTestRuns(ctx, card.ID)
	if err != nil || len(report.Runs) != 1 || report.Runs[0].Revision != sha {
		t.Fatal(report, err)
	}
}
