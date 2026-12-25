package kanban

import (
	"context"
	"regexp"
	"strings"
)

// FinishCard 完成交接：写一条总结评论，记录分支和链接，把任务移到目标列的指定位置（默认顶部），清除领取。
// 这些都在同一个事务里，任何一步失败整体回滚，不会出现总结写了但任务还留在进行中的半成品。
// 人可以完成任何任务；agent 只能完成自己持有的任务。目标列不指定时用当前列设置的下一列，
// agent 显式指定的目标列不能是开启了 agent 领取的列，否则它能把任务重新放回队列，绕过人的评审。
func (c Core) FinishCard(ctx context.Context, actor Actor, cardID int64, in FinishCardInput) (*CardDetail, error) {
	return c.FinishCardWithExt(ctx, actor, cardID, in, "")
}

// FinishCardWithExt 在 FinishCard 的基础上给总结评论带扩展字段，规则见 AddCommentWithExt。
// 只供服务内部的调用方使用，HTTP 和 MCP 的完成交接入口不接收扩展字段。
func (c Core) FinishCardWithExt(ctx context.Context, actor Actor, cardID int64, in FinishCardInput, ext string) (*CardDetail, error) {
	if err := requireWriter(actor); err != nil {
		return nil, err
	}
	if err := checkCommentExt(ext); err != nil {
		return nil, err
	}
	summary, err := finishSummary(in)
	if err != nil {
		return nil, err
	}
	if err := checkText("总结", summary, 1, maxCommentLen); err != nil {
		return nil, err
	}
	boardID, err := c.boardOfCard(ctx, cardID)
	if err != nil {
		return nil, err
	}
	err = c.run(ctx, boardID, func(u *unit) error {
		card, err := u.loadCard(ctx, boardID, cardID)
		if err != nil {
			return err
		}
		return u.finishCard(ctx, actor, card, summary, ext, in)
	})
	if err != nil {
		return nil, err
	}
	return c.GetCardDetail(ctx, cardID)
}

