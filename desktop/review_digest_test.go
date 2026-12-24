package desktop

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/core/kanban/stores/blobfs"
)

// The actual desktop scheduler must fold failure actively without additional
// model calls, and keep every original report, test and attachment readable.
func TestReviewDigestRolling(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t, kanban.WithResources(blobfs.New(t.TempDir()), blobfs.New(t.TempDir())))
	if _, err := gitOutput(ctx, board.ProjectPath, "branch", "review-digest"); err != nil {
		t.Fatal(err)
	}
	head, err := gitOutput(ctx, board.ProjectPath, "rev-parse", "review-digest")
	if err != nil {
		t.Fatal(err)
	}
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "digest", ColumnID: flow.review, Branch: "review-digest"})
	if err != nil {
		t.Fatal(err)
	}
	job := dispatchJob{id: card.ID, boardID: board.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
	run := dispatchRun{core: core, sessions: t.TempDir()}
	keep, err := core.AddComment(ctx, human, card.ID, "设计讨论，审查不通过只是示例")
	if err != nil {
		t.Fatal(err)
	}
	pass, err := core.AddCommentWithExt(ctx, job.actor(), card.ID, "审查通过", markerExt(completedReview))
	if err != nil {
		t.Fatal(err)
	}
	var round, calls int
	png := []byte("\x89PNG\r\n\x1a\nslate-test")
	run.host = func(_ context.Context, _ dispatchProfile, _, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		calls++
		if readOnly || strings.Contains(prompt, "Summarize technical review failures") {
			t.Fatal("unexpected extra summary model call")
		}
		match := regexp.MustCompile(`directly in ("[^"]+")`).FindStringSubmatch(prompt)
		if len(match) != 2 {
			t.Fatal("missing screenshot staging")
		}
		stage, err := strconv.Unquote(match[1])
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(stage, "shot.png"), png, 0600); err != nil {
			t.Fatal(err)
		}
		summary := fmt.Sprintf("- [ ] R%d-01 阻塞 issue%d\nMultiline reproduction for round %d.\nSlate return: defect\nSlate test: run%d %s arm test package %d %d failed 1 normal log%d\n![evidence](slate-upload:shot.png)", round, round, round, round, head, 100+2*round, 101+2*round, round)
		return dispatchReply{Outcome: "failed", Summary: summary}, nil
	}
	counts := []int{1, 2, 1, 2, 1, 2, 1, 2, 1}
	originals := map[int64]string{}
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
		active, preserved := 0, 0
		for _, comment := range detail.Comments {
			if comment.ID == keep.ID || comment.ID == pass.ID {
				preserved++
			}
			if strings.Contains(comment.Ext, "failed_review_round") {
				failures = append(failures, comment)
				if comment.ReportArchivedBy == 0 {
					active++
				}
				if previous, ok := originals[comment.ID]; ok && previous != comment.Body {
					t.Fatalf("original report changed: %d", comment.ID)
				}
				originals[comment.ID] = comment.Body
			}
		}
		if detail.ColumnID != flow.dev || preserved != 2 || len(failures) != round || active != counts[round-1] || calls != round {
			t.Fatalf("round=%d all=%d active=%d preserved=%d calls=%d col=%d", round, len(failures), active, preserved, calls, detail.ColumnID)
		}
		if next, _ := kanban.ReviewBatch(detail.Comments); next != round+1 {
			t.Fatal("lost failure numbering", next)
		}
		last := failures[len(failures)-1]
		if !strings.Contains(last.Body, fmt.Sprintf("Multiline reproduction for round %d.", round)) || !strings.Contains(last.Ext, "test_runs") {
			t.Fatalf("lost failure evidence %s", last.Body)
		}
		refs := regexp.MustCompile(`/api/v1/attachments/([0-9a-f]{32})`).FindStringSubmatch(last.Body)
		if len(refs) != 2 {
			t.Fatal("lost attachment reference", last.Body)
		}
		item, data, err := core.GetAttachment(ctx, refs[1])
		if err != nil || item.BoardID != board.ID || !bytes.Equal(data, png) {
			t.Fatalf("lost attachment bytes %v", err)
		}
		report, err := core.CardTestRuns(ctx, card.ID)
		if err != nil || len(report.Runs) != round {
			t.Fatalf("lost test record: %d %v", len(report.Runs), err)
		}
		// Real fourth-and-later technical failures now freeze ordinary
		// dispatch. Resolve the explicit guard lease before continuing
		// the digest fixture; never bypass the production gate.
		if round >= 4 {
			if detail.ReviewLoop == nil || !detail.ReviewLoop.GuardPending {
				t.Fatalf("technical failure %d should enter guard: %+v", round, detail.ReviewLoop)
			}
			if round == len(counts) {
				continue
			}
			guard := kanban.Actor{Kind: kanban.ActorAgent, Name: "digest-fixture-guard"}
			held, e := core.ClaimReviewGuard(ctx, guard, card.ID, kanban.ClaimReviewGuardInput{EngineerID: board.Engineers[2].ID})
			if e != nil || held == nil {
				t.Fatalf("cannot claim explicit guard: %+v %v", held, e)
			}
			in := kanban.ResolveReviewGuardInput{Version: held.ReviewLoop.GuardLeaseVersion, EngineerID: board.Engineers[2].ID, FeedbackDigest: kanban.DispatchFeedbackDigest(held.Comments, guard.Name), Decision: kanban.ReviewGuardDecision{
				Action: "continue", Reason: fmt.Sprintf("Known fixture issue %d independently recoverable", round), RootCause: fmt.Sprintf("Reproduce exact issue %d on committed fixture", round), EvidenceIDs: []int64{last.ID}, Targets: []string{fmt.Sprintf("R%d-01", round)}, EstimatedTokens: 100, SuccessProbability: 80}}
			if e = core.ResolveReviewGuard(ctx, guard, card.ID, in); e != nil {
				t.Fatal(e)
			}
		}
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
