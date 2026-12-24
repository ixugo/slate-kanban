package kanban

import "context"

// AcceptanceFence is the immutable server-side formal dispatch snapshot. It
// never comes from model tool parameters. Card version advances on re-claim,
// including a new claim with the exact same actor and engineer names.
type AcceptanceFence struct {
	cardID, boardID, version, columnID, engineerID int64
	iteration                                      int
	actor                                          Actor
	feedback, instruction                          string
}

type acceptanceFenceKey struct{}

// ClaimVersion exposes the immutable server-owned version to scoped adapters.
func (f AcceptanceFence) ClaimVersion() int64 { return f.version }

func NewAcceptanceFence(detail *CardDetail, actor Actor) AcceptanceFence {
	return AcceptanceFence{
		cardID: detail.ID, boardID: detail.BoardID, version: detail.Version, columnID: detail.ColumnID, engineerID: detail.ClaimEngineerID,
		iteration: detail.Iteration, actor: actor, feedback: DispatchFeedbackDigest(detail.Comments, actor.Name), instruction: detail.ColumnInstruction,
	}
}

// WithAcceptanceFence carries a server-owned expectation into the same
// transaction that modifies a criterion, test run, or proof.
func WithAcceptanceFence(ctx context.Context, fence AcceptanceFence) context.Context {
	return context.WithValue(ctx, acceptanceFenceKey{}, fence)
}

func acceptanceFenceFrom(ctx context.Context) (AcceptanceFence, bool) {
	fence, ok := ctx.Value(acceptanceFenceKey{}).(AcceptanceFence)
	return fence, ok
}

func (u *unit) checkAcceptanceFence(ctx context.Context, actor Actor, card *Card) error {
	fence, ok := acceptanceFenceFrom(ctx)
	if !ok {
		return nil
	}
	if fence.actor != actor || fence.cardID != card.ID || fence.boardID != card.BoardID || fence.engineerID != card.ClaimEngineerID || !actor.IsAgent() || !claimActive(card, u.now()) || card.ClaimedBy != actor.Name {
		return ErrNotHolder
	}
	if fence.version <= 0 || fence.version != card.Version || fence.iteration != card.Iteration || fence.columnID != card.ColumnID {
		return ErrCardVersionConflict
	}
	comments, err := u.comment.ListByCard(ctx, card.ID)
	if err != nil {
		return wrapDB("读取验收反馈", err)
	}
	if DispatchFeedbackDigest(comments, actor.Name) != fence.feedback {
		return ErrCardVersionConflict
	}
	cols, err := u.column.ListByBoard(ctx, card.BoardID)
	if err != nil {
		return wrapDB("读取验收工作阶段", err)
	}
	col := columnByID(cols, card.ColumnID)
	if col == nil || col.Instruction != fence.instruction {
		return ErrCardVersionConflict
	}
	return nil
}
