package kanban_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
)

func TestRepeatedReviewFailureStopsClaims(t *testing.T) {
	ctx := t.Context()
	e := newClaimEnv(t)
	_, _, reviewer := e.twoDevOneReview(t)
	card := e.card(t, colReview, "Repeated review failure")
	actor := agentNamed("reviewer")
	for i := 1; i <= 4; i++ {
		if _, err := e.core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID}); err != nil {
			t.Fatal(err)
		}
		review := &kanban.FailedReview{Summary: "Failed actual regression", Blockers: []kanban.ReworkItem{{ID: fmt.Sprintf("R%d-01", i), Text: "same timeout in upload"}}}
		if _, err := e.core.MoveCard(ctx, actor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing), ReturnReason: "defect", FailedReview: review}); err != nil {
			t.Fatal(err)
		}
		if i < 4 {
			if _, err := e.core.MoveCard(ctx, testAgent, card.ID, kanban.MoveCardInput{ColumnID: e.col(colReview)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{}); err == nil {
		t.Fatal("four actual failed reviews must stop ordinary claims")
	}
	if picked, err := e.core.NextCard(ctx, testAgent, e.board.ID, kanban.NextCardInput{ColumnID: e.col(colDoing), FreshOnly: true}); err != nil || picked != nil {
		t.Fatalf("automatic selector must skip paused card: %+v %v", picked, err)
	}
	if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{DesktopDispatch: true}); err == nil {
		t.Fatal("desktop must not bypass loop pause")
	}
	if _, err := e.core.AddComment(ctx, testActor, card.ID, "New diagnostic information: verify the upload server timer"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{}); err == nil {
		t.Fatal("human feedback must not silently reset global guard budget")
	}
	guard := agentNamed("scheduler-guard")
	held, err := e.core.ClaimReviewGuard(ctx, guard, card.ID, kanban.ClaimReviewGuardInput{EngineerID: reviewer.ID})
	if err != nil || held == nil {
		t.Fatalf("missing guard claim: %+v %v", held, err)
	}
	if _, err := e.core.FinishCard(ctx, guard, card.ID, kanban.FinishCardInput{Summary: "false approval"}); err == nil {
		t.Fatal("guard lease allowed ordinary handoff")
	}
	if _, err := e.core.ClaimCard(ctx, guard, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID}); err == nil {
		t.Fatal("guard lease allowed normal claim")
	}
	var commentID int64
	for _, row := range held.Comments {
		if row.Body != "" {
			commentID = row.ID
		}
	}
	in := kanban.ResolveReviewGuardInput{Version: held.Version, EngineerID: reviewer.ID, FeedbackDigest: kanban.DispatchFeedbackDigest(held.Comments, guard.Name), Decision: kanban.ReviewGuardDecision{Action: "continue", Reason: "New targeted diagnosis is feasible", RootCause: "verify server deadline propagation using an isolated timer", EvidenceIDs: []int64{commentID}, Targets: []string{"R4-01"}, EstimatedTokens: 1000, SuccessProbability: 65}}
	if err := e.core.ResolveReviewGuard(ctx, guard, card.ID, in); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{}); err != nil {
		t.Fatalf("guard approved one recovery: %v", err)
	}
}

