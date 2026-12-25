package kanban

import (
	"context"
	"encoding/json"
)

// 验收概览只读取最近的移列事件，避免加载整板评论及历史。
const ReturnWindow = 500

// ReviewReturn 以一次实际退回为一轮，不按照评论或阻塞项计数。
type ReviewReturn struct {
	CardID int64  `json:"card_id"`
	Reason string `json:"reason"`
}

// CorrectionProof 由本地仓库核验后提供。未绑定时仍保留分类，但不能缩减复审。
type CorrectionProof struct {
	Head     string `json:"head"`
	Target   string `json:"target"`
	Proof    string `json:"proof"`
	Evidence int64  `json:"evidence"`
}

// validateReturn 仅在从审查列退回时接受分类，不允许其他人替持有者伪造审核决定。
func (u *unit) validateReturn(ctx context.Context, actor Actor, card *Card, from, to *Column, in MoveCardInput) error {
	if in.ReturnReason == "" && in.Correction == nil {
		return nil
	}
	switch in.ReturnReason {
	case "clarification":
		if in.Peer == nil || in.Peer.Kind != "ask" {
			return ErrInvalidInput
		}
	case "defect", "correction", "merge", "waiting", "other":
	default:
		return invalidf("退回分类无效")
	}
	if to.IsDone || from.ID == to.ID || (in.ReturnReason != "waiting" && to.NextColumnID != from.ID) {
		return invalidf("退回时请选研发或澄清列")
	}
	cols, err := u.column.ListByBoard(ctx, card.BoardID)
	if err != nil {
		return wrapDB("读取审查阶段", err)
	}
	if !deliveryReviewColumn(from, cols) {
		return invalidf("只有审查退回可分类")
	}
	if actor.IsAgent() && (!claimActive(card, u.now()) || card.ClaimedBy != actor.Name) {
		return ErrNotHolder
	}
	if actor.IsAgent() {
		team, err := u.engineer.ListByBoard(ctx, card.BoardID)
		if err != nil {
			return wrapDB("读取审查工程师", err)
		}
		review := false
		for _, e := range team {
			if e.ID == card.ClaimEngineerID && e.Kind == EngineerReview {
				review = true
				break
			}
		}
		if !review {
			return ErrNotHolder
		}
	}
	if in.ReturnReason == "correction" {
		rows, err := u.comment.ListByCard(ctx, card.ID)
		if err != nil {
			return wrapDB("核对补正证据", err)
		}
		if len(rows) == 0 || rows[len(rows)-1].Author != actor.Name || rows[len(rows)-1].Body == "" {
			return invalidf("请先提交本卡独立审查证据")
		}
		last := rows[len(rows)-1]
		if actor.IsAgent() {
			var meta reworkMeta
			if last.AuthorKind != string(ActorAgent) || last.CreatedAt.UnixMilli() < card.ColumnEnteredMS || json.Unmarshal([]byte(last.Ext), &meta) != nil || meta.State != "blocked" {
				return invalidf("补正须附本轮审核阻塞项和独立证据")
			}
		}
		if in.Correction != nil && in.Correction.Evidence != last.ID {
			return ErrCardVersionConflict
		}
	}
	if in.Correction != nil && in.ReturnReason != "correction" {
		return ErrInvalidInput
	}
	return nil
}

type returnMove struct {
	From       int64            `json:"from_id"`
	To         int64            `json:"to_id"`
	Reason     string           `json:"return_reason"`
	Correction *CorrectionProof `json:"correction"`
}

// ReviewReturns 只读最近的移列事件。历史记录缺少原因时按原列和去向识别，找不到原列不猜测。
func (c Core) ReviewReturns(ctx context.Context, board int64) ([]ReviewReturn, error) {
	cols, err := c.store.Column().ListByBoard(ctx, board)
	if err != nil {
		return nil, wrapDB("读取列", err)
	}
	reviews := map[int64]bool{}
	for _, col := range cols {
		reviews[col.ID] = deliveryReviewColumn(col, cols)
	}
	events, err := c.store.Event().ListBefore(ctx, board, 0, ActivityFilter{Types: []string{EventCardMoved}}, ReturnWindow)
	if err != nil {
		return nil, wrapDB("读取审核退回", err)
	}
	out := []ReviewReturn{}
	for _, e := range events {
		var m returnMove
		if err := json.Unmarshal([]byte(e.Payload), &m); err != nil {
			return nil, err
		}
		if m.Reason == "clarification" {
			continue
		}
		if m.Reason == "" {
			to := columnByID(cols, m.To)
			if !reviews[m.From] || to == nil || to.IsDone || m.To == m.From {
				continue
			}
			m.Reason = "unknown"
		}
		out = append(out, ReviewReturn{e.CardID, m.Reason})
	}
	return out, nil
}

// LastCorrection 仅检查本次交审前紧邻的退回事件，避免引用更早的补正。
func (c Core) LastCorrection(ctx context.Context, card *CardDetail) (*CorrectionProof, error) {
	events, err := c.store.Event().ListBefore(ctx, card.BoardID, 0, ActivityFilter{Types: []string{EventCardMoved}, CardID: card.ID}, 2)
	if err != nil {
		return nil, wrapDB("读取上一轮补正", err)
	}
	if len(events) != 2 {
		return nil, nil
	}
	var a, b returnMove
	if err := json.Unmarshal([]byte(events[0].Payload), &a); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(events[1].Payload), &b); err != nil {
		return nil, err
	}
	if a.To != card.ColumnID || b.From != a.To || b.To != a.From || b.Reason != "correction" {
		return nil, nil
	}
	return b.Correction, nil
}
