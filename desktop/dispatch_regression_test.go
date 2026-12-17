package desktop

import (
	"context"
	"os"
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
		{"tests passed", false},
	} {
		summary := "<!-- slate-delivery:evidence -->\n" + tt.line + "\n<!-- slate-delivery:risks -->\nRegression file: new test.ts"
		if err := verifyRegressionFiles(t.Context(), dir, base, head, summary); (err == nil) != tt.valid {
			t.Errorf("%q: %v", tt.line, err)
		}
	}
	if err := verifyRegressionFiles(t.Context(), dir, base, head, "legacy report"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(chatTaskSkill, "关联回归") {
		t.Fatal("missing regression guidance for chat")
	}
}

func TestRegressionHandoffRequiresCommittedTest(t *testing.T) {
	for _, include := range []bool{false, true} {
		core, human, board, flow := setupMergeTest(t)
		card, err := core.CreateCard(t.Context(), human, board.ID, kanban.CreateCardInput{Title: "Regression fixture", ColumnID: flow.dev})
		if err != nil {
			t.Fatal(err)
		}
		host := func(_ context.Context, _ dispatchProfile, dir, prompt string, _ bool, _ dispatchSession) (dispatchReply, error) {
			if strings.Contains(prompt, "Outcome must be keywords.") {
				return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
			}
			if strings.Contains(prompt, "Outcome must be plan.") {
				return dispatchReply{Outcome: "plan", Summary: "Check shared behavior"}, nil
			}
			if err := os.WriteFile(filepath.Join(dir, "feature.py"), []byte("x=1"), 0600); err != nil {
				return dispatchReply{}, err
			}
			if include {
				if err := os.WriteFile(filepath.Join(dir, "test_feature.py"), []byte("import feature\nassert feature.x==1"), 0600); err != nil {
					return dispatchReply{}, err
				}
			}
			return dispatchReply{Outcome: "ready", Items: "- [x] Implementation", Summary: "<!-- slate-delivery:evidence -->\nRegression file: test_feature.py"}, nil
		}
		run := dispatchRun{core: core, host: host, sessions: t.TempDir()}
		job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
		runErr := run.handle(t.Context(), job, nil)
		got, err := core.GetCardDetail(t.Context(), card.ID)
		if err != nil {
			t.Fatal(err)
		}
		if include {
			if runErr != nil || got.ColumnID != flow.review {
				t.Fatal(runErr, got.ColumnID)
			}
		} else if runErr == nil || got.ColumnID != flow.dev || !strings.Contains(lastDesktopComment(got), "test_feature.py") {
			t.Fatal(runErr, got.ColumnID, lastDesktopComment(got))
		}
	}
}
