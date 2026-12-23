package desktop

import (
	"context"
	"errors"
	"strings"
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

func (c *reviewApprovalFeedbackCore) AddCommentWithExt(ctx context.Context, actor kanban.Actor, id int64, body, ext string) (*kanban.CommentWriteResult, error) {
	if c.when == "before-approval" && strings.Contains(ext, reviewApproved) {
		if err := c.feedback(ctx, id); err != nil {
			return nil, err
		}
	}
	return c.dispatchCore.AddCommentWithExt(ctx, actor, id, body, ext)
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
