package mcpapi_test

import (
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestSessionDelta(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "DELT")
	c := s.card(t, b, b.doing, "Delta")
	a := s.agent(t, "codex")
	type M = map[string]any
	full := ok(t, a, "claim_card", M{"card_id": c.ID, "engineer_id": b.Engineers[0].ID, "delta": true}).Data
	cursor := func(x M) M { return M{"card_id": c.ID, "context_cursor": x["context_cursor"]} }
	same := ok(t, a, "get_card", cursor(full)).Data
	if full["reset"] != true || same["unchanged"] != true || same["description"] != nil || same["comments"] != nil || same["claim_active"] != true {
		t.Fatalf("bad snapshot %v %v", full, same)
	}
	comment, err := s.core.AddComment(t.Context(), humanActor, c.ID, "new instruction")
	if err != nil {
		t.Fatal(err)
	}
	diff := ok(t, a, "get_card", cursor(same)).Data
	if diff["version"] != same["version"] || len(items(t, diff, "comments_added")) != 1 || diff["human_digest"] == same["human_digest"] {
		t.Fatal(diff)
	}
	fails(t, call(t, a, "finish_card", M{"card_id": c.ID, "version": same["version"], "summary": "stale", "human_digest": same["human_digest"]}), "ErrCardVersionConflict")
	if err := s.core.DeleteComment(t.Context(), humanActor, comment.Comment.ID); err != nil {
		t.Fatal(err)
	}
	deleted := ok(t, a, "get_card", cursor(diff)).Data
	if deleted["replace_comments"] != true || len(items(t, deleted, "comments")) != 0 {
		t.Fatal(deleted)
	}
	recovered := ok(t, s.agent(t, "codex"), "get_card", cursor(deleted)).Data
	if recovered["reset"] != true || recovered["description"] == nil {
		t.Fatal(recovered)
	}
	board := ok(t, a, "get_board", M{"board_id": b.ID, "delta": true}).Data
	name := "new policy"
	if _, err = s.core.UpdateBoard(t.Context(), humanActor, b.ID, kanban.UpdateBoardInput{Description: &name}); err != nil {
		t.Fatal(err)
	}
	patch := ok(t, a, "get_board", M{"board_id": b.ID, "context_cursor": board["context_cursor"]}).Data
	if patch["description"] != name || patch["columns"] != nil || patch["engineers"] != nil {
		t.Fatal(patch)
	}
}
