package desktop

import (
	"slices"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

// TestPreflightCard 通过真实仓库检查独立分支、目标前进、变基和只读约束。
func TestPreflightCard(t *testing.T) {
	core, human, b, flow := setupMergeTest(t)
	c, dir := newMergeTestCard(t, core, human, b, flow)
	holder := kanban.Actor{Kind: kanban.ActorAgent, Name: "holder"}
	held, err := core.ClaimCard(t.Context(), holder, c.ID, kanban.ClaimCardInput{EngineerID: b.Engineers[2].ID})
	if err != nil {
		t.Fatal(err)
	}
	local := localAgentTools(core, nil, nil)
	for _, actor := range []kanban.Actor{human, {Kind: kanban.ActorAgent, Name: "other"}} {
		if _, err := local.Preflight(t.Context(), actor, c.ID); err == nil {
			t.Fatal("non-holder read repository")
		}
	}
	for _, branch := range []string{"--help", "slate/other-task", "main", "slate/" + strings.ToLower(c.Key) + "-absent"} {
		held.Branch = branch
		if _, err := preflightCard(t.Context(), b.ProjectPath, held); err == nil {
			t.Fatal(branch)
		}
	}
	held.Branch = c.Branch
	if _, err := preflightCard(t.Context(), b.ProjectPath+"/.git", held); err == nil {
		t.Fatal("accepted nonroot")
	}
	fork := mergeTestCommit(t, b.ProjectPath, "base", "new")
	mergeTestGit(t, dir, "rebase", fork)
	head := mergeTestCommit(t, dir, " shared", "one")
	target := mergeTestCommit(t, b.ProjectPath, " shared", "two")
	got, err := local.Preflight(t.Context(), holder, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	p := got.(preflightReport)
	if p.Target != target || p.Head != head || p.Fork != fork || !p.Advanced || !slices.Equal(p.Shared, []string{" shared"}) {
		t.Fatal(p)
	}
	if mergeTestGit(t, b.ProjectPath, "rev-parse", "HEAD") != target || mergeTestGit(t, dir, "rev-parse", "HEAD") != head {
		t.Fatal("changed refs")
	}
	if prompt := reviewPreflight(t.Context(), b.ProjectPath, held, head, core); !strings.Contains(prompt, target) || !strings.Contains(prompt, "shared") {
		t.Fatal(prompt)
	}
}
