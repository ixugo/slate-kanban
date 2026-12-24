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

func TestAcceptanceSuiteBindsSeveralAssertionsToOneActualRun(t *testing.T) {
	e := newCardEnv(t)
	ctx := t.Context()
	card, err := e.core.CreateCard(ctx, testActor, e.board.ID, kanban.CreateCardInput{Title: "suite", Description: "## 验收标准\n- A实际验证\n- B实际验证\n- C尚未验证", ColumnID: e.col(colDoing)})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{})
	if err != nil {
		t.Fatal(err)
	}
	fenced := kanban.WithAcceptanceFence(ctx, kanban.NewAcceptanceFence(claim, testAgent))
	m, err := e.core.GetAcceptanceMatrix(ctx, card.ID, nil)
	if err != nil || len(m.Items) != 3 {
		t.Fatal(m, err)
	}
	target := kanban.AcceptanceTarget{Revision: strings.Repeat("a", 40), Environment: "isolated", Binary: "not-applicable", Parameters: "one-suite"}
	a, b, c := m.Items[0].AcceptanceCriterion, m.Items[1].AcceptanceCriterion, m.Items[2].AcceptanceCriterion
	scope := kanban.AcceptanceRunScope{CriterionID: a.ID, Assertion: a.Assertion, Target: target}
	start := kanban.StartAcceptanceBatchInput{CardID: card.ID, Runs: []kanban.AcceptanceBatchStart{{RequestID: "actual-suite", Command: "suite", Scope: "all", Acceptance: scope, AdditionalAcceptance: []kanban.AcceptanceCriterion{b, c}}}}
	started, err := e.core.StartAcceptanceBatch(fenced, testAgent, start)
	if err != nil || len(started) != 1 {
		t.Fatal(started, err)
	}
	retry, err := e.core.StartAcceptanceBatch(fenced, testAgent, start)
	if err != nil || retry[0].RunID != started[0].RunID {
		t.Fatal(retry, err)
	}
	end := kanban.FinishAcceptanceBatchInput{CardID: card.ID, SourceBody: "实际 suite 验证 A 和 B，C 尚无独立结论", Runs: []kanban.AcceptanceBatchFinish{{RunID: started[0].RunID, Scope: scope, Outcome: "passed", ExitCode: new(0), AdditionalEvidence: []kanban.AcceptanceBatchObservation{{CriterionID: b.ID, Assertion: b.Assertion, Outcome: "passed"}}}}}
	// Attempt to add an assertion not bound when the process started. The
	// entire terminal write is rolled back, even if suite exit was zero.
	unbound := kanban.AcceptanceCriterion{ID: "outside", Assertion: "未预绑定"}
	if err := e.core.PutAcceptanceCriterion(fenced, testAgent, card.ID, unbound); err != nil {
		t.Fatal(err)
	}
	bad := end
	bad.Runs = []kanban.AcceptanceBatchFinish{end.Runs[0]}
	bad.Runs[0].AdditionalEvidence = []kanban.AcceptanceBatchObservation{{CriterionID: unbound.ID, Assertion: unbound.Assertion, Outcome: "passed"}}
	if _, err = e.core.FinishAcceptanceBatch(fenced, testAgent, bad); err == nil {
		t.Fatal("未预绑定断言不能伪造通过")
	}
	out, err := e.core.FinishAcceptanceBatch(fenced, testAgent, end)
	if err != nil || len(out) != 1 || len(out[0].AdditionalEvidence) != 1 || out[0].SourceCommentID != out[0].AdditionalEvidence[0].SourceCommentID {
		t.Fatal(out, err)
	}
	again, err := e.core.FinishAcceptanceBatch(fenced, testAgent, end)
	if err != nil || again[0].EvidenceCommentID != out[0].EvidenceCommentID || again[0].AdditionalEvidence[0].EvidenceCommentID != out[0].AdditionalEvidence[0].EvidenceCommentID {
		t.Fatal(again, err)
	}
	rows, err := e.db.TimedTest().ListByCard(ctx, card.ID)
	if err != nil || len(rows) != 1 || rows[0].Run.State != "passed" {
		t.Fatal(rows, err)
	}
	m, err = e.core.GetAcceptanceMatrix(ctx, card.ID, &target)
	if err != nil || len(m.History) != 2 {
		t.Fatal(m, err)
	}
	states := map[string]string{}
	for _, item := range m.Items {
		states[item.ID] = item.Development.State
		if item.Review.State != "unknown" {
			t.Fatal("研发 suite 不能冒充审查")
		}
	}
	if states[a.ID] != "valid" || states[b.ID] != "valid" || states[c.ID] != "unknown" || states[unbound.ID] != "unknown" {
		t.Fatal(states)
	}
}

