package mcpapi_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"slate-kanban/internal/core/kanban"
)

// fails 要求一次工具调用是工具错误，并且错误文本以指定的 reason 开头。
func fails(t *testing.T, got result, reason string) {
	t.Helper()
	if !got.IsError || !strings.HasPrefix(got.Text, reason+":") {
		t.Errorf("应该是 %s 工具错误，实际: %+v", reason, got)
	}
}

// inputProps 取出某个工具入参 Schema 里的字段名集合，用来检查两个视图的同名工具入参不同。
func inputProps(t *testing.T, sess *mcp.ClientSession, tool string) map[string]bool {
	t.Helper()
	for got, err := range sess.Tools(t.Context(), nil) {
		if err != nil {
			t.Fatalf("列出工具失败: %v", err)
		}
		if got.Name != tool {
			continue
		}
		schema, isMap := got.InputSchema.(map[string]any)
		props, hasProps := schema["properties"].(map[string]any)
		if !isMap || !hasProps {
			t.Fatalf("%s 的入参 Schema 不对: %v", tool, got.InputSchema)
		}
		out := make(map[string]bool, len(props))
		for name := range props {
			out[name] = true
		}
		return out
	}
	t.Fatalf("没有找到工具 %s", tool)
	return nil
}

// TestAgentWorkLoop 走完 agent 的一次完整工作：取卡、读指令和全文、写评论、记分支、交接到审查，
// 之后队列空了再取卡，得到 null。
func TestAgentWorkLoop(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	c := s.card(t, b, b.doing, "写文档")
	sess := s.agent(t, "claude")

	next := ok(t, sess, "next_card", map[string]any{"board_id": b.ID, "column_id": b.doing}).Data
	detail, _ := next["card"].(map[string]any)
	if detail == nil || detail["id"] != float64(c.ID) || detail["claimed_by"] != "claude" || detail["claim_active"] != true {
		t.Fatalf("应该领到刚建的任务: %v", next)
	}
	if detail["description"] != "描述：写文档" || detail["column_instruction"] == "" {
		t.Errorf("领到的任务要带全文和所在列的指令: %v", detail)
	}

	comment := ok(t, sess, "comment_card", map[string]any{"card_id": c.ID, "body": "开始处理"}).Data
	if comment["author"] != "claude" || comment["author_kind"] != "agent" || comment["body"] != "开始处理" {
		t.Errorf("评论的作者和正文不对: %v", comment)
	}
	updated := ok(t, sess, "update_card", map[string]any{"card_id": c.ID, "branch": "feat/docs"}).Data
	if updated["branch"] != "feat/docs" {
		t.Errorf("分支应该写上了: %v", updated)
	}

	done := ok(t, sess, "finish_card", map[string]any{"card_id": c.ID, "summary": "文档写完了", "url": "https://example.com/pr/1"}).Data
	if done["column"] != "审查" || done["claimed_by"] != "" || done["url"] != "https://example.com/pr/1" || done["branch"] != "feat/docs" {
		t.Errorf("交接后应该在审查列、不再被持有、带着链接和分支: %v", done)
	}
	full := ok(t, sess, "get_card", map[string]any{"card_id": c.ID}).Data
	if comments := items(t, full, "comments"); len(comments) != 2 || comments[1]["body"] != "文档写完了" {
		t.Errorf("总结应该写成最后一条评论: %v", full["comments"])
	}

	again := ok(t, sess, "next_card", map[string]any{"board_id": b.ID, "column_id": b.doing}).Data
	if card, has := again["card"]; !has || card != nil {
		t.Errorf("队列空了应该返回 card 为 null: %v", again)
	}
}

