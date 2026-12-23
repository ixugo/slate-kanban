package desktop

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"slate-kanban/internal/core/kanban"
)

// isPlanningPrompt 判断宿主提示词是不是只读规划阶段。
func isPlanningPrompt(prompt string) bool {
	return strings.Contains(prompt, "Slate advisory planning only.")
}

func TestFindReusableDevelopmentPlan(t *testing.T) {
	engineer := kanban.Engineer{ID: 1, Name: "codex"}
	job := dispatchJob{engineer: engineer}
	desc := "Do the thing"
	mk := func(id int64, kind, author, body, ext string) *kanban.Comment {
		return &kanban.Comment{ID: id, AuthorKind: kind, Author: author, Body: body, Ext: ext}
	}
	started := job.startedMarker()

	tests := []struct {
		name string
		cmts []*kanban.Comment
		want bool
	}{
		{
			name: "带标记的新方案可复用",
			cmts: []*kanban.Comment{
				mk(1, "human", "tester", "req", ""),
				mk(2, "agent", "codex", "Plan A", developmentPlanExt(desc)),
				mk(3, "agent", "codex", "", markerExt(started)),
			},
			want: true,
		},
		{
			name: "旧版无标记方案靠开工标记上的描述摘要",
			cmts: []*kanban.Comment{
				mk(1, "agent", "codex", "Legacy plan", ""),
				mk(2, "agent", "codex", "", startedMarkerExt(started, desc)),
			},
			want: true,
		},
		{
			name: "只有开工标记没有方案",
			cmts: []*kanban.Comment{
				mk(1, "agent", "codex", "", markerExt(started)),
			},
			want: false,
		},
		{
			name: "开工标记前一条是标记评论",
			cmts: []*kanban.Comment{
				mk(1, "agent", "codex", "Plan", developmentPlanExt(desc)),
				mk(2, "agent", "codex", "", markerExt(job.deferredMarker())),
				mk(3, "agent", "codex", "", markerExt(started)),
			},
			want: true,
		},
		{
			name: "方案后有人工评论",
			cmts: []*kanban.Comment{
				mk(1, "agent", "codex", "Plan", developmentPlanExt(desc)),
				mk(2, "agent", "codex", "", markerExt(started)),
				mk(3, "human", "tester", "revise", ""),
			},
			want: true,
		},
		{
			name: "描述摘要对不上",
			cmts: []*kanban.Comment{
				mk(1, "agent", "codex", "Plan", developmentPlanExt(desc)),
				mk(2, "agent", "codex", "", commentExt(started, "other")),
			},
			want: false,
		},
		{
			name: "无法确认描述是否未变",
			cmts: []*kanban.Comment{
				mk(1, "agent", "codex", "Legacy plan", ""),
				mk(2, "agent", "codex", "", markerExt(started)),
			},
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			card := &kanban.CardDetail{
				CardView: &kanban.CardView{Card: &kanban.Card{Description: desc}},
				Comments: tt.cmts,
			}
			got, ok := findReusableDevelopmentPlan(card, job)
			if ok != tt.want {
				t.Fatalf("reuse=%v, want %v", ok, tt.want)
			}
			if ok && got == "" {
				t.Fatal("expected non-empty plan text")
			}
		})
	}
}

