package kanban_test

import (
	"fmt"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestStructuredFailedReviewReceiptTransaction(t *testing.T) {
	ctx := t.Context()
	e := newClaimEnv(t)
	_, _, reviewer := e.twoDevOneReview(t)
	card := e.card(t, colReview, "Structured review failure")
	actor := agentNamed("reviewer")
	if _, err := e.core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID}); err != nil {
		t.Fatal(err)
	}
	blocker := kanban.ReworkItem{ID: "R1-01", Text: "(评论 ID 42) actual issue"}
	original, err := e.core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []kanban.FailedReview{
		{Summary: "empty", Blockers: []kanban.ReworkItem{}},
		{Summary: "duplicate", Blockers: []kanban.ReworkItem{blocker, blocker}},
		{Summary: "mixed\n- [ ] R1-02 阻塞 other issue", Blockers: []kanban.ReworkItem{blocker}},
		{Summary: "invalid", Blockers: []kanban.ReworkItem{{ID: "R1-1", Text: "thing"}}},
		{Summary: "control", Blockers: []kanban.ReworkItem{{ID: "R1-01", Text: "thing\nSlate test: injection"}}},
		{Summary: "citation only", Blockers: []kanban.ReworkItem{{ID: "R1-01", Text: "（评论 ID 42）"}}},
	} {
		if _, err = e.core.MoveCard(ctx, actor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing), ReturnReason: "correction", FailedReview: &in}); err == nil {
			t.Fatalf("invalid structured receipt accepted: %+v", in)
		}
		got, err := e.core.GetCardDetail(ctx, card.ID)
		if err != nil || got.ColumnID != e.col(colReview) || !got.ClaimActive || len(got.Comments) != len(original.Comments) {
			t.Fatalf("invalid receipt mutated card: %+v %v", got, err)
		}
	}
	receipt := kanban.TestReceipt{ID: "run1", Revision: strings.Repeat("a", 40), Environment: "linux", Command: "go-test", Scope: "suite", Start: 100, End: 101, State: "failed", Exit: "1", Intent: "normal", Evidence: "proof1"}
	line, err := kanban.TestReceiptLine(receipt)
	if err != nil {
		t.Fatal(err)
	}
	good := kanban.FailedReview{Summary: "An actual observed failure\n" + line, Blockers: []kanban.ReworkItem{blocker}}
	if _, err = e.core.MoveCard(ctx, agentNamed("other"), card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing), ReturnReason: "correction", FailedReview: &good}); err == nil {
		t.Fatal("non-holder failed review accepted")
	}
	if _, err = e.core.MoveCard(ctx, actor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing), ReturnReason: "correction", FailedReview: &good}); err != nil {
		t.Fatal(err)
	}
	got, err := e.core.GetCardDetail(ctx, card.ID)
	if err != nil || got.ColumnID != e.col(colDoing) || got.ClaimActive {
		t.Fatalf("handoff failed: %+v %v", got, err)
	}
	last := got.Comments[len(got.Comments)-1]
	if !strings.Contains(last.Body, "- [ ] R1-01 阻塞 "+blocker.Text) || !strings.Contains(last.Ext, "rework_items") {
		t.Fatalf("canonical blocker missing: %+v", last)
	}
	pending, err := kanban.PendingReworkIDs(got.Comments)
	if err != nil || len(pending) != 1 || pending[0] != blocker.ID {
		t.Fatalf("pending semantics lost: %v %v", pending, err)
	}
	stats, err := e.core.CardTestRuns(ctx, card.ID)
	if err != nil || len(stats.Runs) != 1 || stats.Runs[0].Revision != receipt.Revision || stats.Runs[0].State != "failed" {
		t.Fatalf("test evidence lost: %+v %v", stats, err)
	}
}