func TestFailedReviewDependenciesAtomic(t *testing.T) {
	ctx := t.Context()
	e := newClaimEnv(t)
	_, _, reviewer := e.twoDevOneReview(t)
	card := e.card(t, colReview, "review")
	old := e.card(t, colDone, "previous dependency")
	dep := e.card(t, colTodo, "needed prerequisite")
	cycle := e.card(t, colTodo, "cycle")
	actor := agentNamed("reviewer")
	if _, err := e.core.UpdateCard(ctx, testActor, cycle.ID, kanban.UpdateCardInput{WaitsOn: &[]int64{card.ID}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.UpdateCard(ctx, testActor, card.ID, kanban.UpdateCardInput{WaitsOn: &[]int64{old.ID}}); err != nil {
		t.Fatal(err)
	}
	original, err := e.core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, ids := range [][]int64{{card.ID}, {cycle.ID}, {99999}, {dep.ID, cycle.ID}} {
		r := &kanban.FailedReview{Summary: "Blocked by prerequisite", Blockers: []kanban.ReworkItem{{ID: "R1-01", Text: "missing dependency"}}, DependencyIDs: ids}
		if _, err := e.core.MoveCard(ctx, actor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing), ReturnReason: "defect", FailedReview: r}); err == nil {
			t.Fatal("invalid dependencies accepted", ids)
		}
		got, err := e.core.GetCardDetail(ctx, card.ID)
		if err != nil || !got.ClaimActive || got.ColumnID != original.ColumnID || !slices.Equal(got.WaitsOn, original.WaitsOn) || len(got.Comments) != len(original.Comments) || got.Version != original.Version {
			t.Fatalf("transaction changed on rejection: %+v %v", got, err)
		}
	}
	r := &kanban.FailedReview{Summary: "Blocked by prerequisite", Blockers: []kanban.ReworkItem{{ID: "R1-01", Text: "missing dependency"}}, DependencyIDs: []int64{dep.ID, old.ID}}
	if _, err := e.core.MoveCard(ctx, actor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing), ReturnReason: "defect", FailedReview: r}); err != nil {
		t.Fatal(err)
	}
	got, err := e.core.GetCardDetail(ctx, card.ID)
	if err != nil || !got.Waiting || got.ClaimActive || !slices.Equal(got.WaitsOn, []int64{old.ID, dep.ID}) || len(got.Comments) != len(original.Comments)+1 {
		t.Fatalf("atomic return lost state: %+v %v", got, err)
	}
	if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{}); err == nil {
		t.Fatal("unmet prerequisite must prevent claim")
	}
	if e.stored(t, dep.ID).Version != dep.Version {
		t.Fatal("review changed another card")
	}
	if _, err := e.core.MoveCard(ctx, testActor, dep.ID, kanban.MoveCardInput{ColumnID: e.col(colDone)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{}); err != nil {
		t.Fatal("delivered dependency should unblock", err)
	}
}

