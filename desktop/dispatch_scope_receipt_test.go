package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

func TestDesktopScopeReceiptCommentIDCorrectedBeforeAcceptance(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Fixture", ColumnID: flow.dev})
	linked := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Linked", ColumnID: flow.dev})
	actor := kanban.Actor{Kind: kanban.ActorAgent, Name: "fixture"}
	for range 8 {
		if _, err := core.AddComment(t.Context(), actor, card.ID, "Synthetic evidence"); err != nil {
			t.Fatal(err)
		}
	}
	expected, err := core.ClaimCard(t.Context(), actor, card.ID, kanban.ClaimCardInput{EngineerID: board.Engineers[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	commentID := expected.Comments[len(expected.Comments)-1].ID
	if commentID == card.ID || commentID == linked.ID {
		t.Fatal("fixture collision")
	}
	run := dispatchRun{core: core}
	tool, err := mcpapi.NewCompatibleResultTool(structuredReceiptSchema(false), legacyStructuredReceiptSchema(false), func(ctx context.Context, raw json.RawMessage) error {
		reply, err := parseStructuredReceipt(raw, false)
		if err != nil {
			return err
		}
		return run.validateFormalReceipt(ctx, actor, reply, expected, false)
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(tool.Handler())
	defer srv.Close()
	scope := map[string]any{"kind": "full", "unverified": nil, "follow_up_of": nil, "regression_of": nil, "verifies": []int64{commentID}}
	receipt := map[string]any{"summary": "Actual fixture outcome", "solution": "", "evidence": "Actual fixture test", "risks": "", "preview": "", "screenshots": nil, "tests": nil, "result": map[string]any{"outcome": "reported", "task_items": []taskCheck{{Text: "Done", Done: true}}, "delivery_scope": scope, "replies": nil, "decision_replies": nil, "runtime_screenshot_deferral": nil}}
	if err := dispatchToolForTest(srv.URL, "submit_result", receipt); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("delivery_scope.verifies[0]=%d", commentID)) || !strings.Contains(err.Error(), "评论 ID") {
		t.Fatalf("not actionable: %v", err)
	}
	if _, ok := tool.Accepted(); ok {
		t.Fatal("invalid comment ID staged")
	}
	scope["verifies"] = []int64{linked.ID}
	if err := dispatchToolForTest(srv.URL, "submit_result", receipt); err != nil {
		t.Fatal(err)
	}
	if _, ok := tool.Accepted(); !ok || tool.Attempts() != 2 {
		t.Fatalf("expected single correction; attempts=%d", tool.Attempts())
	}
}

func TestDesktopRootCauseReceiptRejectsSelfReportedIDBeforeAcceptance(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Fixture defect", ColumnID: flow.review})
	actor := kanban.Actor{Kind: kanban.ActorAgent, Name: "reviewer"}
	expected, err := core.ClaimCard(t.Context(), actor, card.ID, kanban.ClaimCardInput{EngineerID: board.Engineers[2].ID})
	if err != nil {
		t.Fatal(err)
	}
	run := dispatchRun{core: core}
	tool, err := mcpapi.NewCompatibleResultTool(structuredReceiptSchema(true), legacyStructuredReceiptSchema(true), func(ctx context.Context, raw json.RawMessage) error {
		reply, err := parseStructuredReceipt(raw, true)
		if err != nil {
			return err
		}
		return run.validateFormalReceipt(ctx, actor, reply, expected, true)
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(tool.Handler())
	defer srv.Close()
	result := map[string]any{"outcome": "failed", "return_kind": "defect", "blockers": []kanban.ReworkItem{{ID: "R1-01", Text: "Observed fixture regression"}}, "root_cause_test_id": "review110-fixture-before", "root_cause_evidence": "Observed baseline gap"}
	receipt := map[string]any{"summary": "Actual fixture outcome", "solution": "", "evidence": "Actual fixture test", "risks": "", "preview": "", "screenshots": nil, "tests": nil, "result": result}
	if err := dispatchToolForTest(srv.URL, "submit_result", receipt); err == nil || !strings.Contains(err.Error(), "root_cause_test_id") || !strings.Contains(err.Error(), "tests[].id") {
		t.Fatalf("not actionable: %v", err)
	}
	if _, ok := tool.Accepted(); ok || !tool.SawFailedOutcome() {
		t.Fatal("invalid proof accepted or failed verdict lost")
	}
	// A first failure needs no root-cause loop reset. Omit the unsupported
	// optional pair without changing actual blockers or outcome.
	delete(result, "root_cause_test_id")
	delete(result, "root_cause_evidence")
	if err := dispatchToolForTest(srv.URL, "submit_result", receipt); err != nil {
		t.Fatal(err)
	}
	if _, ok := tool.Accepted(); !ok || tool.Attempts() != 2 {
		t.Fatalf("expected one correction, got %d", tool.Attempts())
	}
}

// The first review tries to leave before running the real local check. The
// same native conversation must first correct the receipt to continue, then
// regain ordinary scoped execution. A genuine Office-only subcheck can still
// wait without marking a mixed criterion completely passed.
func TestDesktopReviewWaitCompletesLocalChecksBeforeInbox(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := setupMergeTest(t)
	card, source := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, source, "feature.txt", "implementation\n")
	for _, c := range []kanban.AcceptanceCriterion{{ID: "api", Assertion: "Actual API database roundtrip"}, {ID: "office", Assertion: "Local import plus physical Office save"}} {
		if err := core.PutAcceptanceCriterion(ctx, human, card.ID, c); err != nil {
			t.Fatal(err)
		}
	}
	calls, localRuns := 0, 0
	var originalSession string
	run := dispatchRun{core: core, sessions: t.TempDir(), structuredReceipts: true, host: func(ctx context.Context, _ dispatchProfile, dir, prompt string, _ bool, s dispatchSession) (dispatchReply, error) {
		calls++
		receipt := map[string]any{"summary": "Review actual observed state", "evidence": "Current review results", "result": map[string]any{"outcome": "waiting"}}
		url := s.reviewURL
		if url == "" {
			url = s.resultURL
		}
		if calls == 1 {
			originalSession = s.dir
			if err := s.rememberThread(continueThread); err != nil {
				t.Fatal(err)
			}
			// The historic compact shape was accepted with no external reason. The
			// new shape must refuse it; legacy v2 remains parseable, not actionable.
			if err := dispatchToolForTest(url, "submit_result", receipt); err == nil {
				t.Fatal("bare waiting accepted")
			}
			return dispatchReply{}, nil
		}
		if s.dir != originalSession {
			t.Fatal("reopened another session")
		}
		id, err := s.priorThread()
		if err != nil || id != continueThread {
			t.Fatal("lost native identity")
		}
		result := receipt["result"].(map[string]any)
		if calls == 2 {
			if !s.receiptOnly || !strings.Contains(prompt, "FORMAT CORRECTION") {
				t.Fatal("must correct in same native session")
			}
			result["outcome"] = "continue"
			receipt["summary"] = "API and local import can still execute"
		} else {
			if s.receiptOnly || !strings.Contains(prompt, "CONTINUATION") {
				t.Fatal("local verification permissions not restored")
			}
			localRuns++
			result["review_wait"] = kanban.ReviewWait{ExternalBlockers: []kanban.ReviewWaitBlocker{{Kind: "physical_environment", CriterionIDs: []string{"office"}, Check: "Native Office roundtrip only", Observed: "Office not installed on fixture machine"}}, CompletedChecks: []kanban.ReviewWaitCheck{{CriterionID: "api", Evidence: "Executed synthetic API/DB assertions"}, {CriterionID: "office", Evidence: "Executed local XLSX read/write; native Office still absent"}}, RemainingLocalChecks: []string{}}
			receipt["summary"] = "Local synthetic checks completed; native Office alone remains unavailable"
		}
		if err := dispatchToolForTest(url, "submit_result", receipt); err != nil {
			return dispatchReply{}, err
		}
		return dispatchReply{}, nil
	}}
	job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, job, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || calls != 3 || localRuns != 1 || got.ColumnID != flow.inbox || got.ClaimActive || got.PendingAcceptance {
		t.Fatalf("did not wait honestly: calls=%d local=%d card=%+v err=%v", calls, localRuns, got, err)
	}
}

func TestDesktopReviewWaitRejectedFourTimesGoesToGuard(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := setupMergeTest(t)
	card, source := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, source, "feature.txt", "implementation\n")
	calls := 0
	run := dispatchRun{core: core, sessions: t.TempDir(), structuredReceipts: true, host: func(_ context.Context, _ dispatchProfile, dir, prompt string, _ bool, s dispatchSession) (dispatchReply, error) {
		calls++
		if err := s.rememberThread(continueThread); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 4; i++ {
			if err := dispatchToolForTest(s.reviewURL, "submit_result", map[string]any{"summary": "Did not execute local API", "result": map[string]any{"outcome": "waiting"}}); err == nil {
				t.Fatal("premature wait accepted")
			}
		}
		return dispatchReply{}, nil
	}}
	job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, job, nil); err == nil {
		t.Fatal("exhausted format budget accepted")
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || calls != 1 || got.ColumnID != flow.review || got.ClaimActive || got.ReviewLoop == nil || !got.ReviewLoop.GuardPending || got.ReviewLoop.Total != 0 || got.ReviewLoop.Validation.TargetID() != "program-validation" {
		t.Fatalf("wrong fourth validation outcome calls=%d %+v %v", calls, got, err)
	}
}
