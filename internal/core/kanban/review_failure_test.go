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
	if _, batch = ReviewBatch(rows); len(batch) != 1 || batch[0].ID != 4 {
		t.Fatal(batch)
	}
}
