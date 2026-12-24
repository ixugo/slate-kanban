package desktop

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	"slate-kanban/internal/core/kanban"
)

type reviewApprovalFeedbackCore struct {
	dispatchCore
	cardID   int64
	when     string
	injected atomic.Bool
}

func (c *reviewApprovalFeedbackCore) feedback(ctx context.Context, id int64) error {
	if id != c.cardID || c.injected.Swap(true) {
		return nil
	}
	_, err := c.dispatchCore.AddComment(ctx, kanban.Actor{Kind: kanban.ActorAgent, Name: "coordinator"}, id, "Important defect found: reassess boundary before delivery.")
	return err
}

func (c *reviewApprovalFeedbackCore) AddFencedReviewApproval(ctx context.Context, actor kanban.Actor, id int64, body string, version, engineer int64, feedback, base, head string, trusted bool) (*kanban.CommentWriteResult, error) {
	if c.when == "before-approval" {
		if err := c.feedback(ctx, id); err != nil {
			return nil, err
		}
	}
	return c.dispatchCore.AddFencedReviewApproval(ctx, actor, id, body, version, engineer, feedback, base, head, trusted)
}

func (c *reviewApprovalFeedbackCore) FinishCardWithExt(ctx context.Context, actor kanban.Actor, id int64, input kanban.FinishCardInput, ext string) (*kanban.CardDetail, error) {
	if c.when == "after-merge" && len(input.MergedCommits) > 0 {
		if err := c.feedback(ctx, id); err != nil {
			return nil, err
		}
	}
	return c.dispatchCore.FinishCardWithExt(ctx, actor, id, input, ext)
}

// External task feedback after review was evaluated, but before the approval
// comment is committed, must not be hidden by the newer approval comment.
func TestDesktopReviewFeedbackFencesPublicationAndDelivery(t *testing.T) {
	for _, when := range []string{"before-approval", "after-merge"} {
		t.Run(when, func(t *testing.T) {
			ctx := t.Context()
			core, human, board, flow := setupMergeTest(t)
			card, source := newMergeTestCard(t, core, human, board, flow)
			mergeTestCommit(t, source, "feature.txt", "needs review")
			base := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
			wrapped := &reviewApprovalFeedbackCore{dispatchCore: core, cardID: card.ID, when: when}
			host, calls := newReviewHost("passed")
			run := dispatchRun{core: wrapped, host: host, sessions: t.TempDir()}
			job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
			err := run.handle(ctx, job, nil)
			head := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
			got, getErr := core.GetCardDetail(ctx, card.ID)
			if getErr != nil || !wrapped.injected.Load() || got.Done {
				t.Fatalf("stale review must not deliver: %+v %v %v", got, err, getErr)
			}
			if when == "before-approval" {
				if head != base || !errors.Is(err, errDispatchSuperseded) || got.ColumnID != flow.review {
					t.Fatalf("stale review published: head changed=%v err=%v col=%d", head != base, err, got.ColumnID)
				}
				// A fresh review must run instead of resuming the stale approval.
				if err := run.handle(ctx, job, nil); err != nil || calls.Load() != 2 {
					t.Fatalf("stale approval was resumed: calls=%d err=%v", calls.Load(), err)
				}
			} else if head == base || err != nil || got.ColumnID != flow.dev || got.Iteration != 1 {
				t.Fatalf("already merged work must be retained and sent to correction: changed=%v err=%v col=%d iteration=%d", head != base, err, got.ColumnID, got.Iteration)
			}
		})
	}
}

type legacyApprovalReceiptFailure struct {
	dispatchCore
	failed atomic.Bool
}

func (c *legacyApprovalReceiptFailure) AddFencedReviewApproval(ctx context.Context, actor kanban.Actor, id int64, body string, version, engineer int64, feedback, base, head string, trusted bool) (*kanban.CommentWriteResult, error) {
	card, err := c.dispatchCore.GetCardDetail(ctx, id)
	if err != nil {
		return nil, err
	}
	// Deliberately emulate the old publisher: legacy marker without feedback.
	return c.dispatchCore.AddCommentWithExt(ctx, actor, id, body, fmt.Sprintf(`{%q:%q,"proof":%q}`, markerExtKey, reviewApproved, approvalProof(card, base, head)))
}

