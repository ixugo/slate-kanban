package desktop

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"slate-kanban/internal/core/kanban"
	"testing"
)

// A review discovers the conflict before integration, so there is no
// integration-generated mergeConflictPrefix. This is the observed #110 path.
func TestDesktopDispatchFailedReviewRebaseWithoutMergeMarker(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card, source := newMergeTestCard(t, core, human, board, flow)
	old := mergeTestCommit(t, source, "feature.txt", "old source\n")
	tip := mergeTestCommit(t, board.ProjectPath, "feature.txt", "target\n")
	calls := 0
	devCalls := 0
	host := func(ctx context.Context, profile dispatchProfile, dir, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if readOnly {
			return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
		}
		if profile.Host == "codex" {
			devCalls++
			if _, err := gitOutput(ctx, dir, "rebase", "-X", "theirs", tip); err != nil {
				return dispatchReply{}, err
			}
			mergeTestCommit(t, dir, "feature.txt", "resolved and fixed\n")
			return dispatchReply{Outcome: outcomeReady, Summary: "- [x] R1-01（评论 ID 42）：冲突已解决，回归断言通过。", Items: "- [x] resolved conflict"}, nil
		}
		calls++
		if calls == 1 {
			return dispatchReply{Outcome: "failed", Summary: "- [ ] R1-01 阻塞 verified conflict with target; resolve and rerun checks\nSlate return: defect"}, nil
		}
		return dispatchReply{Outcome: "passed", Summary: "Independent review evidence", Items: "Regression N/A: text fixture only"}, nil
	}
	run := dispatchRun{core: core, host: host, sessions: t.TempDir()}
	review := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
	if err := run.handle(t.Context(), review, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(t.Context(), card.ID)
	if err != nil || got.ColumnID != flow.dev || rebaseTarget(got) != "" {
		t.Fatalf("review did not return without merge marker: %+v %v", got, err)
	}
	dev := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err := run.handle(t.Context(), dev, nil); err != nil {
		t.Fatalf("valid rebased commit blocked after successful development: %v", err)
	}
	got, err = core.GetCardDetail(t.Context(), card.ID)
	if err != nil || got.ColumnID != flow.review || devCalls != 1 {
		t.Fatalf("handoff not reached: %+v %v devCalls=%d", got, err, devCalls)
	}
	head := mergeTestGit(t, source, "rev-parse", "HEAD")
	if _, err := gitOutput(t.Context(), source, "merge-base", "--is-ancestor", old, head); err == nil {
		t.Fatal("fixture did not rewrite old HEAD")
	}
	if mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD") != tip {
		t.Fatal("development moved target")
	}
	if err := run.handle(t.Context(), review, nil); err != nil {
		t.Fatal(err)
	}
	got, err = core.GetCardDetail(t.Context(), card.ID)
	if err != nil || got.ColumnID != flow.done || !got.PendingAcceptance || calls != 2 {
		t.Fatalf("independent review did not deliver: %+v %v calls=%d", got, err, calls)
	}
	if mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD^") != tip {
		t.Fatal("integration was not linear")
	}
}