func TestReviewLoopNewEvidenceOrDifferentFailure(t *testing.T) {
	ctx := t.Context()
	e := newClaimEnv(t)
	_, _, reviewer := e.twoDevOneReview(t)
	card := e.card(t, colReview, "review")
	actor := agentNamed("reviewer")
	for i, detail := range []struct {
		blocker, evidence string
		want              int
	}{
		{"timeout", "", 1},
		{"timeout", "", 2},
		{"timeout", "timer trace shows deadline is computed from stale generation", 1},
		{"timeout", "timer trace shows deadline is computed from stale generation", 2},
	} {
		if _, err := e.core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID}); err != nil {
			t.Fatal(err)
		}
		review := &kanban.FailedReview{Summary: "actual failed check", Blockers: []kanban.ReworkItem{{ID: fmt.Sprintf("R%d-01", i+1), Text: detail.blocker}}, RootCauseEvidence: detail.evidence}
		if detail.evidence != "" {
			// New run and intentionally different caller labels/revision: the
			// same terminal unscoped source must not repeatedly reset the loop.
			run, err := e.core.StartTestRun(ctx, actor, kanban.StartTestInput{
				CardID: card.ID, RequestID: fmt.Sprintf("trace%d", i), Revision: strings.Repeat(fmt.Sprintf("%x", i), 40),
				Environment: fmt.Sprintf("linux%d", i), Command: fmt.Sprintf("test%d", i), Scope: fmt.Sprintf("scope%d", i),
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = e.core.FinishTestRun(ctx, actor, kanban.FinishTestInput{CardID: card.ID, RunID: run.ID, ExitCode: new(1)}); err != nil {
				t.Fatal(err)
			}
			review.RootCauseTestID = run.ID
		}
		if _, err := e.core.MoveCard(ctx, actor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing), ReturnReason: "defect", FailedReview: review}); err != nil {
			t.Fatal(err)
		}
		state := e.stored(t, card.ID).ReviewLoop
		if state == nil || state.Blocked != (i == 3) || state.Total != i+1 || state.Count != detail.want {
			t.Fatalf("unexpected round %d: %+v", i+1, state)
		}
		if i < 3 {
			if _, err := e.core.MoveCard(ctx, testAgent, card.ID, kanban.MoveCardInput{ColumnID: e.col(colReview)}); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestStableReviewFailureKeysAndProofGate(t *testing.T) {
	ctx := t.Context()
	e := newClaimEnv(t)
	_, _, reviewer := e.twoDevOneReview(t)
	card := e.card(t, colReview, "review")
	actor := agentNamed("reviewer")
	for i := 1; i <= 4; i++ {
		if _, err := e.core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID}); err != nil {
			t.Fatal(err)
		}
		r := &kanban.FailedReview{Summary: "actual failed regression", FailureKeys: []string{"upload.timeout", fmt.Sprintf("other.issue.%d", i)}, Blockers: []kanban.ReworkItem{{ID: fmt.Sprintf("R%d-01", i), Text: fmt.Sprintf("paraphrased timeout %d", i)}, {ID: fmt.Sprintf("R%d-02", i), Text: fmt.Sprintf("other defect %d", i)}}}
		if i == 3 {
			bad := *r
			bad.RootCauseEvidence = "new words do not prove new diagnosis"
			if _, err := e.core.MoveCard(ctx, actor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing), ReturnReason: "defect", FailedReview: &bad}); err == nil {
				t.Fatal("free-text root cause bypassed proof gate")
			}
			if got := e.stored(t, card.ID); got.ReviewLoop.Count != 2 || got.ColumnID != e.col(colReview) || got.ClaimedBy != actor.Name {
				t.Fatal("rejected proof mutated state", got)
			}
		}
		if _, err := e.core.MoveCard(ctx, actor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing), ReturnReason: "defect", FailedReview: r}); err != nil {
			t.Fatal(err)
		}
		got := e.stored(t, card.ID)
		if got.ReviewLoop.Count != i || got.ReviewLoop.Blocked != (i == 4) {
			t.Fatalf("stable key in round %d did not count: %+v", i, got.ReviewLoop)
		}
		if i < 4 {
			if _, err := e.core.MoveCard(ctx, testAgent, card.ID, kanban.MoveCardInput{ColumnID: e.col(colReview)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := e.core.MoveCard(ctx, testAgent, card.ID, kanban.MoveCardInput{ColumnID: e.col(colReview)}); err == nil {
		t.Fatal("paused card bypassed gate via direct move")
	}
}

func TestRootCauseProofRejectsUnrecordedTest(t *testing.T) {
	ctx := t.Context()
	e := newClaimEnv(t)
	_, _, reviewer := e.twoDevOneReview(t)
	card := e.card(t, colReview, "review")
	actor := agentNamed("reviewer")
	if _, err := e.core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID}); err != nil {
		t.Fatal(err)
	}
	line, err := kanban.TestReceiptLine(kanban.TestReceipt{ID: "claimed-run", Revision: strings.Repeat("a", 40), Environment: "linux", Command: "test", Scope: "diagnostic", Start: 100, End: 101, State: "failed", Exit: "1", Intent: "normal", Evidence: "arbitrary-label"})
	if err != nil {
		t.Fatal(err)
	}
	review := &kanban.FailedReview{Summary: "Observed failure\n" + line, Blockers: []kanban.ReworkItem{{ID: "R1-01", Text: "timeout"}}, RootCauseEvidence: "A claimed new diagnosis", RootCauseTestID: "claimed-run"}
	if _, err := e.core.MoveCard(ctx, actor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing), ReturnReason: "defect", FailedReview: review}); err == nil {
		t.Fatal("self-reported legacy line was accepted as a current durable test")
	}
	if got := e.stored(t, card.ID); got.ColumnID != e.col(colReview) || got.ReviewLoop != nil || got.ClaimedBy != actor.Name {
		t.Fatal("invalid proof changed card", got)
	}
}

