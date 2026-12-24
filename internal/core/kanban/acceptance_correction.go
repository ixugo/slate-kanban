package kanban

import (
	"context"
	json "encoding/json/v2"
	"fmt"
	"strings"
)

// AcceptanceEvidenceCorrection is an auditable link, not a replacement verdict.
// The original blocked evidence remains in history.
type AcceptanceEvidenceCorrection struct {
	EvidenceID            int64            `json:"evidence_id"`
	ReplacementEvidenceID int64            `json:"replacement_evidence_id"`
	ReplacementRunID      string           `json:"replacement_run_id"`
	ReplacementTarget     AcceptanceTarget `json:"replacement_target"`
	Reason                string           `json:"reason"`
	CommentID             int64            `json:"comment_id,omitempty"`
}

type CorrectAcceptanceEvidenceInput struct {
	CardID     int64                        `json:"card_id"`
	Version    int64                        `json:"version"`
	Correction AcceptanceEvidenceCorrection `json:"correction"`
}

// CorrectAcceptanceEvidence withdraws only an explicitly misbound blocked
// observation from a successful (not failed) old run. The replacement must be
// current, independently recorded proof of the same assertion and revision,
// under the active role/lease, using different actual conditions.
func (c Core) CorrectAcceptanceEvidence(ctx context.Context, actor Actor, in CorrectAcceptanceEvidenceInput) (AcceptanceEvidenceCorrection, error) {
	if err := requireAgent(actor); err != nil {
		return AcceptanceEvidenceCorrection{}, err
	}
	req := in.Correction
	req.Reason = strings.TrimSpace(req.Reason)
	if err := checkText("验收纠正原因", req.Reason, 1, 1000); err != nil {
		return AcceptanceEvidenceCorrection{}, err
	}
	if in.Version <= 0 || req.EvidenceID <= 0 || req.ReplacementEvidenceID <= 0 || req.EvidenceID == req.ReplacementEvidenceID || req.CommentID != 0 || req.ReplacementRunID == "" {
		return AcceptanceEvidenceCorrection{}, invalidf("必须提供原证据、正确证据和实际运行 ID，以及当前领取版本")
	}
	boardID, err := c.boardOfCard(ctx, in.CardID)
	if err != nil {
		return AcceptanceEvidenceCorrection{}, err
	}
	var result AcceptanceEvidenceCorrection
	err = c.run(ctx, boardID, func(u *unit) error {
		card, e := u.loadCard(ctx, boardID, in.CardID)
		if e != nil {
			return e
		}
		if e = u.checkCardWritable(actor, card); e != nil {
			return e
		}
		if !claimActive(card, u.now()) || card.ClaimedBy != actor.Name {
			return ErrNotHolder
		}
		if card.Version != in.Version {
			return ErrCardVersionConflict
		}
		if e = u.checkAcceptanceFence(ctx, actor, card); e != nil {
			return e
		}
		role, e := acceptanceRole(ctx, u, card)
		if e != nil {
			return e
		}
		comments, e := u.comment.ListByCard(ctx, card.ID)
		if e != nil {
			return e
		}
		criteria, history, e := recoverAcceptance(comments)
		if e != nil {
			return e
		}
		var old, replacement *AcceptanceEvidence
		for i := range history {
			v := &history[i]
			if v.CommentID == req.EvidenceID {
				old = v
			}
			if v.CommentID == req.ReplacementEvidenceID {
				replacement = v
			}
		}
		if old == nil || replacement == nil || old.CardID != card.ID || replacement.CardID != card.ID || old.Role != role || replacement.Role != role || old.Iteration != card.Iteration || replacement.Iteration != card.Iteration ||
			old.Scope.CriterionID != replacement.Scope.CriterionID || old.Scope.Assertion != replacement.Scope.Assertion || old.Scope.Target.Revision != replacement.Scope.Target.Revision || old.Scope.Target == replacement.Scope.Target ||
			old.Outcome != "blocked" || old.RunID == "" || replacement.CommentID <= old.CommentID || replacement.Outcome != "passed" || replacement.Correction != nil || replacement.Actor != actor.Name || replacement.EngineerID != card.ClaimEngineerID || replacement.ClaimVersion != card.Version ||
			replacement.RunID != req.ReplacementRunID || replacement.Scope.Target != req.ReplacementTarget || replacement.Scope.Target.WorktreeDirty {
			return invalidf("仅允许纠正本卡同角色、同断言同提交的误绑定 blocked 证据；新证据须匹配当前领取和实际条件")
		}
		var criterion AcceptanceCriterion
		for _, v := range criteria {
			if v.ID == old.Scope.CriterionID && v.Assertion == old.Scope.Assertion {
				criterion = v
				break
			}
		}
		if criterion.ID == "" {
			return invalidf("验收断言已失效")
		}
		runs := map[string]TestRun{}
		for _, ev := range []*AcceptanceEvidence{old, replacement} {
			row, e := u.timedTest.Find(ctx, card.ID, "", ev.RunID)
			if e != nil {
				return e
			}
			r := row.Run
			fp, e := ev.Scope.fingerprint()
			if e != nil {
				return e
			}
			if row.ID == "" || r.CardID != card.ID || r.Agent != ev.Actor || r.EngineerID != ev.EngineerID || r.Iteration != ev.Iteration || r.AcceptanceClaimVersion != ev.ClaimVersion || r.AcceptanceRole != role || !r.matchesAcceptanceFingerprint(fp) || r.State != "passed" || r.Exit != "0" {
				return invalidf("原误绑定和新证据都必须引用本卡实际通过的匹配运行；实际失败不可纠正撤销")
			}
			runs[ev.RunID] = r
		}
		sources := map[int64]*Comment{}
		for _, v := range comments {
			sources[v.ID] = v
		}
		if source := sources[old.SourceCommentID]; source == nil || sourceDigest(source) != old.SourceHash {
			return invalidf("原误绑定证据来源缺失或已变更")
		}
		if acceptanceStatus(criterion, &req.ReplacementTarget, []AcceptanceEvidence{*replacement}, runs, sources, role).State != "valid" {
			return invalidf("新证据不是有效独立实测")
		}
		// Idempotent replay from persisted comment after process restart.
		if old.Correction != nil {
			existing := *old.Correction
			id := existing.CommentID
			existing.CommentID = 0
			if existing == req {
				result = *old.Correction
				return nil
			}
			return invalidf("原证据已通过评论 %d 纠正", id)
		}
		raw, e := json.Marshal(acceptanceExt{Acceptance: &acceptanceEvent{Correction: &req}})
		if e != nil {
			return e
		}
		if e = checkCommentExt(string(raw)); e != nil {
			return e
		}
		body := fmt.Sprintf("验收证据纠正：原误绑定证据评论 ID %d；正确独立运行 %s，证据评论 ID %d。原因：%s。原始记录保留。", req.EvidenceID, req.ReplacementRunID, req.ReplacementEvidenceID, req.Reason)
		row, _, e := u.addComment(ctx, actor, card, body, string(raw))
		if e != nil {
			return e
		}
		result = req
		result.CommentID = row.ID
		return nil
	})
	return result, err
}
