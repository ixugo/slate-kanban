package kanban_test

import (
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestCrossColumnDefaultsToNewestFirst(t *testing.T) {
	t.Run("move", func(t *testing.T) {
		e := newCardEnv(t)
		for _, title := range []string{"A", "B", "C", "D"} {
			card := e.card(t, colTodo, title)
			if _, err := e.core.MoveCard(t.Context(), testActor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing)}); err != nil {
				t.Fatal(err)
			}
		}
		if got := e.titles(t, colDoing); got != "D,C,B,A" {
			t.Fatalf("want D,C,B,A, got %s", got)
		}
	})
	t.Run("finish", func(t *testing.T) {
		e := newClaimEnv(t)
		for _, title := range []string{"A", "B", "C", "D"} {
			card := e.card(t, colDoing, title)
			if _, err := e.core.FinishCard(t.Context(), testActor, card.ID, kanban.FinishCardInput{Summary: "交审"}); err != nil {
				t.Fatal(err)
			}
			if _, err := e.core.FinishCard(t.Context(), testActor, card.ID, kanban.FinishCardInput{Summary: "交付", ColumnID: e.col(colDone)}); err != nil {
				t.Fatal(err)
			}
		}
		if got := e.titles(t, colDone); got != "D,C,B,A" {
			t.Fatalf("want D,C,B,A, got %s", got)
		}
	})
	t.Run("rule", func(t *testing.T) {
		e := newCardEnv(t)
		e.enterRule(t, "进入进行中后移到审查", e.col(colDoing), kanban.RuleAction{Type: kanban.ActionMoveToColumn, ColumnID: e.col(colReview)})
		for _, title := range []string{"A", "B", "C", "D"} {
			card := e.card(t, colTodo, title)
			e.moveTo(t, testActor, card.ID, colDoing)
		}
		if got := e.titles(t, colReview); got != "D,C,B,A" {
			t.Fatalf("want D,C,B,A, got %s", got)
		}
	})
}