// finishCard 在事务里依次完成：检查权限、确定目标列、写总结评论、写分支和链接、换列并清除领取。
func (u *unit) finishCard(ctx context.Context, actor Actor, card *Card, summary, ext string, in FinishCardInput) error {
	if err := u.checkCardWritable(actor, card); err != nil {
		return err
	}
	from, to, err := u.finishTarget(ctx, card, in.ColumnID)
	if err != nil {
		return err
	}
	if !actor.IsHuman() && from.HumanGate {
		return ErrCardHumanOnly
	}
	if err := u.checkHumanTransition(ctx, actor, card, from, to); err != nil {
		return err
	}
	if in.Version != nil && card.Version != *in.Version {
		return ErrCardVersionConflict
	}
	if card.PendingAcceptance && !in.Acceptance {
		return invalidf("请在交付中通过或退回")
	}
	checkReplies := actor.IsAgent() && !to.IsDone && from.ID != to.ID && !in.NoCode && len(in.MergedCommits) == 0
	if in.RequireScope && (!checkReplies || !developmentToReview(from, to) || in.DeliveryScope == nil) {
		return invalidf("新版研发交审必须填写 delivery_scope，且只能交接到下一审查列")
	}
	if in.Replies != nil && !checkReplies {
		return invalidf("仅研发交审时可提交返工回应")
	}
	if in.DecisionReplies != nil && (!checkReplies || !developmentToReview(from, to)) {
		return invalidf("仅研发交审时可提交结构化决定回应")
	}
	if in.Description != nil && (!checkReplies || !developmentToReview(from, to)) {
		return invalidf("仅研发交审时可同时更新任务项")
	}
	if in.HumanDigest != "" || in.DispatchFeedbackDigest != "" || actor.IsAgent() || from.ID != to.ID {
		comments, err := u.comment.ListByCard(ctx, card.ID)
		if err != nil {
			return err
		}
		if in.HumanDigest != "" && HumanDigest(comments) != in.HumanDigest {
			return ErrCardVersionConflict
		}
		if in.DispatchFeedbackDigest != "" && DispatchFeedbackDigest(comments, actor.Name) != in.DispatchFeedbackDigest {
			return ErrCardVersionConflict
		}
		if from.ID != to.ID {
			proof := ""
			if checkReplies {
				proof = summary
			}
			if err := u.closeDecisions(ctx, actor, card, comments, proof, in.DecisionReplies); err != nil {
				return err
			}
		}
		if in.PeerRepair != nil {
			if !checkReplies || !developmentToReview(from, to) || in.PeerRepair.Kind != "repair" || in.Version == nil || in.DispatchFeedbackDigest == "" {
				return ErrInvalidInput
			}
			if err := u.recordPeerDialogue(ctx, actor, card, comments, *in.PeerRepair); err != nil {
				return err
			}
		}
		if checkReplies {
			summary, ext, err = checkRework(comments, summary, ext, in.Replies)
			if err != nil {
				return err
			}
		}
		if actor.IsAgent() {
			if RequiresRuntimeScreenshots(card.EvidenceType) && designHost.MatchString(in.URL) {
				return invalidf("Figma 仅作需求输入，不能作为交付链接")
			}
			ext, err = u.checkScreenshots(ctx, card, comments, shotReport{body: summary, ext: ext, approval: to.IsDone, receipt: len(in.MergedCommits) > 0,
				deferredHandoff: checkReplies && developmentToReview(from, to) && deferredRuntimeShots(in.DeliveryScope)})
			if err != nil {
				return err
			}
		}
	}
	if err := u.setScope(ctx, card, in.DeliveryScope); err != nil {
		return err
	}
	if in.NoCode && (len(in.MergedCommits) != 0 || card.dedicatedDevelopment() || card.Branch != "" && ext == "") {
		return invalidf("有关联分支的任务不能跳过合并")
	}
	if len(in.MergedCommits) > 0 || in.NoCode {
		if err := u.checkReviewedMerge(ctx, actor, card, from, to, in); err != nil {
			return err
		}
		if in.VerificationRepairColumn != 0 {
			if ext == "" || len(in.MergedCommits) == 0 {
				return invalidf("修正迭代缺少合并回执")
			}
			_, repair, err := u.finishTarget(ctx, card, in.VerificationRepairColumn)
			if err != nil {
				return err
			}
			if repair.IsDone || repair.HumanGate || repair.NextColumnID != from.ID || repair.ID == from.ID {
				return invalidf("无效的修正列")
			}
			if err := u.checkHumanTransition(ctx, actor, card, from, repair); err != nil {
				return err
			}
			to = repair
			target := card.TargetBranch
			card.startCorrection()
			card.TargetBranch = target
			card.DeliveryApproved = false
		} else {
			card.MergedCommits = in.MergedCommits
			card.PendingAcceptance = true
		}
	} else if to.IsDone && !in.Acceptance && !from.IsDone {
		if card.dedicatedDevelopment() {
			return invalidf("请先完成技术审查并交付")
		}
		if actor.IsAgent() {
			card.PendingAcceptance = true
		}
	}
	reportKind := ""
	if actor.IsAgent() && checkReplies && developmentToReview(from, to) {
		reportKind = "development_handoff"
	}
	if _, _, err := u.addComment(ctx, actor, card, summary, ext, reportKind); err != nil {
		return err
	}
	if err := u.recordLinks(ctx, actor, card, in); err != nil {
		return err
	}
	return u.handOver(ctx, actor, card, from, to, in)
}

var fullCommit = regexp.MustCompile(TestReceiptRevisionPattern)
var shortCommit = regexp.MustCompile(`^[0-9a-f]{6}$`)

// finishSummary 把合并提交一并写入审查评论，和卡片的状态使用同一份数据。
func finishSummary(in FinishCardInput) (string, error) {
	summary := strings.TrimSpace(in.Summary)
	if err := checkText("总结", summary, 1, maxCommentLen); err != nil {
		return "", err
	}
	if len(in.MergedCommits) > maxCommentLen/10 {
		return "", invalidf("合并提交过多")
	}
	if len(in.MergedCommits) == 0 {
		return summary, nil
	}
	for _, hash := range in.MergedCommits {
		if !shortCommit.MatchString(hash) {
			return "", invalidf("合并提交需填写哈希前六位小写十六进制")
		}
	}
	summary += "\n\n合并提交：`" + strings.Join(in.MergedCommits, "`, `") + "`"
	return summary, checkText("总结（含合并提交）", summary, 1, maxCommentLen)
}

func (u *unit) checkReviewedMerge(ctx context.Context, actor Actor, card *Card, from, to *Column, in FinishCardInput) error {
	if err := requireAgent(actor); err != nil {
		return err
	}
	if !claimActive(card, u.now()) {
		return ErrNotHolder
	}
	if in.Version == nil {
		return invalidf("记录合并需要提供审查时读到的 version")
	}
	if from.IsDone || !to.IsDone || from.NextColumnID != to.ID {
		return invalidf("记录合并时目标必须是审查列的下一列且标记为完成")
	}
	if in.Branch != "" || !in.NoCode && !strings.HasPrefix(card.Branch, "slate/"+strings.ToLower(card.Key)+"-") {
		return invalidf("只能记录卡片已有的专属 Slate 分支")
	}
	engineers, err := u.engineer.ListByBoard(ctx, card.BoardID)
	if err != nil {
		return wrapDB("读取工程师名册", err)
	}
	for _, engineer := range engineers {
		if engineer.ID == card.ClaimEngineerID && engineer.Kind == EngineerReview {
			return nil
		}
	}
	return invalidf("只有使用测试工程师名额的持卡 agent 可以记录合并")
}

