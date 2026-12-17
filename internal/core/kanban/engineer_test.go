package kanban_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

// member 描述团队里的一位工程师：ID 非 0 表示已有工程师，为 0 表示要新培养。
type member struct {
	ID                         int64
	Name, Kind, Prompt, Avatar string
}

// setEngineers 把看板的团队整体调成入参描述的样子并返回调整后的团队：
// 已有工程师内容不同就修改，并保证在团队里；新的先培养再招募；团队里原有、入参里没有的解绑。
// 新招募的成员排在原有成员后面，不支持调整顺序。
func (e *cardEnv) setEngineers(t *testing.T, in []member) []*kanban.Engineer {
	t.Helper()
	ctx := context.Background()
	keep := make(map[int64]bool)
	for _, item := range in {
		id := item.ID
		if id == 0 {
			made, err := e.core.CultivateEngineer(ctx, testActor, kanban.EngineerInput{Name: item.Name, Kind: item.Kind, Prompt: item.Prompt, Avatar: item.Avatar})
			if err != nil {
				t.Fatalf("培养工程师失败: %v", err)
			}
			id = made.ID
			members, err := e.core.RecruitEngineer(ctx, testActor, e.board.ID, id, item.Name)
			if err != nil {
				t.Fatal(err)
			}
			keep[members[len(members)-1].ID] = true
		} else {
			current, err := e.core.GetBoard(ctx, e.board.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range current.Engineers {
				if m.ID == id {
					if _, err := e.core.UpdateEngineer(ctx, testActor, m.RoleID, kanban.UpdateEngineerInput{Name: &item.Name, Kind: &item.Kind, Prompt: &item.Prompt, Avatar: &item.Avatar}); err != nil {
						t.Fatal(err)
					}
					keep[id] = true
				}
			}
		}
	}
	d, err := e.core.GetBoard(ctx, e.board.ID)
	if err != nil {
		t.Fatalf("读取看板失败: %v", err)
	}
	for _, m := range d.Engineers {
		if !keep[m.ID] {
			if _, err := e.core.UnbindEngineer(ctx, testActor, e.board.ID, m.ID); err != nil {
				t.Fatalf("解绑工程师失败: %v", err)
			}
		}
	}
	if d, err = e.core.GetBoard(ctx, e.board.ID); err != nil {
		t.Fatalf("读取看板失败: %v", err)
	}
	return d.Engineers
}

// twoDevOneReview 招募 2 个全栈和 1 个测试，返回他们（按这个顺序）。
func (e *cardEnv) twoDevOneReview(t *testing.T) (dev1, dev2, rev *kanban.Engineer) {
	t.Helper()
	list := e.setEngineers(t, []member{
		{Name: "全栈一号", Kind: kanban.EngineerDev, Prompt: "做研发"},
		{Name: "全栈二号", Kind: kanban.EngineerDev, Prompt: "做研发"},
		{Name: "审查一号", Kind: kanban.EngineerReview, Prompt: "做审查"},
	})
	return list[0], list[1], list[2]
}

// agentNamed 返回一个指定名字的 agent。
func agentNamed(name string) kanban.Actor {
	return kanban.Actor{Kind: kanban.ActorAgent, Name: name}
}

// Each built-in project starts with one developer and one tester.
func TestSeedEngineers(t *testing.T) {
	env := newEnv(t)
	cases := map[string][]string{}
	for _, tpl := range []string{kanban.TemplateDev, kanban.TemplateSimple, kanban.TemplateEmpty} {
		cases[tpl] = []string{kanban.EngineerDev, kanban.EngineerReview}
	}
	for template, kinds := range cases {
		d := mustCreateBoard(t, env.core, kanban.CreateBoardInput{Name: "起步 " + template, Template: template, Locale: "zh-CN"})
		if len(d.Engineers) != len(kinds) {
			t.Fatalf("%s 模板起步工程师数量 = %d，期望 %d", template, len(d.Engineers), len(kinds))
		}
		for i, kind := range kinds {
			if d.Engineers[i].Kind != kind || d.Engineers[i].Name != []string{"Tom", "Jerry"}[i] || d.Engineers[i].Prompt == "" {
				t.Fatalf("%s 模板第 %d 位工程师不对: %+v", template, i, d.Engineers[i])
			}
		}
		got, err := env.core.GetBoard(context.Background(), d.ID)
		if err != nil || len(got.Engineers) != len(kinds) {
			t.Fatalf("读回的名册不对: %+v %v", got, err)
		}
	}
}

// Projects share role configuration but have independent worker identities.
func TestSeedEngineersReusePeople(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	first := mustCreateBoard(t, env.core, kanban.CreateBoardInput{Name: "甲项目", Locale: "zh-CN"})
	second := mustCreateBoard(t, env.core, kanban.CreateBoardInput{Name: "乙项目", Locale: "zh-CN"})
	if len(first.Engineers) != 2 || len(second.Engineers) != 2 {
		t.Fatalf("团队人数不对: %d %d", len(first.Engineers), len(second.Engineers))
	}
	for i := range first.Engineers {
		if first.Engineers[i].ID == second.Engineers[i].ID || first.Engineers[i].RoleID != second.Engineers[i].RoleID {
			t.Fatalf("第 %d 位应共用岗位、成员独立: %d %d", i, first.Engineers[i].ID, second.Engineers[i].ID)
		}
	}
	all, err := env.core.ListEngineers(ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("一共应该只有 2 个岗位: %d %v", len(all), err)
	}
}

// TestCultivateEngineer 验证培养：只有人能做，名称不区分大小写不重名，字段校验，培养出来的人不属于任何项目。
func TestCultivateEngineer(t *testing.T) {
	ctx := context.Background()
	e := newCardEnv(t)
	got, err := e.core.CultivateEngineer(ctx, testActor, kanban.EngineerInput{Name: " 小明 ", Kind: kanban.EngineerFrontend, Prompt: " 做前端 "})
	if err != nil || got.ID == 0 || got.Name != "小明" || got.Prompt != "做前端" || got.Avatar == "" || got.Shelved {
		t.Fatalf("培养结果不对: %+v %v", got, err)
	}
	if d, err := e.core.GetBoard(ctx, e.board.ID); err != nil || len(d.Engineers) != 0 {
		t.Fatalf("培养不应该让他进入任何团队: %+v %v", d, err)
	}
	ok := kanban.EngineerInput{Name: "乙", Kind: kanban.EngineerDev, Prompt: "x"}
	cases := map[string]kanban.EngineerInput{
		"名称为空":    {Name: " ", Kind: kanban.EngineerDev, Prompt: "x"},
		"名称太长":    {Name: strings.Repeat("长", 31), Kind: kanban.EngineerDev, Prompt: "x"},
		"提示词为空":   {Name: "乙", Kind: kanban.EngineerDev, Prompt: " "},
		"提示词太长":   {Name: "乙", Kind: kanban.EngineerDev, Prompt: strings.Repeat("长", 2001)},
		"类型不认识":   {Name: "乙", Kind: "boss", Prompt: "x"},
		"重名不分大小写": {Name: "小明", Kind: kanban.EngineerDev, Prompt: "x"},
		"头像种子太长":  {Name: "乙", Kind: kanban.EngineerDev, Prompt: "x", Avatar: strings.Repeat("a", 33)},
		"头像种子有符号": {Name: "乙", Kind: kanban.EngineerDev, Prompt: "x", Avatar: "a b<"},
	}
	for name, in := range cases {
		if _, err := e.core.CultivateEngineer(ctx, testActor, in); !errors.Is(err, kanban.ErrInvalidInput) {
			t.Errorf("%s: 期望 ErrInvalidInput，实际 %v", name, err)
		}
	}
	if _, err := e.core.CultivateEngineer(ctx, testAgent, ok); !errors.Is(err, kanban.ErrHumanOnly) {
		t.Errorf("agent 培养应该返回 ErrHumanOnly，实际 %v", err)
	}
}

// TestUpdateEngineerAndShelve 验证修改和雪藏：没有变化不写事件；改动会通知他所在的每个项目；
// 雪藏的人在全局列表和团队里都排到最后，取消雪藏后回到原位；校验和权限同培养。
func TestUpdateEngineerAndShelve(t *testing.T) {
	ctx := context.Background()
	e := newCardEnv(t)
	dev1, dev2, rev := e.twoDevOneReview(t)
	before := len(e.events(t))

	same := dev1.Name
	if _, err := e.core.UpdateEngineer(ctx, testActor, dev1.RoleID, kanban.UpdateEngineerInput{Name: &same}); err != nil || len(e.events(t)) != before {
		t.Fatalf("没有变化不应该写事件: %v", err)
	}
	renamed := "改名了"
	got, err := e.core.UpdateEngineer(ctx, testActor, dev1.RoleID, kanban.UpdateEngineerInput{Name: &renamed})
	if err != nil || got.Name != renamed || len(e.events(t)) != before+1 || !strings.Contains(e.lastEvent(t).Payload, "engineers") {
		t.Fatalf("改名应该生效并通知项目: %+v %v", got, err)
	}

	shelved := true
	if _, err := e.core.UpdateEngineer(ctx, testActor, dev1.RoleID, kanban.UpdateEngineerInput{Shelved: &shelved}); err != nil {
		t.Fatalf("雪藏失败: %v", err)
	}
	d, _ := e.core.GetBoard(ctx, e.board.ID)
	if len(d.Engineers) != 3 || d.Engineers[2].ID != dev1.ID || !d.Engineers[2].Shelved || d.Engineers[0].ID != dev2.ID || d.Engineers[1].ID != rev.ID {
		t.Fatalf("雪藏的应该排到团队最后: %+v", d.Engineers)
	}
	all, _ := e.core.ListEngineers(ctx)
	if all[len(all)-1].ID != dev1.RoleID {
		t.Fatalf("雪藏的应该排到全局列表最后: %+v", all[len(all)-1])
	}
	shelved = false
	if _, err := e.core.UpdateEngineer(ctx, testActor, dev1.RoleID, kanban.UpdateEngineerInput{Shelved: &shelved}); err != nil {
		t.Fatalf("取消雪藏失败: %v", err)
	}
	if d, _ = e.core.GetBoard(ctx, e.board.ID); d.Engineers[0].ID != dev1.ID {
		t.Fatalf("取消雪藏后应该回到团队原位: %+v", d.Engineers)
	}

	taken := rev.Name
	empty := " "
	for name, in := range map[string]kanban.UpdateEngineerInput{
		"改成别人的名字": {Name: &taken}, "名称为空": {Name: &empty}, "提示词为空": {Prompt: &empty},
	} {
		if _, err := e.core.UpdateEngineer(ctx, testActor, dev1.ID, in); !errors.Is(err, kanban.ErrInvalidInput) {
			t.Errorf("%s: 期望 ErrInvalidInput，实际 %v", name, err)
		}
	}
	if _, err := e.core.UpdateEngineer(ctx, testAgent, dev1.RoleID, kanban.UpdateEngineerInput{Name: &renamed}); !errors.Is(err, kanban.ErrHumanOnly) {
		t.Errorf("agent 修改应该返回 ErrHumanOnly，实际 %v", err)
	}
	if _, err := e.core.UpdateEngineer(ctx, testActor, 9999, kanban.UpdateEngineerInput{Name: &renamed}); !errors.Is(err, kanban.ErrEngineerNotFound) {
		t.Errorf("不存在的工程师应该返回 ErrEngineerNotFound，实际 %v", err)
	}
}

// TestRecruitAndUnbindEngineer 验证团队：招募写事件，重复花名不写事件，重复解绑幂等；
// 解绑清掉他在项目里的任务绑定和占用，但工程师本人还在；同一位工程师可以同时在两个项目里。
func TestRecruitAndUnbindEngineer(t *testing.T) {
	ctx := context.Background()
	e := newClaimEnv(t)
	dev1, _, _ := e.twoDevOneReview(t)
	other := newCardEnvOn(t, e.core, e.db, "TS2")
	before := len(other.events(t))

	team, err := e.core.RecruitEngineer(ctx, testActor, other.board.ID, dev1.RoleID, dev1.Name)
	if err != nil || len(team) != 1 || team[0].ID == dev1.ID || team[0].RoleID != dev1.RoleID || len(other.events(t)) != before+1 {
		t.Fatalf("招募到第二个项目失败: %+v %v", team, err)
	}
	if _, err := e.core.RecruitEngineer(ctx, testActor, other.board.ID, dev1.RoleID, dev1.Name); !errors.Is(err, kanban.ErrInvalidInput) || len(other.events(t)) != before+1 {
		t.Fatalf("重复花名应拒绝且不写事件: %v", err)
	}
	if d, _ := e.core.GetBoard(ctx, e.board.ID); len(d.Engineers) != 3 {
		t.Fatalf("第一个项目的团队不应该受影响: %+v", d.Engineers)
	}

	c := e.card(t, colDoing, "任务")
	bound := dev1.ID
	if _, err := e.core.UpdateCard(ctx, testActor, c.ID, kanban.UpdateCardInput{EngineerID: &bound}); err != nil {
		t.Fatalf("绑定失败: %v", err)
	}
	team, err = e.core.UnbindEngineer(ctx, testActor, e.board.ID, dev1.ID)
	if err != nil || len(team) != 2 {
		t.Fatalf("解绑失败: %+v %v", team, err)
	}
	if got := e.stored(t, c.ID); got.EngineerID != 0 {
		t.Fatalf("解绑后任务绑定应该清掉: %+v", got)
	}
	if d, _ := e.core.GetBoard(ctx, other.board.ID); len(d.Engineers) != 1 {
		t.Fatalf("解绑只影响这个项目: %+v", d.Engineers)
	}
	if all, _ := e.core.ListEngineers(ctx); !slices.ContainsFunc(all, func(x *kanban.Engineer) bool { return x.ID == dev1.RoleID }) {
		t.Fatalf("解绑后工程师本人应该还在")
	}
	n := len(e.events(t))
	if _, err := e.core.UnbindEngineer(ctx, testActor, e.board.ID, dev1.ID); err != nil || len(e.events(t)) != n {
		t.Fatalf("重复解绑应该成功且不写事件: %v", err)
	}
}

// TestRecruitEngineerInvalid 验证招募的拒绝场景：权限、不存在的工程师或看板、团队满员。
func TestRecruitEngineerInvalid(t *testing.T) {
	ctx := context.Background()
	e := newCardEnv(t)
	dev1, _, _ := e.twoDevOneReview(t)
	if _, err := e.core.RecruitEngineer(ctx, testAgent, e.board.ID, dev1.RoleID, dev1.Name); !errors.Is(err, kanban.ErrHumanOnly) {
		t.Errorf("agent 招募应该返回 ErrHumanOnly，实际 %v", err)
	}
	if _, err := e.core.UnbindEngineer(ctx, testAgent, e.board.ID, dev1.ID); !errors.Is(err, kanban.ErrHumanOnly) {
		t.Errorf("agent 解绑应该返回 ErrHumanOnly，实际 %v", err)
	}
	if _, err := e.core.RecruitEngineer(ctx, testActor, e.board.ID, 9999, "Name"); !errors.Is(err, kanban.ErrEngineerNotFound) {
		t.Errorf("不存在的工程师应该返回 ErrEngineerNotFound，实际 %v", err)
	}
	if _, err := e.core.RecruitEngineer(ctx, testActor, 9999, dev1.RoleID, dev1.Name); !errors.Is(err, kanban.ErrBoardNotFound) {
		t.Errorf("不存在的看板应该返回 ErrBoardNotFound，实际 %v", err)
	}
	for i := 0; i < 17; i++ {
		made, err := e.core.CultivateEngineer(ctx, testActor, kanban.EngineerInput{Name: "队员" + strconv.Itoa(i), Kind: kanban.EngineerDev, Prompt: "x"})
		if err != nil {
			t.Fatalf("培养失败: %v", err)
		}
		if _, err := e.core.RecruitEngineer(ctx, testActor, e.board.ID, made.ID, made.Name); err != nil {
			t.Fatalf("团队未满时招募失败: %v", err)
		}
	}
	extra, _ := e.core.CultivateEngineer(ctx, testActor, kanban.EngineerInput{Name: "第二十一位", Kind: kanban.EngineerDev, Prompt: "x"})
	if _, err := e.core.RecruitEngineer(ctx, testActor, e.board.ID, extra.ID, extra.Name); !errors.Is(err, kanban.ErrInvalidInput) {
		t.Errorf("团队满员应该返回 ErrInvalidInput，实际 %v", err)
	}
}

// TestEngineerBusyPerBoard 验证忙闲按项目各自计算：同一位工程师在 A 项目占着任务，
// 不妨碍他在 B 项目领取任务。
func TestEngineerBusyPerBoard(t *testing.T) {
	ctx := context.Background()
	a := newClaimEnv(t)
	dev1, _, _ := a.twoDevOneReview(t)
	b := newCardEnvOn(t, a.core, a.db, "TS2")
	team, err := a.core.RecruitEngineer(ctx, testActor, b.board.ID, dev1.RoleID, dev1.Name)
	if err != nil {
		t.Fatalf("招募失败: %v", err)
	}
	cardA, cardB := a.card(t, colDoing, "甲"), b.card(t, colDoing, "乙")
	claude := agentNamed("claude")
	if _, err := a.core.ClaimCard(ctx, claude, cardA.ID, kanban.ClaimCardInput{EngineerID: dev1.ID}); err != nil {
		t.Fatalf("A 项目领取失败: %v", err)
	}
	if d, err := a.core.ClaimCard(ctx, agentNamed("codex"), cardB.ID, kanban.ClaimCardInput{EngineerID: team[0].ID}); err != nil || d.ClaimEngineerID != team[0].ID {
		t.Fatalf("同一位工程师在 B 项目应该仍然空闲: %+v %v", d, err)
	}
}

// TestBindEngineer 验证任务绑定工程师：只有人能绑，只能绑本看板的全栈工程师，解聘后绑定被清掉。
func TestBindEngineer(t *testing.T) {
	ctx := context.Background()
	e := newClaimEnv(t)
	dev1, _, rev := e.twoDevOneReview(t)
	c := e.card(t, colDoing, "任务")

	id := dev1.ID
	got, err := e.core.UpdateCard(ctx, testActor, c.ID, kanban.UpdateCardInput{EngineerID: &id})
	if err != nil || got.EngineerID != dev1.ID {
		t.Fatalf("绑定失败: %+v %v", got, err)
	}
	if _, err := e.core.UpdateCard(ctx, testAgent, c.ID, kanban.UpdateCardInput{EngineerID: &id}); !errors.Is(err, kanban.ErrHumanOnly) {
		t.Fatalf("agent 绑定应该返回 ErrHumanOnly，实际 %v", err)
	}
	for name, bad := range map[string]int64{"测试": rev.ID, "不存在": 9999, "为负": -3} {
		if _, err := e.core.UpdateCard(ctx, testActor, c.ID, kanban.UpdateCardInput{EngineerID: &bad}); !errors.Is(err, kanban.ErrInvalidInput) {
			t.Fatalf("绑定%s的工程师应该返回 ErrInvalidInput，实际 %v", name, err)
		}
	}
	if _, err := e.core.CreateCard(ctx, testAgent, e.board.ID, kanban.CreateCardInput{Title: "x", EngineerID: dev1.ID}); !errors.Is(err, kanban.ErrHumanOnly) {
		t.Fatalf("agent 创建时绑定应该返回 ErrHumanOnly，实际 %v", err)
	}
	created, err := e.core.CreateCard(ctx, testActor, e.board.ID, kanban.CreateCardInput{Title: "带绑定", EngineerID: dev1.ID})
	if err != nil || created.EngineerID != dev1.ID {
		t.Fatalf("创建时绑定失败: %+v %v", created, err)
	}

	e.setEngineers(t, nil)
	if got := e.stored(t, c.ID); got.EngineerID != 0 || got.Version != 3 {
		t.Fatalf("解聘后绑定应该清掉并涨版本: %+v", got)
	}
}

// TestClaimAssignsEngineer 验证领取时的分配：任务没有绑定就随机挑一位空闲全栈并记到任务上，
// 占满名额后再领返回 ErrNoIdleEngineer，释放后名额回来；绑定的工程师优先。
func TestClaimAssignsEngineer(t *testing.T) {
	ctx := context.Background()
	e := newClaimEnv(t)
	dev1, dev2, _ := e.twoDevOneReview(t)
	a, b, c := e.card(t, colDoing, "甲"), e.card(t, colDoing, "乙"), e.card(t, colDoing, "丙")
	claude := agentNamed("claude")

	da, err := e.core.ClaimCard(ctx, claude, a.ID, kanban.ClaimCardInput{})
	if err != nil || da.EngineerID == 0 || da.ClaimEngineerID != da.EngineerID {
		t.Fatalf("领取应该分配工程师: %+v %v", da, err)
	}
	db, err := e.core.ClaimCard(ctx, claude, b.ID, kanban.ClaimCardInput{})
	if err != nil || db.EngineerID == da.EngineerID || (db.EngineerID != dev1.ID && db.EngineerID != dev2.ID) {
		t.Fatalf("第二张应该落到另一位全栈: %+v %v", db, err)
	}
	if _, err := e.core.ClaimCard(ctx, claude, c.ID, kanban.ClaimCardInput{}); !errors.Is(err, kanban.ErrNoIdleEngineer) {
		t.Fatalf("名额占满应该返回 ErrNoIdleEngineer，实际 %v", err)
	}
	if _, err := e.core.ReleaseCard(ctx, claude, a.ID); err != nil {
		t.Fatalf("释放失败: %v", err)
	}
	if got := e.stored(t, a.ID); got.ClaimEngineerID != 0 || got.EngineerID != da.EngineerID {
		t.Fatalf("释放后应该清掉占用、保留分配: %+v", got)
	}
	dc, err := e.core.ClaimCard(ctx, claude, c.ID, kanban.ClaimCardInput{})
	if err != nil || dc.ClaimEngineerID != da.EngineerID {
		t.Fatalf("释放后第三张应该拿到空出来的名额: %+v %v", dc, err)
	}
	// 再领 a：它原来的工程师在做第三张，而 a 绑定着他，所以要排队。
	if _, err := e.core.ClaimCard(ctx, claude, a.ID, kanban.ClaimCardInput{}); !errors.Is(err, kanban.ErrEngineerBusy) {
		t.Fatalf("绑定的工程师在忙应该返回 ErrEngineerBusy，实际 %v", err)
	}
}

// TestClaimEngineerRules 验证指定工程师的规则：类型要对，不能和绑定冲突，同一位不能同时做两张。
func TestClaimEngineerRules(t *testing.T) {
	ctx := context.Background()
	e := newClaimEnv(t)
	dev1, dev2, rev := e.twoDevOneReview(t)
	a, b := e.card(t, colDoing, "甲"), e.card(t, colDoing, "乙")
	claude := agentNamed("claude")

	if _, err := e.core.ClaimCard(ctx, claude, a.ID, kanban.ClaimCardInput{EngineerID: rev.ID}); err != nil {
		t.Fatalf("提示词决定角色，显式选择测试工程师应允许领取: %v", err)
	}
	if _, err := e.core.ReleaseCard(ctx, claude, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.ClaimCard(ctx, claude, a.ID, kanban.ClaimCardInput{EngineerID: 9999}); !errors.Is(err, kanban.ErrInvalidInput) {
		t.Fatalf("指定不存在的工程师应该返回 ErrInvalidInput，实际 %v", err)
	}
	if d, err := e.core.ClaimCard(ctx, claude, a.ID, kanban.ClaimCardInput{EngineerID: dev1.ID}); err != nil || d.ClaimEngineerID != dev1.ID {
		t.Fatalf("指定全栈领取失败: %+v %v", d, err)
	}
	if _, err := e.core.ClaimCard(ctx, claude, b.ID, kanban.ClaimCardInput{EngineerID: dev1.ID}); !errors.Is(err, kanban.ErrEngineerBusy) {
		t.Fatalf("同一位不能同时做两张，实际 %v", err)
	}
	bound := dev2.ID
	if _, err := e.core.UpdateCard(ctx, testActor, b.ID, kanban.UpdateCardInput{EngineerID: &bound}); err != nil {
		t.Fatalf("绑定失败: %v", err)
	}
	if _, err := e.core.ClaimCard(ctx, claude, b.ID, kanban.ClaimCardInput{EngineerID: dev1.ID}); !errors.Is(err, kanban.ErrEngineerBound) {
		t.Fatalf("和绑定冲突应该返回 ErrEngineerBound，实际 %v", err)
	}
	if d, err := e.core.ClaimCard(ctx, claude, b.ID, kanban.ClaimCardInput{}); err != nil || d.ClaimEngineerID != dev2.ID {
		t.Fatalf("没指定时应该用绑定的工程师: %+v %v", d, err)
	}
}

// TestClaimHolderByEngineer 验证同名的多个 agent 靠工程师区分：别的工程师不能抢走租约有效的卡，
// 自己用同一位工程师（或没指定）才是续租。
func TestClaimHolderByEngineer(t *testing.T) {
	ctx := context.Background()
	e := newClaimEnv(t)
	dev1, dev2, _ := e.twoDevOneReview(t)
	a := e.card(t, colDoing, "甲")
	one, other := agentNamed("agent"), agentNamed("agent")

	if _, err := e.core.ClaimCard(ctx, one, a.ID, kanban.ClaimCardInput{EngineerID: dev1.ID}); err != nil {
		t.Fatalf("领取失败: %v", err)
	}
	if _, err := e.core.ClaimCard(ctx, other, a.ID, kanban.ClaimCardInput{EngineerID: dev2.ID}); !errors.Is(err, kanban.ErrEngineerBound) {
		t.Fatalf("同名但换了工程师应该被拒绝，实际 %v", err)
	}
	if _, err := e.core.NextCard(ctx, other, e.board.ID, kanban.NextCardInput{ColumnID: e.col(colDoing), EngineerID: dev2.ID}); err != nil {
		t.Fatalf("另一位工程师取下一张不该出错: %v", err)
	}
	if d, err := e.core.NextCard(ctx, other, e.board.ID, kanban.NextCardInput{ColumnID: e.col(colDoing), EngineerID: dev2.ID}); err != nil || d != nil {
		t.Fatalf("只有一张卡且被别人占着，应该取不到: %+v %v", d, err)
	}
	if d, err := e.core.ClaimCard(ctx, one, a.ID, kanban.ClaimCardInput{}); err != nil || d.ClaimEngineerID != dev1.ID {
		t.Fatalf("没指定视为续租原来的工程师: %+v %v", d, err)
	}
}

// TestClaimReviewEngineer 验证审查列的领取用测试工程师，且不改任务绑定的全栈工程师；没有测试工程师时不要求。
func TestClaimReviewEngineer(t *testing.T) {
	ctx := context.Background()
	e := newClaimEnv(t)
	dev1, _, rev := e.twoDevOneReview(t)
	c := e.card(t, colReview, "待审")
	bound := dev1.ID
	if _, err := e.core.UpdateCard(ctx, testActor, c.ID, kanban.UpdateCardInput{EngineerID: &bound}); err != nil {
		t.Fatalf("绑定失败: %v", err)
	}
	d, err := e.core.ClaimCard(ctx, agentNamed("reviewer"), c.ID, kanban.ClaimCardInput{EngineerID: rev.ID})
	if err != nil || d.ClaimEngineerID != rev.ID || d.EngineerID != dev1.ID {
		t.Fatalf("审查应该用测试工程师并保留绑定: %+v %v", d, err)
	}
	e.setEngineers(t, []member{{ID: dev1.ID, Name: dev1.Name, Kind: dev1.Kind, Prompt: dev1.Prompt}})
	if _, err := e.core.ReleaseCard(ctx, agentNamed("reviewer"), c.ID); err != nil {
		t.Fatalf("释放失败: %v", err)
	}
	if d, err := e.core.ClaimCard(ctx, agentNamed("reviewer"), c.ID, kanban.ClaimCardInput{EngineerID: rev.ID}); !errors.Is(err, kanban.ErrInvalidInput) {
		t.Fatalf("已解聘的测试工程师不能领取: %+v %v", d, err)
	}
}

// TestNextCardWithEngineers 验证取下一张卡：绑定了别的工程师的卡会被跳过，名额满了取不到，
// 并发取卡时不会超过全栈工程师的数量。
func TestNextCardWithEngineers(t *testing.T) {
	ctx := context.Background()
	e := newClaimEnv(t)
	dev1, dev2, _ := e.twoDevOneReview(t)
	a, b := e.card(t, colDoing, "甲"), e.card(t, colDoing, "乙")
	bound := dev2.ID
	if _, err := e.core.UpdateCard(ctx, testActor, a.ID, kanban.UpdateCardInput{EngineerID: &bound}); err != nil {
		t.Fatalf("绑定失败: %v", err)
	}
	d, err := e.core.NextCard(ctx, agentNamed("w1"), e.board.ID, kanban.NextCardInput{ColumnID: e.col(colDoing), EngineerID: dev1.ID})
	if err != nil || d == nil || d.ID != b.ID || d.ClaimEngineerID != dev1.ID {
		t.Fatalf("全栈一号应该跳过绑定给二号的甲，拿到乙: %+v %v", d, err)
	}
	if d, err := e.core.NextCard(ctx, agentNamed("w1"), e.board.ID, kanban.NextCardInput{ColumnID: e.col(colDoing), EngineerID: dev1.ID}); err != nil || d == nil || d.ID != b.ID {
		t.Fatalf("同一位再取应该接着做乙: %+v %v", d, err)
	}
	if d, err := e.core.NextCard(ctx, agentNamed("w2"), e.board.ID, kanban.NextCardInput{ColumnID: e.col(colDoing)}); err != nil || d == nil || d.ID != a.ID || d.ClaimEngineerID != dev2.ID {
		t.Fatalf("没指定工程师时，甲应该按绑定给二号: %+v %v", d, err)
	}
	if d, err := e.core.NextCard(ctx, agentNamed("w3"), e.board.ID, kanban.NextCardInput{ColumnID: e.col(colDoing)}); err != nil || d != nil {
		t.Fatalf("名额满了应该取不到卡: %+v %v", d, err)
	}
}

// TestEngineerAvatar 验证头像种子：招募时留空由服务端生成，修改时留空沿用原来的，显式传入才会换，换了算名册变化。
func TestEngineerAvatar(t *testing.T) {
	e := newCardEnv(t)
	dev1, dev2, rev := e.twoDevOneReview(t)
	if dev1.Avatar == "" || dev2.Avatar == "" || dev1.Avatar == dev2.Avatar {
		t.Fatalf("招募应该各自生成头像种子: %q %q", dev1.Avatar, dev2.Avatar)
	}
	roster := func(avatar string) []member {
		return []member{
			{ID: dev1.ID, Name: dev1.Name, Kind: dev1.Kind, Prompt: dev1.Prompt, Avatar: avatar},
			{ID: dev2.ID, Name: dev2.Name, Kind: dev2.Kind, Prompt: dev2.Prompt},
			{ID: rev.ID, Name: rev.Name, Kind: rev.Kind, Prompt: rev.Prompt},
		}
	}
	before := len(e.events(t))
	keep := e.setEngineers(t, roster(""))
	if keep[0].Avatar != dev1.Avatar || len(e.events(t)) != before {
		t.Fatalf("留空应该沿用原头像且不写事件: %+v", keep[0])
	}
	swap := e.setEngineers(t, roster("newseed_1"))
	if swap[0].Avatar != "newseed_1" || swap[1].Avatar != dev2.Avatar || len(e.events(t)) != before+1 {
		t.Fatalf("显式换头像应该生效并写事件: %+v", swap)
	}
}

// TestDevKindsShareStage 验证前端、后端、UI 和全栈同属研发阶段：都能被任务绑定、都在研发列领取、互相占名额；
// 测试仍然只干审查阶段，不能绑定；领取时由 agent 显式指定，服务端不从列推断。
func TestDevKindsShareStage(t *testing.T) {
	ctx := context.Background()
	e := newClaimEnv(t)
	list := e.setEngineers(t, []member{
		{Name: "前端甲", Kind: kanban.EngineerFrontend, Prompt: "做前端"},
		{Name: "后端乙", Kind: kanban.EngineerBackend, Prompt: "做后端"},
		{Name: "界面丙", Kind: kanban.EngineerUI, Prompt: "做界面"},
		{Name: "测试丁", Kind: kanban.EngineerReview, Prompt: "做测试"},
	})
	front, back, ui, tester := list[0], list[1], list[2], list[3]
	claude := agentNamed("claude")

	a, b := e.card(t, colDoing, "甲"), e.card(t, colDoing, "乙")
	for _, bind := range []struct {
		card *kanban.Card
		eng  *kanban.Engineer
	}{{a, front}, {b, ui}} {
		id := bind.eng.ID
		if got, err := e.core.UpdateCard(ctx, testActor, bind.card.ID, kanban.UpdateCardInput{EngineerID: &id}); err != nil || got.EngineerID != id {
			t.Fatalf("应该能绑定%s: %+v %v", bind.eng.Name, got, err)
		}
	}
	tid := tester.ID
	if _, err := e.core.UpdateCard(ctx, testActor, a.ID, kanban.UpdateCardInput{EngineerID: &tid}); !errors.Is(err, kanban.ErrInvalidInput) {
		t.Fatalf("绑定测试应该返回 ErrInvalidInput，实际 %v", err)
	}
	// 服务端不从列推断角色：agent 按列提示词指定了测试，就由测试承担；释放后不指定再领，用任务绑定的前端。
	if dt, err := e.core.ClaimCard(ctx, claude, a.ID, kanban.ClaimCardInput{EngineerID: tid}); err != nil || dt.ClaimEngineerID != tid {
		t.Fatalf("显式指定测试应该由测试承担: %+v %v", dt, err)
	}
	if _, err := e.core.ReleaseCard(ctx, claude, a.ID); err != nil {
		t.Fatalf("释放失败: %v", err)
	}
	da, err := e.core.ClaimCard(ctx, claude, a.ID, kanban.ClaimCardInput{})
	if err != nil || da.ClaimEngineerID != front.ID {
		t.Fatalf("应该用任务绑定的前端: %+v %v", da, err)
	}
	c := e.card(t, colDoing, "丙")
	dc, err := e.core.ClaimCard(ctx, claude, c.ID, kanban.ClaimCardInput{EngineerID: back.ID})
	if err != nil || dc.ClaimEngineerID != back.ID {
		t.Fatalf("应该能指定后端领取: %+v %v", dc, err)
	}
	d := e.card(t, colDoing, "丁")
	dd, err := e.core.ClaimCard(ctx, claude, d.ID, kanban.ClaimCardInput{})
	if err != nil || dd.ClaimEngineerID != ui.ID {
		t.Fatalf("前端和后端都占着，随机应该落到 UI: %+v %v", dd, err)
	}
	if _, err := e.core.ClaimCard(ctx, claude, e.card(t, colDoing, "戊").ID, kanban.ClaimCardInput{}); !errors.Is(err, kanban.ErrNoIdleEngineer) {
		t.Fatalf("三位研发都占满应该返回 ErrNoIdleEngineer，实际 %v", err)
	}
}

func TestDesktopRoster(t *testing.T) {
	env := newEnv(t)
	ids, err := env.core.SeedDesktopRoster(t.Context())
	if err != nil || len(ids) != 2 {
		t.Fatal(ids, err)
	}
	again, err := env.core.SeedDesktopRoster(t.Context())
	if err != nil || len(again) != 0 {
		t.Fatal(again, err)
	}
	all, err := env.core.ListEngineers(t.Context())
	if err != nil || len(all) != 2 {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, e := range all {
		kinds[e.Kind]++
	}
	if kinds[kanban.EngineerDev] != 1 || kinds[kanban.EngineerReview] != 1 {
		t.Fatal(kinds)
	}
	board := mustCreateBoard(t, env.core, kanban.CreateBoardInput{Name: "First", Template: kanban.TemplateDev})
	for _, e := range board.Engineers {
		if !slices.Contains(ids, e.RoleID) {
			t.Fatal("duplicate engineer")
		}
	}
}

func TestNamedHiresShareRoleButNotClaims(t *testing.T) {
	e := newClaimEnv(t)
	ctx := t.Context()
	role, err := e.core.CultivateEngineer(ctx, testActor, kanban.EngineerInput{Name: "Web", Kind: "dev", Prompt: "before"})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{" Tom ", "Ivy"} {
		if _, err := e.core.RecruitEngineer(ctx, testActor, e.board.ID, role.ID, n); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{" tom ", " ", "IVY"} {
		if _, err := e.core.RecruitEngineer(ctx, testActor, e.board.ID, role.ID, n); !errors.Is(err, kanban.ErrInvalidInput) {
			t.Fatal(n, err)
		}
	}
	prompt := "changed"
	if _, err := e.core.UpdateEngineer(ctx, testActor, role.ID, kanban.UpdateEngineerInput{Prompt: &prompt}); err != nil {
		t.Fatal(err)
	}
	b, err := e.core.GetBoard(ctx, e.board.ID)
	if err != nil || len(b.Engineers) != 2 || b.Engineers[0].ID == b.Engineers[1].ID {
		t.Fatal(err, b)
	}
	for i, m := range b.Engineers {
		if m.RoleID != role.ID || m.Prompt != prompt || m.Name != []string{"Tom", "Ivy"}[i] {
			t.Fatal(m)
		}
		card := e.card(t, colDoing, m.Name)
		if _, err := e.core.ClaimCard(ctx, agentNamed(m.Name), card.ID, kanban.ClaimCardInput{EngineerID: m.ID}); err != nil {
			t.Fatal(err)
		}
	}
	left, err := e.core.UnbindEngineer(ctx, testActor, b.ID, b.Engineers[0].ID)
	if err != nil || len(left) != 1 || left[0].Name != "Ivy" {
		t.Fatal(err, left)
	}
}