// TestAgentDispatchesTodoOnlyBoard 验证待办是唯一有任务的列时，调度能从待办开始并完成流转。
func TestAgentDispatchesTodoOnlyBoard(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	unclear := s.card(t, b, b.todo, "需要人确认的任务")
	clear := s.card(t, b, b.todo, "需求明确的任务")
	sess := s.agent(t, "claude")
	dev, review := b.Engineers[0].ID, b.Engineers[1].ID
	next := func(columnID int64) map[string]any {
		return ok(t, sess, "next_card", map[string]any{
			"board_id": b.ID, "column_id": columnID, "engineer_id": dev,
		}).Data
	}

	if got := next(b.doing); got["card"] != nil {
		t.Fatalf("只有待办有任务，进行中应该为空: %v", got)
	}
	for _, want := range []int64{unclear.ID, clear.ID} {
		got, _ := next(b.todo)["card"].(map[string]any)
		if got["id"] != float64(want) || got["claim_engineer_id"] != float64(dev) {
			t.Fatalf("应在待办用研发名额领取 %d: %v", want, got)
		}
		if want == unclear.ID {
			ok(t, sess, "comment_card", map[string]any{"card_id": want, "body": "请补充验收标准"})
			moved := ok(t, sess, "move_card", map[string]any{"card_id": want, "column_id": b.idea}).Data
			if moved["column_id"] != float64(b.idea) || moved["claimed_by"] != "" {
				t.Fatalf("不明确的任务应移回收件箱并结束领取: %v", moved)
			}
		}
	}

	moved := ok(t, sess, "move_card", map[string]any{"card_id": clear.ID, "column_id": b.doing}).Data
	if moved["claimed_by"] != "" {
		t.Fatalf("从待办移到进行中应结束原领取: %v", moved)
	}
	claimed, _ := next(b.doing)["card"].(map[string]any)
	if claimed["id"] != float64(clear.ID) || claimed["claim_engineer_id"] != float64(dev) {
		t.Fatalf("进行中应重新领取该任务: %v", claimed)
	}
	handoff := ok(t, sess, "finish_card", map[string]any{"card_id": clear.ID, "summary": "研发交接"}).Data
	if handoff["column_id"] != float64(b.review) {
		t.Fatalf("研发应交接到审查: %v", handoff)
	}

	ok(t, sess, "claim_card", map[string]any{"card_id": clear.ID, "engineer_id": review})
	image := ok(t, sess, "upload_image", map[string]any{"board_id": b.ID, "path": writeImage(t, "review.png", pngBytes)}).Data
	evidence := fmt.Sprintf("审查通过\n\n- [x] 页面检查通过，见截图\n- [x] 功能检查通过，测试成功\n\n%s", image["markdown"])
	ok(t, sess, "comment_card", map[string]any{"card_id": clear.ID, "body": evidence})
	done := ok(t, sess, "move_card", map[string]any{"card_id": clear.ID, "column_id": b.done}).Data
	if done["column_id"] != float64(b.done) {
		t.Fatalf("审查通过后应移到完成: %v", done)
	}
	full := ok(t, s.human(t), "get_card", map[string]any{"card_id": clear.ID}).Data
	if comments := items(t, full, "comments"); len(comments) != 2 || comments[1]["body"] != evidence {
		t.Errorf("完成后应保留审查清单和截图引用: %v", full["comments"])
	}
	if res := callImage(t, s.human(t), image["token"].(string)); res.IsError {
		t.Errorf("应能从审查证据读取截图: %v", res)
	}
	if got := next(b.todo); got["card"] != nil {
		t.Errorf("问题任务已移到收件箱，待办应为空: %v", got)
	}
}

// TestNextCardSkipsHumanOnly 验证只能由人处理的任务不会被 agent 领到：取卡跳过它，指定领取被拒绝。
func TestNextCardSkipsHumanOnly(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	mine, err := s.core.CreateCard(t.Context(), humanActor, b.ID, kanban.CreateCardInput{Title: "人来做", ColumnID: b.doing, HumanOnly: true})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	sess := s.agent(t, "claude")
	if got := ok(t, sess, "next_card", map[string]any{"board_id": b.ID, "column_id": b.doing}).Data; got["card"] != nil {
		t.Errorf("只能由人处理的任务不应该被领走: %v", got)
	}
	fails(t, call(t, sess, "claim_card", map[string]any{"card_id": mine.ID}), "ErrCardHumanOnly")
}