func TestRootCauseProofRequiresCurrentCompletedReviewRun(t *testing.T) {
	ctx := t.Context()
	now := claimNow
	e := newCardEnv(t, kanban.WithClock(func() time.Time { return now }))
	_, _, reviewer := e.twoDevOneReview(t)
	card := e.card(t, colReview, "review")
	actor := agentNamed("reviewer")
	claim := func() {
		t.Helper()
		if _, err := e.core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID}); err != nil {
			t.Fatal(err)
		}
	}
	start := func(req string) kanban.TestRun {
		t.Helper()
		run, err := e.core.StartTestRun(ctx, actor, kanban.StartTestInput{CardID: card.ID, RequestID: req, Revision: strings.Repeat("a", 40), Environment: "linux", Command: "test", Scope: "scope"})
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	move := func(id string) error {
		r := &kanban.FailedReview{Summary: "Actual observation", Blockers: []kanban.ReworkItem{{ID: "R1-01", Text: "timeout"}}}
		if id != "" {
			r.RootCauseEvidence = "Root cause observation"
			r.RootCauseTestID = id
		}
		_, err := e.core.MoveCard(ctx, actor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing), ReturnReason: "defect", FailedReview: r})
		return err
	}
	claim()
	old := start("old")
	if _, err := e.core.FinishTestRun(ctx, actor, kanban.FinishTestInput{CardID: card.ID, RunID: old.ID, ExitCode: new(1)}); err != nil {
		t.Fatal(err)
	}
	if err := move(""); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	if _, err := e.core.MoveCard(ctx, testAgent, card.ID, kanban.MoveCardInput{ColumnID: e.col(colReview)}); err != nil {
		t.Fatal(err)
	}
	claim()
	if err := move(old.ID); err == nil {
		t.Fatal("prior review run accepted")
	}
	running := start("running")
	if err := move(running.ID); err == nil {
		t.Fatal("unfinished run accepted")
	}
	if _, err := e.core.FinishTestRun(ctx, actor, kanban.FinishTestInput{CardID: card.ID, RunID: running.ID, Interrupted: true}); err != nil {
		t.Fatal(err)
	}
	if err := move(running.ID); err == nil {
		t.Fatal("interrupted run accepted")
	}
	fresh := start("fresh")
	if _, err := e.core.FinishTestRun(ctx, actor, kanban.FinishTestInput{CardID: card.ID, RunID: fresh.ID, ExitCode: new(2)}); err != nil {
		t.Fatal(err)
	}
	if err := move(fresh.ID); err != nil {
		t.Fatalf("new recorded test rejected: %v", err)
	}
}

