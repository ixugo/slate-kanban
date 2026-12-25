package kanban_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
)

func TestValidationGuardDoesNotCountTechnicalFailures(t *testing.T) {
	ctx := t.Context()
	e := newClaimEnv(t)
	dev, _, reviewer := e.twoDevOneReview(t)
	card := e.card(t, colReview, "Program validation")
	review := agentNamed("reviewer")
	if _, err := e.core.ClaimCard(ctx, review, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID}); err != nil {
		t.Fatal(err)
	}
	f := &kanban.FailedReview{Summary: "Actual technical regression", Blockers: []kanban.ReworkItem{{ID: "R1-01", Text: "actual defect"}}}
	if _, err := e.core.MoveCard(ctx, review, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing), ReturnReason: "defect", FailedReview: f}); err != nil {
		t.Fatal(err)
	}
	actor := agentNamed("developer")
	held, err := e.core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: dev.ID})
	if err != nil {
		t.Fatal(err)
	}
	input := kanban.ParkValidationGuardInput{Version: held.Version, EngineerID: dev.ID, FeedbackDigest: kanban.DispatchFeedbackDigest(held.Comments, actor.Name), Problem: "task_items[1].done is false", Attempts: 3, Profile: kanban.ReviewGuardProfile{Host: "codex", Model: "gpt-6.1-terra"}}
	if err = e.core.ParkValidationGuard(ctx, actor, card.ID, input); err == nil {
		t.Fatal("guard launched before four actual validation rejections")
	}
	input.Attempts = kanban.ValidationGuardAttempts
	if err = e.core.ParkValidationGuard(ctx, actor, card.ID, input); err != nil {
		t.Fatal(err)
	}
	got, err := e.core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ClaimActive || !got.ReviewLoop.GuardPending || got.ReviewLoop.Total != 1 || got.ReviewLoop.Validation == nil || got.ReviewLoop.Validation.Attempts != 4 || got.ReviewLoop.Validation.Phase != "development" || got.ReviewLoop.Validation.EvidenceID == 0 {
		t.Fatalf("validation created fake review or lost evidence: %+v", got.ReviewLoop)
	}
	round, _ := kanban.ReviewBatch(got.Comments)
	if round != 2 {
		t.Fatalf("validation falsely counted technical review: %d", round)
	}
	// Persisted freeze must survive service recreation.
	e.core = kanban.NewCore(e.db, kanban.WithClock(func() time.Time { return claimNow }))
	guard := agentNamed("guard")
	stopped, err := e.core.ClaimReviewGuard(ctx, guard, card.ID, kanban.ClaimReviewGuardInput{EngineerID: reviewer.ID})
	if err != nil || stopped == nil {
		t.Fatal(err)
	}
	if _, err = e.core.FinishCard(ctx, guard, card.ID, kanban.FinishCardInput{Summary: "false approval"}); err == nil {
		t.Fatal("validation guard approved itself")
	}
	d := kanban.ResolveReviewGuardInput{Version: stopped.ReviewLoop.GuardLeaseVersion, EngineerID: reviewer.ID, FeedbackDigest: kanban.DispatchFeedbackDigest(stopped.Comments, guard.Name), Decision: kanban.ReviewGuardDecision{Action: "continue", Reason: "Existing real implementation needs one more bounded recovery", RootCause: "Separate unresolved development from independent evidence", EvidenceIDs: []int64{stopped.ReviewLoop.Validation.EvidenceID}, Targets: []string{"program-validation"}, EstimatedTokens: 2000, SuccessProbability: 80}}
	if err = e.core.ResolveReviewGuard(ctx, guard, card.ID, d); err != nil {
		t.Fatal(err)
	}
	resumed, err := e.core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: dev.ID})
	if err != nil {
		t.Fatal(err)
	}
	if resumed.ReviewLoop.Total != 1 || resumed.ReviewLoop.GuardPending || resumed.ReviewLoop.Validation == nil {
		t.Fatal("guard altered review budget")
	}
	// One normal recovery and a fresh guard after another exhaustion, not
	// infinite ordinary retries. Same diagnosis cannot be approved twice.
	input.Version = resumed.Version
	input.FeedbackDigest = kanban.DispatchFeedbackDigest(resumed.Comments, actor.Name)
	if err = e.core.ParkValidationGuard(ctx, actor, card.ID, input); err != nil {
		t.Fatal(err)
	}
	second, err := e.core.ClaimReviewGuard(ctx, guard, card.ID, kanban.ClaimReviewGuardInput{EngineerID: reviewer.ID})
	if err != nil || second == nil {
		t.Fatal(err)
	}
	d.Version = second.ReviewLoop.GuardLeaseVersion
	d.FeedbackDigest = kanban.DispatchFeedbackDigest(second.Comments, guard.Name)
	d.Decision.EvidenceIDs = []int64{second.ReviewLoop.Validation.EvidenceID}
	if err = e.core.ResolveReviewGuard(ctx, guard, card.ID, d); err == nil {
		t.Fatal("same validation diagnosis allowed forever")
	}
	d.Decision = kanban.ReviewGuardDecision{Action: "inbox", Reason: "Further repetition cannot solve the identified constraint"}
	if err = e.core.ResolveReviewGuard(ctx, guard, card.ID, d); err != nil {
		t.Fatal(err)
	}
	final, err := e.core.GetCardDetail(ctx, card.ID)
	if err != nil || final.ClaimActive || final.ReviewLoop.Total != 1 || final.ReviewLoop.GuardPending {
		t.Fatalf("unexpected final guard %v %+v", err, final)
	}
}

