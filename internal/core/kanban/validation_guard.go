package kanban

import (
	"context"
	"fmt"
	"strings"
)

const ValidationGuardAttempts = 4 // initial validation + three same-session corrections
const validationGuardTarget = "program-validation"

// ValidationGuardFailure records deterministic receipt/evidence rejection,
// independently of the cumulative number of genuine technical review failures.
type ValidationGuardFailure struct {
	ColumnID         int64              `json:"column_id"`
	Phase            string             `json:"phase"`
	Problem          string             `json:"problem"`
	Attempts         int                `json:"attempts"`
	EvidenceID       int64              `json:"evidence_id"`
	OriginEngineerID int64              `json:"origin_engineer_id"`
	Profile          ReviewGuardProfile `json:"profile"`
}

func (s *ReviewLoopState) GuardTargets() []ReworkItem {
	if s.Validation != nil {
		return []ReworkItem{{ID: validationGuardTarget, Text: s.Validation.Problem}}
	}
	return s.Targets
}

type ParkValidationGuardInput struct {
	Version        int64              `json:"version"`
	EngineerID     int64              `json:"engineer_id"`
	FeedbackDigest string             `json:"feedback_digest"`
	Problem        string             `json:"problem"`
	Attempts       int                `json:"attempts"`
	Profile        ReviewGuardProfile `json:"profile"`
}

// ParkValidationGuard is the common transactional transition from an exhausted
// program validation to an independent guard. It freezes ordinary scheduling
// and releases the actual originating worker without fabricating a failed review.
func (c Core) ParkValidationGuard(ctx context.Context, actor Actor, cardID int64, in ParkValidationGuardInput) error {
	if err := requireAgent(actor); err != nil {
		return err
	}
	in.Problem = strings.TrimSpace(in.Problem)
	if in.Attempts != ValidationGuardAttempts || in.Problem == "" || (in.Profile.Host == "") != (in.Profile.Model == "") || in.FeedbackDigest == "" {
		return ErrInvalidInput
	}
	if err := checkText("程序校验错误", in.Problem, 1, 3000); err != nil {
		return err
	}
	board, err := c.boardOfCard(ctx, cardID)
	if err != nil {
		return err
	}
	return c.run(ctx, board, func(u *unit) error {
		card, err := u.loadCard(ctx, board, cardID)
		if err != nil {
			return err
		}
		if err = u.checkCardWritable(actor, card); err != nil {
			return err
		}
		if card.Version != in.Version || card.ClaimEngineerID != in.EngineerID {
			return ErrCardVersionConflict
		}
		rows, err := u.comment.ListByCard(ctx, card.ID)
		if err != nil {
			return err
		}
		if DispatchFeedbackDigest(rows, actor.Name) != in.FeedbackDigest {
			return ErrCardVersionConflict
		}
		ix, err := u.boardIndex(ctx, board)
		if err != nil {
			return err
		}
		col := ix.columns[card.ColumnID]
		if col == nil || col.HumanGate || col.IsDone || card.HumanOnly || card.PendingAcceptance {
			return ErrCardHumanOnly
		}
		phase := "development"
		if deliveryReviewColumn(col, ix.cols) {
			phase = "review"
		} else if !automaticDevelopmentColumn(col) {
			return ErrInvalidInput
		}
		state := card.ReviewLoop
		if state == nil {
			state = &ReviewLoopState{}
		}
		round, _ := ReviewBatch(rows)
		state.Total = max(state.Total, round-1)
		// The comment and freeze are committed atomically, preserve the
		// original technical history and do not insert a failed review report.
		note := fmt.Sprintf("确定性程序校验未通过（初次 + 3 次同会话纠正）：%s。已保留工作成果及现有证据；停止普通派发，等待独立调度守卫。本故障不是技术审查失败。", in.Problem)
		comment, _, err := u.addComment(ctx, actor, card, note, "")
		if err != nil {
			return err
		}
		state.Validation = &ValidationGuardFailure{ColumnID: card.ColumnID, Phase: phase, Problem: in.Problem, Attempts: in.Attempts, EvidenceID: comment.ID, Profile: in.Profile, OriginEngineerID: card.ClaimEngineerID}
		state.GuardPending, state.Blocked = true, true
		state.GuardAttempts = 0
		state.GuardLeaseVersion = 0
		state.Decision = nil
		card.ReviewLoop = state
		if err = u.clearClaim(ctx, actor, card, releaseReleased); err != nil {
			return err
		}
		return u.saveCardChange(ctx, actor, card, EventCardUpdated, map[string]any{"fields": []string{"review_loop"}})
	})
}