func TestReviewGuardDependencyAndFencedRecovery(t *testing.T) {
	ctx := t.Context()
	e := newClaimEnv(t)
	_, _, reviewer := e.twoDevOneReview(t)
	card := e.card(t, colReview, "Guard dependency")
	cycle := e.card(t, colTodo, "A cycle")
	if _, err := e.core.UpdateCard(ctx, testActor, cycle.ID, kanban.UpdateCardInput{WaitsOn: &[]int64{card.ID}}); err != nil {
		t.Fatal(err)
	}
	actor := agentNamed("reviewer")
	guard := agentNamed("guard")
	fail := func(i int) {
		t.Helper()
		if _, err := e.core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID}); err != nil {
			t.Fatal(err)
		}
		f := &kanban.FailedReview{Summary: "Real failed review with distinct failure", Blockers: []kanban.ReworkItem{{ID: fmt.Sprintf("R%d-01", i), Text: fmt.Sprintf("distinct defect %d", i)}}}
		if _, err := e.core.MoveCard(ctx, actor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing), ReturnReason: "defect", FailedReview: f}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 4; i++ {
		fail(i)
		if i < 4 {
			if got, err := e.core.ClaimReviewGuard(ctx, guard, card.ID, kanban.ClaimReviewGuardInput{EngineerID: reviewer.ID}); err != nil || got != nil {
				t.Fatalf("early guard %d: %+v %v", i, got, err)
			}
			if _, err := e.core.MoveCard(ctx, testActor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colReview)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	claim, err := e.core.ClaimReviewGuard(ctx, guard, card.ID, kanban.ClaimReviewGuardInput{EngineerID: reviewer.ID})
	if err != nil || claim == nil {
		t.Fatal(err)
	}
	if _, err = e.core.ClaimReviewGuard(ctx, agentNamed("other"), card.ID, kanban.ClaimReviewGuardInput{EngineerID: reviewer.ID}); err == nil {
		t.Fatal("duplicate guard claim")
	}
	if _, err = e.core.ReleaseCard(ctx, guard, card.ID); err == nil {
		t.Fatal("ordinary release bypasses guard version fence")
	}
	decision := kanban.ResolveReviewGuardInput{Version: claim.Version, EngineerID: reviewer.ID, FeedbackDigest: kanban.DispatchFeedbackDigest(claim.Comments, guard.Name), Decision: kanban.ReviewGuardDecision{Action: "dependency", Reason: "An independently blocking prerequisite", DependencyIDs: []int64{cycle.ID}, NewDependencies: []kanban.ReviewGuardDependency{{Title: "Needed task", Description: "Actual acceptance: prerequisite resolves the missing test setup", EvidenceType: "backend"}}}}
	if err = e.core.ResolveReviewGuard(ctx, guard, card.ID, decision); err == nil {
		t.Fatal("cycle allowed")
	}
	got, err := e.core.GetCardDetail(ctx, card.ID)
	if err != nil || got.Version != claim.Version || !got.ClaimActive || len(got.WaitsOn) != 0 || len(got.Comments) != len(claim.Comments) {
		t.Fatalf("rollback failed %+v %v", got, err)
	}
	decision.Decision.DependencyIDs = nil
	if err = e.core.ResolveReviewGuard(ctx, guard, card.ID, decision); err != nil {
		t.Fatal(err)
	}
	got, err = e.core.GetCardDetail(ctx, card.ID)
	if err != nil || got.ClaimActive || !got.Waiting || len(got.WaitsOn) != 1 || got.ReviewLoop.Decision.Action != "dependency" {
		t.Fatalf("atomic prerequisite failed %+v %v", got, err)
	}
	if _, err = e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{}); err == nil {
		t.Fatal("premature recovery before prerequisite delivery")
	}
	if _, err = e.core.MoveCard(ctx, testActor, got.WaitsOn[0], kanban.MoveCardInput{ColumnID: e.col(colDone)}); err != nil {
		t.Fatal(err)
	}
	if _, err = e.core.MoveCard(ctx, testActor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colReview)}); err != nil {
		t.Fatal(err)
	}
	fail(5)
	fifth, err := e.core.ClaimReviewGuard(ctx, guard, card.ID, kanban.ClaimReviewGuardInput{EngineerID: reviewer.ID})
	if err != nil || fifth == nil || fifth.ReviewLoop.Total != 5 {
		t.Fatalf("fifth failure was not guarded: %+v %v", fifth, err)
	}
	if _, err = e.core.AddComment(ctx, testActor, card.ID, "new feedback changes the guard input"); err != nil {
		t.Fatal(err)
	}
	stale := kanban.ResolveReviewGuardInput{Version: fifth.Version, EngineerID: reviewer.ID, FeedbackDigest: kanban.DispatchFeedbackDigest(fifth.Comments, guard.Name), Decision: kanban.ReviewGuardDecision{Action: "inbox", Reason: "No path"}}
	if err = e.core.ResolveReviewGuard(ctx, guard, card.ID, stale); err == nil {
		t.Fatal("stale guard applied")
	}
	if err = e.core.ReleaseReviewGuard(ctx, guard, card.ID, kanban.ReleaseReviewGuardInput{Version: fifth.Version, EngineerID: reviewer.ID, Failure: "superseded"}); err != nil {
		t.Fatal(err)
	}
	got, err = e.core.GetCardDetail(ctx, card.ID)
	if err != nil || got.ClaimActive || !got.ReviewLoop.GuardPending || got.ColumnID != e.col(colDoing) {
		t.Fatalf("stale guard release not safely fenced: %+v %v", got, err)
	}
}