func TestValidationGuardCanFreezeReviewWithoutFailedVerdict(t *testing.T) {
	ctx := t.Context()
	e := newClaimEnv(t)
	_, _, reviewer := e.twoDevOneReview(t)
	card := e.card(t, colReview, "Review format failure")
	actor := agentNamed("reviewer")
	held, err := e.core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID})
	if err != nil {
		t.Fatal(err)
	}
	in := kanban.ParkValidationGuardInput{Version: held.Version, EngineerID: reviewer.ID, FeedbackDigest: kanban.DispatchFeedbackDigest(held.Comments, actor.Name), Problem: "invalid regression path", Attempts: kanban.ValidationGuardAttempts, Profile: kanban.ReviewGuardProfile{Host: "claude", Model: "opus"}}
	if err = e.core.ParkValidationGuard(ctx, actor, card.ID, in); err != nil {
		t.Fatal(err)
	}
	guard := agentNamed("guard")
	claim, err := e.core.ClaimReviewGuard(ctx, guard, card.ID, kanban.ClaimReviewGuardInput{EngineerID: reviewer.ID})
	if err != nil || claim == nil {
		t.Fatal(err)
	}
	if claim.ColumnID != e.col(colReview) || claim.ReviewLoop.Total != 0 || claim.ReviewLoop.Validation.Phase != "review" {
		t.Fatalf("program error turned into review: %+v", claim.ReviewLoop)
	}
	if _, err = e.core.AddFencedReviewApproval(ctx, guard, card.ID, "approved", claim.Version, reviewer.ID, kanban.DispatchFeedbackDigest(claim.Comments, guard.Name), fmt.Sprintf("%040d", 1), fmt.Sprintf("%040d", 2), true); err == nil {
		t.Fatal("guard wrote approval")
	}
}

// Persist an operational continuation fault separately from real review
// failures and receipt validation rejections. A new service cannot re-claim
// ordinary work even with a fresh in-memory dispatch state.
func TestContinuationGuardRestartsWithoutTechnicalVerdict(t *testing.T) {
	ctx := t.Context()
	e := newClaimEnv(t)
	_, _, reviewer := e.twoDevOneReview(t)
	card := e.card(t, colReview, "Fixture runner exhausted")
	actor := agentNamed("reviewer")
	held, err := e.core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID})
	if err != nil {
		t.Fatal(err)
	}
	in := kanban.ParkValidationGuardInput{Kind: kanban.ContinuationGuardKind, Version: held.Version, EngineerID: reviewer.ID, FeedbackDigest: kanban.DispatchFeedbackDigest(held.Comments, actor.Name), Problem: "Browser fixture never reached target assertion\n" + strings.Repeat("actual setup output ", 200) + "\n独立执行尾部原始进度", Attempts: 3, Profile: kanban.ReviewGuardProfile{Host: "codex", Model: "gpt-6.1-terra", Effort: "high"}}
	if err = e.core.ParkValidationGuard(ctx, actor, card.ID, in); err == nil {
		t.Fatal("premature continuation guard")
	}
	in.Attempts = 4
	if err = e.core.ParkValidationGuard(ctx, actor, card.ID, in); err != nil {
		t.Fatal(err)
	}
	e.core = kanban.NewCore(e.db, kanban.WithClock(func() time.Time { return claimNow }))
	frozen, err := e.core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	if frozen.ReviewLoop.Total != 0 || frozen.ReviewLoop.Validation.Kind != kanban.ContinuationGuardKind || frozen.ReviewLoop.Validation.TargetID() != "execution-continuation" || frozen.ClaimActive {
		t.Fatalf("lost operational distinction %+v", frozen.ReviewLoop)
	}
	if strings.Contains(frozen.ReviewLoop.Validation.Problem, "独立执行尾部原始进度") {
		t.Fatal("guard state not compacted")
	}
	var preserved bool
	for _, c := range frozen.Comments {
		if c.ID == frozen.ReviewLoop.Validation.EvidenceID && strings.Contains(c.Body, "独立执行尾部原始进度") {
			preserved = true
		}
	}
	if !preserved {
		t.Fatal("lost original continuation progress")
	}
	if _, err = e.core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID}); err == nil {
		t.Fatal("ordinary claim bypassed persisted guard")
	}
	guard := agentNamed("guard")
	g, err := e.core.ClaimReviewGuard(ctx, guard, card.ID, kanban.ClaimReviewGuardInput{EngineerID: reviewer.ID})
	if err != nil || g == nil {
		t.Fatal(err)
	}
	d := kanban.ResolveReviewGuardInput{Version: g.ReviewLoop.GuardLeaseVersion, EngineerID: reviewer.ID, FeedbackDigest: kanban.DispatchFeedbackDigest(g.Comments, guard.Name), Decision: kanban.ReviewGuardDecision{Action: "continue", Reason: "Repair actual fixture without touching reviewed business code", RootCause: "Wrong fixture binary path verified in startup log", EvidenceIDs: []int64{frozen.ReviewLoop.Validation.EvidenceID}, Targets: []string{"program-validation"}, EstimatedTokens: 2000, SuccessProbability: 80}}
	if err = e.core.ResolveReviewGuard(ctx, guard, card.ID, d); err == nil {
		t.Fatal("operational fault accepted program validation target")
	}
	d.Decision.Targets = []string{"execution-continuation"}
	if err = e.core.ResolveReviewGuard(ctx, guard, card.ID, d); err != nil {
		t.Fatal(err)
	}
	resumed, err := e.core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID})
	if err != nil {
		t.Fatal(err)
	}
	if resumed.ReviewLoop.Total != 0 || resumed.ReviewLoop.GuardPending || resumed.PendingAcceptance {
		t.Fatal("guard bypassed independent verdict")
	}
}