func TestDevelopmentGitFenceRejectsUnrelatedRewrites(t *testing.T) {
	for _, tc := range []string{"target-only", "unrelated-replacement", "wrong-target", "wrong-branch", "changed-target", "checkpoint-removed", "nonconflicting-rebase", "ordinary-commit", "advanced-target", "task-merge", "target-historical-merge"} {
		t.Run(tc, func(t *testing.T) {
			core, human, board, flow := setupMergeTest(t)
			card, source := newMergeTestCard(t, core, human, board, flow)
			before := mergeTestCommit(t, source, "feature.txt", "source\n")
			target := mergeTestCommit(t, board.ProjectPath, "different.txt", "target\n")
			if tc == "target-historical-merge" {
				mergeTestGit(t, board.ProjectPath, "checkout", "-b", "prior-target-side", card.BaseSHA)
				mergeTestCommit(t, board.ProjectPath, "old-target-side.txt", "target's historical merge\n")
				mergeTestGit(t, board.ProjectPath, "checkout", card.TargetBranch)
				mergeTestGit(t, board.ProjectPath, "merge", "--no-ff", "--no-edit", "prior-target-side")
				target = mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
			}
			// Main checkout may be on a different branch: the actual pinned target
			// (not the current branch) remains the only authorized target.
			mergeTestGit(t, board.ProjectPath, "checkout", "-b", "work-in-progress", card.BaseSHA)
			detail, err := core.GetCardDetail(t.Context(), card.ID)
			if err != nil {
				t.Fatal(err)
			}
			fence, err := developmentGitPreflight(t.Context(), board.ProjectPath, source, card.Branch, before, detail)
			if err != nil || fence == nil || fence.target != target || !fence.mayRebase {
				t.Fatalf("invalid captured refs: %+v %v", fence, err)
			}
			if got := mergeTestGit(t, source, "rev-parse", fence.backupRef); got != before {
				t.Fatal("original source not preserved")
			}
			switch tc {
			case "target-only":
				mergeTestGit(t, source, "reset", "--hard", target)
			case "unrelated-replacement":
				mergeTestGit(t, source, "reset", "--hard", target)
				mergeTestCommit(t, source, "unrelated.txt", "not original task\n")
			case "wrong-target":
				mergeTestGit(t, source, "reset", "--hard", card.BaseSHA)
				mergeTestCommit(t, source, "feature.txt", "different history\n")
			case "wrong-branch":
				mergeTestGit(t, source, "checkout", "-b", "not-task")
			case "changed-target":
				mergeTestGit(t, source, "rebase", target)
				mergeTestGit(t, board.ProjectPath, "branch", "-f", card.TargetBranch, card.BaseSHA)
			case "checkpoint-removed":
				mergeTestGit(t, source, "rebase", target)
				mergeTestGit(t, source, "update-ref", "-d", fence.backupRef)
			case "task-merge":
				mergeTestGit(t, source, "merge", "--no-ff", "--no-edit", target)
			case "nonconflicting-rebase", "target-historical-merge":
				mergeTestGit(t, source, "rebase", target)
			case "advanced-target":
				mergeTestGit(t, source, "rebase", target)
				mergeTestGit(t, board.ProjectPath, "checkout", card.TargetBranch)
				mergeTestCommit(t, board.ProjectPath, "new-target.txt", "target advanced concurrently\n")
				mergeTestGit(t, board.ProjectPath, "checkout", "work-in-progress")
			case "ordinary-commit":
				mergeTestCommit(t, source, "feature.txt", "developed without rebase\n")
			}
			head, err := fence.readyCommit(t.Context(), source, "dev")
			valid := tc == "nonconflicting-rebase" || tc == "ordinary-commit" || tc == "advanced-target" || tc == "target-historical-merge"
			if valid {
				if err != nil || head == "" {
					t.Fatalf("valid result rejected: %v", err)
				}
			} else if !errors.Is(err, errDevelopmentGitHandoff) || dispatchFailureCode(err) != "git_handoff_rejected" {
				t.Fatalf("unsafe rewrite accepted or misdiagnosed: %q %v", head, err)
			}
			if mergeTestGit(t, board.ProjectPath, "branch", "--show-current") != "work-in-progress" {
				t.Fatal("preflight changed the user's checkout")
			}
		})
	}
}

func TestDesktopDispatchSupersededRebaseKeepsWIP(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card, source := newMergeTestCard(t, core, human, board, flow)
	before := mergeTestCommit(t, source, "feature.txt", "source\n")
	target := mergeTestCommit(t, board.ProjectPath, "different.txt", "target\n")
	if _, err := core.MoveCard(t.Context(), human, card.ID, kanban.MoveCardInput{ColumnID: flow.dev}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	run := dispatchRun{core: core, sessions: t.TempDir()}
	run.host = func(ctx context.Context, _ dispatchProfile, dir, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if readOnly {
			return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
		}
		calls++
		if calls == 1 {
			if _, err := gitOutput(ctx, dir, "rebase", target); err != nil {
				return dispatchReply{}, err
			}
			if err := os.WriteFile(filepath.Join(dir, "partial.txt"), []byte("work before feedback\n"), 0600); err != nil {
				return dispatchReply{}, err
			}
			if _, err := core.AddComment(ctx, human, card.ID, "Fresh feedback"); err != nil {
				return dispatchReply{}, err
			}
		} else {
			b, err := os.ReadFile(filepath.Join(dir, "partial.txt"))
			if err != nil || string(b) != "work before feedback\n" {
				return dispatchReply{}, errors.New("lost WIP")
			}
			if err := os.WriteFile(filepath.Join(dir, "next.txt"), []byte("feedback addressed\n"), 0600); err != nil {
				return dispatchReply{}, err
			}
		}
		return dispatchReply{Outcome: outcomeReady, Summary: "Work", Items: "- [x] work"}, nil
	}
	job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err := run.handle(t.Context(), job, nil); !errors.Is(err, errDispatchSuperseded) {
		t.Fatalf("valid rebased WIP must be deferred, got %v", err)
	}
	got, err := core.GetCardDetail(t.Context(), card.ID)
	if err != nil || got.ColumnID != flow.dev || got.ClaimActive || lastDesktopMarker(got) != job.deferredMarker() {
		t.Fatalf("expected unblocked deferred task: %+v %v", got, err)
	}
	if _, err := gitOutput(t.Context(), source, "merge-base", "--is-ancestor", before, "HEAD"); err == nil {
		t.Fatal("fixture did not rebase")
	}
	if got := mergeTestGit(t, source, "show", "HEAD:partial.txt"); got != "work before feedback" {
		t.Fatalf("partial work not saved: %q", got)
	}
	if err := run.handle(t.Context(), job, nil); err != nil {
		t.Fatal(err)
	}
	got, err = core.GetCardDetail(t.Context(), card.ID)
	if err != nil || got.ColumnID != flow.review || calls != 2 {
		t.Fatalf("fresh feedback did not hand off: %+v %v calls=%d", got, err, calls)
	}
}
