package kanban

import (
	"context"
	"crypto/sha256"
	json "encoding/json/v2"
	"fmt"
	"slices"
	"strings"
)

// BaselineFailureClassification is an append-only independent review decision,
// not a pass, correction, or waiver of other failed tests. Diagnostics originate
// in reviewer-supplied machine output; the Core compares them deterministically.
type BaselineFailureClassification struct {
	FailedEvidenceID   int64  `json:"failed_evidence_id"`
	BaselineEvidenceID int64  `json:"baseline_evidence_id"`
	PassingEvidenceID  int64  `json:"passing_evidence_id"`
	BaselineRevision   string `json:"baseline_revision"`
	DiagnosticsSHA256  string `json:"diagnostics_sha256"`
	DiagnosticCount    int    `json:"diagnostic_count"`
	Provenance         string `json:"provenance"`
	Reason             string `json:"reason"`
	CommentID          int64  `json:"comment_id,omitempty"`
}

type ClassifyBaselineFailureInput struct {
	CardID              int64    `json:"card_id,omitempty"`
	Version             int64    `json:"version,omitempty"`
	FailedEvidenceID    int64    `json:"failed_evidence_id"`
	BaselineEvidenceID  int64    `json:"baseline_evidence_id"`
	PassingEvidenceID   int64    `json:"passing_evidence_id"`
	TargetDiagnostics   []string `json:"target_diagnostics" jsonschema:"Complete machine-produced normalized diagnostic identities including repeated occurrences; reviewer-reported."`
	BaselineDiagnostics []string `json:"baseline_diagnostics" jsonschema:"Complete comparable machine-produced normalized identities including repeated occurrences; reviewer-reported."`
	Reason              string   `json:"reason" jsonschema:"Reference the actual target and baseline machine logs in the evidence source comments."`
}

func normalizeBaselineDiagnostics(items []string) ([]string, error) {
	if len(items) == 0 || len(items) > 256 {
		return nil, invalidf("基线对照需 1 到 256 条完整机器诊断，含重复出现")
	}
	out := slices.Clone(items)
	for _, item := range out {
		if strings.TrimSpace(item) != item || strings.ContainsAny(item, "\r\n") || checkText("诊断标识", item, 1, 512) != nil {
			return nil, invalidf("基线对照需逐条有效的完整诊断标识")
		}
	}
	slices.Sort(out)
	return out, nil
}

func findBaselineEvidence(history []AcceptanceEvidence, id int64) *AcceptanceEvidence {
	for i := range history {
		if history[i].CommentID == id {
			return &history[i]
		}
	}
	return nil
}

func baselineProofsValid(card *Card, head string, failed, base, passed *AcceptanceEvidence, runs map[string]TestRun, sources map[int64]*Comment) bool {
	if failed == nil || base == nil || passed == nil || card.BaseSHA == "" || card.BaseSHA == head || failed.CardID != card.ID || base.CardID != card.ID || passed.CardID != card.ID || failed.Iteration != card.Iteration || base.Iteration != card.Iteration || passed.Iteration != card.Iteration || failed.Role != EngineerReview || base.Role != EngineerReview || passed.Role != EngineerReview || failed.Outcome != "failed" || base.Outcome != "failed" || passed.Outcome != "passed" || failed.Correction != nil || base.Correction != nil || passed.Correction != nil {
		return false
	}
	if failed.Scope.CriterionID != base.Scope.CriterionID || failed.Scope.CriterionID != passed.Scope.CriterionID || failed.Scope.Assertion != base.Scope.Assertion || failed.Scope.Assertion != passed.Scope.Assertion || failed.Scope.Target.Revision != head || passed.Scope.Target.Revision != head || base.Scope.Target.Revision != card.BaseSHA || failed.Scope.Target.WorktreeDirty || base.Scope.Target.WorktreeDirty || passed.Scope.Target.WorktreeDirty || failed.Scope.Target == passed.Scope.Target {
		return false
	}
	compare := base.Scope.Target
	compare.Revision = head
	if compare != failed.Scope.Target {
		return false
	}
	fr, br := runs[failed.RunID], runs[base.RunID]
	if fr.BaselineComparison || !br.BaselineComparison || fr.CardID != card.ID || br.CardID != card.ID || runs[passed.RunID].CardID != card.ID || runs[passed.RunID].Revision != head || runs[passed.RunID].BaselineComparison || fr.Command != br.Command || fr.Scope != br.Scope || fr.Environment != br.Environment || fr.Revision != head || br.Revision != card.BaseSHA || fr.Exit == "" || fr.Exit == "0" || fr.Exit != br.Exit {
		return false
	}
	crit := AcceptanceCriterion{ID: failed.Scope.CriterionID, Assertion: failed.Scope.Assertion}
	for _, ev := range []*AcceptanceEvidence{failed, base} {
		status := acceptanceStatus(crit, &ev.Scope.Target, []AcceptanceEvidence{*ev}, runs, sources, EngineerReview)
		if status.State != "invalid" && status.State != "known_baseline" {
			return false
		}
		// invalid can also describe assertion drift; exact singleton scope and
		// source binding are deliberately checked above and in acceptanceStatus.
		r := runs[ev.RunID]
		fp, err := ev.Scope.fingerprint()
		if err != nil || r.State != "failed" || !r.matchesAcceptanceFingerprint(fp) || r.AcceptanceRole != EngineerReview || r.Agent != ev.Actor || r.EngineerID != ev.EngineerID || r.Iteration != ev.Iteration || r.AcceptanceClaimVersion != ev.ClaimVersion {
			return false
		}
	}
	return acceptanceStatus(crit, &passed.Scope.Target, []AcceptanceEvidence{*passed}, runs, sources, EngineerReview).State == "valid"
}

