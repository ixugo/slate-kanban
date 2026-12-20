package kanban

import (
	"strings"
	"testing"
)

// TestReworkHistory 旧评论沿用标记与正文，新评论只信事务内记录的编号，不能被正文中的示例替换。
func TestReworkHistory(t *testing.T) {
	comments := []*Comment{
		{AuthorKind: string(ActorAgent), Ext: `{"rework_state":"blocked"}`, Body: "- [ ] R1-01 阻塞 旧问题"},
		{AuthorKind: string(ActorAgent), Ext: `{"rework_state":"blocked","rework_items":{"R1-02":""}}`, Body: "- [ ] R1-03 阻塞 无关"},
	}
	summary := "<!-- slate-delivery:result -->\n结果\n<!-- slate-delivery:evidence -->\n复验\n<!-- slate-delivery:risks -->\n风险"
	replies := []ReworkItem{{"R1-01", "已验证 A"}, {"R1-02", "已验证 B"}}
	if _, _, err := checkRework(comments, summary, "", replies[:1]); err == nil {
		t.Fatal("未检查新记录")
	}
	body, ext, err := checkRework(comments, summary, `{"desktop_marker":"done","test_runs":["x"]}`, replies)
	if err != nil || !strings.Contains(body, "evidence -->\n- [x] R1-01 已验证 A\n- [x] R1-02 已验证 B\n\n复验") || !strings.Contains(ext, `"test_runs":["x"]`) {
		t.Fatal(body, ext, err)
	}
	comments = append(comments, &Comment{AuthorKind: string(ActorAgent), Ext: ext}, &Comment{AuthorKind: string(ActorAgent), Ext: `{"rework_state":"blocked","rework_items":{"R2-01":""}}`})
	if _, _, err := checkRework(comments, summary, "", []ReworkItem{{"R2-01", "已验证 A"}}); err == nil {
		t.Fatal("跨轮照抄了旧证据")
	}
}
