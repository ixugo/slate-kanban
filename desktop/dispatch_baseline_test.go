package desktop

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestBaselineSurvivesSwitchAndCorrection(t *testing.T) {
	core, h, b, f := setupMergeTest(t)
	ctx, p := t.Context(), b.ProjectPath
	git := func(args ...string) string { return mergeTestGit(t, p, args...) }
	git("update-ref", "refs/remotes/origin/master", "HEAD")
	git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/master")
	git("switch", "-c", "xiexu/dev1")
	base := mergeTestCommit(t, p, "dev", "committed")
	dirty := filepath.Join(p, "dev")
	if err := os.WriteFile(dirty, []byte("dirty"), 0600); err != nil {
		t.Fatal(err)
	}
	card := createContextCard(t, core, h, b.ID, kanban.CreateCardInput{Title: "Work", ColumnID: f.dev})
	dev := dispatchJob{id: card.ID, engineer: *b.Engineers[0], profile: testDispatchProfile("pi"), flow: f, project: p}
	runner := dispatchRun{core: core, sessions: t.TempDir()}
	runner.host = func(_ context.Context, _ dispatchProfile, dir, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if dir == p {
			t.Fatal("used main workspace")
		}
		if data, err := os.ReadFile(filepath.Join(dir, "dev")); err != nil || string(data) != "committed" {
			t.Fatal("dirty input leaked", err)
		}
		if readOnly {
			return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
		}
		mergeTestCommit(t, dir, "feature", "approved"+mergeTestGit(t, dir, "rev-parse", "HEAD"))
		return dispatchReply{Outcome: "ready", Summary: "Ready", Items: "- [x] Work"}, nil
	}
	if err := runner.handle(ctx, dev, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || got.TargetBranch != "xiexu/dev1" || got.BaseSHA != base || got.ColumnID != f.review {
		t.Fatal(got, err)
	}
	if data, _ := os.ReadFile(dirty); string(data) != "dirty" {
		t.Fatal("modified main workspace")
	}
	if err := os.WriteFile(dirty, []byte("committed"), 0600); err != nil {
		t.Fatal(err)
	}
	git("switch", "-c", "unrelated")
	review := dev
	review.review = true
	review.engineer = *b.Engineers[2]
	host, _ := newReviewHost("passed", "passed")
	restarted := dispatchRun{core: core, host: host, sessions: t.TempDir()}
	if err := restarted.handle(ctx, review, nil); err == nil || !strings.Contains(err.Error(), "xiexu/dev1") {
		t.Fatal("expected branch mismatch", err)
	}
	if git("rev-parse", "HEAD") != base || git("rev-parse", "xiexu/dev1") != base {
		t.Fatal("wrong target modified")
	}
	git("switch", "xiexu/dev1")
	if err := restarted.handle(ctx, review, nil); err != nil {
		t.Fatal(err)
	}
	got, err = core.GetCardDetail(ctx, card.ID)
	if err != nil || !got.Done || !got.PendingAcceptance || len(got.MergedCommits) != 1 {
		t.Fatal(got, err)
	}
	merged := git("rev-parse", "HEAD")
	if merged == base || git("rev-parse", "unrelated") != base {
		t.Fatal("incorrect publication")
	}
	original := got.Branch
	corrected, err := core.ReviewDelivery(ctx, h, card.ID, kanban.DeliveryReviewInput{Decision: "return", Version: &got.Version, Reason: "Follow up"})
	if err != nil || corrected.Iteration != 1 || corrected.Branch != "" || corrected.PendingAcceptance || !strings.Contains(lastDesktopComment(corrected), base) {
		t.Fatal(corrected, err)
	}
	if err := runner.handle(ctx, dev, nil); err != nil {
		t.Fatal(err)
	}
	next, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || next.BaseSHA != merged || next.Branch == original || git("rev-parse", "HEAD") != merged {
		t.Fatal(next, err)
	}
}
func TestDevelopmentBaseValidation(t *testing.T) {
	_, _, b, _ := setupMergeTest(t)
	ctx, p := t.Context(), b.ProjectPath
	mergeTestGit(t, p, "branch", "explicit")
	sha := mergeTestGit(t, p, "rev-parse", "HEAD")
	mergeTestCommit(t, p, "new", "advance")
	name, got, err := developmentBase(ctx, p, "基础分支：explicit", "slate-base: absent")
	if err != nil || name != "explicit" || got != sha {
		t.Fatal(name, got, err)
	}
	mergeTestGit(t, p, "switch", "--detach")
	if _, _, err = developmentBase(ctx, p); err == nil || !strings.Contains(err.Error(), "detached") {
		t.Fatal(err)
	}
	empty := t.TempDir()
	mergeTestGit(t, empty, "init")
	for _, dir := range []string{empty, filepath.Join(empty, "missing"), t.TempDir()} {
		if _, _, err := developmentBase(ctx, dir); err == nil {
			t.Fatal(dir)
		}
	}
}

// A user may revoke authorization after staging. Simulate the exact last
// permission check, after refs are locked but before Git updates files.
func TestPublicationFenceStopsStagedMerge(t *testing.T) {
	core, h, b, f := setupMergeTest(t)
	c, dir := newMergeTestCard(t, core, h, b, f)
	ctx := t.Context()
	head := mergeTestCommit(t, dir, "feature", "reviewed")
	actor := kanban.Actor{Kind: kanban.ActorAgent, Name: "reviewer"}
	if _, err := core.ClaimCard(ctx, actor, c.ID, kanban.ClaimCardInput{EngineerID: b.Engineers[2].ID}); err != nil {
		t.Fatal(err)
	}
	approval, err := core.AddComment(ctx, actor, c.ID, approvalLine(c.BaseSHA, head))
	if err != nil {
		t.Fatal(err)
	}
	detail, err := core.GetCardDetail(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	called := false
	_, err = runIntegrateChecked(ctx, b.ProjectPath, detail, approval.Comment.ID, func() error {
		called = true
		return kanban.ErrNotHolder
	}, "apply", "--base", c.BaseSHA, "--reviewed-head", head)
	if !called || err == nil || mergeTestGit(t, b.ProjectPath, "rev-parse", "HEAD") != c.BaseSHA || mergeTestGit(t, b.ProjectPath, "status", "--porcelain") != "" {
		t.Fatal(called, err)
	}
}
