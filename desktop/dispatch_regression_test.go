package desktop

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestRegressionEvidenceUsesCommittedTree(t *testing.T) {
	_, _, board, _ := setupMergeTest(t)
	dir := board.ProjectPath
	base := mergeTestCommit(t, dir, "existing_test.go", "existing assertion")
	branch := mergeTestGit(t, dir, "branch", "--show-current")
	for path, body := range map[string]string{"feature.ts": "implementation", "new test.ts": "new assertion", ".gitignore": "ignored.spec.ts\n", "ignored.spec.ts": "ignored"} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	head, err := dispatchCommit(t.Context(), dir, branch, base, "feature and test")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "new test.ts")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "late.ts"), []byte("not committed"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		line  string
		valid bool
	}{
		{"Regression file: new test.ts", true},
		{"Regression reuse: existing_test.go", true},
		{"Regression file: existing_test.go", false},
		{"Regression file: ignored.spec.ts", false},
		{"Regression file: late.ts", false},
		{"Regression file: ../replay.sh", false},
		{"Regression file: *.ts", false},
		{"Regression file: new test.ts\nRegression file: missing.fixture", false},
		{"Regression N/A: docs only", true},
		{"Regression N/A:", false},
		{"Regression N/A: docs only\nRegression file: new test.ts", false},
		{"Regression reuse: existing_test.go\nRegression files: missing", false},
		{"tests passed", false},
	} {
		if err := verifyRegressionFiles(t.Context(), dir, base, head, tt.line); (err == nil) != tt.valid {
			t.Errorf("%q: %v", tt.line, err)
		}
	}
	if strings.Contains(chatTaskSkill, "关联回归") {
		t.Fatal("review rules leaked into chat")
	}
}

func TestRegressionReviewBeforeIntegration(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("requires sh")
	}
	for _, tc := range []struct {
		name, value, items string
		pass               bool
	}{
		{"broken old behavior", "broken", "Regression reuse: verify.sh", false},
		{"missing evidence", "stable", "", false},
		{"missing fixture", "stable", "Regression file: missing.sh", false},
		{"verified", "stable", "Regression reuse: verify.sh", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, human, board, flow := setupMergeTest(t)
			mergeTestCommit(t, board.ProjectPath, "verify.sh", `grep -qx stable shared.cfg`)
			base := mergeTestCommit(t, board.ProjectPath, "shared.cfg", "stable\n")
			old := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Preferences", Description: "shared.cfg", ColumnID: flow.done})
			if _, err := core.AddComment(t.Context(), human, old.ID, "验收记录 verify.sh 保留旧值"); err != nil {
				t.Fatal(err)
			}
			card, source := newMergeTestCard(t, core, human, board, flow)
			ids := []int64{old.ID}
			if _, err := core.UpdateCard(t.Context(), human, card.ID, kanban.UpdateCardInput{WaitsOn: &ids}); err != nil {
				t.Fatal(err)
			}
			mergeTestCommit(t, source, "shared.cfg", tc.value+"\nnew-setting\n")
			ran := false
			host := func(ctx context.Context, _ dispatchProfile, dir, prompt string, _ bool, _ dispatchSession) (dispatchReply, error) {
				if !strings.Contains(prompt, old.Key) || !strings.Contains(prompt, "验收记录 verify.sh") {
					t.Fatal("missing related acceptance evidence")
				}
				cmd := exec.CommandContext(ctx, "sh", "verify.sh")
				cmd.Dir = dir
				ran = true
				if err := cmd.Run(); err != nil {
					return dispatchReply{Outcome: "failed", Summary: "verify.sh failed: stable missing"}, nil
				}
				return dispatchReply{Outcome: "passed", Summary: "verify.sh passed: stable preserved", Items: tc.items}, nil
			}
			run := dispatchRun{core: core, host: host, sessions: t.TempDir()}
			job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
			if err := run.handle(t.Context(), job, nil); err != nil {
				t.Fatal(err)
			}
			got, err := core.GetCardDetail(t.Context(), card.ID)
			if err != nil {
				t.Fatal(err)
			}
			head := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
			if !ran || got.PendingAcceptance != tc.pass || (head != base) != tc.pass || (!tc.pass && got.ColumnID != flow.dev) {
				t.Fatal(got.ColumnID, head, lastDesktopComment(got))
			}
		})
	}
}

// After a legitimate task rebase, a test added by the target branch is not
// a test added by this card. It may only be reported as regression reuse.
func TestRegressionReviewRejectsTargetOnlyFileAfterRebase(t *testing.T) {
	for _, tc := range []struct {
		name, evidence string
		pass           bool
	}{
		{"target-only-new", "Regression file: target_test.go", false},
		{"target-reuse", "Regression reuse: target_test.go", true},
		{"task-new", "Regression file: task_test.go", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, human, board, flow := setupMergeTest(t)
			card, source := newMergeTestCard(t, core, human, board, flow)
			mergeTestCommit(t, source, "task_test.go", "task-specific assertion")
			target := mergeTestCommit(t, board.ProjectPath, "target_test.go", "target historical assertion")
			mergeTestGit(t, source, "rebase", target)
			run := dispatchRun{core: core, sessions: t.TempDir(), host: func(_ context.Context, _ dispatchProfile, _, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
				if readOnly {
					return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
				}
				return dispatchReply{Outcome: "passed", Summary: "fixture review", Items: tc.evidence}, nil
			}}
			job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
			if err := run.handle(t.Context(), job, nil); err != nil {
				t.Fatal(err)
			}
			got, err := core.GetCardDetail(t.Context(), card.ID)
			if err != nil || got.PendingAcceptance != tc.pass {
				t.Fatalf("wrong regression review decision: card=%+v err=%v", got, err)
			}
			if !tc.pass && (got.ColumnID != flow.dev || mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD") != target) {
				t.Fatal("target-only test must not authorize approval or change target")
			}
		})
	}
}

func TestStructuredRegressionRebaseCorrectionInOriginalMCP(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card, source := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, source, "task_test.go", "task-specific assertion")
	target := mergeTestCommit(t, board.ProjectPath, "target_test.go", "target historical assertion")
	mergeTestGit(t, source, "rebase", target)
	calls := 0
	run := dispatchRun{core: core, sessions: t.TempDir(), structuredReceipts: true, prepareHost: func(context.Context, dispatchProfile, string, string, bool, dispatchSession) (dispatchReply, error) {
		return dispatchReply{}, nil
	},
		host: func(_ context.Context, _ dispatchProfile, _, _ string, _ bool, s dispatchSession) (dispatchReply, error) {
			calls++
			receipt := structuredDispatchReceipt{Version: 2, Outcome: "passed", Summary: "Independent fixture review", Evidence: "Actual committed test exists", Regression: []regressionReceipt{{Kind: "file", Path: "target_test.go"}}}
			err := dispatchToolForTest(s.reviewURL, "submit_result", receipt)
			if err == nil || !strings.Contains(err.Error(), "target-only files are reuse") {
				t.Fatalf("MCP did not reject target-only new evidence precisely: %v", err)
			}
			receipt.Regression[0].Kind = "reuse"
			if err := dispatchToolForTest(s.reviewURL, "submit_result", receipt); err != nil {
				t.Fatalf("same-session correction failed: %v", err)
			}
			return dispatchReply{}, nil
		}}
	job := dispatchJob{id: card.ID, boardID: board.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
	if err := run.handle(t.Context(), job, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(t.Context(), card.ID)
	if err != nil || !got.PendingAcceptance || calls != 1 {
		t.Fatalf("corrected structured evidence did not hand off in original session: %+v %v calls=%d", got, err, calls)
	}
}