// TestDesktopDispatchDevelopmentPlanReuse 验证任务输入未变时复用已有研发方案。
func TestDesktopDispatchDevelopmentPlanReuse(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	const planText = "Stable implementation plan"

	var planCalls atomic.Int32
	countingHost := func(ctx context.Context, _ dispatchProfile, dir, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if strings.Contains(prompt, "Outcome must be keywords.") {
			return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
		}
		if isPlanningPrompt(prompt) {
			planCalls.Add(1)
			return dispatchReply{Outcome: "plan", Summary: planText}, nil
		}
		if err := os.WriteFile(filepath.Join(dir, "done.txt"), []byte("ok"), 0o600); err != nil {
			return dispatchReply{}, err
		}
		for _, args := range [][]string{{"add", "done.txt"}, {"-c", "user.name=Test", "-c", "user.email=test@example.local", "commit", "-m", "done"}} {
			if _, err := gitOutput(ctx, dir, args...); err != nil {
				return dispatchReply{}, err
			}
		}
		return dispatchReply{Outcome: outcomeReady, Summary: "Done", Items: "- [x] Task"}, nil
	}

	t.Run("首次派发只尝试一次且不代发 stdout", func(t *testing.T) {
		planCalls.Store(0)
		card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "First plan", ColumnID: flow.dev})
		if err != nil {
			t.Fatal(err)
		}
		startDispatchFixture(t, core, board, countingHost)
		waitDesktopCheck(t, func() bool {
			got, err := core.GetCardDetail(ctx, card.ID)
			return err == nil && got.ColumnID == flow.review && !got.ClaimActive
		})
		if planCalls.Load() != 1 {
			t.Fatalf("first dispatch wanted one planning call, got %d", planCalls.Load())
		}
		plans := 0
		for _, c := range mustCard(t, core, card.ID).Comments {
			if c.Body == planText {
				plans++
			}
		}
		if plans != 0 {
			t.Fatalf("unexpected plan comments, got %d", plans)
		}
	})

	t.Run("无新人工评论且描述未变时复用方案", func(t *testing.T) {
		planCalls.Store(0)
		card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Reuse plan", Description: "Same work", ColumnID: flow.dev})
		if err != nil {
			t.Fatal(err)
		}
		job := dispatchJob{id: card.ID, engineer: *board.Engineers[0]}
		detail, err := core.GetCardDetail(ctx, card.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := core.AddCommentWithExt(ctx, job.actor(), card.ID, planText, developmentPlanExt(detail.Description)); err != nil {
			t.Fatal(err)
		}
		if _, err := core.AddCommentWithExt(ctx, job.actor(), card.ID, "", startedMarkerExt(job.startedMarker(), card.Description)); err != nil {
			t.Fatal(err)
		}
		startDispatchFixture(t, core, board, countingHost)
		waitDesktopCheck(t, func() bool {
			got, err := core.GetCardDetail(ctx, card.ID)
			return err == nil && got.ColumnID == flow.review && !got.ClaimActive
		})
		if planCalls.Load() != 0 {
			t.Fatalf("redispatch must not call planning host, got %d calls", planCalls.Load())
		}
		plans := 0
		for _, c := range mustCard(t, core, card.ID).Comments {
			if c.Body == planText {
				plans++
			}
		}
		if plans != 1 {
			t.Fatalf("must not duplicate plan comments, got %d", plans)
		}
	})

	t.Run("有人工评论仍复用已尝试记录", func(t *testing.T) {
		planCalls.Store(0)
		card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Human delta", Description: "Work", ColumnID: flow.dev})
		if err != nil {
			t.Fatal(err)
		}
		job := dispatchJob{id: card.ID, engineer: *board.Engineers[0]}
		detail, err := core.GetCardDetail(ctx, card.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := core.AddCommentWithExt(ctx, job.actor(), card.ID, planText, developmentPlanExt(detail.Description)); err != nil {
			t.Fatal(err)
		}
		if _, err := core.AddCommentWithExt(ctx, job.actor(), card.ID, "", startedMarkerExt(job.startedMarker(), card.Description)); err != nil {
			t.Fatal(err)
		}
		if _, err := core.AddComment(ctx, human, card.ID, "Please adjust scope."); err != nil {
			t.Fatal(err)
		}
		startDispatchFixture(t, core, board, countingHost)
		waitDesktopCheck(t, func() bool {
			got, err := core.GetCardDetail(ctx, card.ID)
			return err == nil && got.ColumnID == flow.review && !got.ClaimActive
		})
		if planCalls.Load() != 0 {
			t.Fatalf("human comment alone must not force replanning, got %d planning calls", planCalls.Load())
		}
	})

	t.Run("描述变了重新规划", func(t *testing.T) {
		planCalls.Store(0)
		card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Desc change", Description: "Before", ColumnID: flow.dev})
		if err != nil {
			t.Fatal(err)
		}
		job := dispatchJob{id: card.ID, engineer: *board.Engineers[0]}
		if _, err := core.AddCommentWithExt(ctx, job.actor(), card.ID, planText, developmentPlanExt("Before")); err != nil {
			t.Fatal(err)
		}
		if _, err := core.AddCommentWithExt(ctx, job.actor(), card.ID, "", startedMarkerExt(job.startedMarker(), "Before")); err != nil {
			t.Fatal(err)
		}
		next := "After"
		if _, err := core.UpdateCard(ctx, human, card.ID, kanban.UpdateCardInput{Description: &next, Version: &card.Version}); err != nil {
			t.Fatal(err)
		}
		startDispatchFixture(t, core, board, countingHost)
		waitDesktopCheck(t, func() bool {
			got, err := core.GetCardDetail(ctx, card.ID)
			return err == nil && got.ColumnID == flow.review && !got.ClaimActive
		})
		if planCalls.Load() != 1 {
			t.Fatalf("description change must force replanning, got %d planning calls", planCalls.Load())
		}
	})

	t.Run("找不到方案评论时重新规划", func(t *testing.T) {
		planCalls.Store(0)
		card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "No plan body", ColumnID: flow.dev})
		if err != nil {
			t.Fatal(err)
		}
		job := dispatchJob{id: card.ID, engineer: *board.Engineers[0]}
		if _, err := core.AddCommentWithExt(ctx, job.actor(), card.ID, "", markerExt(job.startedMarker())); err != nil {
			t.Fatal(err)
		}
		startDispatchFixture(t, core, board, countingHost)
		waitDesktopCheck(t, func() bool {
			got, err := core.GetCardDetail(ctx, card.ID)
			return err == nil && got.ColumnID == flow.review && !got.ClaimActive
		})
		if planCalls.Load() != 1 {
			t.Fatalf("missing plan comment must replan, got %d planning calls", planCalls.Load())
		}
	})

	t.Run("审查阶段照常规划", func(t *testing.T) {
		planCalls.Store(0)
		if _, err := gitOutput(ctx, board.ProjectPath, "branch", "reuse-review-branch"); err != nil {
			t.Fatal(err)
		}
		card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Review only", ColumnID: flow.review, Branch: "reuse-review-branch"})
		if err != nil {
			t.Fatal(err)
		}
		job := dispatchJob{id: card.ID, engineer: *board.Engineers[2]}
		if _, err := core.AddCommentWithExt(ctx, job.actor(), card.ID, planText, developmentPlanExt("ignored")); err != nil {
			t.Fatal(err)
		}
		run := dispatchRun{core: core, sessions: t.TempDir()}
		run.host = func(_ context.Context, _ dispatchProfile, _, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
			if isPlanningPrompt(prompt) {
				planCalls.Add(1)
				return dispatchReply{Outcome: "plan", Summary: "Review plan"}, nil
			}
			return dispatchReply{Outcome: "passed", Items: "Regression N/A: text fixture only", Summary: "Reviewed"}, nil
		}
		job.profile = testDispatchProfile("pi")
		job.flow = flow
		job.review = true
		job.project = board.ProjectPath
		if err := run.handle(ctx, job, nil); err != nil {
			t.Fatal(err)
		}
		if planCalls.Load() != 1 {
			t.Fatalf("review must still plan, got %d planning calls", planCalls.Load())
		}
	})
}

