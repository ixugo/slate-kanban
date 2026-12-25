package kanban

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// ReviewWait describes an external wait, not a technical verdict or acceptance
// evidence. Explicitly declaring remaining local work prevents a voluntary
// unexecuted check from being presented as an external dependency.
type ReviewWait struct {
	ExternalBlockers     []ReviewWaitBlocker `json:"external_blockers"`
	CompletedChecks      []ReviewWaitCheck   `json:"completed_checks"`
	RemainingLocalChecks []string            `json:"remaining_local_checks"`
}
type ReviewWaitBlocker struct {
	Kind         string   `json:"kind"`
	CriterionIDs []string `json:"criterion_ids"`
	Check        string   `json:"check"`
	Observed     string   `json:"observed"`
}
type ReviewWaitCheck struct {
	CriterionID string   `json:"criterion_id"`
	Evidence    string   `json:"evidence"`
	RunIDs      []string `json:"run_ids,omitempty"`
}

// ValidateReviewWaitShape is independent of prose inference. The caller must
// still verify scope and any cited actual run. A report is never itself proof.
func ValidateReviewWaitShape(wait *ReviewWait) error {
	if wait == nil || len(wait.ExternalBlockers) == 0 {
		return invalidf("waiting/blocked must identify a genuine external blocker; use continue for checks still locally executable")
	}
	if wait.CompletedChecks == nil {
		return invalidf("review_wait.completed_checks must be an explicit array (empty when nothing could be checked)")
	}
	if wait.RemainingLocalChecks == nil {
		return invalidf("review_wait.remaining_local_checks must be an explicit array; use continue if any local work remains")
	}
	if len(wait.RemainingLocalChecks) > 0 {
		return invalidf("review_wait.remaining_local_checks is not empty; perform the independently executable checks using continue before waiting")
	}
	if len(wait.ExternalBlockers) > 16 || len(wait.CompletedChecks) > 64 {
		return ErrInvalidInput
	}
	seen := map[string]bool{}
	for _, b := range wait.ExternalBlockers {
		if !slices.Contains([]string{"authorization", "physical_environment", "external_service", "external_dependency"}, b.Kind) {
			return invalidf("review_wait.external_blockers.kind must describe an actual external condition, not unexecuted local work")
		}
		if strings.TrimSpace(b.Check) == "" || strings.TrimSpace(b.Observed) == "" {
			return invalidf("review_wait must include the precise blocked check and actual external observation")
		}
		if err := checkLine("review_wait.external_blockers.check", b.Check, 1, 500); err != nil {
			return err
		}
		if err := checkLine("review_wait.external_blockers.observed", b.Observed, 1, 1000); err != nil {
			return err
		}
		if len(b.CriterionIDs) > 64 {
			return ErrInvalidInput
		}
		for _, id := range b.CriterionIDs {
			if !testToken.MatchString(id) {
				return invalidf("review_wait criterion id must use a current acceptance criterion identifier")
			}
		}
	}
	for _, c := range wait.CompletedChecks {
		if !testToken.MatchString(c.CriterionID) || seen[c.CriterionID] {
			return invalidf("review_wait.completed_checks must use distinct current criterion IDs")
		}
		seen[c.CriterionID] = true
		if strings.TrimSpace(c.Evidence) == "" {
			return invalidf("review_wait.completed_checks.evidence needs the actual local observation")
		}
		if err := checkLine("review_wait.completed_checks.evidence", c.Evidence, 1, 1000); err != nil {
			return err
		}
		if len(c.RunIDs) > 16 {
			return ErrInvalidInput
		}
		for _, id := range c.RunIDs {
			if !testToken.MatchString(id) {
				return invalidf("review_wait completed run ID is invalid")
			}
		}
	}
	return nil
}