// TestClaimAndRelease 验证领取和释放：别的 agent 不能抢走有效的领取；释放后可以被别人领；
// 人可以收回任何一张；释放是幂等的。
func TestClaimAndRelease(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	c := s.card(t, b, b.doing, "写文档")
	first, second, human := s.agent(t, "claude"), s.agent(t, "codex"), s.human(t)
	cardArg := map[string]any{"card_id": c.ID}

	if got := ok(t, first, "claim_card", map[string]any{"card_id": c.ID, "lease_minutes": 30}).Data; got["claimed_by"] != "claude" {
		t.Fatalf("应该领取成功: %v", got)
	}
	fails(t, call(t, second, "claim_card", cardArg), "ErrCardClaimed")
	fails(t, call(t, second, "release_card", cardArg), "ErrNotHolder")

	if got := ok(t, first, "release_card", cardArg).Data; got["ok"] != true {
		t.Errorf("释放应该返回 ok: %v", got)
	}
	if got := ok(t, second, "claim_card", cardArg).Data; got["claimed_by"] != "codex" {
		t.Errorf("释放之后别人应该能领: %v", got)
	}
	ok(t, human, "release_card", cardArg)
	if got := ok(t, human, "get_card", cardArg).Data; got["claimed_by"] != "" {
		t.Errorf("人应该能收回领取: %v", got)
	}
	ok(t, human, "release_card", cardArg) // 已经没有领取，再释放也成功
}

// TestAgentLimits 验证 agent 的限制原样透传：Core 怎么拒绝，工具就怎么报错，
// 不会因为换了入口而放宽。
func TestAgentLimits(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	other := s.card(t, b, b.todo, "没人领的卡")
	sess := s.agent(t, "claude")
	cardArg := func(extra map[string]any) map[string]any {
		args := map[string]any{"card_id": other.ID}
		for k, v := range extra {
			args[k] = v
		}
		return args
	}

	fails(t, call(t, sess, "update_card", cardArg(map[string]any{"title": "改名"})), "ErrNotHolder")
	fails(t, call(t, sess, "finish_card", cardArg(map[string]any{"summary": "做完了"})), "ErrNotHolder")
	fails(t, call(t, sess, "claim_card", map[string]any{"card_id": 9999}), "ErrCardNotFound")

	ok(t, sess, "comment_card", cardArg(map[string]any{"body": "没持有也能回复人的问题"}))
}

// TestAgentWorksAcrossColumns 验证服务端不按列限制 agent：审查 agent 能领审查列的任务，
// 通过的移到完成列，不通过的放回进行中；agent 也能把任务建进进行中。唯一的限制是不能动正被别的 agent 持有的任务。
func TestAgentWorksAcrossColumns(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	pass := s.card(t, b, b.review, "通过的任务")
	fail := s.card(t, b, b.review, "不通过的任务")
	reviewer := s.agent(t, "reviewer")

	ok(t, reviewer, "claim_card", map[string]any{"card_id": pass.ID})
	moved := ok(t, reviewer, "move_card", map[string]any{"card_id": pass.ID, "column_id": b.done}).Data
	if moved["column_id"] != float64(b.done) || moved["claimed_by"] != "" {
		t.Errorf("审查通过应该能移到完成列并结束领取: %v", moved)
	}
	back := ok(t, reviewer, "move_card", map[string]any{"card_id": fail.ID, "column_id": b.doing}).Data
	if back["column_id"] != float64(b.doing) {
		t.Errorf("没有领取的任务 agent 也应该能放回进行中: %v", back)
	}
	made := ok(t, reviewer, "create_card", map[string]any{"board_id": b.ID, "title": "直接建进进行中", "column_id": b.doing}).Data
	if made["column_id"] != float64(b.doing) {
		t.Errorf("agent 应该能把任务建进进行中: %v", made)
	}

	held := s.card(t, b, b.review, "别人正在审的任务")
	ok(t, s.agent(t, "other"), "claim_card", map[string]any{"card_id": held.ID})
	fails(t, call(t, reviewer, "move_card", map[string]any{"card_id": held.ID, "column_id": b.done}), "ErrCardClaimed")
}

