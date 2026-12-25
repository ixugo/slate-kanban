package kanban

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// The originating desktop invocation records its actual profile. For manual
// MCP review the orchestrator must retain its model/provider; the server
// cannot infer the client's actual model from a model-authored receipt.
type ReviewGuardProfile struct {
	Host   string `json:"host"`
	Model  string `json:"model"`
	Effort string `json:"effort,omitempty"`
}

type ReviewGuardDependency struct {
	Title        string `json:"title"`
	Description  string `json:"description"`
	EvidenceType string `json:"evidence_type,omitempty"`
}

// A decision only schedules a bounded recovery or returns the task to intake.
// It cannot be used as an approval or a delivery receipt.
type ReviewGuardDecision struct {
	Action             string                  `json:"action" jsonschema:"continue, dependency or inbox"`
	Reason             string                  `json:"reason" jsonschema:"Explain feasibility, cost and concrete evidence"`
	RootCause          string                  `json:"root_cause,omitempty" jsonschema:"New, evidence-grounded diagnosis or explicitly testable hypothesis; required for continue"`
	EvidenceIDs        []int64                 `json:"evidence_ids,omitempty" jsonschema:"Actual comment IDs on this card supporting the diagnosis"`
	Targets            []string                `json:"targets,omitempty" jsonschema:"Exact current blocker IDs targeted in the next recovery round"`
	EstimatedTokens    int                     `json:"estimated_tokens,omitempty" jsonschema:"Positive estimated token budget for the single next round"`
	SuccessProbability int                     `json:"success_probability,omitempty" jsonschema:"Estimated percent chance of success, from 1 to 100; not measured usage"`
	DependencyIDs      []int64                 `json:"dependency_ids,omitempty" jsonschema:"Existing same-board unfinished prerequisite IDs"`
	NewDependencies    []ReviewGuardDependency `json:"new_dependencies,omitempty" jsonschema:"Only genuinely blocking separate tasks, with concrete acceptance requirements"`
}

func (c *Card) clearFailureStreak() {
	if c.ReviewLoop == nil {
		return
	}
	// Preserve legacy frozen cards for reconciliation as well as cumulative
	// budget, guard decision and lease. Human feedback cannot reset a budget.
	if c.ReviewLoop.Total == 0 && c.ReviewLoop.Blocked {
		return
	}
	c.ReviewLoop.Count = 0
	c.ReviewLoop.Counts = nil
	c.ReviewLoop.Signature = ""
}

func (c *Card) ReviewGuardCandidate() bool {
	if c.ReviewLoop == nil {
		return false
	}
	return c.ReviewLoop.GuardPending || (c.ReviewLoop.Total == 0 && c.ReviewLoop.Blocked)
}

type ClaimReviewGuardInput struct {
	EngineerID   int64 `json:"engineer_id"`
	LeaseMinutes int   `json:"lease_minutes,omitempty"`
}
type ResolveReviewGuardInput struct {
	Version        int64               `json:"version"`
	EngineerID     int64               `json:"engineer_id"`
	FeedbackDigest string              `json:"feedback_digest"`
	Decision       ReviewGuardDecision `json:"decision"`
}
type ReleaseReviewGuardInput struct {
	Version    int64  `json:"version"`
	EngineerID int64  `json:"engineer_id"`
	Failure    string `json:"failure,omitempty"`
}

const maxGuardAttempts = 2

