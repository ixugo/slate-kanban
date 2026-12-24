package kanban_test

import (
	"strconv"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestExactDuplicateCommentsFoldAtWriteAndRetainSources(t *testing.T) {
	ctx := t.Context()
	e := newClaimEnv(t)
	card := e.card(t, colDoing, "duplicate")
	body := strings.TrimSpace(strings.Repeat("same old explanatory report. ", 400))
	a, err := e.core.AddComment(ctx, testAgent, card.ID, body)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.core.AddComment(ctx, testActor, card.ID, "retain source comment ID "+strconv.FormatInt(a.Comment.ID, 10)); err != nil {
		t.Fatal(err)
	}
	b, err := e.core.AddComment(ctx, testAgent, card.ID, body)
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.core.AddComment(ctx, testAgent, card.ID, body)
	if err != nil {
		t.Fatal(err)
	}
	detail, err := e.core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	rows := detail.Comments
	if len(rows) != 4 || rows[0].ReportArchivedBy != 0 || rows[2].ReportArchivedBy != c.Comment.ID || rows[2].Body != body || rows[3].Body != body {
		t.Fatalf("unexpected persisted duplicate fold: %+v", rows)
	}
	out := kanban.ArchivedReportContext(rows)
	if out[0].Body != body || out[3].Body != body || !strings.Contains(out[2].Body, "Duplicate AI report") || out[2].ID != b.Comment.ID {
		t.Fatal("projection lost protected source, latest report, or stable ID")
	}
}

func TestCurrentContextBudgetPreservesProtectedAndShortensSafeIndex(t *testing.T) {
	long := strings.Repeat("old diagnostic. ", 500)
	run := "run1 " + strings.Repeat("a", 40) + " local go-test suite 1 2 failed 1 normal log1"
	rows := []*kanban.Comment{
		{ID: 1, CardID: 1, BoardID: 1, AuthorKind: "agent", Body: long, Ext: `{"failed_review_round":1}`, ReportArchivedBy: 4},
		{ID: 2, CardID: 1, BoardID: 1, AuthorKind: "agent", Body: long + "\n- [ ] R2-01 阻塞 current fault", Ext: `{"failed_review_round":2,"rework_state":"blocked","rework_items":{"R2-01":"current fault"}}`, ReportArchivedBy: 4},
		{ID: 3, CardID: 1, BoardID: 1, AuthorKind: "agent", Body: long, Ext: `{"failed_review_round":3,"test_runs":["` + run + `"]}`, ReportArchivedBy: 4},
		{ID: 4, CardID: 1, BoardID: 1, AuthorKind: "agent", Body: "Current review evidence", Ext: `{"failed_review_round":4}`},
		{ID: 5, CardID: 1, BoardID: 1, AuthorKind: "agent", Body: long, Ext: `{"unknown_metadata":true}`},
	}
	under := kanban.ArchivedReportContext(rows)
	if !strings.Contains(under[0].Body, "folded into a later report") {
		t.Fatalf("expected ordinary archive index: %q", under[0].Body)
	}
	for id := int64(6); id <= 9; id++ {
		rows = append(rows, &kanban.Comment{ID: id, CardID: 1, BoardID: 1, AuthorKind: "human", Body: strings.Repeat("Human requirement remains exact. ", 550)})
	}
	over := kanban.ArchivedReportContext(rows)
	if len(over) != len(rows) || len(over[0].Body) >= len(under[0].Body) || over[0].ID != 1 {
		t.Fatal("soft history threshold did not shorten an already safe historical index")
	}
	if over[1].Body != rows[1].Body || !strings.Contains(over[2].Body, kanban.RegisteredTestReference) || strings.Contains(over[2].Body, "Slate test: "+run) || over[3].Body != rows[3].Body || over[4].Body != rows[4].Body {
		t.Fatal("protected/current/unknown evidence changed")
	}
	for i := 5; i < len(over); i++ {
		if over[i].Body != rows[i].Body {
			t.Fatal("human requirements trimmed")
		}
	}
	if rows[0].Body != long {
		t.Fatal("original report changed")
	}
}

// Machine test records remain queryable in original comments and raw
// test-report storage, but the default model context need not repeat them.
func TestRegisteredTestMetadataExcludedFromDefaultContext(t *testing.T) {
	full := strings.Repeat("a", 40)
	run := "run1 " + full + " local go-test suite 1 2 failed 1 normal log1"
	line := "Slate test: " + strings.Replace(run, full, full[:6], 1)
	stats := "**测试统计** 累计 1 次，重复 0.0%，主动复跑 0 次，已结束跨度 1s，并行重叠 0s。go-test 1s"
	preserved := "Actual failing assertion\n~~~text\n" + line + "\n~~~\nSlate test: not registered\n" + stats + "\nHuman-described duration: 1s"
	body := preserved + "\n" + stats + "\n\n" + line + "\nSlate review: 123456..abcdef"
	row := &kanban.Comment{ID: 1, BoardID: 1, CardID: 1, AuthorKind: "agent", Body: body, Ext: `{"test_runs":["` + run + `"],"proof":"actual"}`}
	human := &kanban.Comment{ID: 2, BoardID: 1, CardID: 1, AuthorKind: "human", Body: line + "\n" + stats, Ext: row.Ext}
	unknown := &kanban.Comment{ID: 3, BoardID: 1, CardID: 1, AuthorKind: "agent", Body: line + "\n" + stats, Ext: `{"test_runs":["invalid"]}`}
	got := kanban.ArchivedReportContext([]*kanban.Comment{row, human, unknown})
	if got[0].Body != preserved+"\nSlate review: 123456..abcdef" || strings.Contains(got[0].Ext, "test_runs") || !strings.Contains(got[0].Ext, "actual") {
		t.Fatalf("machine data still duplicated or meaningful evidence lost: %+v", got[0])
	}
	if got[1].Body != human.Body || got[1].Ext != human.Ext || got[2].Body != unknown.Body || got[2].Ext != unknown.Ext || row.Body != body || !strings.Contains(row.Ext, full) {
		t.Fatal("human, malformed or raw audit data mutated")
	}
}