func (c *legacyApprovalReceiptFailure) FinishCardWithExt(ctx context.Context, actor kanban.Actor, id int64, in kanban.FinishCardInput, ext string) (*kanban.CardDetail, error) {
	if len(in.MergedCommits) > 0 && !c.failed.Swap(true) {
		return nil, context.DeadlineExceeded
	}
	return c.dispatchCore.FinishCardWithExt(ctx, actor, id, in, ext)
}

// Before publication, legacy approval must be re-reviewed; if the Git
// publication already happened pre-upgrade, the durable receipt still resumes.
func TestDesktopDispatchRecoversLegacyPublishedReceipt(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := setupMergeTest(t)
	c, src := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, src, "feature.txt", "legacy reviewed")
	initial := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
	wrapped := &legacyApprovalReceiptFailure{dispatchCore: core}
	host, calls := newReviewHost("passed")
	run := dispatchRun{core: wrapped, host: host, sessions: t.TempDir()}
	job := dispatchJob{id: c.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, job, nil); err == nil {
		t.Fatal("expected synthetic receipt failure")
	}
	published := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
	before, err := core.GetCardDetail(ctx, c.ID)
	if err != nil || published == initial || before.Done {
		t.Fatalf("legacy fixture not published cleanly: %v %v", before, err)
	}
	id, _, _, ok := pendingApproval(before)
	if !ok {
		t.Fatal("no legacy approval retained")
	}
	fields, _ := approvalFields(before, id)
	if fields.Feedback != "" {
		t.Fatal("fixture did not remove new field")
	}
	resumed := dispatchRun{core: core, host: host, sessions: run.sessions}
	if err := resumed.handle(ctx, job, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(ctx, c.ID)
	finalHead := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
	t.Logf("legacy publication recovered: done=%v reviewerCalls=%d publishedSame=%v mergedReceipts=%v", got.Done, calls.Load(), finalHead == published, got.MergedCommits)
	if err != nil || !got.Done || calls.Load() != 1 || finalHead != published || len(got.MergedCommits) != 1 {
		t.Fatalf("legacy receipt recovery repeated/lost merge: %+v calls=%d err=%v", got, calls.Load(), err)
	}
}

// A valid but merely staged legacy receipt is not published. The worker
// must independently review again, and recovery-only may not publish it.
func TestDesktopDispatchRechecksUnpublishedLegacyReceipt(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := setupMergeTest(t)
	card, source := newMergeTestCard(t, core, human, board, flow)
	head := mergeTestCommit(t, source, "feature.txt", "legacy ready")
	base := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
	job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
	claimed, err := core.ClaimCard(ctx, job.actor(), card.ID, kanban.ClaimCardInput{EngineerID: job.engineer.ID})
	if err != nil {
		t.Fatal(err)
	}
	oldApproval, err := core.AddCommentWithExt(ctx, job.actor(), card.ID, "Old approval\n"+approvalLine(base, head), fmt.Sprintf(`{%q:%q,"proof":%q}`, markerExtKey, reviewApproved, approvalProof(claimed, base, head)))
	if err != nil {
		t.Fatal(err)
	}
	claimed, err = core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	checks := 0
	// Stop at the publication callback, after staging the durable receipt.
	_, err = runIntegrateChecked(ctx, board.ProjectPath, claimed, oldApproval.ID, func() error {
		checks++
		if checks > 1 {
			return errors.New("synthetic stop before publication")
		}
		return nil
	}, "apply", "--base", base, "--reviewed-head", head)
	if err == nil || checks < 2 || mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD") != base {
		t.Fatal("fixture unexpectedly published", err, checks)
	}
	if published, err := legacyPublishedReceipt(ctx, board.ProjectPath, claimed, oldApproval.ID, base, head); err != nil || published {
		t.Fatal("staged receipt was treated as published", published, err)
	}
	if _, err = runIntegrate(ctx, board.ProjectPath, claimed, oldApproval.ID, "apply", "--base", base, "--reviewed-head", head, "--recover-only"); err == nil || mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD") != base {
		t.Fatal("recovery-only published an unapproved legacy receipt", err)
	}
	if _, err := core.ReleaseCard(ctx, job.actor(), card.ID); err != nil {
		t.Fatal(err)
	}
	host, calls := newReviewHost("passed")
	run := dispatchRun{core: core, host: host, sessions: t.TempDir()}
	if err := run.handle(ctx, job, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || !got.Done || calls.Load() != 1 || len(got.MergedCommits) != 1 || mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD") == base {
		t.Fatal("fresh review did not publish exactly once", got, calls.Load(), err)
	}
}
