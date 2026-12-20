package desktop

import (
	"slate-kanban/internal/core/kanban"
	"strings"
	"testing"
)

// TestPeerPaths 对比同一目标的真实任务分支，不读取未提交工作区，也不把主线修改算到其他任务。
func TestPeerPaths(t *testing.T) {
	core, human, b, flow := setupMergeTest(t)
	one, dir := newMergeTestCard(t, core, human, b, flow)
	two, other := newMergeTestCard(t, core, human, b, flow)
	if _, err := core.ClaimCard(t.Context(), kanban.Actor{Kind: kanban.ActorAgent, Name: "other"}, two.ID, kanban.ClaimCardInput{EngineerID: b.Engineers[2].ID}); err != nil {
		t.Fatal(err)
	}
	target := mergeTestCommit(t, b.ProjectPath, "target", "original")
	mergeTestCommit(t, other, " peer", "first")
	mergeTestCommit(t, other, "untouched", "only")
	c, err := core.GetCardDetail(t.Context(), one.ID)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := core.BoardSnapshot(t.Context(), b.ID)
	if err != nil {
		t.Fatal(err)
	}
	job := dispatchJob{project: b.ProjectPath, peers: snap}
	preview := job.peerPaths(t.Context(), c, c.BaseSHA)
	if !strings.Contains(preview, "untouched") || strings.Contains(preview, "\"target\"") {
		t.Fatal(preview)
	}
	head := mergeTestCommit(t, dir, " peer", "second")
	out := job.peerPaths(t.Context(), c, head)
	if !strings.Contains(out, " peer") || !strings.Contains(out, two.Key) || strings.Contains(out, "untouched") {
		t.Fatal(out)
	}
	if mergeTestGit(t, b.ProjectPath, "rev-parse", "HEAD") != target {
		t.Fatal("主线被改写")
	}
	c.TargetBranch = "another"
	if out := job.peerPaths(t.Context(), c, head); out != "" {
		t.Fatal(out)
	}
}