func TestAcceptanceRetryKeepsFailedTargetAndApprovalFence(t *testing.T) {
	e := newCardEnv(t)
	ctx := t.Context()
	team := e.setEngineers(t, []member{{Name: "dev", Kind: kanban.EngineerDev, Prompt: "dev"}, {Name: "reviewer", Kind: kanban.EngineerReview, Prompt: "review"}})
	card := e.card(t, colReview, "fixture retry")
	if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{EngineerID: team[1].ID}); err != nil {
		t.Fatal(err)
	}
	head, base := strings.Repeat("a", 40), strings.Repeat("b", 40)
	scope := kanban.AcceptanceRunScope{CriterionID: "R5", Assertion: "valid random key", Target: kanban.AcceptanceTarget{Revision: head, Environment: "isolated", Binary: "not-applicable", Parameters: "normal"}}
	start := func(id string, acceptance kanban.AcceptanceRunScope, ref string) ([]kanban.AcceptanceBatchStarted, error) {
		return e.core.StartAcceptanceBatch(ctx, testAgent, kanban.StartAcceptanceBatchInput{CardID: card.ID, Runs: []kanban.AcceptanceBatchStart{{RequestID: id, Command: "unit", Scope: "fixture", Acceptance: acceptance, RetryOfRunID: ref}}})
	}
	finish := func(id string, acceptance kanban.AcceptanceRunScope, exit int, body string) {
		t.Helper()
		outcome := "failed"
		if exit == 0 {
			outcome = "passed"
		}
		if _, err := e.core.FinishAcceptanceBatch(ctx, testAgent, kanban.FinishAcceptanceBatchInput{CardID: card.ID, SourceBody: body, Runs: []kanban.AcceptanceBatchFinish{{RunID: id, Scope: acceptance, Outcome: outcome, ExitCode: &exit}}}); err != nil {
			t.Fatal(err)
		}
	}
	approve := func() error {
		detail, err := e.core.GetCardDetail(ctx, card.ID)
		if err != nil {
			return err
		}
		_, err = e.core.AddFencedReviewApproval(ctx, testAgent, card.ID, "actual review\nSlate review: "+base[:6]+".."+head[:6], detail.Version, detail.ClaimEngineerID, kanban.DispatchFeedbackDigest(detail.Comments, testAgent.Name), base, head, false)
		return err
	}
	initial, err := start("initial", scope, "")
	if err != nil {
		t.Fatal(err)
	}
	id := initial[0].RunID
	finish(id, scope, 9, "fixture invalid key")
	if err := approve(); err == nil {
		t.Fatal("failed target was approved")
	}
	wrong := scope
	wrong.Target.Parameters += " fixture fixed"
	if _, err := start("wrong-retry", wrong, id); err == nil {
		t.Fatal("changed target accepted as same-target retry")
	}
	wrongCriterion := scope
	wrongCriterion.CriterionID = "electron"
	if _, err := start("wrong-criterion", wrongCriterion, id); err == nil {
		t.Fatal("different criterion accepted as same-target retry")
	}
	differing, err := start("different-business-target", wrong, "")
	if err != nil {
		t.Fatal(err)
	}
	finish(differing[0].RunID, wrong, 0, "fixture fixed in different conditions")
	if err := approve(); err == nil {
		t.Fatal("passed different target cleared failed target")
	}
	if _, err := start("initial", scope, id); err == nil {
		t.Fatal("old failure UUID/request was reused")
	}
	actual, err := start("actual-retry", scope, id)
	if err != nil || actual[0].RunID == id || actual[0].Acceptance == nil || *actual[0].Acceptance != scope {
		t.Fatalf("retry scope not bound: %+v %v", actual, err)
	}
	if err := approve(); err == nil {
		t.Fatal("start alone cleared failure")
	}
	finish(actual[0].RunID, scope, 0, "fixture key alphabet corrected; exact same assertion passed")
	if err := approve(); err != nil {
		t.Fatalf("exact same fresh run could not satisfy gate: %v", err)
	}
	m, err := e.core.GetAcceptanceMatrix(ctx, card.ID, &scope.Target)
	if err != nil || len(m.History) != 3 || m.History[0].RunID != id || m.History[0].Outcome != "failed" {
		t.Fatalf("failure history lost: %+v %v", m, err)
	}
	report, err := e.core.CardTestRuns(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range report.Runs {
		if r.ID == actual[0].RunID && r.RetryOfRunID == id && r.Intent == "rerun" {
			found = true
		}
	}
	if !found {
		t.Fatal("retry identity not retained")
	}
	if _, err := e.core.ReleaseCard(ctx, testAgent, card.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.MoveCard(ctx, testActor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{EngineerID: team[0].ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := start("cross-role", scope, id); err == nil {
		t.Fatal("different role inherited failed run")
	}
	other := e.card(t, colReview, "other")
	if _, err := e.core.ReleaseCard(ctx, testAgent, card.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.ClaimCard(ctx, testAgent, other.ID, kanban.ClaimCardInput{EngineerID: team[1].ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.StartAcceptanceBatch(ctx, testAgent, kanban.StartAcceptanceBatchInput{CardID: other.ID, Runs: []kanban.AcceptanceBatchStart{{RequestID: "cross-card", Command: "unit", Scope: "fixture", Acceptance: scope, RetryOfRunID: id}}}); err == nil {
		t.Fatal("cross-card prior run reused")
	}
}

func TestAcceptanceRetryPreservesActualSuiteAssertionSet(t *testing.T) {
	e := newCardEnv(t)
	ctx := t.Context()
	card := e.card(t, colDoing, "suite retry")
	if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{}); err != nil {
		t.Fatal(err)
	}
	scope := kanban.AcceptanceRunScope{CriterionID: "a", Assertion: "actual A", Target: kanban.AcceptanceTarget{Revision: strings.Repeat("a", 40), Environment: "isolated", Binary: "not-applicable", Parameters: "same suite"}}
	second := kanban.AcceptanceCriterion{ID: "b", Assertion: "actual B"}
	start := kanban.StartAcceptanceBatchInput{CardID: card.ID, Runs: []kanban.AcceptanceBatchStart{{RequestID: "suite-1", Command: "suite", Scope: "ab", Acceptance: scope, AdditionalAcceptance: []kanban.AcceptanceCriterion{second}}}}
	prior, err := e.core.StartAcceptanceBatch(ctx, testAgent, start)
	if err != nil {
		t.Fatal(err)
	}
	exit := 1
	end := kanban.FinishAcceptanceBatchInput{CardID: card.ID, SourceBody: "actual suite failed", Runs: []kanban.AcceptanceBatchFinish{{RunID: prior[0].RunID, ExitCode: &exit, Scope: scope, Outcome: "failed", AdditionalEvidence: []kanban.AcceptanceBatchObservation{{CriterionID: second.ID, Assertion: second.Assertion, Outcome: "blocked"}}}}}
	if _, err := e.core.FinishAcceptanceBatch(ctx, testAgent, end); err != nil {
		t.Fatal(err)
	}
	retry := kanban.StartAcceptanceBatchInput{CardID: card.ID, Runs: []kanban.AcceptanceBatchStart{{RequestID: "suite-2", Command: "suite", Scope: "ab", RetryOfRunID: prior[0].RunID, RetryObservedRevision: scope.Target.Revision, RetryObservedDirty: new(false)}}}
	got, err := e.core.StartAcceptanceBatch(ctx, testAgent, retry)
	if err != nil || got[0].Acceptance == nil || *got[0].Acceptance != scope || len(got[0].AdditionalAcceptance) != 1 || got[0].AdditionalAcceptance[0] != second {
		t.Fatalf("original actual suite lost or changed: %+v %v", got, err)
	}
	exit = 0
	end.SourceBody = "suite fixed and both actual assertions passed"
	end.Runs[0].RunID = got[0].RunID
	end.Runs[0].Outcome = "passed"
	end.Runs[0].AdditionalEvidence[0].Outcome = "passed"
	if _, err := e.core.FinishAcceptanceBatch(ctx, testAgent, end); err != nil {
		t.Fatal(err)
	}
	m, err := e.core.GetAcceptanceMatrix(ctx, card.ID, &scope.Target)
	if err != nil || len(m.Items) != 2 || m.Items[0].Development.State != "valid" || m.Items[1].Development.State != "valid" || len(m.History) != 4 {
		t.Fatalf("actual suite did not independently satisfy both original conditions: %+v %v", m, err)
	}
}