func (c Core) ClassifyBaselineFailure(ctx context.Context, actor Actor, in ClassifyBaselineFailureInput) (BaselineFailureClassification, error) {
	var out BaselineFailureClassification
	if err := requireAgent(actor); err != nil {
		return out, err
	}
	target, err := normalizeBaselineDiagnostics(in.TargetDiagnostics)
	if err != nil {
		return out, err
	}
	baseline, err := normalizeBaselineDiagnostics(in.BaselineDiagnostics)
	if err != nil {
		return out, err
	}
	if !slices.Equal(target, baseline) {
		return out, invalidf("基线与当前逐条诊断或重数不一致，不允许分类")
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if err = checkText("基线分类原因", in.Reason, 1, 500); err != nil {
		return out, err
	}
	if in.CardID <= 0 || in.Version <= 0 || in.FailedEvidenceID <= 0 || in.BaselineEvidenceID <= 0 || in.PassingEvidenceID <= 0 || in.FailedEvidenceID == in.BaselineEvidenceID || in.FailedEvidenceID == in.PassingEvidenceID || in.BaselineEvidenceID == in.PassingEvidenceID {
		return out, invalidf("需要不同的目标失败、固定基线失败及定向通过证据")
	}
	raw, err := json.Marshal(target)
	if err != nil {
		return out, err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	board, err := c.boardOfCard(ctx, in.CardID)
	if err != nil {
		return out, err
	}
	err = c.run(ctx, board, func(u *unit) error {
		card, e := u.loadCard(ctx, board, in.CardID)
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
		if role != EngineerReview {
			return invalidf("只有持有当前独立审查租约的审查者可分类基线诊断")
		}
		comments, e := u.comment.ListByCard(ctx, card.ID)
		if e != nil {
			return e
		}
		criteria, history, e := recoverAcceptance(comments)
		if e != nil {
			return e
		}
		failed := findBaselineEvidence(history, in.FailedEvidenceID)
		base := findBaselineEvidence(history, in.BaselineEvidenceID)
		passed := findBaselineEvidence(history, in.PassingEvidenceID)
		if failed == nil || base == nil || passed == nil {
			return invalidf("找不到本卡真实目标、基线和定向通过证据")
		}
		if base.ClaimVersion != card.Version || base.EngineerID != card.ClaimEngineerID || base.Actor != actor.Name || passed.ClaimVersion != card.Version || passed.EngineerID != card.ClaimEngineerID || passed.Actor != actor.Name {
			return invalidf("基线和定向通过证据必须由当前独审租约登记")
		}
		if !slices.Contains(criteria, AcceptanceCriterion{ID: failed.Scope.CriterionID, Assertion: failed.Scope.Assertion}) {
			return invalidf("验收断言已失效")
		}
		runs := map[string]TestRun{}
		for _, ev := range []*AcceptanceEvidence{failed, base, passed} {
			row, e := u.timedTest.Find(ctx, card.ID, "", ev.RunID)
			if e != nil {
				return e
			}
			runs[ev.RunID] = row.Run
		}
		sources := map[int64]*Comment{}
		for _, comment := range comments {
			sources[comment.ID] = comment
		}
		if !baselineProofsValid(card, failed.Scope.Target.Revision, failed, base, passed, runs, sources) {
			return invalidf("基线比较证据不完整或条件不相同；原始失败继续阻断")
		}
		out = BaselineFailureClassification{FailedEvidenceID: in.FailedEvidenceID, BaselineEvidenceID: in.BaselineEvidenceID, PassingEvidenceID: in.PassingEvidenceID, BaselineRevision: card.BaseSHA, DiagnosticsSHA256: digest, DiagnosticCount: len(target), Provenance: "reviewer-reported", Reason: in.Reason}
		if prev := failed.BaselineClassification; prev != nil {
			old := *prev
			old.CommentID = 0
			if old == out {
				out = *prev
				return nil
			}
			return invalidf("原失败已有基线分类，不能覆盖")
		}
		raw, e := json.Marshal(acceptanceExt{Acceptance: &acceptanceEvent{BaselineClassification: &out}})
		if e != nil {
			return e
		}
		if e = checkCommentExt(string(raw)); e != nil {
			return e
		}
		body := fmt.Sprintf("独审历史基线分类：原失败证据 %d（仍失败），固定基线证据 %d；同一诊断多重集合 %d 项（SHA256 %s，审查者提供机器输出）；定向通过证据 %d。%s", out.FailedEvidenceID, out.BaselineEvidenceID, out.DiagnosticCount, out.DiagnosticsSHA256, out.PassingEvidenceID, out.Reason)
		row, _, e := u.addComment(ctx, actor, card, body, string(raw))
		if e != nil {
			return e
		}
		out.CommentID = row.ID
		return nil
	})
	return out, err
}

func (u *unit) knownBaselineFailure(ctx context.Context, card *Card, head string, ev *AcceptanceEvidence, history []AcceptanceEvidence, comments []*Comment) bool {
	cl := ev.BaselineClassification
	if cl == nil || cl.BaselineRevision != card.BaseSHA || cl.FailedEvidenceID != ev.CommentID || cl.Provenance != "reviewer-reported" || cl.DiagnosticCount <= 0 || len(cl.DiagnosticsSHA256) != 64 {
		return false
	}
	base, passed := findBaselineEvidence(history, cl.BaselineEvidenceID), findBaselineEvidence(history, cl.PassingEvidenceID)
	if base == nil || passed == nil {
		return false
	}
	runs := map[string]TestRun{}
	for _, p := range []*AcceptanceEvidence{ev, base, passed} {
		r, err := u.timedTest.Find(ctx, card.ID, "", p.RunID)
		if err != nil {
			return false
		}
		runs[p.RunID] = r.Run
	}
	sources := map[int64]*Comment{}
	for _, c := range comments {
		sources[c.ID] = c
	}
	if !baselineProofsValid(card, head, ev, base, passed, runs, sources) {
		return false
	}
	// If the separately passing scope was subsequently tested and failed, the
	// current approval must not reuse an older passed result.
	for i := len(history) - 1; i >= 0; i-- {
		p := history[i]
		if p.Role == EngineerReview && p.Scope == passed.Scope && p.Iteration == card.Iteration && p.Correction == nil {
			if p.Outcome != "passed" {
				return false
			}
			r, err := u.timedTest.Find(ctx, card.ID, "", p.RunID)
			if err != nil {
				return false
			}
			runs[p.RunID] = r.Run
			crit := AcceptanceCriterion{ID: p.Scope.CriterionID, Assertion: p.Scope.Assertion}
			return r.Run.CardID == card.ID && !r.Run.BaselineComparison && r.Run.Revision == head && acceptanceStatus(crit, &p.Scope.Target, []AcceptanceEvidence{p}, runs, sources, EngineerReview).State == "valid"
		}
	}
	return false
}
