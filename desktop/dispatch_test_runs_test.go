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
		return dispatchReply{Outcome: "reported", Summary: "Slate test: a " + sha + " arm test package 100 110 passed 0 normal evidence\nSlate scope: {\"kind\":\"prototype\"}", Items: "- [x] 输出验证结果"}, nil
	}
	job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, job, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.DeliveryScope == nil || got.DeliveryScope.Kind != "prototype" || strings.Contains(lastDesktopComment(got), "Slate scope:") {
		t.Fatal("交付范围未正确保存")
	}
	if lastDesktopMarker(got) != completedDevelopment || !strings.Contains(lastDesktopComment(got), "test 10s") {
		t.Fatal(got)
	}
	report, err := core.CardTestRuns(ctx, card.ID)
	if err != nil || len(report.Runs) != 1 || report.Runs[0].Revision != sha {
		t.Fatal(report, err)
	}
}

// TestSplitScope 忽略正文中的示例，只接受真正末行的有效范围。
func TestSplitScope(t *testing.T) {
	example := "说明\r\n~~~\r\nSlate scope: demo\r\n~~~"
	body, scope, err := kanban.SplitDeliveryScope(example + "\r\nSlate scope: {\"kind\":\"full\"}\r\n")
	if err != nil || scope == nil || scope.Kind != "full" || body != example {
		t.Fatal(body, scope, err)
	}
	for _, input := range []string{example, "正文\nSlate scope: demo\n后文", "正文\n~~~\nSlate scope: demo"} {
		got, s, e := kanban.SplitDeliveryScope(input)
		if got != input || s != nil || e != nil {
			t.Fatal(got, s, e)
		}
	}
	if _, _, err := kanban.SplitDeliveryScope("正文\nSlate scope: invalid"); err == nil {
		t.Fatal("未拒绝非法范围")
	}
}

// TestScopeProtocol 验证新派发缺少范围时拒绝交审，旧回执和非交付状态仍可读取。
func TestScopeProtocol(t *testing.T) {
	for _, outcome := range []string{outcomeReady, outcomeReported} {
		reply := dispatchReply{Outcome: outcome, Summary: "成果"}
		if checkHostScope(reply, true) == nil || checkHostScope(reply, false) != nil {
			t.Fatal("新旧回执未区分")
		}
		reply.Summary += "\nSlate scope: {\"kind\":\"limited\"}"
		if checkHostScope(reply, true) == nil {
			t.Fatal("缺少承接人")
		}
		reply.Summary = "成果\nSlate scope: {\"kind\":\"full\"}"
		if err := checkHostScope(reply, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := checkHostScope(dispatchReply{Outcome: "waiting"}, true); err != nil {
		t.Fatal(err)
	}
}
