package kanban_test

import (
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestBaselineClassificationRetainsFailureAndFencesApproval(t *testing.T) {
	ctx := t.Context()
	e := newCardEnv(t)
	team := e.setEngineers(t, []member{{Name: "dev", Kind: kanban.EngineerDev, Prompt: "dev"}, {Name: "review", Kind: kanban.EngineerReview, Prompt: "review"}})
	card := e.card(t, colDoing, "scope baseline")
	actor := testAgent
	head, base := strings.Repeat("a", 40), strings.Repeat("b", 40)
	branch := "slate/task-baseline"
	if _, err := e.core.UpdateCard(ctx, testActor, card.ID, kanban.UpdateCardInput{Branch: &branch, TargetBranch: "main", BaseSHA: base, Version: &card.Version}); err != nil {
		t.Fatal(err)
	}
	crit := kanban.AcceptanceCriterion{ID: "route", Assertion: "定向路由，历史基线诊断单列"}
	if err := e.core.PutAcceptanceCriterion(ctx, testActor, card.ID, crit); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.MoveCard(ctx, testActor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colReview)}); err != nil {
		t.Fatal(err)
	}
	claim, err := e.core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: team[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	target := kanban.AcceptanceTarget{Revision: head, Environment: "pg-redis", Binary: "go-test", Parameters: "full"}
	record := func(key string, val kanban.AcceptanceTarget, baseline bool, exit int) kanban.AcceptanceEvidence {
		t.Helper()
		scope := kanban.AcceptanceRunScope{CriterionID: crit.ID, Assertion: crit.Assertion, Target: val}
		run, err := e.core.StartTestRun(ctx, actor, kanban.StartTestInput{CardID: card.ID, RequestID: key, Revision: val.Revision, Environment: val.Environment, Command: "go-test", Scope: "suite", Acceptance: &scope, BaselineComparison: baseline})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.core.FinishTestRun(ctx, actor, kanban.FinishTestInput{CardID: card.ID, RunID: run.ID, ExitCode: &exit}); err != nil {
			t.Fatal(err)
		}
		outcome := "failed"
		if exit == 0 {
			outcome = "passed"
		}
		proof, err := e.core.RecordAcceptanceEvidenceWithSource(ctx, actor, card.ID, []kanban.AcceptanceEvidenceInput{{Scope: scope, Outcome: outcome, RunID: run.ID}}, key+" actual raw artifact referred")
		if err != nil {
			t.Fatal(err)
		}
		return proof[0]
	}
	wrong := kanban.AcceptanceRunScope{CriterionID: crit.ID, Assertion: crit.Assertion, Target: target}
	if _, err := e.core.StartTestRun(ctx, actor, kanban.StartTestInput{CardID: card.ID, RequestID: "wrong-base", Revision: head, Environment: target.Environment, Command: "go-test", Scope: "suite", Acceptance: &wrong, BaselineComparison: true}); err == nil {
		t.Fatal("nonfixed baseline accepted")
	}
	wrong.Target.Revision = base
	wrong.Target.WorktreeDirty = true
	if _, err := e.core.StartTestRun(ctx, actor, kanban.StartTestInput{CardID: card.ID, RequestID: "dirty-base", Revision: base, Environment: target.Environment, Command: "go-test", Scope: "suite", Acceptance: &wrong, BaselineComparison: true}); err == nil {
		t.Fatal("dirty baseline accepted")
	}
	old := record("target-failed", target, false, 1)
	bt := target
	bt.Revision = base
	baseline := record("baseline-failed", bt, true, 1)
	targeted := target
	targeted.Parameters = "race route only"
	pass := record("targeted-pass", targeted, false, 0)
	approve := func() error {
		d, err := e.core.GetCardDetail(ctx, card.ID)
		if err != nil {
			return err
		}
		_, err = e.core.AddFencedReviewApproval(ctx, actor, card.ID, "独立复核\nSlate review: "+base[:6]+".."+head[:6], d.Version, d.ClaimEngineerID, kanban.DispatchFeedbackDigest(d.Comments, actor.Name), base, head, false)
		return err
	}
	if err := approve(); err == nil {
		t.Fatal("different-scope pass hid actual failure")
	}
	in := kanban.ClassifyBaselineFailureInput{CardID: card.ID, Version: claim.Version, FailedEvidenceID: old.CommentID, BaselineEvidenceID: baseline.CommentID, PassingEvidenceID: pass.CommentID, TargetDiagnostics: []string{"pkg: failure A", "pkg: failure B", "pkg: failure B"}, BaselineDiagnostics: []string{"pkg: failure B", "pkg: failure A", "pkg: failure B"}, Reason: "exact package diagnostics and multiplicity from preserved machine output"}
	bad := in
	bad.BaselineDiagnostics = []string{"pkg: failure A", "pkg: failure A", "pkg: failure B"}
	if _, err := e.core.ClassifyBaselineFailure(ctx, actor, bad); err == nil {
		t.Fatal("equal counts but different diagnostics")
	}
	bad = in
	bad.Version--
	if _, err := e.core.ClassifyBaselineFailure(ctx, actor, bad); err == nil {
		t.Fatal("stale lease")
	}
	bad = in
	bad.PassingEvidenceID = old.CommentID
	if _, err := e.core.ClassifyBaselineFailure(ctx, actor, bad); err == nil {
		t.Fatal("missing targeted pass")
	}
	bad = in
	bad.BaselineEvidenceID = old.CommentID
	if _, err := e.core.ClassifyBaselineFailure(ctx, actor, bad); err == nil {
		t.Fatal("same revision not a baseline")
	}
	different := bt
	different.Parameters = "a different command"
	otherBaseline := record("different-baseline", different, true, 1)
	bad = in
	bad.BaselineEvidenceID = otherBaseline.CommentID
	if _, err := e.core.ClassifyBaselineFailure(ctx, actor, bad); err == nil {
		t.Fatal("different baseline target accepted")
	}
	bad = in
	bad.TargetDiagnostics = nil
	bad.BaselineDiagnostics = nil
	if _, err := e.core.ClassifyBaselineFailure(ctx, actor, bad); err == nil {
		t.Fatal("empty diagnostics accepted")
	}
	got, err := e.core.ClassifyBaselineFailure(ctx, actor, in)
	if err != nil {
		t.Fatal(err)
	}
	if got.DiagnosticCount != 3 || got.DiagnosticsSHA256 == "" {
		t.Fatal(got)
	}
	if err := approve(); err != nil {
		t.Fatal(err)
	}
	core := kanban.NewCore(e.db)
	m, err := core.GetAcceptanceMatrix(ctx, card.ID, &target)
	if err != nil {
		t.Fatal(err)
	}
	if m.Items[0].Review.State != "known_baseline" || m.Items[0].Review.Evidence.Outcome != "failed" {
		t.Fatal(m)
	}
	again, err := core.ClassifyBaselineFailure(ctx, actor, in)
	if err != nil || again.CommentID != got.CommentID {
		t.Fatal(again, err)
	}
	record("later-same-pass", targeted, false, 0)
	if err := approve(); err != nil {
		t.Fatalf("new exact-condition valid pass should not invalidate classification: %v", err)
	}
	other := target
	other.Parameters = "separate actual failure"
	record("other-failed", other, false, 1)
	if err := approve(); err == nil {
		t.Fatal("classification hid another failure")
	}
}
