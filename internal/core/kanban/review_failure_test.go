package kanban

import (
	"strings"
	"testing"
)

func TestReviewBatchKeepsEvidenceInFoldedHistory(t *testing.T) {
	var rows []*Comment
	for round := 1; round <= 9; round++ {
		next, batch := ReviewBatch(rows)
		if next != round {
			t.Fatalf("round=%d next=%d", round, next)
		}
		for _, r := range batch {
			r.ReportArchivedBy = int64(round)
		}
		rows = append(rows, &Comment{ID: int64(round), AuthorKind: string(ActorAgent), Body: "failed verification", Ext: fmtFailure(round)})
		active := 0
		for _, r := range rows {
			if r.ReportArchivedBy == 0 {
				active++
			}
		}
		if active != 1+(round-1)%2 {
			t.Fatalf("round %d: active %d", round, active)
		}
	}
	if len(rows) != 9 {
		t.Fatal("old evidence removed")
	}
}
func fmtFailure(round int) string { return "{\"failed_review_round\":" + string(rune('0'+round)) + "}" }
func TestArchiveProjectionKeepsPendingAndReferencedEvidence(t *testing.T) {
	old := &Comment{ID: 1, AuthorKind: "agent", Body: "- [ ] R1-01 阻塞 regression\n" + strings.Repeat("complex details ", 500), Ext: `{"failed_review_round":1,"rework_state":"blocked","rework_items":{"R1-01":"x"}}`, ReportArchivedBy: 3}
	historical := &Comment{ID: 2, AuthorKind: "agent", Body: strings.Repeat("past proof ", 500), Ext: `{"failed_review_round":2}`, ReportArchivedBy: 3}
	latest := &Comment{ID: 3, AuthorKind: "agent", Body: "new finding", Ext: `{"failed_review_round":3}`}
	rows := []*Comment{old, historical, latest}
	got := ArchivedReportContext(rows)
	if got[0].Body != old.Body || got[1].Body == historical.Body || got[1].ID != historical.ID || historical.Ext == "" {
		t.Fatal("lost pending evidence or failed compression")
	}
	rows = append(rows, &Comment{ID: 4, AuthorKind: "human", Body: "comment ID 2"})
	if got = ArchivedReportContext(rows); got[1].Body != historical.Body {
		t.Fatal("explicit reference lost")
	}
}

func TestReviewBatchRetainsUnknownLegacyMetadata(t *testing.T) {
	rows := []*Comment{
		{ID: 1, AuthorKind: "agent", Body: "old unusual proof", Ext: `{"failed_review_round":1,"runtime_shots":[2]}`},
		{ID: 2, AuthorKind: "agent", Body: "known proof", Ext: `{"failed_review_round":2}`},
	}
	if round, batch := ReviewBatch(rows); round != 3 || len(batch) != 0 {
		t.Fatalf("unexpected legacy fold %d %v", round, batch)
	}
	rows = append(rows, &Comment{ID: 3, AuthorKind: "agent", Body: "next", Ext: `{"failed_review_round":3}`})
	if round, batch := ReviewBatch(rows); round != 4 || len(batch) != 2 || batch[0].ID != 2 {
		t.Fatalf("legacy proof must not be folded %d %v", round, batch)
	}
}
