package kanban

import "testing"

func TestReviewDigestRequiresExactFailureIDs(t *testing.T) {
	rows := []*Comment{
		{ID: 1, AuthorKind: string(ActorAgent), Body: "failure", Ext: `{"failed_review_round":1}`},
		{ID: 2, AuthorKind: "human", Body: "design"},
		{ID: 3, AuthorKind: string(ActorAgent), Body: "passed"},
		{ID: 4, AuthorKind: string(ActorAgent), Body: "failure", Ext: `{"failed_review_round":2}`},
	}
	round, batch := ReviewBatch(rows)
	if round != 3 || len(batch) != 2 || reviewDigest(batch, "- [x] 1 verified\n- [ ] 4 pending") == "" {
		t.Fatal(round, batch)
	}
	for _, bad := range []string{"", "- [x] 1 verified", "- [x] 2 design\n- [ ] 4 pending", "- [x] 1 verified\n- [ ] 3 passed", "- [x] 1 verified\n- [ ] 4 <!-- marker -->"} {
		if reviewDigest(batch, bad) != "" {
			t.Fatal(bad)
		}
	}
	rows[0].Ext = `{"failed_review_round":1,"test_runs":[1]}`
	if round, batch = ReviewBatch(rows); round != 3 || len(batch) != 0 {
		t.Fatal(batch)
	}
}

func TestReviewBatchProtectsEvidenceBeforeCounting(t *testing.T) {
	agent := string(ActorAgent)
	rows := []*Comment{
		{ID: 7, AuthorKind: agent, Body: "review digest", Ext: `{"failed_review_round":5}`},
		{ID: 8, AuthorKind: agent, Body: "decision source", Ext: `{"failed_review_round":6}`},
		{ID: 9, AuthorKind: "human", Body: "confirm", Ext: `{"decision":{"action":"confirm","ref":8}}`},
		{ID: 10, AuthorKind: agent, Body: "tests", Ext: `{"failed_review_round":7,"test_runs":[1]}`},
		{ID: 11, AuthorKind: agent, Body: "screenshots", Ext: `{"failed_review_round":8,"runtime_shots":[2]}`},
		{ID: 12, AuthorKind: "human", Body: "human", Ext: `{"failed_review_round":88}`},
		{ID: 13, AuthorKind: agent, Body: "awaiting evidence", Ext: `{"desktop_marker":"waiting"}`},
		{ID: 14, AuthorKind: agent, Body: "waiting for prerequisites", Ext: `{"desktop_marker":"<!-- slate-desktop:review-deferred -->"}`},
	}
	if next, batch := ReviewBatch(rows); next != 9 || len(batch) != 0 {
		t.Fatal(next, batch)
	}
	rows = append(rows, &Comment{ID: 15, AuthorKind: agent, Body: "new", Ext: `{"failed_review_round":9}`})
	if next, batch := ReviewBatch(rows); next != 10 || len(batch) != 2 || batch[0].ID != 7 || batch[1].ID != 15 {
		t.Fatal(next, batch)
	}
}
