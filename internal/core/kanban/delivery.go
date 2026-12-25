package kanban

import (
	"context"
	"fmt"
	"strings"
)

// DeliveryReviewInput is a human decision against the version actually reviewed.
// It never claims a merge took place or changes the original acceptance criteria.
type DeliveryReviewInput struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
	Version  *int64 `json:"version"`
}

func deliveryReviewColumn(col *Column, cols []*Column) bool {
	if col == nil || col.IsDone {
		return false
	}
	next := columnByID(cols, col.NextColumnID)
	if next == nil || !next.IsDone {
		return false
	}
	switch strings.ToLower(col.Name) {
	case "审查", "審查", "review", "レビュー", "검토":
		return true
	}
	return col.WorkflowStage == "review" || col.HumanGate
}

// ReviewDelivery atomically records a human decision and the resulting transition.
// A dedicated unmerged Slate worktree stays in review so the existing integration
// checks cannot be bypassed by approving the delivery in the UI.
func (c Core) ReviewDelivery(ctx context.Context, actor Actor, cardID int64, in DeliveryReviewInput) (*CardDetail, error) {
	if err := requireHuman(actor); err != nil {
		return nil, err
	}
	if in.Version == nil || (in.Decision != "approve" && in.Decision != "return") {
		return nil, ErrInvalidInput
	}
	reason := strings.TrimSpace(in.Reason)
	if in.Decision == "return" && reason == "" {
		return nil, invalidf("退回需要填写原因")
	}
	if err := checkText("审核说明", reason, 0, maxCommentLen-150); err != nil {
		return nil, err
	}
	bid, err := c.boardOfCard(ctx, cardID)
	if err != nil {
		return nil, err
	}
	err = c.run(ctx, bid, func(u *unit) error {
		card, err := u.loadCard(ctx, bid, cardID)
		if err != nil {
			return err
		}
		if err = checkCardUnarchived(card); err != nil {
			return err
		}
		if card.Version != *in.Version {
			return ErrCardVersionConflict
		}
		if card.PeerLane != nil || claimActive(card, u.now()) {
			return ErrCardClaimed
		}
		cols, err := u.column.ListByBoard(ctx, bid)
		if err != nil {
			return err
		}
		from := columnByID(cols, card.ColumnID)
		if from == nil {
			return ErrColumnNotFound
		}
		// Ordinary technical review belongs to AI. Explicit human gates still
		// support their configured manual workflow. Older receipts may be
		// parked in review until the database has been migrated.
		if !from.IsDone && !(deliveryReviewColumn(from, cols) && (card.PendingAcceptance || from.HumanGate || card.HumanOnly)) {
			return invalidf("请等待 AI 审查并交付后再进行人工审核")
		}
		if from.IsDone && card.DeliveryApproved {
			return invalidf("本次交付已经审核通过")
		}
		if !from.IsDone && !card.PendingAcceptance && (in.Decision == "approve" || !(card.HumanOnly || from.HumanGate)) && strings.HasPrefix(card.Branch, "slate/"+strings.ToLower(card.Key)+"-") {
			return invalidf("请等待技术审查和合并后再验收")
		}
		target := from.NextColumnID
		if from.IsDone {
			target = from.ID
		}
		marker := "approved"
		summary := "交付审核：通过"
		if in.Decision == "return" {
			marker, summary = "returned", "交付审核：退回返工"
			target = 0
			// Delivery is one step beyond AI review. Follow the configured
			// links backwards, never send corrections back to the reviewer.
			review := from
			if from.IsDone {
				review = nil
				for _, col := range cols {
					if col.NextColumnID != from.ID || !deliveryReviewColumn(col, cols) {
						continue
					}
					if review != nil {
						return invalidf("交付列对应多个审查节点，无法确定返工列")
					}
					review = col
				}
				if review == nil {
					return invalidf("未配置交付前的审查列")
				}
			}
			// Explicit development stage wins; otherwise use the linked preceding column.
			for _, col := range cols {
				if !col.IsDone && col.ID != review.ID && col.NextColumnID == review.ID && !col.HumanGate && col.WorkflowStage == "development" {
					target = col.ID
					break
				}
			}
			if target == 0 {
				for _, col := range cols {
					if !col.IsDone && !col.HumanGate && col.ID != review.ID && col.NextColumnID == review.ID && col.Sort < review.Sort {
						target = col.ID
					}
				}
			}
			if target == 0 {
				return invalidf("未配置交付审查前的返工列")
			}
		}
		if (from.IsDone || card.PendingAcceptance) && in.Decision == "return" {
			if card.Branch != "" {
				summary += "\n\n" + card.Branch
				if card.BaseSHA != "" {
					summary += fmt.Sprintf(" @ %s → %s", card.BaseSHA, card.TargetBranch)
				}
				if len(card.MergedCommits) > 0 {
					summary += " · " + strings.Join(card.MergedCommits, ", ")
				}
			}
			card.startCorrection()
		}
		if reason != "" {
			summary += "\n\n" + reason
		}
		summary += "\n\n<!-- slate-delivery-review:" + marker + " -->"
		card.PendingAcceptance = false
		card.DeliveryApproved = in.Decision == "approve"
		return u.finishCard(ctx, actor, card, summary, "", FinishCardInput{Acceptance: true, Summary: summary, ColumnID: target, Version: in.Version})
	})
	if err != nil {
		return nil, err
	}
	return c.GetCardDetail(ctx, cardID)
}

func (card *Card) dedicatedDevelopment() bool {
	return card.BaseSHA != "" || strings.HasPrefix(card.Branch, "slate/"+strings.ToLower(card.Key)+"-")
}
func (card *Card) startCorrection() {
	card.clearScope()
	card.Iteration++
	card.Branch, card.TargetBranch, card.BaseSHA = "", "", ""
	card.MergedCommits = []string{}
}
