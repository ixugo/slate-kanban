package mcpapi_test

import (
	"strconv"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/core/kanban/kanbantest"
)

func TestMCPArchivedReportContextAndExplicitEvidence(t *testing.T) {
	db := kanbantest.NewDB(t)
	s := stackWithCore(t, kanban.NewCore(db, kanbantest.Resources(t)))
	b := s.seed(t, "REPORT")
	card := s.card(t, b, b.doing, "报告历史")
	other := s.card(t, b, b.doing, "另一张卡")
	a := s.agent(t, "codex")
	m := func(args map[string]any) map[string]any { return ok(t, a, "get_card", args).Data }
	agent := kanban.Actor{Kind: kanban.ActorAgent, Name: "codex"}
	add := func(actor kanban.Actor, text, ext string) *kanban.Comment {
		t.Helper()
		got, err := s.core.AddCommentWithExt(t.Context(), actor, card.ID, text, ext)
		if err != nil {
			t.Fatal(err)
		}
		return got.Comment
	}
	oldText := strings.Repeat("原始研发报告中的长证据。", 80)
	oldExt := `{"report_kind":"development_handoff"}`
	old := add(agent, oldText, oldExt)
	humanBody := strings.Repeat("普通人类反馈不能隐藏。", 80)
	human := add(humanActor, humanBody, "")
	legacyBody := strings.Repeat("旧版普通agent评论没有可靠类型。", 80)
	legacy := add(agent, legacyBody, "")
	byID := func(rows []map[string]any, id int64) map[string]any {
		t.Helper()
		for _, row := range rows {
			if row["id"] == float64(id) {
				return row
			}
		}
		t.Fatalf("找不到评论 %d: %v", id, rows)
		return nil
	}
	full := m(map[string]any{"card_id": card.ID, "delta": true})
	if byID(items(t, full, "comments"), old.ID)["body"] != oldText {
		t.Fatal("原报告过早折叠")
	}

	// The core automatically folds superseded long development reports.
	current := add(agent, "这是新研发交付报告", `{"report_kind":"development_handoff"}`)
	delta := m(map[string]any{"card_id": card.ID, "context_cursor": full["context_cursor"]})
	if delta["replace_comments"] != true || delta["comments_added"] != nil {
		t.Fatalf("旧报告的投影变化必须替换已有评论前缀: %v", delta)
	}
	rows := items(t, delta, "comments")
	folded := byID(rows, old.ID)
	if folded["body"] == oldText || len(folded["body"].(string)) >= len(oldText) || folded["report_archived_by"] != float64(current.ID) || folded["ext"] != nil {
		t.Fatalf("折叠投影没有保留目标ID或错误暴露长原文/扩展: %v", folded)
	}
	if byID(rows, human.ID)["body"] != humanBody || byID(rows, legacy.ID)["body"] != legacyBody || byID(rows, current.ID)["body"] != current.Body {
		t.Fatal("误折叠普通反馈、旧未分类评论或最新报告")
	}
	raw := m(map[string]any{"card_id": card.ID, "comment_id": old.ID})
	if raw["body"] != oldText || raw["ext"] != oldExt || raw["report_archived_by"] != float64(current.ID) {
		t.Fatalf("按ID必须返回原始证据: %v", raw)
	}
	fails(t, call(t, a, "get_card", map[string]any{"card_id": other.ID, "comment_id": old.ID}), "ErrInvalidInput")
	page := m(map[string]any{"card_id": card.ID, "after_id": 0, "comment_limit": 1})
	paged := byID(items(t, page, "comments"), old.ID)
	if paged["body"] != oldText || paged["ext"] != oldExt || paged["report_archived_by"] != float64(current.ID) || page["has_more"] != true {
		t.Fatalf("显式分页必须保留长证据和归档目标: %v", page)
	}
	claimed := ok(t, a, "claim_card", map[string]any{"card_id": card.ID}).Data
	if byID(items(t, claimed, "comments"), old.ID)["body"] != folded["body"] {
		t.Fatal("领取上下文没有使用相同的折叠投影")
	}
	again := m(map[string]any{"card_id": card.ID, "context_cursor": delta["context_cursor"]})
	if again["comments"] != nil || again["comments_added"] != nil {
		t.Fatal("不变的评论投影重复传输")
	}
	fresh := add(humanActor, "新反馈", "")
	appendDelta := m(map[string]any{"card_id": card.ID, "context_cursor": again["context_cursor"]})
	if appendDelta["replace_comments"] == true || len(items(t, appendDelta, "comments_added")) != 1 || byID(items(t, appendDelta, "comments_added"), fresh.ID)["body"] != fresh.Body {
		t.Fatalf("普通追加不应退化为全量: %v", appendDelta)
	}
	// A human citing an archived original re-exposes that complete source in
	// the default prompt. This too changes the previous projected prefix.
	ref := add(humanActor, "请使用评论 ID "+strconv.FormatInt(old.ID, 10)+" 的原始证据", "")
	refDelta := m(map[string]any{"card_id": card.ID, "context_cursor": appendDelta["context_cursor"]})
	refRows := items(t, refDelta, "comments")
	if refDelta["replace_comments"] != true || byID(refRows, old.ID)["body"] != oldText || byID(refRows, ref.ID)["body"] != ref.Body {
		t.Fatalf("引用历史证据后必须重新显示原报告: %v", refDelta)
	}
	detail, err := s.core.GetCardDetail(t.Context(), card.ID)
	if err != nil || detail.Comments[0].Body != oldText || detail.Comments[0].Ext != oldExt {
		t.Fatalf("投影修改了原始领域数据: %v %v", detail, err)
	}
}

