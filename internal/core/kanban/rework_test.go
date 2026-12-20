package kanban_test

import (
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

// TestReworkReplies 验证错误交接不会释放租约，换编号后仍不能重复使用旧证据。
func TestReworkReplies(t *testing.T) {
	ctx := t.Context()
	e := newClaimEnv(t)
	c := e.card(t, colReview, "返工")
	old := "- [x] R1-01 已修，复测坐标 83"
	for _, round := range []struct {
		request, answer string
		invalid         []string
	}{
		{"- [ ] R1-01 阻塞 坐标错误\n- [ ] R1-02 阻塞 尺寸错误", old + "\n- [x] R1-02 已修，宽 130", []string{"只跑测试", old, old + "\n~~~\n- [x] R1-02 假证据\n~~~", old + "\n- [x] R1-02 "}},
		{"- [ ] R2-01 阻塞 坐标错误", "- [x] R2-01 实窗复测坐标 85", []string{old, "- [x] R2-01 已修，复测坐标 83"}},
	} {
		if _, err := e.core.ClaimCard(ctx, testAgent, c.ID, kanban.ClaimCardInput{}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.core.AddCommentWithExt(ctx, testAgent, c.ID, round.request+"\n~~~\n- [ ] R3-03 阻塞 示例\n~~~", `{"desktop_marker":"review"}`); err != nil {
			t.Fatal(err)
		}
		if _, err := e.core.MoveCard(ctx, testAgent, c.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing)}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.core.ClaimCard(ctx, testAgent, c.ID, kanban.ClaimCardInput{}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.core.AddComment(ctx, testAgent, c.ID, "- [ ] R9-01 阻塞 研发计划中的普通示例"); err != nil {
			t.Fatal(err)
		}
		for _, bad := range round.invalid {
			if _, err := e.core.FinishCard(ctx, testAgent, c.ID, kanban.FinishCardInput{Summary: bad}); err == nil {
				t.Fatalf("错误放行 %q", bad)
			}
		}
		d, err := e.core.FinishCardWithExt(ctx, testAgent, c.ID, kanban.FinishCardInput{Summary: round.answer}, `{"desktop_marker":"done"}`)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(d.Comments[len(d.Comments)-1].Ext, `"desktop_marker":"done"`) {
			t.Fatal("丢失桌面标记")
		}
	}
}

// TestBlockerPunctuation 确认审查常用标点不能绕过交接门禁，普通描述和代码示例不参与校验。
func TestBlockerPunctuation(t *testing.T) {
	ctx := t.Context()
	e := newClaimEnv(t)
	c := e.card(t, colReview, "格式")
	if _, err := e.core.ClaimCard(ctx, testAgent, c.ID, kanban.ClaimCardInput{}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"- [ ] R1-1 阻塞 错误", "- [ ] R1-01 阻塞。", "- [ ] R1-01 阻塞错误", "- [ ] R1-01 阻塞 A\n- [ ] R1-01 阻塞 B"} {
		if _, err := e.core.AddComment(ctx, testAgent, c.ID, s); err == nil {
			t.Fatalf("错误未提示 %s", s)
		}
	}
	for _, s := range []string{"- [ ] 普通阻塞", "- [ ] R1-01 检查阻塞问题", "~~~\n- [ ] R1-1 阻塞 错误\n~~~"} {
		r, err := e.core.AddComment(ctx, testAgent, c.ID, s)
		if err != nil || r.Comment.Ext != "" {
			t.Fatalf("误判 %s %v", s, err)
		}
	}
	for _, sep := range []string{"。", "：", ":", "，", " ", ". "} {
		r, err := e.core.AddComment(ctx, testAgent, c.ID, "- [ ] R1-01 阻塞"+sep+"保存失败")
		if err != nil || !strings.Contains(r.Comment.Ext, "blocked") {
			t.Fatalf("遗漏 %q %v", sep, err)
		}
	}
}
