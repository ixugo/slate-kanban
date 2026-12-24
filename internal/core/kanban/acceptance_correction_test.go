package kanban_test

import (
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestAcceptanceCorrectionPreservesRealFailuresAndRestarts(t *testing.T) {
	ctx := t.Context()
	e := newCardEnv(t)
	team := e.setEngineers(t, []member{{Name: "dev", Kind: kanban.EngineerDev, Prompt: "开发"}, {Name: "review", Kind: kanban.EngineerReview, Prompt: "测试"}})
	card := e.card(t, colDoing, "确认 race 验收")
	actor := testAgent
	criterion := kanban.AcceptanceCriterion{ID: "race", Assertion: "race 检查通过"}
	head, base := strings.Repeat("a", 40), strings.Repeat("b", 40)
	target := kanban.AcceptanceTarget{Revision: head, Environment: "isolated", Binary: "go-test", Parameters: "normal"}
	race := target
	race.Parameters = "race"
	actualFail := target
	actualFail.Parameters = "actual-fail"
	create := func(cardID int64, target kanban.AcceptanceTarget, key, outcome string, exit int) kanban.AcceptanceEvidence {
		t.Helper()
		scope := kanban.AcceptanceRunScope{CriterionID: criterion.ID, Assertion: criterion.Assertion, Target: target}
		run, err := e.core.StartTestRun(ctx, actor, kanban.StartTestInput{CardID: cardID, RequestID: key, Revision: head, Environment: target.Environment, Scope: "race", Command: "go-test", Acceptance: &scope})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = e.core.FinishTestRun(ctx, actor, kanban.FinishTestInput{CardID: cardID, RunID: run.ID, ExitCode: &exit}); err != nil {
			t.Fatal(err)
		}
		res, err := e.core.RecordAcceptanceEvidenceWithSource(ctx, actor, cardID, []kanban.AcceptanceEvidenceInput{{Scope: scope, Outcome: outcome, RunID: run.ID}}, key+" actual observation")
		if err != nil {
			t.Fatal(err)
		}
		return res[0]
	}
	if _, err := e.core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: team[0].ID}); err != nil {
		t.Fatal(err)
	}
	if err := e.core.PutAcceptanceCriterion(ctx, actor, card.ID, criterion); err != nil {
		t.Fatal(err)
	}
	dev := create(card.ID, target, "dev-pass", "passed", 0)
	if _, err := e.core.ReleaseCard(ctx, actor, card.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.MoveCard(ctx, testActor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colReview)}); err != nil {
		t.Fatal(err)
	}
	claim := func() *kanban.CardDetail {
		t.Helper()
		d, err := e.core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: team[1].ID})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	oldClaim := claim()
	old := create(card.ID, target, "misbound", "blocked", 0)
	if _, err := e.core.ReleaseCard(ctx, actor, card.ID); err != nil {
		t.Fatal(err)
	}
	now := claim()
	good := create(card.ID, race, "actual-race", "passed", 0)
	approve := func() error {
		d, err := e.core.GetCardDetail(ctx, card.ID)
		if err != nil {
			return err
		}
		_, err = e.core.AddFencedReviewApproval(ctx, actor, card.ID, "独立复核\nSlate review: "+base[:6]+".."+head[:6], d.Version, d.ClaimEngineerID, kanban.DispatchFeedbackDigest(d.Comments, actor.Name), base, head, false)
		return err
	}
	if err := approve(); err == nil {
		t.Fatal("old mismatched blocked target incorrectly ignored")
	}
	in := kanban.CorrectAcceptanceEvidenceInput{CardID: card.ID, Version: now.Version, Correction: kanban.AcceptanceEvidenceCorrection{EvidenceID: old.CommentID, ReplacementEvidenceID: good.CommentID, ReplacementRunID: good.RunID, ReplacementTarget: race, Reason: "普通命令误绑定 race，真实 race 已完成"}}
	bad := in
	bad.Version = oldClaim.Version
	if _, err := e.core.CorrectAcceptanceEvidence(ctx, actor, bad); err == nil {
		t.Fatal("stale lease accepted")
	}
	bad = in
	bad.Correction.EvidenceID = dev.CommentID
	if _, err := e.core.CorrectAcceptanceEvidence(ctx, actor, bad); err == nil {
		t.Fatal("other role accepted")
	}
	bad = in
	bad.Correction.ReplacementRunID = "invented-uuid"
	if _, err := e.core.CorrectAcceptanceEvidence(ctx, actor, bad); err == nil {
		t.Fatal("invented run accepted")
	}
	bad = in
	bad.Correction.ReplacementTarget = target
	if _, err := e.core.CorrectAcceptanceEvidence(ctx, actor, bad); err == nil {
		t.Fatal("false normal target accepted")
	}
	other := e.card(t, colReview, "other")
	bad = in
	bad.CardID = other.ID
	if _, err := e.core.CorrectAcceptanceEvidence(ctx, actor, bad); err == nil {
		t.Fatal("cross-card accepted")
	}
	corrected, err := e.core.CorrectAcceptanceEvidence(ctx, actor, in)
	if err != nil {
		t.Fatal(err)
	}
	if err = approve(); err != nil {
		t.Fatalf("valid correction should permit approval: %v", err)
	}
	core := kanban.NewCore(e.db)
	again, err := core.CorrectAcceptanceEvidence(ctx, actor, in)
	if err != nil || again.CommentID != corrected.CommentID {
		t.Fatal(again, err)
	}
	m, err := core.GetAcceptanceMatrix(ctx, card.ID, &race)
	if err != nil || m.Items[0].Review.State != "valid" {
		t.Fatal(m, err)
	}
	found := false
	for _, p := range m.History {
		if p.CommentID == old.CommentID {
			found = p.Outcome == "blocked" && p.Correction != nil && p.Correction.CommentID == corrected.CommentID
		}
	}
	if !found {
		t.Fatal("historical blocked proof/relationship lost")
	}
	// An explicitly failed test and a blocked result backed by an actual
	// failed run both remain protected; only exact-condition rerun can clear.
	failed := create(card.ID, actualFail, "real-failed", "failed", 1)
	bad = in
	bad.Correction.EvidenceID = failed.CommentID
	if _, err = core.CorrectAcceptanceEvidence(ctx, actor, bad); err == nil {
		t.Fatal("real failure withdrawn")
	}
	if err = approve(); err == nil {
		t.Fatal("real different target failure ignored")
	}
	actualFail.Parameters = "blocked-failed"
	blockedFailed := create(card.ID, actualFail, "blocked-failed", "blocked", 1)
	bad.Correction.EvidenceID = blockedFailed.CommentID
	if _, err = core.CorrectAcceptanceEvidence(ctx, actor, bad); err == nil {
		t.Fatal("blocked from real failed execution withdrawn")
	}
}
