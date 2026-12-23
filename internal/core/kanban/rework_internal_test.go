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

// Review replies from localized agents commonly put a comment reference
// immediately after the issue ID. Accept those separators without relaxing
// unique issue IDs, required evidence, or fenced-code protections.
func TestReworkReplyLocalizedSeparators(t *testing.T) {
	comments := []*Comment{{AuthorKind: string(ActorAgent), Ext: `{"rework_state":"blocked","rework_items":{"R1-01":"","R1-02":""}}`}}
	for _, sep := range []string{" ", "（评论 ID 42）：", "(comment ID 42): ", "：", ": "} {
		summary := "- [x] R1-01" + sep + "Boundary verified\n- [x] R1-02" + sep + "Regression verified"
		if _, ext, err := checkRework(comments, summary, "", nil); err != nil || !strings.Contains(ext, `"rework_state":"accepted"`) {
			t.Fatalf("separator %q: %v %s", sep, err, ext)
		}
	}
	for _, summary := range []string{
		"- [x] R1-01（评论 ID 42）：Boundary verified",
		"- [x] R1-01（评论 ID 42）：Boundary verified\n- [x] R1-03：Unknown",
		"- [x] R1-01：Boundary verified\n- [x] R1-01：Duplicate\n- [x] R1-02：Regression verified",
		"- [x] R1-01：Boundary verified\n~~~\n- [x] R1-02：Example\n~~~",
		"- [x] R1-01：\n- [x] R1-02：Regression verified",
	} {
		if _, _, err := checkRework(comments, summary, "", nil); err == nil {
			t.Fatalf("invalid reply accepted: %q", summary)
		}
	}
}