// ValidateReviewWait checks matrix coverage before an actual waiting receipt
// can release the reviewer. A completed_checks summary may report the local
// subscope of a mixed criterion without claiming that the entire criterion
// passed. The optional actual run references are checked, never converted into
// acceptance results. Unknown omissions do not count as external blockers.
func (c Core) ValidateReviewWait(ctx context.Context, actor Actor, expected *CardDetail, head string, wait *ReviewWait) error {
	if err := ValidateReviewWaitShape(wait); err != nil {
		return err
	}
	if err := requireAgent(actor); err != nil {
		return err
	}
	return c.run(ctx, expected.BoardID, func(u *unit) error {
		card, err := u.loadCard(ctx, expected.BoardID, expected.ID)
		if err != nil {
			return err
		}
		if card.Version != expected.Version || card.ClaimEngineerID != expected.ClaimEngineerID || card.ColumnID != expected.ColumnID {
			return ErrCardVersionConflict
		}
		if !claimActive(card, u.now()) || card.ClaimedBy != actor.Name {
			return ErrNotHolder
		}
		role, err := acceptanceRole(ctx, u, card)
		if err != nil {
			return err
		}
		if role != EngineerReview {
			return ErrNotHolder
		}
		comments, err := u.comment.ListByCard(ctx, card.ID)
		if err != nil {
			return wrapDB("读取等待验收项", err)
		}
		criteria, history, err := recoverAcceptance(comments)
		if err != nil {
			return err
		}
		byID := map[string]AcceptanceCriterion{}
		for _, k := range criteria {
			byID[k.ID] = k
		}
		covered := map[string]bool{}
		for _, b := range wait.ExternalBlockers {
			if len(criteria) > 0 && len(b.CriterionIDs) == 0 {
				return invalidf("review_wait external blocker must identify affected matrix criterion IDs, not an unscoped wait")
			}
			for _, id := range b.CriterionIDs {
				if _, ok := byID[id]; !ok {
					return invalidf("review_wait external blocker criterion %s is not in the current matrix", id)
				}
				covered[id] = true
			}
		}
		rows, err := u.timedTest.ListByCard(ctx, card.ID)
		if err != nil {
			return wrapDB("读取等待验收运行", err)
		}
		runs := map[string]TestRun{}
		for _, row := range rows {
			runs[row.ID] = row.Run
		}
		sources := map[int64]*Comment{}
		for _, m := range comments {
			sources[m.ID] = m
		}
		for _, check := range wait.CompletedChecks {
			if _, ok := byID[check.CriterionID]; !ok {
				return invalidf("review_wait completed criterion %s is not in the current matrix", check.CriterionID)
			}
			for _, id := range check.RunIDs {
				r, ok := runs[id]
				isReview := r.AcceptanceRole == EngineerReview || (r.AcceptanceRole == "" && r.Agent == actor.Name && r.EngineerID == card.ClaimEngineerID && r.AcceptanceClaimVersion == card.Version)
				if !ok || r.CardID != card.ID || !isReview || r.Iteration != card.Iteration || r.Revision != head || r.State != "passed" || r.Exit != "0" {
					return invalidf("review_wait completed run %s must be an actual passed review run on this card and reviewed revision", id)
				}
				// A scoped run for another criterion is not evidence for this one.
				if r.AcceptanceFingerprint != "" && !slices.ContainsFunc(history, func(ev AcceptanceEvidence) bool {
					fp, _ := ev.Scope.fingerprint()
					return ev.RunID == id && ev.Scope.CriterionID == check.CriterionID && ev.Scope.Assertion == byID[check.CriterionID].Assertion && ev.Role == EngineerReview && ev.Iteration == card.Iteration && ev.Outcome == "passed" && r.matchesAcceptanceFingerprint(fp)
				}) {
					return invalidf("review_wait completed run %s belongs to a different or unverified criterion; cite actual local subcheck evidence instead", id)
				}
			}
			covered[check.CriterionID] = true
		}
		// A known, still valid independent proof may be reused without asking the
		// model to list it again. Same target/scope latest-result semantics remain.
		currentHistory := slices.DeleteFunc(slices.Clone(history), func(ev AcceptanceEvidence) bool { return ev.Iteration != card.Iteration })
		for _, ev := range currentHistory {
			k, ok := byID[ev.Scope.CriterionID]
			if !ok || covered[k.ID] || ev.Correction != nil || ev.Role != EngineerReview || ev.Iteration != card.Iteration || ev.Scope.Target.Revision != head || ev.Scope.Target.WorktreeDirty {
				continue
			}
			if status := acceptanceStatus(k, &ev.Scope.Target, currentHistory, runs, sources, EngineerReview); status.State == "valid" {
				covered[k.ID] = true
			}
		}
		var missing []string
		for _, k := range criteria {
			if !covered[k.ID] {
				missing = append(missing, k.ID)
			}
		}
		if len(missing) > 0 {
			return invalidf("review_wait matrix checks not accounted for: %s. Use continue for locally executable checks; cite actual local results already obtained or identify the precise genuinely external blocked subcheck", strings.Join(missing, ", "))
		}
		return nil
	})
}

// ReviewWaitSummary renders the declared data as a human audit trail, not as
// machine controls or a passed matrix result.
func ReviewWaitSummary(wait *ReviewWait) string {
	if wait == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n外部等待依据（审查者报告，非验收通过）：\n")
	for _, x := range wait.ExternalBlockers {
		fmt.Fprintf(&b, "- [%s] %s：%s（验收项 %s）\n", x.Kind, x.Check, x.Observed, strings.Join(x.CriterionIDs, ", "))
	}
	for _, x := range wait.CompletedChecks {
		fmt.Fprintf(&b, "- 已执行局部核对 %s：%s（运行 %s）\n", x.CriterionID, x.Evidence, strings.Join(x.RunIDs, ", "))
	}
	return b.String()
}
