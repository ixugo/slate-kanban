package kanban_test

import (
	"context"
	"errors"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestRiskApprovalPolicyAndHumanGate(t *testing.T) {
	ctx := context.Background()
	e := newCardEnv(t)
	policy := "medium"
	if _, err := e.core.UpdateBoard(ctx, testActor, e.board.ID, kanban.UpdateBoardInput{ReviewRisk: &policy}); err != nil {
		t.Fatal(err)
	}
	medium, err := e.core.CreateCard(ctx, testActor, e.board.ID, kanban.CreateCardInput{Title: "medium risk", Risk: "medium", ColumnID: e.col(colTodo)})
	if err != nil || !medium.HumanOnly || medium.Risk != "medium" {
		t.Fatalf("%+v %v", medium, err)
	}
	low, err := e.core.CreateCard(ctx, testActor, e.board.ID, kanban.CreateCardInput{Title: "low risk", Risk: "low", ColumnID: e.col(colTodo)})
	if err != nil || low.HumanOnly {
		t.Fatalf("%+v %v", low, err)
	}
	if _, err = e.core.ClaimCard(ctx, testAgent, medium.ID, kanban.ClaimCardInput{}); !errors.Is(err, kanban.ErrCardHumanOnly) {
		t.Fatal(err)
	}
	if _, err = e.core.MoveCard(ctx, testAgent, medium.ID, kanban.MoveCardInput{ColumnID: e.col(colDone)}); !errors.Is(err, kanban.ErrCardHumanOnly) {
		t.Fatal(err)
	}
	if _, err = e.core.CreateCard(ctx, testAgent, e.board.ID, kanban.CreateCardInput{Title: "agent sets risk", Risk: "low"}); !errors.Is(err, kanban.ErrHumanOnly) {
		t.Fatal(err)
	}
	no := false
	if _, err = e.core.UpdateCard(ctx, testActor, medium.ID, kanban.UpdateCardInput{HumanOnly: &no}); err != nil {
		t.Fatal(err)
	}
	if _, err = e.core.ClaimCard(ctx, testAgent, medium.ID, kanban.ClaimCardInput{}); err != nil {
		t.Fatal(err)
	}
	yes := true
	gate, err := e.core.UpdateColumn(ctx, testActor, e.board.ID, e.col(colReview), kanban.UpdateColumnInput{HumanGate: &yes})
	if err != nil || !gate.HumanGate {
		t.Fatalf("%+v %v", gate, err)
	}
	skip := e.card(t, colDoing, "cannot jump over gate")
	if _, err = e.core.MoveCard(ctx, testAgent, skip.ID, kanban.MoveCardInput{ColumnID: e.col(colDone)}); !errors.Is(err, kanban.ErrCardHumanOnly) {
		t.Fatal(err)
	}
	task := e.card(t, colReview, "approval gate")
	if _, err = e.core.ClaimCard(ctx, testAgent, task.ID, kanban.ClaimCardInput{}); !errors.Is(err, kanban.ErrCardHumanOnly) {
		t.Fatal(err)
	}
	if _, err = e.core.MoveCard(ctx, testAgent, task.ID, kanban.MoveCardInput{ColumnID: e.col(colDone)}); !errors.Is(err, kanban.ErrCardHumanOnly) {
		t.Fatal(err)
	}
	if _, err = e.core.MoveCard(ctx, testActor, task.ID, kanban.MoveCardInput{ColumnID: e.col(colDone)}); err != nil {
		t.Fatal(err)
	}
}

func TestCustomWorkflowStageUniqueness(t *testing.T) {
	e := newCardEnv(t)
	ctx := context.Background()
	stage := "review"
	if _, err := e.core.UpdateColumn(ctx, testActor, e.board.ID, e.col(colReview), kanban.UpdateColumnInput{WorkflowStage: &stage}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.UpdateColumn(ctx, testActor, e.board.ID, e.col(colTodo), kanban.UpdateColumnInput{WorkflowStage: &stage}); err == nil {
		t.Fatal("duplicate stage allowed")
	}
}