func TestReviewGuardRestartAndStableDiagnosisFence(t *testing.T) {
	ctx := t.Context()
	now := claimNow
	e := newCardEnv(t, kanban.WithClock(func() time.Time { return now }))
	_, _, reviewer := e.twoDevOneReview(t)
	card := e.card(t, colReview, "Guard lifetime")
	actor, guard := agentNamed("reviewer"), agentNamed("guard")
	fail := func(i int) {
		t.Helper()
		if _, err := e.core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID}); err != nil {
			t.Fatal(err)
		}
		f := &kanban.FailedReview{Summary: "Real failure", Blockers: []kanban.ReworkItem{{ID: fmt.Sprintf("R%d-01", i), Text: "same regression"}}}
		if _, err := e.core.MoveCard(ctx, actor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing), ReturnReason: "defect", FailedReview: f}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 4; i++ {
		fail(i)
		if i != 4 {
			if _, err := e.core.MoveCard(ctx, testActor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colReview)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	restart := func() { e.core = kanban.NewCore(e.db, kanban.WithClock(func() time.Time { return now })) }
	restart()
	first, err := e.core.ClaimReviewGuard(ctx, guard, card.ID, kanban.ClaimReviewGuardInput{EngineerID: reviewer.ID, LeaseMinutes: 5})
	if err != nil || first == nil {
		t.Fatal(err)
	}
	// Simulate an interrupted host with an expired persisted lease and then a
	// new scheduler process claiming as exactly the same named guard.
	now = now.Add(6 * time.Minute)
	restart()
	second, err := e.core.ClaimReviewGuard(ctx, guard, card.ID, kanban.ClaimReviewGuardInput{EngineerID: reviewer.ID, LeaseMinutes: 5})
	if err != nil || second == nil {
		t.Fatal(err)
	}
	if first.ReviewLoop.GuardLeaseVersion == second.ReviewLoop.GuardLeaseVersion || second.ReviewLoop.GuardAttempts != 2 || second.ReviewLoop.Total != 4 {
		t.Fatal("restart reset budget or lease")
	}
	if err = e.core.ReleaseReviewGuard(ctx, guard, card.ID, kanban.ReleaseReviewGuardInput{Version: first.ReviewLoop.GuardLeaseVersion, EngineerID: reviewer.ID}); err == nil {
		t.Fatal("late old release revoked a replacement")
	}
	receipt := kanban.ResolveReviewGuardInput{Version: second.ReviewLoop.GuardLeaseVersion, EngineerID: reviewer.ID, FeedbackDigest: kanban.DispatchFeedbackDigest(second.Comments, guard.Name), Decision: kanban.ReviewGuardDecision{Action: "continue", Reason: "New hypothesis", RootCause: "Wrong timer generation", EvidenceIDs: []int64{second.Comments[len(second.Comments)-1].ID}, Targets: []string{"R4-01"}, EstimatedTokens: 1000, SuccessProbability: 70}}
	if err = e.core.ResolveReviewGuard(ctx, guard, card.ID, receipt); err != nil {
		t.Fatal(err)
	}
	if _, err = e.core.MoveCard(ctx, testActor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colReview)}); err != nil {
		t.Fatal(err)
	}
	fail(5)
	restart()
	fifth, err := e.core.ClaimReviewGuard(ctx, guard, card.ID, kanban.ClaimReviewGuardInput{EngineerID: reviewer.ID})
	if err != nil || fifth == nil {
		t.Fatal(err)
	}
	receipt.Version = fifth.ReviewLoop.GuardLeaseVersion
	receipt.FeedbackDigest = kanban.DispatchFeedbackDigest(fifth.Comments, guard.Name)
	receipt.Decision.Targets = []string{"R5-01"}
	receipt.Decision.RootCause = "  wrong   timer GENERATION "
	if err = e.core.ResolveReviewGuard(ctx, guard, card.ID, receipt); err == nil {
		t.Fatal("same root cause was accepted with changed blocker number")
	}
	receipt.Decision.RootCause = "New evidence indicates a disconnected transport"
	if err = e.core.ResolveReviewGuard(ctx, guard, card.ID, receipt); err != nil {
		t.Fatal(err)
	}
	if _, err = e.core.MoveCard(ctx, testActor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDone)}); err != nil {
		t.Fatal(err)
	}
	delivered := e.stored(t, card.ID)
	if delivered.ReviewLoop == nil || delivered.ReviewLoop.Total != 5 || delivered.ReviewLoopBlocked() || len(delivered.ReviewLoop.Targets) != 0 || len(delivered.ReviewLoop.DecisionFingerprints) != 2 {
		t.Fatalf("delivery reset lifetime budget or retained stale guard state: %+v", delivered.ReviewLoop)
	}
}