// TestUpdateCardVersionConflict 验证乐观锁：带着过期的版本号修改会被拒绝，带着最新的才行。
func TestUpdateCardVersionConflict(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	c := s.card(t, b, b.doing, "写文档")
	sess := s.agent(t, "claude")
	version := ok(t, sess, "claim_card", map[string]any{"card_id": c.ID}).Data["version"]

	first := ok(t, sess, "update_card", map[string]any{"card_id": c.ID, "title": "新标题", "version": version}).Data
	if first["title"] != "新标题" || first["version"] == version {
		t.Fatalf("带最新版本号应该修改成功并涨版本: %v", first)
	}
	fails(t, call(t, sess, "update_card", map[string]any{"card_id": c.ID, "title": "更新的标题", "version": version}), "ErrCardVersionConflict")
}

// TestSetProjectPath 验证 agent 写项目路径：空的时候可以写，写相同的值是成功，
// 换成别的值被拒绝；空路径和相对路径是输入错误。
func TestSetProjectPath(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	sess := s.agent(t, "claude")
	arg := func(id int64, path string) map[string]any {
		return map[string]any{"board_id": id, "project_path": path}
	}

	if got := ok(t, sess, "set_project_path", arg(b.ID, "/work/slate")).Data; got["project_path"] != "/work/slate" {
		t.Fatalf("应该写入路径: %v", got)
	}
	ok(t, sess, "set_project_path", arg(b.ID, "/work/slate"))
	fails(t, call(t, sess, "set_project_path", arg(b.ID, "/work/other")), "ErrProjectPathLocked")
	if got := ok(t, sess, "get_board", map[string]any{"board_id": b.ID}).Data; got["project_path"] != "/work/slate" {
		t.Errorf("看板上应该能读到路径: %v", got)
	}

	empty := s.seed(t, "OTHER")
	fails(t, call(t, sess, "set_project_path", arg(empty.ID, "")), "ErrInvalidInput")
	fails(t, call(t, sess, "set_project_path", arg(empty.ID, "relative/dir")), "ErrInvalidInput")
	fails(t, call(t, sess, "set_project_path", arg(empty.ID, "   ")), "ErrInvalidInput")
	if got := ok(t, sess, "set_project_path", arg(empty.ID, "  /work/padded  ")).Data; got["project_path"] != "/work/padded" {
		t.Errorf("路径两端的空白应该被去掉: %v", got)
	}
}

