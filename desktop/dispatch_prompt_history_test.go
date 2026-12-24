package desktop

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func promptHistoryRow(id int64, kind, body, ext string, target int64) *kanban.Comment {
	return &kanban.Comment{ID: id, BoardID: 1, CardID: 2, AuthorKind: kind, Author: "fixture", Body: body, Ext: ext, ReportArchivedBy: target}
}
func promptHistoryByID(rows []*kanban.Comment, id int64) *kanban.Comment {
	for _, row := range rows {
		if row.ID == id {
			return row
		}
	}
	return nil
}

func TestDispatchPromptCompactsNineRoundsWithoutMutatingOriginal(t *testing.T) {
	var rows []*kanban.Comment
	originals := map[int64]string{}
	for i := 1; i <= 9; i++ {
		devID, reviewID := int64(i*2-1), int64(i*2)
		devBody := fmt.Sprintf("Development #%d unique log\n", i) + strings.Repeat("implementation finished, test log data; ", 330)
		reviewBody := fmt.Sprintf("Review #%d unique log\n", i) + strings.Repeat("review check, regression diagnostic data; ", 330)
		devExt := fmt.Sprintf(`{"desktop_marker":%q,"rework_state":"accepted","rework_items":{}}`, completedDevelopment)
		failedExt := fmt.Sprintf(`{"desktop_marker":%q,"failed_review_round":%d}`, completedReview, i)
		target := int64(0)
		if i < 9 {
			target = 18
		}
		rows = append(rows, promptHistoryRow(devID, "agent", devBody, devExt, 0), promptHistoryRow(reviewID, "agent", reviewBody, failedExt, target))
		originals[devID], originals[reviewID] = devBody, reviewBody
	}
	rows = append(rows, promptHistoryRow(19, "human", "Human feedback must remain fully visible", "", 0), promptHistoryRow(20, "agent", "legacy note\n"+completedReview, "", 0))
	card := &kanban.CardDetail{CardView: &kanban.CardView{Card: &kanban.Card{ID: 2, BoardID: 1, Title: "fixture", Description: "full requirements"}}, Comments: rows}
	before, _ := json.Marshal(historyCardOf(card.CardView, rows))
	slices.Reverse(card.Comments)
	raw, err := dispatchCardDataForHost(card)
	if err != nil {
		t.Fatal(err)
	}
	var payload historyCard
	if err = json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if len(raw) >= len(before)/4 {
		t.Fatalf("not compacted: %d → %d", len(before), len(raw))
	}
	if payload.Description != "full requirements" || len(payload.Comments) != 20 {
		t.Fatal("lost description/comment IDs")
	}
	for i, row := range payload.Comments {
		if row.ID != int64(i+1) {
			t.Fatal("unsorted comments")
		}
		if row.ID < 17 && (!strings.Contains(row.Body, "comment ID") || strings.Contains(row.Body, "unique log")) {
			t.Fatalf("old row %d not indexed", row.ID)
		}
	}
	if payload.Comments[16].Body != originals[17] || payload.Comments[17].Body != originals[18] || !strings.Contains(payload.Comments[18].Body, "Human feedback") || !strings.Contains(payload.Comments[19].Body, "legacy note") {
		t.Fatal("current or unclassified content lost")
	}
	for id, body := range originals {
		if promptHistoryByID(card.Comments, id).Body != body {
			t.Fatalf("source %d mutated", id)
		}
	}
	if card.Comments[0].ID != 20 {
		t.Fatal("original ordering mutated")
	}
	t.Logf("nine-round JSON history: %d → %d bytes", len(before), len(raw))
}

