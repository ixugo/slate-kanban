package kanban_test

import (
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestAcceptanceBatchRestartAndIndependentRole(t *testing.T) {
	e := newCardEnv(t)
	ctx := t.Context()
	dev, _, review := e.twoDevOneReview(t)
	card := e.card(t, colDoing, "batch")
	if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{EngineerID: dev.ID}); err != nil {
		t.Fatal(err)
	}
	scope := kanban.AcceptanceRunScope{CriterionID: "config", Assertion: "actual fixture", Target: kanban.AcceptanceTarget{Revision: strings.Repeat("a", 40), Environment: "local", Binary: "not-applicable", Parameters: "fixture"}}
	start := kanban.StartAcceptanceBatchInput{CardID: card.ID, Runs: []kanban.AcceptanceBatchStart{{RequestID: "before-restart", Command: "fixture", Scope: "config", Acceptance: scope}}}
	started, err := e.core.StartAcceptanceBatch(ctx, testAgent, start)
	if err != nil {
		t.Fatal(err)
	}
	restarted := kanban.NewCore(e.db)
	retry, err := restarted.StartAcceptanceBatch(ctx, testAgent, start)
	if err != nil || retry[0].RunID != started[0].RunID || retry[0].State != "unknown" {
		t.Fatal(retry, err)
	}
	end := kanban.FinishAcceptanceBatchInput{CardID: card.ID, SourceBody: "unknown process cannot be attested", Runs: []kanban.AcceptanceBatchFinish{{RunID: started[0].RunID, Scope: scope, Outcome: "passed", ExitCode: new(0)}}}
	if _, err = restarted.FinishAcceptanceBatch(ctx, testAgent, end); err == nil {
		t.Fatal("unknown run falsely became passed")
	}
	end.Runs[0].Outcome = "blocked"
	end.Runs[0].ExitCode = nil
	end.Runs[0].Interrupted = true
	if got, err := restarted.FinishAcceptanceBatch(ctx, testAgent, end); err != nil || got[0].State != "interrupted" {
		t.Fatal(got, err)
	}
	start.Runs[0].RequestID = "fresh"
	start.Runs[0].Rerun = true
	fresh, err := restarted.StartAcceptanceBatch(ctx, testAgent, start)
	if err != nil {
		t.Fatal(err)
	}
	end.Runs[0].RunID = fresh[0].RunID
	end.Runs[0].Outcome = "passed"
	end.Runs[0].Interrupted = false
	end.Runs[0].ExitCode = new(0)
	end.SourceBody = "actual rerun passed"
	if _, err = restarted.FinishAcceptanceBatch(ctx, testAgent, end); err != nil {
		t.Fatal(err)
	}
	if _, err = restarted.ReleaseCard(ctx, testAgent, card.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = restarted.MoveCard(ctx, testActor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colReview)}); err != nil {
		t.Fatal(err)
	}
	if _, err = restarted.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{EngineerID: review.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err = restarted.FinishAcceptanceBatch(ctx, testAgent, end); err == nil {
		t.Fatal("developer run reused by independent reviewer")
	}
	m, err := restarted.GetAcceptanceMatrix(ctx, card.ID, &scope.Target)
	if err != nil || m.Items[0].Development.State != "valid" || m.Items[0].Review.State != "unknown" {
		t.Fatal(m, err)
	}
}