func TestMCPArchivedReportKeepsPendingBlockerAndReferencedEvidence(t *testing.T) {
	db := kanbantest.NewDB(t)
	s := stackWithCore(t, kanban.NewCore(db, kanbantest.Resources(t)))
	b := s.seed(t, "PENDING")
	card := s.card(t, b, b.doing, "未解决审查证据")
	a := s.agent(t, "codex")
	add := func(kind, body, ext string) *kanban.Comment {
		t.Helper()
		row := &kanban.Comment{BoardID: b.ID, CardID: card.ID, AuthorKind: kind, Author: "fixture", Body: body, Ext: ext}
		if err := db.Comment().Create(t.Context(), row); err != nil {
			t.Fatal(err)
		}
		return row
	}
	const pendingLine = "- [ ] R1-01 阻塞 关键旧问题必须保留"
	old := add("agent", pendingLine+"\n唯一复现参数721 rows\n"+strings.Repeat("旧日志。", 500), `{"failed_review_round":1,"rework_state":"blocked","rework_items":{"R1-01":""}}`)
	decision := add("agent", strings.Repeat("原始决策依据。", 500), `{"failed_review_round":2}`)
	reference := add("agent", strings.Repeat("人类引用的原始证据。", 500), `{"failed_review_round":3}`)
	approval := add("agent", strings.Repeat("审批关联的研发报告。", 500), `{"report_kind":"development_handoff"}`)
	add("human", "确认保留原始决策", `{"decision":{"action":"confirm","ref":`+strconv.FormatInt(decision.ID, 10)+`}}`)
	add("human", "请看评论 ID "+strconv.FormatInt(reference.ID, 10), "")
	add("agent", "实际独立审批", `{"runtime_shots":{"iteration":1,"development":`+strconv.FormatInt(approval.ID, 10)+`,"approved":true}}`)
	newest := add("agent", "最新失败报告", `{"failed_review_round":4}`)
	newDev := add("agent", "最新研发报告", `{"report_kind":"development_handoff"}`)
	if err := db.Comment().FoldReports(t.Context(), card.ID, []int64{old.ID, decision.ID, reference.ID}, newest.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.Comment().FoldReports(t.Context(), card.ID, []int64{approval.ID}, newDev.ID); err != nil {
		t.Fatal(err)
	}
	data := ok(t, a, "get_card", map[string]any{"card_id": card.ID}).Data
	pending, hasPending := data["pending_rework_ids"].([]any)
	if !hasPending || len(pending) != 1 || pending[0] != "R1-01" {
		t.Fatalf("服务端活动返工ID缺失: %v", data["pending_rework_ids"])
	}
	rows := items(t, data, "comments")
	if !strings.Contains(rows[0]["body"].(string), pendingLine) {
		t.Fatalf("待修复的原始问题必须保留: %v", rows[0])
	}
	for i, want := range []*kanban.Comment{decision, reference, approval} {
		if rows[i+1]["body"] != want.Body || rows[i+1]["ext"] != want.Ext {
			t.Fatalf("活动引用源必须保留全文: %v", rows[i+1])
		}
	}
	raw := ok(t, a, "get_card", map[string]any{"card_id": card.ID, "comment_id": old.ID}).Data
	if raw["body"] != old.Body || raw["ext"] != old.Ext {
		t.Fatal("活动问题的原证据查询失败")
	}
}