// ClaimReviewGuard reserves the same engineer capacity and card lease as the
// ordinary scheduler, but on an exclusively pending guard; regular writes,
// review approval and normal claim/move remain fenced by ReviewLoopBlocked.
func (c Core) ClaimReviewGuard(ctx context.Context, actor Actor, cardID int64, in ClaimReviewGuardInput) (*CardDetail, error) {
	if err := requireAgent(actor); err != nil {
		return nil, err
	}
	lease, err := normalizeLease(in.LeaseMinutes)
	if err != nil {
		return nil, err
	}
	board, err := c.boardOfCard(ctx, cardID)
	if err != nil {
		return nil, err
	}
	var leaseVersion int64
	err = c.run(ctx, board, func(u *unit) error {
		card, err := u.loadCard(ctx, board, cardID)
		if err != nil {
			return err
		}
		if !card.ReviewGuardCandidate() {
			return nil
		}
		if err := checkCardUnarchived(card); err != nil {
			return err
		}
		ix, err := u.boardIndex(ctx, board)
		if err != nil {
			return err
		}
		col := ix.columns[card.ColumnID]
		if col == nil || col.HumanGate || col.IsDone || card.HumanOnly || card.PendingAcceptance {
			return ErrCardHumanOnly
		}
		state := card.ReviewLoop
		// Program validation may fail in the development or review stage.
		// It is a scheduling failure, never a technical review return.
		if state.Validation == nil && !automaticDevelopmentColumn(col) ||
			state.Validation != nil && (state.Validation.ColumnID != col.ID || !(automaticDevelopmentColumn(col) || deliveryReviewColumn(col, ix.cols))) {
			return ErrCardHumanOnly
		}
		if err = checkFreshLease(claimActive(card, ix.now), card.AutoClaimAfter, ix.now); err != nil {
			return err
		}
		if state.Total == 0 && state.Validation == nil {
			// Upgrade blocked legacy cards from trusted failure metadata, not
			// their consecutive-signature counter. Never guard a third round.
			rows, err := u.comment.ListByCard(ctx, card.ID)
			if err != nil {
				return err
			}
			round, _ := ReviewBatch(rows)
			state.Total = max(state.Count, round-1)
			state.GuardPending = state.Total >= 4
			state.Blocked = state.GuardPending
			// Recover typed blocker IDs and last reviewer identity where available.
			team, teamErr := u.engineer.ListByBoard(ctx, board)
			if teamErr != nil {
				return teamErr
			}
			for i := len(rows) - 1; i >= 0; i-- {
				meta, ok := reportMetadata(rows[i])
				if !ok || meta.Round != round-1 {
					continue
				}
				for _, engineer := range team {
					if engineer.Kind == EngineerReview && engineer.Name == rows[i].Author {
						state.ReviewerID = engineer.ID
						break
					}
				}
				// The stored rework map holds hashes, not the original blocker text.
				// Recover current typed targets from their trusted recorded report.
				if blockers, parseErr := parseReviewBlockers(rows[i].Body); parseErr == nil {
					state.Targets = blockers
				}
				break
			}
			if !state.GuardPending {
				return u.saveCardChange(ctx, actor, card, EventCardUpdated, map[string]any{"fields": []string{"review_loop"}})
			}
		}
		if state.GuardAttempts >= maxGuardAttempts {
			return u.guardInbox(ctx, actor, card, ix.cols, "调度守卫连续两次未取得有效结论（宿主异常、失效租约或取消）；安全归还收件箱，不是技术审查通过或不可行判断。")
		}
		pool, err := u.loadEngineerPool(ctx, board, ix.all)
		if err != nil {
			return err
		}
		var engineer *Engineer
		if pool != nil {
			id, err := pool.engineerFor(card, in.EngineerID, EngineerReview)
			if err != nil {
				return err
			}
			engineer = pool.find(id)
		} else if in.EngineerID != 0 {
			return ErrEngineerNotFound
		}
		state.GuardAttempts++
		state.GuardLeaseVersion = card.Version + 1
		if err := u.grantClaim(ctx, actor, card, ix.now, lease, engineer, false); err != nil {
			return err
		}
		leaseVersion = state.GuardLeaseVersion
		return nil
	})
	if err != nil || leaseVersion == 0 {
		return nil, err
	}
	detail, err := c.GetCardDetail(ctx, cardID)
	if err != nil {
		return nil, err
	}
	// A snapshot read after committing the claim may see a replacement
	// lease, even under the same guard actor. Never return that newer lease.
	if !detail.ClaimActive || detail.ClaimedBy != actor.Name ||
		detail.ReviewLoop == nil || detail.ReviewLoop.GuardLeaseVersion != leaseVersion {
		return nil, nil
	}
	return detail, nil
}

func guardHeld(card *Card, actor Actor, version, engineer int64, now time.Time) error {
	if !card.ReviewGuardCandidate() || !card.ReviewLoop.GuardPending || !claimActive(card, now) || card.ClaimedBy != actor.Name || card.ClaimEngineerID != engineer {
		return ErrNotHolder
	}
	if card.Version != version || card.ReviewLoop.GuardLeaseVersion != version {
		return ErrCardVersionConflict
	}
	return checkCardUnarchived(card)
}

func (d ReviewGuardDecision) Validate() error {
	if err := checkText("守卫判断依据", strings.TrimSpace(d.Reason), 1, 2000); err != nil {
		return err
	}
	if len(d.EvidenceIDs) > 32 || len(d.Targets) > 32 || len(d.DependencyIDs)+len(d.NewDependencies) > 16 {
		return ErrInvalidInput
	}
	switch d.Action {
	case "continue":
		if err := checkText("新根因或可验证假设", strings.TrimSpace(d.RootCause), 1, 2000); err != nil {
			return err
		}
		if len(d.Targets) == 0 || len(d.EvidenceIDs) == 0 || d.EstimatedTokens <= 0 || d.SuccessProbability < 1 || d.SuccessProbability > 100 || len(d.DependencyIDs)+len(d.NewDependencies) != 0 {
			return invalidf("继续必须给出可验证新根因、来源评论、当前阻塞编号、预计 token 和成功率，只放行一次")
		}
	case "dependency":
		if len(d.DependencyIDs)+len(d.NewDependencies) == 0 {
			return invalidf("依赖方案必须关联或创建真正的阻塞任务")
		}
	case "inbox":
		if len(d.DependencyIDs)+len(d.NewDependencies) != 0 {
			return ErrInvalidInput
		}
	default:
		return invalidf("无效守卫动作")
	}
	return nil
}

