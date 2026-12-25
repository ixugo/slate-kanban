package kanban

import (
	"cmp"
	"slices"
	"time"
)

// checkClaimGate is the common card-level gate for interactive and automatic claims.
// Dependency details and holder errors are added by the transactional caller.
func checkClaimGate(card *Card, humanGate bool) error {
	if card.PeerLane != nil {
		return ErrCardWaiting.WithMsg("任务正在等待独立同行澄清")
	}
	if err := checkCardUnarchived(card); err != nil {
		return err
	}
	if card.PendingAcceptance || card.HumanOnly || humanGate {
		return ErrCardHumanOnly
	}
	if card.ReviewLoopBlocked() {
		return ErrCardWaiting.WithMsg("累计审核失败，等待独立调度守卫决定")
	}
	return nil
}

// checkFreshLease applies to automatic dispatch, never to explicit lease recovery.
func checkFreshLease(active bool, autoClaimAfter int64, now time.Time) error {
	if active || autoClaimAfter > now.UnixMilli() {
		return ErrCardClaimed
	}
	return nil
}

// FreshDispatchEligible is the side-effect-free gate used when scanning board
// snapshots. ClaimCard and NextCard repeat these checks transactionally.
func FreshDispatchEligible(card *CardView, now time.Time) bool {
	return checkClaimGate(card.Card, card.HumanGate) == nil &&
		!card.Done && !card.Waiting && checkFreshLease(card.ClaimActive, card.AutoClaimAfter, now) == nil
}

// DispatchEngineerMatches checks stage and binding against the current team's
// reusable roles. The caller still verifies membership and active leases.
func DispatchEngineerMatches(card *Card, engineer *Engineer, team []*Engineer, review bool) bool {
	return engineer != nil && (stageOf(engineer.Kind) == EngineerReview) == review &&
		(review || dispatchBindingMatches(card.EngineerID, engineer, team))
}

func dispatchBindingMatches(boundID int64, engineer *Engineer, team []*Engineer) bool {
	if boundID == 0 || boundID == engineer.ID {
		return true
	}
	if engineer.RoleID == 0 {
		return false // Legacy slots without role metadata only match their own ID.
	}
	return slices.ContainsFunc(team, func(bound *Engineer) bool {
		return bound.ID == boundID && bound.RoleID == engineer.RoleID
	})
}

// checkAutomaticColumn prevents new automated claims from the intake or done
// columns. Explicit operations on custom stages remain governed by their instructions.
func checkAutomaticColumn(col *Column) error {
	if col == nil || col.IsDone || col.WorkflowStage == "done" || col.WorkflowStage == "inbox" {
		return invalidf("不能自动领取收件箱或完成列的任务")
	}
	if col.WorkflowStage == "" {
		switch col.Name {
		case "收件箱", "收件匣", "Inbox", "受信トレイ", "받은 편지함":
			return invalidf("不能自动领取收件箱的任务")
		}
	}
	return nil
}

// CompareDispatchCards sorts automatic work: priority first; review FIFO; in
// development favor an already-started card over todo at equal priority;
// finally board position and globally unique card ID give deterministic ties.
// Review candidates are compared with review candidates, development with
// development, as each engineer only handles one role.
func CompareDispatchCards(a *Card, aReview, aDevelopment bool, b *Card, bReview, bDevelopment bool) int {
	if diff := cmp.Compare(b.Priority, a.Priority); diff != 0 {
		return diff
	}
	if aReview && bReview {
		if diff := cmp.Compare(a.ColumnEnteredMS, b.ColumnEnteredMS); diff != 0 {
			return diff
		}
	}
	if aDevelopment != bDevelopment {
		if aDevelopment {
			return -1
		}
		return 1
	}
	return cmp.Or(cmp.Compare(a.Position, b.Position), cmp.Compare(a.ID, b.ID))
}

// automaticClaimRole returns the known standard workflow role. For custom
// columns without a known stage, the existing column-instruction contract
// remains in effect and the agent may explicitly choose a role.
func automaticClaimRole(col *Column, cols []*Column) string {
	if col == nil {
		return ""
	}
	switch col.WorkflowStage {
	case "review":
		return EngineerReview
	case "todo", "development":
		return EngineerDev
	case "":
		if deliveryReviewColumn(col, cols) {
			return EngineerReview
		}
	default:
		return ""
	}
	switch col.Name {
	case "待办", "待辦", "To do", "未着手", "할 일", "进行中", "進行中", "In progress", "진행 중":
		return EngineerDev
	}
	return ""
}

// automaticDevelopmentColumn identifies the in-progress stage (including
// the legacy translated template names) for the cross-column tie-break.
func automaticDevelopmentColumn(col *Column) bool {
	if col.WorkflowStage != "" {
		return col.WorkflowStage == "development"
	}
	switch col.Name {
	case "进行中", "進行中", "In progress", "진행 중":
		return true
	}
	return false
}