// finishTarget 确定交接后任务去哪一列，同时返回任务当前所在的列。
// 指定了目标列就用它；没指定就用当前列设置的下一列，没有设置返回 400 并提示怎么办。
func (u *unit) finishTarget(ctx context.Context, card *Card, columnID int64) (from, to *Column, err error) {
	cols, err := u.column.ListByBoard(ctx, card.BoardID)
	if err != nil {
		return nil, nil, wrapDB("读取列", err)
	}
	if from = columnByID(cols, card.ColumnID); from == nil {
		return nil, nil, ErrColumnNotFound
	}
	if columnID == 0 {
		if to = columnByID(cols, from.NextColumnID); to == nil {
			return nil, nil, invalidf("「%s」列没有设置下一列，请指定 column_id，或者让人在列设置里指定下一列", from.Name)
		}
		return from, to, nil
	}
	if to = columnByID(cols, columnID); to == nil {
		return nil, nil, invalidf("目标列不存在，或者不属于这个看板")
	}
	return from, to, nil
}

// recordLinks 把交接时给出的分支、链接和任务项写到任务上，并按字段追加 card.updated 事件。
// 这里只改内存里的任务，随后的 handOver 会统一保存并涨一次版本号。
func (u *unit) recordLinks(ctx context.Context, actor Actor, card *Card, in FinishCardInput) error {
	patch := UpdateCardInput{Description: in.Description}
	if in.Branch != "" {
		patch.Branch = &in.Branch
	}
	if in.URL != "" {
		patch.URL = &in.URL
	}
	before := *card
	changed, err := patch.apply(card)
	if err != nil || len(changed) == 0 {
		return err
	}
	return u.finishCardUpdate(ctx, actor, card, changed, &before)
}

// handOver 把任务放到目标列的指定位置（默认列尾，in.Top 为真时列头）并清除领取。换了列时 card.moved 已经表达了"领取结束"，
// 所以不再单独写 card.released；留在原列时没有别的事件，才补一条 card.released。
func (u *unit) handOver(ctx context.Context, actor Actor, card *Card, from, to *Column, in FinishCardInput) error {
	if actor.IsHuman() {
		if card.PeerLane.Active(u.now()) {
			return ErrCardClaimed
		}
		if e := u.closePeerLaneLease(ctx, card); e != nil {
			return e
		}
		card.PeerLane = nil
	}
	if from.ID == to.ID {
		if err := u.clearClaim(ctx, actor, card, releaseReleased); err != nil {
			return err
		}
		return u.saveCard(ctx, actor, card)
	}
	others, err := u.cardsExcept(ctx, to.ID, card.ID)
	if err != nil {
		return err
	}
	pos, _, err := u.placeCard(ctx, others, topRef(others, true, in.BeforeID, in.AfterID), in.AfterID)
	if err != nil {
		return err
	}
	// Cross-column handover intentionally emits only card.moved, but
	// it still ends the same real lease as explicit release.
	if card.ClaimedBy != "" {
		if err := u.ensureLeaseUsage(ctx, card); err != nil {
			return err
		}
		card.LeaseUsage.close(card, u.now())
	}
	card.ClaimedBy, card.ClaimExpiresAt, card.ClaimEngineerID = "", nil, 0
	card.ColumnID, card.Position = to.ID, pos
	return u.commitMove(ctx, actor, card, from, to, MoveCardInput{})
}

// developmentToReview 优先使用明确配置的阶段；旧看板按内置模板列名判断，不能只看是否相邻。
func developmentToReview(from, to *Column) bool {
	if from.IsDone || to.IsDone || from.NextColumnID != to.ID {
		return false
	}
	if from.WorkflowStage != "" || to.WorkflowStage != "" {
		return from.WorkflowStage == "development" && to.WorkflowStage == "review"
	}
	switch strings.ToLower(from.Name) {
	case "进行中", "進行中", "in progress", "진행 중":
		switch strings.ToLower(to.Name) {
		case "审查", "審查", "review", "レビュー", "검토":
			return true
		}
	}
	return false
}