func TestReviewGuardLegacyHistoryReconciliation(t *testing.T) {
	ctx := t.Context()
	e := newClaimEnv(t)
	_, _, reviewer := e.twoDevOneReview(t)
	card := e.card(t, colReview, "Legacy blocked state")
	review := agentNamed(reviewer.Name)
	guard := agentNamed("guard")
	for i := 1; i <= 4; i++ {
		if _, err := e.core.ClaimCard(ctx, review, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID}); err != nil {
			t.Fatal(err)
		}
		f := &kanban.FailedReview{Summary: "Review failed", Blockers: []kanban.ReworkItem{{ID: fmt.Sprintf("R%d-01", i), Text: fmt.Sprintf("actual issue %d", i)}}}
		if _, err := e.core.MoveCard(ctx, review, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing), ReturnReason: "defect", FailedReview: f}); err != nil {
			t.Fatal(err)
		}
		if i < 3 {
			if _, err := e.core.MoveCard(ctx, testActor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colReview)}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		stored := e.stored(t, card.ID)
		stored.ReviewLoop = &kanban.ReviewLoopState{Blocked: true, Count: 3}
		if err := e.db.Card().Save(ctx, stored); err != nil {
			t.Fatal(err)
		}
		claim, err := e.core.ClaimReviewGuard(ctx, guard, card.ID, kanban.ClaimReviewGuardInput{EngineerID: reviewer.ID})
		if err != nil {
			t.Fatal(err)
		}
		if i == 3 {
			if claim != nil {
				t.Fatal("legacy third round must not launch a guard")
			}
			got := e.stored(t, card.ID)
			if got.ReviewLoop.Total != 3 || got.ReviewLoop.GuardPending || len(got.ReviewLoop.Targets) != 1 || got.ReviewLoop.Targets[0].Text != "actual issue 3" {
				t.Fatalf("legacy targeted recovery lost evidence: %+v", got.ReviewLoop)
			}
			if _, err := e.core.MoveCard(ctx, testActor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colReview)}); err != nil {
				t.Fatal(err)
			}
		} else if claim == nil || claim.ReviewLoop.Total != 4 || claim.ReviewLoop.Targets[0].Text != "actual issue 4" || claim.ReviewLoop.ReviewerID != reviewer.ID {
			t.Fatalf("legacy historical review budget lost: %+v", claim.ReviewLoop)
		}
	}
}
