package kanban_test

import (
	"slate-kanban/internal/core/kanban"
	"strings"
	"testing"
)

func TestReviewWaitCoversLocalWorkAndMixedExternalSubcheck(t *testing.T) {
	e := newCardEnv(t)
	ctx := t.Context()
	_, _, reviewer := e.twoDevOneReview(t)
	card := e.card(t, colReview, "Import fixture")
	for _, c := range []kanban.AcceptanceCriterion{{ID: "api", Assertion: "API and database"}, {ID: "office", Assertion: "Local import and native Office"}, {ID: "identity", Assertion: "Stable exact person ID"}} {
		if err := e.core.PutAcceptanceCriterion(ctx, testActor, card.ID, c); err != nil {
			t.Fatal(err)
		}
	}
	held, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID})
	if err != nil {
		t.Fatal(err)
	}
	head := strings.Repeat("a", 40)
	check := func(wait *kanban.ReviewWait) error {
		return e.core.ValidateReviewWait(ctx, testAgent, held, head, wait)
	}
	if err = check(nil); err == nil {
		t.Fatal("legacy bare waiting applied as new formal decision")
	}
	wait := &kanban.ReviewWait{ExternalBlockers: []kanban.ReviewWaitBlocker{{Kind: "physical_environment", CriterionIDs: []string{"office"}, Check: "Native Office only", Observed: "Office application unavailable"}}, CompletedChecks: []kanban.ReviewWaitCheck{}, RemainingLocalChecks: []string{"api"}}
	if err = check(wait); err == nil {
		t.Fatal("unexecuted local API accepted")
	}
	wait.RemainingLocalChecks = []string{}
	if err = check(wait); err == nil {
		t.Fatal("unexplained independent matrix checks accepted")
	}
	wait.CompletedChecks = []kanban.ReviewWaitCheck{{CriterionID: "api", Evidence: "Actual local HTTP/PG observed", RunIDs: []string{"invented-run"}}, {CriterionID: "identity", Evidence: "Exact decimal value observed"}}
	if err = check(wait); err == nil {
		t.Fatal("invented run accepted")
	}
	// Existing actual independent pass is reusable; the mixed criterion does
	// not become passed merely because the local part was verified.
	scope := kanban.AcceptanceRunScope{CriterionID: "api", Assertion: "API and database", Target: kanban.AcceptanceTarget{Revision: head, Environment: "local", Binary: "fixture", Parameters: "actual"}}
	started, err := e.core.StartAcceptanceBatch(ctx, testAgent, kanban.StartAcceptanceBatchInput{CardID: card.ID, Runs: []kanban.AcceptanceBatchStart{{RequestID: "api-proof", Command: "api", Scope: "http-pg", Acceptance: scope}}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.core.FinishAcceptanceBatch(ctx, testAgent, kanban.FinishAcceptanceBatchInput{CardID: card.ID, SourceBody: "Actual fixture API and PG passed", Runs: []kanban.AcceptanceBatchFinish{{RunID: started[0].RunID, Scope: scope, Outcome: "passed", ExitCode: new(0)}}})
	if err != nil {
		t.Fatal(err)
	}
	// Reuse the recorded API run without a copied summary. Supply partial
	// review-reported local observation for the Office criterion.
	wait.CompletedChecks = []kanban.ReviewWaitCheck{{CriterionID: "identity", Evidence: "Exact decimal identity observed"}, {CriterionID: "office", Evidence: "Actual local workbook generator roundtrip, native Office not checked", RunIDs: []string{started[0].RunID}}}
	if err = check(wait); err == nil {
		t.Fatal("wrong scoped criterion run accepted")
	}
	partial, err := e.core.StartTestRun(ctx, testAgent, kanban.StartTestInput{CardID: card.ID, RequestID: "local-office-partial", Revision: head, Environment: "isolated", Command: "xlsx-local", Scope: "local-only"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.core.FinishTestRun(ctx, testAgent, kanban.FinishTestInput{CardID: card.ID, RunID: partial.ID, ExitCode: new(0)}); err != nil {
		t.Fatal(err)
	}
	wait.CompletedChecks[1].RunIDs = []string{partial.ID}
	if err = check(wait); err != nil {
		t.Fatalf("genuine mixed wait denied: %v", err)
	}
	matrix, err := e.core.GetAcceptanceMatrix(ctx, card.ID, &scope.Target)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range matrix.Items {
		if m.ID == "office" && m.Review.State == "valid" {
			t.Fatal("wait report became passing evidence")
		}
	}
	bad := *wait
	bad.ExternalBlockers = []kanban.ReviewWaitBlocker{{Kind: "physical_environment", CriterionIDs: []string{"other-card"}, Check: "Native Office", Observed: "Missing"}}
	if err = check(&bad); err == nil {
		t.Fatal("unknown criterion accepted")
	}
	stale, err := e.core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stale.PendingAcceptance || !stale.ClaimActive || stale.ColumnID != e.col(colReview) {
		t.Fatal("validation mutated card")
	}
}
