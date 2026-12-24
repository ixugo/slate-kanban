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
