package desktop

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestReviewDigestRolling(t *testing.T) {
	for _, tc := range []struct {
		name          string
		counts, calls []int
	}{
		{"normal", []int{1, 2, 1, 2, 1, 2, 1, 2, 1}, []int{3, 5, 7, 9}},
		{"invalid", []int{1, 2, 3, 1, 2, 1}, []int{3, 4, 6}},
		{"unavailable", []int{1, 2, 3, 1}, []int{3, 4}},
	} {
		t.Run(tc.name, func(t *testing.T) { testReviewDigest(t, tc.name, tc.counts, tc.calls) })
	}
}

func testReviewDigest(t *testing.T, mode string, counts, attempts []int) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	if _, err := gitOutput(ctx, board.ProjectPath, "branch", "review-digest"); err != nil {
		t.Fatal(err)
	}
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "digest", ColumnID: flow.review, Branch: "review-digest"})
	if err != nil {
		t.Fatal(err)
	}
	job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
	run := dispatchRun{core: core, sessions: t.TempDir()}
	keep, err := core.AddComment(ctx, human, card.ID, "设计讨论，审查不通过只是示例")
	if err != nil {
		t.Fatal(err)
	}
	pass, err := core.AddCommentWithExt(ctx, job.actor(), card.ID, "审查通过", markerExt(completedReview))
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	round, calls := 0, 0
	run.host = func(_ context.Context, _ dispatchProfile, _, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if strings.Contains(prompt, "Summarize technical review failures") {
			calls++
			if !readOnly || calls > len(attempts) || attempts[calls-1] != round || strings.Contains(prompt, "设计讨论") || strings.Contains(prompt, "审查通过") || !strings.Contains(prompt, fmt.Sprintf("issue%d", round)) {
				t.Fatalf("bad digest prompt %s", prompt)
			}
			if round == 3 {
				switch mode {
				case "invalid":
					return dispatchReply{Outcome: "digest", Summary: "- [x] 999 bad id"}, nil
				case "unavailable":
					return dispatchReply{Outcome: "blocked"}, nil
				}
			}
			if round == 4 && (!strings.Contains(prompt, "issue1") || !strings.Contains(prompt, "issue2") || !strings.Contains(prompt, "issue3")) {
				t.Fatal("retry lost evidence", prompt)
			}
			if round >= 5 && !strings.Contains(prompt, "previous-fix-confirmed") {
				t.Fatal("previous digest missing", prompt)
			}
			var lines []string
			for _, id := range ids {
				lines = append(lines, fmt.Sprintf("- [x] %d previous-fix-confirmed", id))
			}
			return dispatchReply{Outcome: "digest", Summary: strings.Join(lines, "\n")}, nil
		}
		if readOnly {
			t.Fatal("unexpected read-only request", prompt)
		}
		return dispatchReply{Outcome: "failed", Summary: fmt.Sprintf("- [ ] R%d-01 阻塞 issue%d\nSlate return: defect", round, round)}, nil
	}
	for round = 1; round <= len(counts); round++ {
		if round > 1 {
			if _, err := core.MoveCard(ctx, human, card.ID, kanban.MoveCardInput{ColumnID: flow.review}); err != nil {
				t.Fatal(err)
			}
		}
		if err := run.handle(ctx, job, nil); err != nil {
			t.Fatal(round, err)
		}
		detail, err := core.GetCardDetail(ctx, card.ID)
		if err != nil {
			t.Fatal(err)
		}
		var failures []*kanban.Comment
		preserved := 0
		for _, comment := range detail.Comments {
			if comment.ID == keep.ID || comment.ID == pass.ID {
				preserved++
			}
			if strings.Contains(comment.Ext, "failed_review_round") {
				failures = append(failures, comment)
			}
		}
		expected := counts[round-1]
		if detail.ColumnID != flow.dev || preserved != 2 || len(failures) != expected {
			t.Fatalf("round=%d comments=%d preserved=%d calls=%d col=%d", round, len(failures), preserved, calls, detail.ColumnID)
		}
		if next, _ := kanban.ReviewBatch(detail.Comments); next != round+1 {
			t.Fatal("lost failure numbering", next)
		}
		if expected == 1 && round > 1 {
			got := failures[0]
			if strings.Count(got.Body, "- [x]") != len(ids) || !strings.Contains(got.Body, fmt.Sprintf("- [ ] R%d-01 阻塞 issue%d", round, round)) || !strings.Contains(got.Ext, "blocked") {
				t.Fatal(got)
			}
		}
		ids = nil
		for _, comment := range failures {
			ids = append(ids, comment.ID)
		}
	}
	if calls != len(attempts) {
		t.Fatalf("digest calls=%d want %v", calls, attempts)
	}
}

func TestConventionalTaskSubjects(t *testing.T) {
	for title, want := range map[string]string{
		"IMPC-98 修复预览": "fix: 修复预览", "下载时保留文件名": "feat: 下载时保留文件名", "docs(ui): 预览": "docs(ui): 预览", "fix: 修复闪烁": "fix: 修复闪烁",
	} {
		if got := dispatchCommitMessage("IMPC-98", title); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