// ResolveReviewGuard checks the same card/lease/version/feedback before any
// write; decision, comments, new prerequisite cards and move share one tx.
func (c Core) ResolveReviewGuard(ctx context.Context, actor Actor, cardID int64, in ResolveReviewGuardInput) error {
	if err := requireAgent(actor); err != nil {
		return err
	}
	if err := in.Decision.Validate(); err != nil {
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
		if err = guardHeld(card, actor, in.Version, in.EngineerID, u.now()); err != nil {
			return err
		}
		rows, err := u.comment.ListByCard(ctx, card.ID)
		if err != nil {
			return err
		}
		if in.FeedbackDigest == "" || DispatchFeedbackDigest(rows, actor.Name) != in.FeedbackDigest {
			return ErrCardVersionConflict
		}
		state := card.ReviewLoop
		d := in.Decision
		for _, id := range d.EvidenceIDs {
			if !slices.ContainsFunc(rows, func(c *Comment) bool { return c.ID == id && c.Body != "" }) {
				return invalidf("守卫引用的证据不属于本卡")
			}
		}
		if d.Action == "continue" {
			if state.Validation != nil && !slices.Contains(d.EvidenceIDs, state.Validation.EvidenceID) {
				return invalidf("守卫必须引用当前运行故障的真实评论")
			}
			ids := slices.Clone(d.Targets)
			slices.Sort(ids)
			if len(slices.Compact(slices.Clone(ids))) != len(ids) {
				return ErrInvalidInput
			}
			for _, id := range ids {
				if !slices.ContainsFunc(state.GuardTargets(), func(r ReworkItem) bool { return r.ID == id }) {
					return invalidf("守卫目标必须为当前真实阻塞编号")
				}
			}
			// Round-local Rn-nn IDs change on every review. The diagnosis
			// must itself be materially new, regardless of those IDs.
			root := normalizedFailureText(d.RootCause)
			if root == "" {
				return invalidf("根因必须包含可验证内容")
			}
			if state.Validation != nil {
				root = state.Validation.TargetID() + ":" + root
			}
			fingerprint := reviewFingerprint(root)
			if slices.Contains(state.DecisionFingerprints, fingerprint) {
				return invalidf("不能再次放行同一根因方案")
			}
			state.DecisionFingerprints = append(state.DecisionFingerprints, fingerprint)
		}
		cols, err := u.column.ListByBoard(ctx, board)
		if err != nil {
			return err
		}
		if d.Action == "dependency" {
			todo := guardColumn(cols, "todo")
			if todo == nil {
				return ErrInvalidInput
			}
			ids := slices.Clone(d.DependencyIDs)
			for _, dep := range d.NewDependencies {
				if strings.TrimSpace(dep.Description) == "" {
					return invalidf("新依赖必须有具体验收说明")
				}
				child, err := u.createCard(ctx, actor, board, CreateCardInput{Title: dep.Title, Description: dep.Description, ColumnID: todo.ID, EvidenceType: dep.EvidenceType, Top: true})
				if err != nil {
					return err
				}
				if err := u.fireCreateRules(ctx, actor, child); err != nil {
					return err
				}
				ids = append(ids, child.ID)
			}
			ids, err = normalizeWaitsOn(append(slices.Clone(card.WaitsOn), ids...))
			if err != nil {
				return err
			}
			if err := u.checkWaitsOn(ctx, board, card.ID, ids); err != nil {
				return err
			}
			before := *card
			card.WaitsOn = ids
			ix, err := u.boardIndex(ctx, board)
			if err != nil {
				return err
			}
			if len(unfinishedDeps(card, ix.cards, ix.doneCols)) == 0 {
				return invalidf("依赖方案没有未交付的前置任务")
			}
			if !slices.Equal(before.WaitsOn, ids) {
				if err := u.emitCardUpdates(ctx, actor, card, []string{"waits_on"}, 0, &before); err != nil {
					return err
				}
			}
		}
		state.Decision = &d
		state.GuardPending, state.Blocked = false, false
		body := fmt.Sprintf("调度守卫（累计 %d 次审查失败）：%s\n%s", state.Total, d.Action, d.Reason)
		if state.Validation != nil {
			body = fmt.Sprintf("调度守卫（程序校验 %d 次拒绝，不计入技术审查失败）：%s\n%s", state.Validation.Attempts, d.Action, d.Reason)
			if state.Validation.Kind == ContinuationGuardKind {
				body = fmt.Sprintf("调度守卫（独立可执行续接预算耗尽，不计入技术审查失败）：%s\n%s", d.Action, d.Reason)
			}
		}
		if d.Action == "continue" {
			body += fmt.Sprintf("\n单轮定向方案；根因/可验证假设：%s\n目标：%s；预计 token：%d；估计成功率：%d%%。", d.RootCause, strings.Join(d.Targets, "、"), d.EstimatedTokens, d.SuccessProbability)
			for _, id := range d.EvidenceIDs {
				body += fmt.Sprintf(" 评论 ID %d", id)
			}
		}
		if _, _, err := u.addComment(ctx, actor, card, body, ""); err != nil {
			return err
		}
		if d.Action == "inbox" {
			return u.guardMoveInbox(ctx, actor, card, cols)
		}
		if err := u.clearClaim(ctx, actor, card, releaseReleased); err != nil {
			return err
		}
		return u.saveCardChange(ctx, actor, card, EventCardUpdated, map[string]any{"fields": []string{"review_loop"}})
	})
}