// TestProjectPathConfirmedOnBoard 验证看板上的确认和路径变更可通过监听接收，无需终端问答。
func TestProjectPathConfirmedOnBoard(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SETUP")
	sess, human := s.agent(t, "claude"), s.human(t)
	boardArgs := map[string]any{"board_id": b.ID}
	made := ok(t, sess, "create_card", map[string]any{
		"board_id": b.ID, "column_id": b.idea,
		"title": "确认项目路径", "description": "请确认是否使用 /work/slate",
	}).Data
	if made["column_id"] != float64(b.idea) {
		t.Fatalf("配置任务应记在收件箱: %v", made)
	}
	if got := ok(t, sess, "get_board", boardArgs).Data; got["project_path"] != "" {
		t.Fatalf("路径确认前应保持为空: %v", got["project_path"])
	}

	first := ok(t, sess, "wait_for_updates", boardArgs).Data
	ok(t, human, "comment_card", map[string]any{"card_id": made["id"], "body": "确认使用 /work/slate"})
	reply := ok(t, sess, "wait_for_updates", map[string]any{
		"board_id": b.ID, "since": first["cursor"], "timeout_seconds": 1,
	}).Data
	events := items(t, reply, "events")
	if len(events) != 1 || events[0]["type"] != "comment.added" || events[0]["card_id"] != made["id"] || events[0]["actor_kind"] != "human" {
		t.Fatalf("应收到配置任务上的人类回复: %v", reply)
	}
	ok(t, sess, "set_project_path", map[string]any{"board_id": b.ID, "project_path": "/work/slate"})

	ok(t, human, "update_board", map[string]any{"board_id": b.ID, "project_path": "/work/slate-renamed"})
	changed := ok(t, sess, "wait_for_updates", map[string]any{
		"board_id": b.ID, "since": reply["cursor"], "timeout_seconds": 1,
	}).Data
	events = items(t, changed, "events")
	if len(events) != 1 || events[0]["type"] != "board.updated" {
		t.Fatalf("应收到看板路径变更: %v", changed)
	}
	if got := ok(t, sess, "get_board", boardArgs).Data; got["project_path"] != "/work/slate-renamed" {
		t.Errorf("应能重新读取人调整的路径: %v", got["project_path"])
	}
}

// TestHumanCardTools 验证人的任务工具带有规划类字段：优先级、仅人处理、依赖、时间都能写，
// 移动到完成列会触发自动化规则写上完成时间。
func TestHumanCardTools(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	dep := s.card(t, b, b.todo, "前置")
	human := s.human(t)

	made := ok(t, human, "create_card", map[string]any{
		"board_id": b.ID, "title": "规划", "description": "细节", "column_id": b.todo, "priority": 3,
		"tags": []string{"后端", "api"}, "human_only": true, "waits_on": []int64{dep.ID}, "due_at": "2026-12-01T00:00:00Z",
	}).Data
	if made["priority"] != float64(3) || made["human_only"] != true || fmt.Sprint(made["tags"]) != "[后端 api]" ||
		fmt.Sprint(made["waits_on"]) != fmt.Sprint([]float64{float64(dep.ID)}) || !strings.HasPrefix(fmt.Sprint(made["due_at"]), "2026-12-01") {
		t.Fatalf("规划类字段应该都写上了: %v", made)
	}

	id := made["id"]
	updated := ok(t, human, "update_card", map[string]any{
		"card_id": id, "priority": 1, "human_only": false, "started_at": "2026-11-17T09:00:00Z", "due_at": "",
	}).Data
	if updated["priority"] != float64(1) || updated["human_only"] != false || updated["due_at"] != nil ||
		!strings.HasPrefix(fmt.Sprint(updated["started_at"]), "2026-11-17") {
		t.Errorf("修改规划类字段应该生效，空字符串清除时间: %v", updated)
	}

	moved := ok(t, human, "move_card", map[string]any{"card_id": id, "column_id": b.done}).Data
	if moved["column_id"] != float64(b.done) || moved["finished_at"] == nil {
		t.Errorf("移到完成列应该触发规则写上完成时间: %v", moved)
	}
}

// TestViewsHaveDifferentInputs 验证同名工具在两个视图里入参不同：agent 的创建和修改任务没有规划类字段，
// 直接传会被 Schema 拒绝；人的有。
func TestViewsHaveDifferentInputs(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	agent, human := s.agent(t, "claude"), s.human(t)
	planning := []string{"priority", "human_only", "waits_on", "due_at", "started_at", "finished_at"}

	for _, tool := range []string{"create_card", "update_card"} {
		agentProps, humanProps := inputProps(t, agent, tool), inputProps(t, human, tool)
		for _, field := range planning {
			if agentProps[field] != (field == "waits_on" && tool == "create_card") || !humanProps[field] {
				t.Errorf("%s 的 %s：agent 有=%v（应该没有），人有=%v（应该有）", tool, field, agentProps[field], humanProps[field])
			}
		}
	}
	got := call(t, agent, "create_card", map[string]any{"board_id": b.ID, "title": "我想要高优先级", "priority": 3})
	if !got.IsError || !strings.Contains(got.Text, "priority") {
		t.Errorf("agent 传规划类字段应该被 Schema 拒绝，并说明是哪个字段: %+v", got)
	}
}

