package desktop

import (
	"context"
	"slate-kanban/internal/core/kanban"
	"testing"
)

func TestPreparationSkipsModelOnlyWhenNoCandidateExists(t *testing.T) {
	core, human, board, flow := newDispatchTestBoard(t)
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "target", ColumnID: flow.todo, Tags: []string{"already tagged"}})
	// Keep the previous snapshot; a later card must defeat the empty fast path.
	snapshot := chatSnapshot(t, core, board.ID)
	job := dispatchJob{peers: snapshot, id: card.ID, engineer: *board.Engineers[0], profile: dispatchProfile{Host: "claude", Model: "fixture"}, flow: flow, project: board.ProjectPath}
	calls := 0
	run := dispatchRun{core: core, prepareHost: func(context.Context, dispatchProfile, string, string, bool, dispatchSession) (dispatchReply, error) {
		calls++
		return dispatchReply{}, nil
	}}
	run.prepare(t.Context(), job, mustCard(t, core, card.ID))
	if calls != 0 {
		t.Fatalf("empty candidate set spawned %d model calls", calls)
	}
	createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "later possible prerequisite", ColumnID: flow.done})
	run.prepare(t.Context(), job, mustCard(t, core, card.ID))
	if calls != 1 {
		t.Fatalf("fresh candidate hidden; got %d model calls", calls)
	}
}