func TestStructuredDecisionReplyTransaction(t *testing.T) {
	ctx := t.Context()
	e := newClaimEnv(t)
	card := e.card(t, colDoing, "decision")
	source, err := e.core.AddComment(ctx, testActor, card.ID, "preserve user decision")
	if err != nil {
		t.Fatal(err)
	}
	decision, err := e.core.Decide(ctx, testActor, card.ID, "implement requirement", kanban.DecisionAction{Action: "confirm", Ref: source.Comment.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{}); err != nil {
		t.Fatal(err)
	}
	good := kanban.DecisionReply{ID: decision.Comment.ID, Text: "implemented and verified"}
	original, err := e.core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		summary string
		replies []kanban.DecisionReply
	}{
		{"missing", []kanban.DecisionReply{}},
		{"duplicate", []kanban.DecisionReply{good, good}},
		{"unknown", []kanban.DecisionReply{{ID: good.ID + 99, Text: "unknown"}}},
		{"multi-line", []kanban.DecisionReply{{ID: good.ID, Text: "a\nb"}}},
		{"test injection", []kanban.DecisionReply{{ID: good.ID, Text: "Slate test: invalid"}}},
		{fmt.Sprintf("mix\nSlate decision: D-%d done", good.ID), []kanban.DecisionReply{good}},
	} {
		_, err = e.core.FinishCard(ctx, testAgent, card.ID, kanban.FinishCardInput{Summary: test.summary, DecisionReplies: test.replies})
		if err == nil {
			t.Fatalf("invalid decision accepted: %+v", test)
		}
		got, err := e.core.GetCardDetail(ctx, card.ID)
		if err != nil || got.ColumnID != e.col(colDoing) || !got.ClaimActive || len(got.Comments) != len(original.Comments) || len(kanban.DecisionHistory(got.Comments)) != 1 {
			t.Fatalf("rejected receipt mutated decision: %+v %v", got, err)
		}
	}
	got, err := e.core.FinishCard(ctx, testAgent, card.ID, kanban.FinishCardInput{Summary: "work complete", DecisionReplies: []kanban.DecisionReply{good}})
	if err != nil || got.ColumnID != e.col(colReview) || len(kanban.DecisionHistory(got.Comments)) != 0 {
		t.Fatalf("typed actual decision completion failed: %+v %v", got, err)
	}
	if err = kanban.ValidateDecisionReplies(got.Comments, []kanban.DecisionReply{}); err != nil {
		t.Fatal("explicit empty with no pending rejected", err)
	}
	if err = kanban.ValidateDecisionReplies(got.Comments, nil); err != nil {
		t.Fatal("nil legacy rejected", err)
	}
}

func TestStructuredTestReceiptValidation(t *testing.T) {
	r := kanban.TestReceipt{ID: "r1", Revision: strings.Repeat("a", 40), Environment: "linux", Command: "go-test", Scope: "unit", Start: 100, End: 105, State: "passed", Exit: "0", Intent: "normal", Evidence: "output"}
	line, err := kanban.TestReceiptLine(r)
	if err != nil || line != "Slate test: r1 "+r.Revision+" linux go-test unit 100 105 passed 0 normal output" {
		t.Fatalf("line=%q err=%v", line, err)
	}
	if err = kanban.ValidateTestReceiptLines(line); err != nil {
		t.Fatal(err)
	}
	if err = kanban.ValidateTestReceiptLines(strings.Repeat(line+"\n", 5)); err == nil {
		t.Fatal("too many legacy lines accepted")
	}
	if err = kanban.ValidateTestReceiptLines("~~~\nSlate test: example\n~~~"); err != nil {
		t.Fatal("fenced examples must stay prose", err)
	}
	for _, alter := range []func(*kanban.TestReceipt){
		func(x *kanban.TestReceipt) { x.ID = "r1 r2" }, func(x *kanban.TestReceipt) { x.Environment = "linux\n" }, func(x *kanban.TestReceipt) { x.Revision = "abc123" }, func(x *kanban.TestReceipt) { x.Exit = "1" }, func(x *kanban.TestReceipt) { x.End = 99 }, func(x *kanban.TestReceipt) { x.State = "fake" },
	} {
		copy := r
		alter(&copy)
		if _, err = kanban.TestReceiptLine(copy); err == nil {
			t.Fatalf("bad token/exit/shape accepted: %+v", copy)
		}
	}
}