// TestWriteResultsAreBrief 验证写入类工具的结果不回显描述：描述最长两万字，agent 刚刚自己写的内容不用再读一遍，
// 但版本号要带上，方便下次修改时做冲突检查。
func TestWriteResultsAreBrief(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	sess := s.agent(t, "claude")
	long := strings.Repeat("长描述", 2000)

	res := ok(t, sess, "create_card", map[string]any{"board_id": b.ID, "title": "带长描述", "description": long, "tags": []string{"a"}})
	if _, has := res.Data["description"]; has || strings.Contains(res.Text, "长描述长描述") {
		t.Errorf("结果不应该回显描述: %.200s", res.Text)
	}
	if res.Data["version"] == nil || res.Data["key"] != "SLATE-1" || res.Data["column_id"] != float64(b.idea) {
		t.Errorf("结果应该有版本号、编号，并默认放进第一列: %v", res.Data)
	}
	detail := ok(t, sess, "get_card", map[string]any{"card_id": res.Data["id"]}).Data
	if detail["description"] != long || detail["created_by"] != "claude" {
		t.Errorf("描述应该完整保存，创建者是 agent: %.200v", detail)
	}
}

// TestWriteInputsAreChecked 验证写入类工具的输入由 Core 校验，错误是带说明的工具错误。
func TestWriteInputsAreChecked(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	c := s.card(t, b, b.doing, "写文档")
	sess := s.agent(t, "claude")
	ok(t, sess, "claim_card", map[string]any{"card_id": c.ID})

	cases := map[string]result{
		"空标题":     call(t, sess, "create_card", map[string]any{"board_id": b.ID, "title": "  "}),
		"标题太长":    call(t, sess, "create_card", map[string]any{"board_id": b.ID, "title": strings.Repeat("长", 201)}),
		"链接协议不对":  call(t, sess, "update_card", map[string]any{"card_id": c.ID, "url": "javascript:alert(1)"}),
		"评论为空":    call(t, sess, "comment_card", map[string]any{"card_id": c.ID, "body": " "}),
		"总结为空":    call(t, sess, "finish_card", map[string]any{"card_id": c.ID, "summary": ""}),
		"租约太长":    call(t, sess, "claim_card", map[string]any{"card_id": c.ID, "lease_minutes": 100000}),
		"租约是负数":   call(t, sess, "next_card", map[string]any{"board_id": b.ID, "column_id": b.doing, "lease_minutes": -1}),
		"移到不存在的列": call(t, sess, "move_card", map[string]any{"card_id": c.ID, "column_id": 9999}),
	}
	for name, got := range cases {
		if !got.IsError || !strings.HasPrefix(got.Text, "ErrInvalidInput:") {
			t.Errorf("%s：应该是 ErrInvalidInput 工具错误，实际 %+v", name, got)
		}
	}
}