func mustCard(t *testing.T, core kanban.Core, id int64) *kanban.CardDetail {
	t.Helper()
	card, err := core.GetCardDetail(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return card
}

func TestDesktopDispatchIgnoresLegacyClarification(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Write report", ColumnID: flow.dev})
	if err != nil {
		t.Fatal(err)
	}
	var plans atomic.Int32
	host := func(_ context.Context, _ dispatchProfile, _, prompt string, _ bool, _ dispatchSession) (dispatchReply, error) {
		if isPlanningPrompt(prompt) {
			if !strings.Contains(prompt, "Do not ask questions") {
				t.Error("missing autonomous plan instruction")
			}
			if plans.Add(1) == 1 {
				return dispatchReply{Outcome: "clarify", Summary: "Please decide?"}, nil
			}
			return dispatchReply{Outcome: "plan", Summary: "Use the existing format"}, nil
		}
		if strings.Contains(prompt, "Please decide?") {
			t.Error("planning stdout reached execution")
		}
		return dispatchReply{Outcome: outcomeReported, Summary: "Report", Items: "- [x] Report"}, nil
	}
	startDispatchFixture(t, core, board, host)
	waitDesktopCheck(t, func() bool {
		got, err := core.GetCardDetail(ctx, card.ID)
		return err == nil && got.ColumnID == flow.review && !got.ClaimActive
	})
	for _, c := range mustCard(t, core, card.ID).Comments {
		if strings.Contains(c.Body, "Please decide?") {
			t.Fatal("clarification published on card")
		}
	}
	if plans.Load() != 1 {
		t.Fatalf("expected a single planning attempt, got %d calls", plans.Load())
	}
}
