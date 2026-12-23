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
	for _, key := range []string{"position", "unread_count"} {
		if _, ok := full[key]; ok {
			t.Fatalf("unexpected %s", key)
		}
	}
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
	for _, row := range items(t, diff, "comments_added") {
		for _, key := range []string{"board_id", "card_id", "updated_at"} {
			if _, ok := row[key]; ok {
				t.Fatalf("unexpected %s", key)
			}
		}
	}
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

func TestBoardWatchBootstrapAndProjection(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "WATCH")
	a := s.agent(t, "codex")
	type M = map[string]any
	absent := func(m M, keys ...string) {
		t.Helper()
		for _, key := range keys {
			if _, ok := m[key]; ok {
				t.Fatalf("unexpected field %s", key)
			}
		}
	}
	absent(items(t, ok(t, a, "list_boards", nil).Data, "boards")[0], "description", "engineers", "tags", "updated_at")
	read := func(args M, want bool) M {
		t.Helper()
		args["board_id"] = b.ID
		got := ok(t, a, "get_board", args).Data
		absent(got, "rules", "rules_patch", "created_at", "updated_at", "review_count", "last_activity_at")
		if p, exists := got["watch_prompt"]; exists != want || (want && (p == nil || p == "")) {
			t.Fatalf("watch_prompt %v for %v", exists, args)
		}
		return got
	}
	full := read(M{"delta": true}, true)
	if full["reset"] != true || full["skill_digest"] == nil {
		t.Fatal("missing initial snapshot")
	}
	absent(items(t, full, "columns")[0], "board_id", "created_at", "updated_at", "sort")
	absent(items(t, full, "engineers")[0], "avatar", "shelved")
	absent(items(t, full, "tags")[0], "color")
	for _, delta := range []bool{false, true} {
		for _, include := range []bool{false, true} {
			read(M{"delta": delta, "include_watch_prompt": include}, include)
		}
	}
	for _, args := range []M{{}, {"include_watch_prompt": false}, {"include_watch_prompt": true}} {
		args["context_cursor"] = full["context_cursor"]
		patch := read(args, args["include_watch_prompt"] == true)
		if patch["unchanged"] != true {
			t.Fatal("watch option changed the snapshot")
		}
		absent(patch, "columns", "engineers", "description")
	}
	read(M{"context_cursor": "expired"}, true)
	read(M{"context_cursor": "expired", "include_watch_prompt": false}, false)
	if len(items(t, ok(t, s.human(t), "list_rules", M{"board_id": b.ID}).Data, "rules")) == 0 {
		t.Fatal("management needs rule IDs")
	}
}