func TestDispatchPromptKeepsPendingDecisionApprovalAndKnownRefs(t *testing.T) {
	long := strings.Repeat("historical details. ", 400)
	attach := "/api/v1/attachments/0123456789abcdef0123456789abcdef"
	testRun := "run1 " + strings.Repeat("a", 40) + " local go-test unit 1 2 passed 0 normal log1"
	testMeta := fmt.Sprintf(`{"report_kind":"test_report","test_runs":[%q]}`, testRun)
	rows := []*kanban.Comment{
		promptHistoryRow(1, "agent", long, `{"desktop_marker":"<!-- slate-desktop:development-confirmed -->"}`, 2),
		promptHistoryRow(2, "agent", "latest handoff", `{"report_kind":"development_handoff"}`, 0),
		promptHistoryRow(3, "agent", long+"\n- [ ] R1-01 阻塞 old issue\nfull multiline reproduction\nfull follow-up explanation", `{"failed_review_round":1,"rework_state":"blocked","rework_items":{"R1-01":""}}`, 5),
		promptHistoryRow(4, "agent", long, testMeta, 8),
		promptHistoryRow(5, "agent", "active review\n- [ ] R2-01 阻塞 current", `{"failed_review_round":2,"rework_state":"blocked","rework_items":{"R2-01":""}}`, 0),
		promptHistoryRow(6, "human", "Keep comment ID 1", "", 0),
		promptHistoryRow(7, "human", "Decision on old report", `{"decision":{"action":"confirm","ref":4}}`, 0),
		promptHistoryRow(8, "agent", "new test report", testMeta, 0),
		promptHistoryRow(9, "agent", long, `{"desktop_marker":"<!-- slate-desktop:review-approved -->","proof":"fixture"}`, 10),
		promptHistoryRow(10, "agent", "latest review", `{"failed_review_round":3}`, 0),
		promptHistoryRow(11, "agent", long+"\n![evidence]("+attach+")", fmt.Sprintf(`{"test_runs":[%q]}`, testRun), 12),
		promptHistoryRow(12, "agent", "new verified test report", testMeta, 0),
	}
	card := &kanban.CardDetail{CardView: &kanban.CardView{Card: &kanban.Card{ID: 2, BoardID: 1}}, Comments: rows}
	raw, err := dispatchCardDataForHost(card)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		historyCard
		Pending []string `json:"pending_rework_ids"`
	}
	if err = json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if strings.Join(payload.Pending, ",") != "R1-01,R2-01" {
		t.Fatalf("missing pending IDs: %v", payload.Pending)
	}
	for _, id := range []int64{1, 2, 3, 4, 5, 6, 7, 9, 10, 12} {
		if payload.Comments[id-1].Body != promptHistoryByID(rows, id).Body {
			t.Fatalf("protected row %d changed", id)
		}
	}
	old := payload.Comments[10].Body
	if strings.Contains(old, long) || !strings.Contains(old, kanban.RegisteredTestReference) || strings.Contains(old, "Slate test: "+testRun) || !strings.Contains(old, attach) || !strings.Contains(old, "comment ID 11") {
		t.Fatalf("lost evidence/index: %.200s", old)
	}
}

func TestDispatchPromptUnknownOrMalformedArchiveKeepsBody(t *testing.T) {
	long := strings.Repeat("ambiguous", 1000)
	for _, tc := range []struct {
		name           string
		source, target *kanban.Comment
	}{
		{"missing", promptHistoryRow(1, "agent", long, `{"failed_review_round":1}`, 99), nil},
		{"backward", promptHistoryRow(2, "agent", long, `{"failed_review_round":2}`, 1), promptHistoryRow(1, "agent", "old", `{"failed_review_round":1}`, 0)},
		{"foreign", promptHistoryRow(1, "agent", long, `{"failed_review_round":1}`, 2), &kanban.Comment{ID: 2, BoardID: 2, CardID: 7, AuthorKind: "agent", Body: "foreign", Ext: `{"failed_review_round":2}`}},
		{"unknown", promptHistoryRow(1, "agent", long, `{"failed_review_round":1,"unknown_protection":true}`, 2), promptHistoryRow(2, "agent", "new", `{"failed_review_round":2}`, 0)},
		{"legacy", promptHistoryRow(1, "agent", long+"\n"+completedDevelopment, "", 2), promptHistoryRow(2, "agent", "new", `{"report_kind":"development_handoff"}`, 0)},
		{"human", promptHistoryRow(1, "human", long, `{"failed_review_round":1}`, 2), promptHistoryRow(2, "agent", "new", `{"failed_review_round":2}`, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := []*kanban.Comment{tc.source}
			if tc.target != nil {
				rows = append(rows, tc.target)
			}
			slices.SortFunc(rows, func(a, b *kanban.Comment) int { return int(a.ID - b.ID) })
			out := dispatchPromptComments(rows, nil)
			if promptHistoryByID(out, tc.source.ID).Body != tc.source.Body {
				t.Fatal("ambiguous data compacted")
			}
		})
	}
}