// TestMCPTagsByNameAndID 验证 agent 既可以按文字也可以按主键设置标签：写入结果和读取结果都带 tags（文字）和 tag_ids，
// 没有文字的标签只出现在 tag_ids 里；两种都填会被拒绝。
func TestMCPTagsByNameAndID(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "TAG")
	sess := s.agent(t, "claude")
	tags := append(inputsOf(b.Tags), kanban.TagInput{Color: "green-3"})
	updated, err := s.core.UpdateBoard(t.Context(), humanActor, b.ID, kanban.UpdateBoardInput{Tags: &tags})
	if err != nil {
		t.Fatalf("加一个没有文字的标签失败: %v", err)
	}
	blank := updated.Tags[len(updated.Tags)-1].ID

	made := ok(t, sess, "create_card", map[string]any{"board_id": b.ID, "title": "按文字", "tags": []string{"Bug", "全新"}}).Data
	if fmt.Sprint(made["tags"]) != "[Bug 全新]" || len(made["tag_ids"].([]any)) != 2 {
		t.Fatalf("写入结果应该同时带文字和主键: %v", made)
	}
	byID := ok(t, sess, "create_card", map[string]any{"board_id": b.ID, "title": "按主键", "tag_ids": []int64{blank}}).Data
	if fmt.Sprint(byID["tags"]) != "[]" || len(byID["tag_ids"].([]any)) != 1 {
		t.Fatalf("没有文字的标签只应该出现在 tag_ids 里: %v", byID)
	}
	res := call(t, sess, "create_card", map[string]any{"board_id": b.ID, "title": "两种都填", "tags": []string{"x"}, "tag_ids": []int64{blank}})
	if !res.IsError {
		t.Fatalf("tags 和 tag_ids 同时填应该被拒绝: %+v", res)
	}
}

// inputsOf 把标签库转成修改标签库的入参，保持原有标签不变。
func inputsOf(tags []*kanban.Tag) []kanban.TagInput {
	out := make([]kanban.TagInput, len(tags))
	for i, t := range tags {
		out[i] = kanban.TagInput{ID: t.ID, Text: t.Text, Color: t.Color}
	}
	return out
}

// TestEngineerSlots 验证工程师名额：get_board 给出名册，领取按名额分配，满了排队，
// 指定的工程师在忙或不在名册里都被拒绝，任务摘要里能看到谁在做。
func TestEngineerSlots(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	if _, err := s.core.RecruitEngineer(t.Context(), humanActor, b.ID, b.Engineers[0].RoleID, "Alice"); err != nil {
		t.Fatal(err)
	}
	one, two, three := s.card(t, b, b.doing, "甲"), s.card(t, b, b.doing, "乙"), s.card(t, b, b.doing, "丙")
	sess := s.agent(t, "agent")

	board := ok(t, sess, "get_board", map[string]any{"board_id": b.ID}).Data
	engineers, _ := board["engineers"].([]any)
	if len(engineers) != 3 {
		t.Fatalf("get_board 应该带着 3 位团队成员: %v", board["engineers"])
	}
	first, _ := engineers[0].(map[string]any)
	review, _ := engineers[1].(map[string]any)
	if first["kind"] != "dev" || review["kind"] != "review" || first["prompt"] == "" {
		t.Fatalf("工程师字段不对: %v", engineers)
	}

	got := ok(t, sess, "claim_card", map[string]any{"card_id": one.ID, "engineer_id": first["id"]}).Data
	card, _ := got["card"].(map[string]any)
	if card == nil {
		card = got
	}
	if card["claim_engineer_id"] != first["id"] {
		t.Fatalf("应该由指定的工程师承担: %v", got)
	}
	fails(t, call(t, sess, "claim_card", map[string]any{"card_id": two.ID, "engineer_id": first["id"]}), "ErrEngineerBusy")
	fails(t, call(t, sess, "claim_card", map[string]any{"card_id": two.ID, "engineer_id": 9999}), "ErrInvalidInput")
	ok(t, sess, "claim_card", map[string]any{"card_id": two.ID})
	fails(t, call(t, sess, "claim_card", map[string]any{"card_id": three.ID}), "ErrNoIdleEngineer")

	list := ok(t, sess, "list_cards", map[string]any{"board_id": b.ID, "query": "is:claimed"}).Data
	cards, _ := list["cards"].([]any)
	if len(cards) != 2 {
		t.Fatalf("应该有两张被领取的卡: %v", list)
	}
	for _, c := range cards {
		if m, _ := c.(map[string]any); m["claim_engineer_id"] == nil || m["engineer_id"] == nil {
			t.Errorf("摘要里应该带着工程师: %v", m)
		}
	}
}

