package kanban

import "context"

// checkAcceptanceApproval rejects a known unresolved failure for the actual
// reviewed commit. Unknown/missing historical matrix items are not a new
// requirement for approval. Previous iterations, amended assertions and
// other revisions are retained as history, not mistaken for current results.
func (u *unit) checkAcceptanceApproval(ctx context.Context, card *Card, comments []*Comment, head string) error {
	criteria, history, err := recoverAcceptance(comments)
	if err != nil {
		return err
	}
	if len(history) == 0 {
		return nil
	}
	assertions := map[string]string{}
	for _, criterion := range criteria {
		assertions[criterion.ID] = criterion.Assertion
	}
	type scopeKey struct {
		criterion string
		target    AcceptanceTarget
	}
	type reports struct {
		dev, review *AcceptanceEvidence
	}
	scopes := map[scopeKey]reports{}
	// Iterate in stored chronological order; later evidence supersedes an
	// earlier outcome only under identical conditions and the same role.
	for _, ev := range history {
		if ev.Correction != nil || ev.Scope.Target.Revision != head || ev.Iteration != card.Iteration || assertions[ev.Scope.CriterionID] != ev.Scope.Assertion {
			continue
		}
		key := scopeKey{ev.Scope.CriterionID, ev.Scope.Target}
		latest := scopes[key]
		switch ev.Role {
		case EngineerDev:
			latest.dev = &ev
		case EngineerReview:
			latest.review = &ev
		}
		scopes[key] = latest
	}
	failed := func(ev *AcceptanceEvidence) bool {
		return ev != nil && (ev.Outcome == "failed" || ev.Outcome == "blocked")
	}
	for key, latest := range scopes {
		if failed(latest.review) && !u.knownBaselineFailure(ctx, card, head, latest.review, history, comments) {
			return invalidf("审查验收项 %s 在当前版本和条件下未通过或被阻塞，不能批准", key.criterion)
		}
	}
	for key, latest := range scopes {
		if !failed(latest.dev) {
			continue
		}
		if latest.review == nil || latest.review.Outcome != "passed" {
			return invalidf("研发验收项 %s 在当前版本和条件下未通过或被阻塞，需独立复核", key.criterion)
		}
		// A reviewer pass only clears a dev failure on the exact same tested
		// scope, with its source and independent run still available.
		rows, err := u.timedTest.ListByCard(ctx, card.ID)
		if err != nil {
			return wrapDB("读取验收运行", err)
		}
		runs := map[string]TestRun{}
		for _, row := range rows {
			runs[row.ID] = row.Run
		}
		sources := map[int64]*Comment{}
		for _, comment := range comments {
			sources[comment.ID] = comment
		}
		criterion := AcceptanceCriterion{ID: key.criterion, Assertion: assertions[key.criterion]}
		status := acceptanceStatus(criterion, &key.target, []AcceptanceEvidence{*latest.review}, runs, sources, EngineerReview)
		if status.State != "valid" {
			return invalidf("研发验收项 %s 的失败尚未有有效独立复核", key.criterion)
		}
	}
	return nil
}