// Release expiry/cancellation without producing a technical verdict. A bounded
// two-attempt policy prevents a host fault from spending tokens repeatedly.
func (c Core) ReleaseReviewGuard(ctx context.Context, actor Actor, cardID int64, in ReleaseReviewGuardInput) error {
	if err := requireAgent(actor); err != nil {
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
		// A concurrent edit can supersede a run. Do not release a replacement.
		if card.ReviewLoop == nil || card.ReviewLoop.GuardLeaseVersion != in.Version || card.ClaimedBy != actor.Name || card.ClaimEngineerID != in.EngineerID || !claimActive(card, u.now()) {
			return ErrNotHolder
		}
		if card.Version != in.Version {
			in.Failure = ""
		} // stale evidence; only release this exact claim
		if in.Failure != "" {
			if err := checkText("守卫运行错误", in.Failure, 1, 1000); err != nil {
				return err
			}
			if card.ReviewLoop.GuardAttempts >= maxGuardAttempts {
				cols, err := u.column.ListByBoard(ctx, board)
				if err != nil {
					return err
				}
				return u.guardInbox(ctx, actor, card, cols, "调度守卫两次未取得有效结论，返回收件箱（未判定技术不可行或通过）："+in.Failure)
			}
			if _, _, err := u.addComment(ctx, actor, card, "调度守卫本轮运行未确认："+in.Failure+"；保留冻结，仅允许一次恢复尝试。", ""); err != nil {
				return err
			}
		}
		if err := u.clearClaim(ctx, actor, card, releaseReleased); err != nil {
			return err
		}
		card.AutoClaimAfter = u.now().Add(time.Minute).UnixMilli()
		return u.saveCardChange(ctx, actor, card, EventCardUpdated, map[string]any{"fields": []string{"review_loop"}})
	})
}
func guardColumn(cols []*Column, stage string) *Column {
	for _, col := range cols {
		if col.WorkflowStage == stage {
			return col
		}
		if col.WorkflowStage != "" {
			continue
		}
		for _, locale := range templateTexts {
			if stage == "inbox" && col.Name == locale.Columns[textIdea].Name || stage == "todo" && col.Name == locale.Columns[textTodo].Name {
				return col
			}
		}
	}
	return nil
}
func (u *unit) guardInbox(ctx context.Context, actor Actor, card *Card, cols []*Column, body string) error {
	card.ReviewLoop.GuardPending, card.ReviewLoop.Blocked = false, false
	if _, _, err := u.addComment(ctx, actor, card, body, ""); err != nil {
		return err
	}
	return u.guardMoveInbox(ctx, actor, card, cols)
}
func (u *unit) guardMoveInbox(ctx context.Context, actor Actor, card *Card, cols []*Column) error {
	inbox := guardColumn(cols, "inbox")
	if inbox == nil {
		return invalidf("找不到收件箱")
	}
	// Clear an expired claim when reconciling a crashed guard; active claim
	// owned by this guard is released atomically by the ordinary move.
	if !claimActive(card, u.now()) && card.ClaimedBy != "" {
		if err := u.clearClaim(ctx, actor, card, releaseExpired); err != nil {
			return err
		}
	}
	return u.moveCard(ctx, actor, card, MoveCardInput{ColumnID: inbox.ID, Top: true})
}