// TestCommentCardResponseHasNoInternalFields 确认 comment_card 只返回评论本身，
// 不暴露写评论事务内部用的事件序号，客户端看到的结构和以前一致。
func TestCommentCardResponseHasNoInternalFields(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	c := s.card(t, b, b.doing, "写文档")
	sess := s.agent(t, "claude")

	got := ok(t, sess, "comment_card", map[string]any{"card_id": c.ID, "body": "一条评论"}).Data
	if got["body"] != "一条评论" || got["card_id"] != float64(c.ID) {
		t.Fatalf("应该返回写下的评论: %v", got)
	}
	for _, internal := range []string{"EventSeq", "event_seq", "Comment"} {
		if _, exists := got[internal]; exists {
			t.Errorf("响应不应包含内部字段 %s: %v", internal, got)
		}
	}
}

func TestAgentDependencyAndRenewal(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	dep := s.card(t, b, b.doing, "dependency")
	a := s.agent(t, "codex")
	c := ok(t, a, "create_card", map[string]any{"board_id": b.ID, "column_id": b.doing, "title": "blocked", "waits_on": []int64{dep.ID}}).Data
	fails(t, call(t, a, "claim_card", map[string]any{"card_id": c["id"]}), "ErrCardWaiting")
	held := ok(t, a, "claim_card", map[string]any{"card_id": dep.ID, "lease_minutes": 1}).Data
	if held["renew_soon"] != true {
		t.Fatal(held)
	}
	renewed := ok(t, a, "claim_card", map[string]any{"card_id": dep.ID, "renew_only": true, "engineer_id": held["claim_engineer_id"], "delta": true}).Data
	if n, _ := renewed["lease_remaining_seconds"].(float64); n < 1700 {
		t.Fatal(renewed)
	}
}

// Guard uses the same automatic binding policy as desktop, through MCP.
func TestClaimSameRoleThroughMCP(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	ctx := t.Context()
	first := b.Engineers[0]
	team, err := s.core.RecruitEngineer(ctx, humanActor, b.ID, first.RoleID, "second slot")
	if err != nil {
		t.Fatal(err)
	}
	var other int64
	for _, m := range team {
		if m.ID != first.ID && m.RoleID == first.RoleID {
			other = m.ID
		}
	}
	if other == 0 {
		t.Fatal("missing second slot")
	}
	busy, free := s.card(t, b, b.doing, "busy"), s.card(t, b, b.doing, "free")
	for _, card := range []*kanban.Card{busy, free} {
		if _, err := s.core.UpdateCard(ctx, humanActor, card.ID, kanban.UpdateCardInput{EngineerID: new(first.ID)}); err != nil {
			t.Fatal(err)
		}
	}
	sess := s.agent(t, "guardian")
	ok(t, sess, "claim_card", map[string]any{"card_id": busy.ID, "engineer_id": first.ID, "fresh_only": true})
	fails(t, call(t, sess, "claim_card", map[string]any{"card_id": busy.ID, "engineer_id": other, "fresh_only": true}), "ErrCardClaimed")
	ok(t, sess, "next_card", map[string]any{"board_id": b.ID, "column_id": b.doing, "engineer_id": other, "fresh_only": true})
	got, err := s.core.GetCardDetail(ctx, free.ID)
	if err != nil || !got.ClaimActive || got.ClaimEngineerID != other || got.EngineerID != first.ID {
		t.Fatalf("MCP next_card did not use same role's vacant slot: %+v, %v", got, err)
	}
	ok(t, sess, "release_card", map[string]any{"card_id": free.ID})
	ok(t, sess, "claim_card", map[string]any{"card_id": free.ID, "engineer_id": other, "fresh_only": true})
	got, err = s.core.GetCardDetail(ctx, free.ID)
	if err != nil || got.ClaimEngineerID != other {
		t.Fatalf("MCP claim_card did not use same role's vacant slot: %+v, %v", got, err)
	}
}
