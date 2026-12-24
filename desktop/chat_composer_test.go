package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestChatSkillsPreferAgentsAndLoadOnlySelected(t *testing.T) {
	root := t.TempDir()
	for _, row := range []struct{ source, folder, name, body string }{
		{"agents", "review", "review", "preferred"},
		{"claude", "different-folder", "Review", "duplicate"},
		{"codex", "review", "review", "duplicate"},
		{"codex", "planning", "planning", "other"},
	} {
		dir := filepath.Join(root, "."+row.source, "skills", row.folder)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		body := "---\nname: " + row.name + "\ndescription: Example\n---\n" + row.body
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	skills := localChatSkills(root)
	if len(skills) != 2 || skills[1].Name != "review" || skills[1].Source != "agents" {
		t.Fatalf("catalog = %+v", skills)
	}
	content, err := chatSkillContext([]string{"review", "REVIEW"}, root)
	if err != nil || strings.Count(content, "preferred") != 1 || strings.Contains(content, "duplicate") || strings.Contains(content, "other") {
		t.Fatalf("context = %q, err = %v", content, err)
	}
}

func TestChatTaskCreatesInSelectedBoardThroughMCP(t *testing.T) {
	core, _, board, flow := newDispatchTestBoard(t)
	request := chatTaskRequest{Turn: "current-turn", Title: "Navigation", Description: "实施方案：Keep the sidebar mounted across navigation.", Acceptance: []string{"Given a project, opening it shows its board."}, Risk: "high"}
	raw, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := applyChatTasks(t.Context(), core, core.CreateCard, chatSnapshot(t, core, board.ID), "codex/session", "another-turn", string(raw)); err == nil {
		t.Fatal("accepted a request from another turn")
	}
	created, err := applyChatTasks(t.Context(), core, core.CreateCard, chatSnapshot(t, core, board.ID), "codex/session", "current-turn", string(raw))
	if err != nil {
		t.Fatal(err)
	}
	detail, err := core.GetCardDetail(t.Context(), created[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := core.BoardSnapshot(t.Context(), board.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.BoardID != board.ID || detail.ColumnID != flow.todo || detail.ColumnID == flow.dev ||
		!strings.Contains(detail.Description, "实施方案：Keep the sidebar mounted") || !detail.HumanOnly || detail.Risk != "high" || !strings.Contains(detail.Description, "- [ ] Given a project") ||
		!strings.Contains(detail.Description, "Slate chat: codex/session") || len(snapshot.Cards) != 1 {
		t.Fatalf("unexpected persisted card: board=%d column=%d human=%t risk=%s cards=%d description=%q", detail.BoardID, detail.ColumnID, detail.HumanOnly, detail.Risk, len(snapshot.Cards), detail.Description)
	}
	// CreateCard now prepares the machine acceptance definition, which is
	// a hidden event rather than a user-visible progress comment.
	for _, comment := range detail.Comments {
		if strings.TrimSpace(comment.Body) != "" || !strings.Contains(comment.Ext, `"description_criterion"`) {
			t.Fatalf("unexpected visible or non-acceptance comment: %+v", comment)
		}
	}
	matrix, e := core.GetAcceptanceMatrix(t.Context(), detail.ID, nil)
	if e != nil || len(matrix.Items) != 1 || matrix.Items[0].Assertion != request.Acceptance[0] {
		t.Fatalf("task acceptance was not prepared: %+v %v", matrix, e)
	}
}

func TestChatUsageUsesHostTelemetry(t *testing.T) {
	output := []byte("{\"type\":\"turn.completed\",\"usage\":{\"input_tokens\":40,\"cached_input_tokens\":10,\"output_tokens\":8}}")
	if usage := chatReplyUsage("codex", output); usage == nil || usage.Used != 48 || usage.Limit != 0 {
		t.Fatalf("usage = %+v", usage)
	}
}

// TestChatTaskBatch 验证实际建卡提示和批量请求，避免拆分规则与依赖写入脱节。
func TestChatTaskBatch(t *testing.T) {
	ctx := t.Context()
	core, _, board, flow := newDispatchTestBoard(t)
	prompt, nonce := chatTaskContext(board.ID, board.Name, board.ProjectPath)
	if !strings.Contains(prompt, "实际使用可用的只读工具") || !strings.Contains(prompt, "独立验收") || strings.Contains(prompt, "一次只创建一张") {
		t.Fatal("missing task planning rules")
	}
	for _, rule := range []string{"先规划再建卡", "实施方案", "可执行的验证项", "初始条件", "可观察的预期结果", "真实调用方", "最终结果", "时间边界", "不可延期", "最小可用链路", "数据正确性", "直接依赖", "联验", "不按技术层"} {
		if !strings.Contains(prompt, rule) {
			t.Errorf("建卡提示缺少 %q", rule)
		}
	}
	empty, _ := chatTaskContext(board.ID, board.Name, "")
	if !strings.Contains(empty, "未绑定项目目录") {
		t.Fatal("unbound workspace described as project")
	}
	encode := func(cards []chatTaskRequest) string {
		raw, err := json.Marshal(cards)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	first := chatTaskRequest{Turn: nonce, Title: "Search", Description: "Find orders", Acceptance: []string{"Shows matching orders"}, Risk: "low"}
	second := first
	second.Title = "Notify"
	third := first
	third.Title = "Export"
	third.After = []int{1, 2}
	for _, bad := range []chatTaskRequest{
		{Turn: nonce, Title: "Incomplete"},
		{Turn: "old", Title: "Invalid turn", Description: "Invalid", Acceptance: []string{"Invalid"}, Risk: "low"},
		third, // the second task cannot depend on itself
	} {
		if _, err := applyChatTasks(ctx, core, core.CreateCard, chatSnapshot(t, core, board.ID), "codex/s", nonce, encode([]chatTaskRequest{first, bad})); err == nil {
			t.Fatal("accepted invalid batch")
		}
	}
	before, err := core.BoardSnapshot(ctx, board.ID)
	if err != nil || len(before.Cards) != 0 {
		t.Fatal("invalid batch wrote cards", err)
	}
	raw := encode([]chatTaskRequest{first, second, third})
	var record chatHistoryRecord
	record.add("assistant", "Plan"+chatTaskFence+raw+"\n```")
	if len(record.Messages) != 1 || record.Messages[0].Text != "Plan" {
		t.Fatal("private payload leaked into history")
	}
	tasks, err := applyChatTasks(ctx, core, core.CreateCard, chatSnapshot(t, core, board.ID), "codex/s", nonce, raw)
	if err != nil || len(tasks) != 3 {
		t.Fatal(tasks, err)
	}
	for i, task := range tasks {
		card, err := core.GetCardDetail(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if card.ColumnID != flow.todo {
			t.Fatalf("card %s outside todo", card.Key)
		}
		var expected []int64
		if i == 2 {
			expected = []int64{tasks[0].ID, tasks[1].ID}
		}
		if !slices.Equal(card.WaitsOn, expected) {
			t.Fatalf("%s waits on %v, want %v", task.Key, card.WaitsOn, expected)
		}
	}
	attempts := 0
	failSecond := func(ctx context.Context, actor kanban.Actor, id int64, in kanban.CreateCardInput) (*kanban.Card, error) {
		attempts++
		if attempts == 2 {
			return nil, errors.New("storage unavailable")
		}
		return core.CreateCard(ctx, actor, id, in)
	}
	partial, err := applyChatTasks(ctx, core, failSecond, chatSnapshot(t, core, board.ID), "codex/s", nonce, raw)
	if err == nil || len(partial) != 1 || attempts != 2 {
		t.Fatal("partial batch result", partial, err)
	}
}

// TestChatTaskMermaidOptionalAndPreserved 验证实际内嵌提示与 Mermaid 描述建卡协议。
func TestChatTaskMermaidOptionalAndPreserved(t *testing.T) {
	ctx := t.Context()
	core, _, board, flow := newDispatchTestBoard(t)
	prompt, nonce := chatTaskContext(board.ID, board.Name, board.ProjectPath)
	for _, rule := range []string{"Mermaid 流程图", "简单任务不必画图", "流程图不能替代文字方案和可执行的验收项"} {
		if !strings.Contains(prompt, rule) {
			t.Errorf("建卡提示缺少 %q", rule)
		}
	}
	diagram := "```mermaid\nflowchart TD\n  A[提交] --> B{校验}\n  B -->|通过| C[保存]\n  B -->|失败| D[回退]\n```"
	complex := chatTaskRequest{Turn: nonce, Title: "Save workflow", Description: "实施方案：检查输入后保存，失败时回退。\n\n" + diagram,
		Acceptance: []string{"初始状态为空，提交非法输入，预期不写入"}, Risk: "low"}
	simple := chatTaskRequest{Turn: nonce, Title: "Fix title", Description: "修改标题文案", Acceptance: []string{"打开页面，显示正确标题"}, Risk: "low"}
	raw, err := json.Marshal([]chatTaskRequest{complex, simple})
	if err != nil {
		t.Fatal(err)
	}
	prose := "流程规划如下：\n" + diagram
	visible, payload := splitChatTaskReply(prose + chatTaskFence + string(raw) + "\n```")
	if visible != prose || payload != string(raw) {
		t.Fatalf("Mermaid 或建卡协议被截断：%q", visible)
	}
	tasks, err := applyChatTasks(ctx, core, core.CreateCard, chatSnapshot(t, core, board.ID), "codex/s", nonce, payload)
	if err != nil || len(tasks) != 2 {
		t.Fatal(tasks, err)
	}
	for i, task := range tasks {
		card, err := core.GetCardDetail(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		request := []chatTaskRequest{complex, simple}[i]
		if card.ColumnID != flow.todo || !strings.Contains(card.Description, request.Description) ||
			!strings.Contains(card.Description, "- [ ] "+request.Acceptance[0]) ||
			strings.Contains(card.Description, "```mermaid") != (i == 0) {
			t.Fatalf("建卡结果错误：%+v", card)
		}
	}
}

func TestChatSkillsNestedCatalog(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".agents", "skills", "team", "plugins", "design", "skills", "review")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("Review the design"), 0600); err != nil {
		t.Fatal(err)
	}
	if skills := localChatSkills(root); len(skills) != 1 || skills[0].Name != "review" {
		t.Fatalf("catalog = %+v", skills)
	}
}

// TestChatExistingDependencies 验证跨批次的依赖能挡住提前领取，且整批校验先于写入。
func TestChatExistingDependencies(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	prompt, _ := chatTaskContext(board.ID, board.Name, board.ProjectPath)
	if !strings.Contains(prompt, `"existing_keys":[]`) || !strings.Contains(prompt, "先请人确认完整编号") {
		t.Fatal("缺少已存在任务的依赖约束")
	}
	old, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "已有任务", ColumnID: flow.todo})
	if err != nil {
		t.Fatal(err)
	}
	// 用原始协议同时覆盖旧格式和新字段，避免结构体序列化掩盖字段缺失。
	const first = `{"turn":"now","title":"新前置","description":"准备","risk":"low","acceptance":["可使用"]}`
	const second = `{"turn":"now","title":"收口","description":"检查","risk":"medium","acceptance":["可交付"],"after":[1],"existing_keys":`
	payload := func(keys string) string { return "[" + first + "," + second + keys + "}]" }
	key := `"` + old.Key + `"`
	for _, bad := range []string{`["OTHER-1"]`, `[""]`, `[0]`, `["` + board.Slug + `-0"]`, `["` + board.Slug + `-9999"]`, "[" + key + "," + key + "]", "[" + strings.Repeat(key+",", 19) + key + "]"} {
		if _, err := applyChatTasks(ctx, core, core.CreateCard, chatSnapshot(t, core, board.ID), "codex/s", "now", payload(bad)); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	snap, err := core.BoardSnapshot(ctx, board.ID)
	if err != nil || len(snap.Cards) != 1 {
		t.Fatal("invalid request wrote a card", err)
	}
	tasks, err := applyChatTasks(ctx, core, core.CreateCard, chatSnapshot(t, core, board.ID), "codex/s", "now", payload("["+key+"]"))
	if err != nil || len(tasks) != 2 {
		t.Fatal(tasks, err)
	}
	card, err := core.GetCardDetail(ctx, tasks[1].ID)
	if err != nil || !slices.Equal(card.WaitsOn, []int64{old.ID, tasks[0].ID}) {
		t.Fatal(card, err)
	}
	agent := kanban.Actor{Kind: kanban.ActorAgent, Name: "test"}
	for _, id := range []int64{tasks[0].ID, old.ID} {
		if _, err := core.ClaimCard(ctx, agent, card.ID, kanban.ClaimCardInput{}); !errors.Is(err, kanban.ErrCardWaiting) {
			t.Fatal("claim should wait", err)
		}
		if _, err := core.MoveCard(ctx, human, id, kanban.MoveCardInput{ColumnID: flow.done}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := core.ClaimCard(ctx, agent, card.ID, kanban.ClaimCardInput{}); err != nil {
		t.Fatal(err)
	}
}

func chatSnapshot(t *testing.T, core dispatchCore, id int64) *kanban.Snapshot {
	t.Helper()
	board, err := core.BoardSnapshot(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return board
}

func TestChatMovesExistingCards(t *testing.T) {
	ctx := t.Context()
	core, human, b, flow := newDispatchTestBoard(t)
	c, err := core.CreateCard(ctx, human, b.ID, kanban.CreateCardInput{Title: "move", ColumnID: flow.inbox})
	if err != nil {
		t.Fatal(err)
	}
	initial := chatSnapshot(t, core, b.ID)
	req := chatTaskRequest{Turn: "turn", Action: "move", Key: c.Key, Column: b.Columns[1].Name}
	run := func(requests ...chatTaskRequest) ([]chatCreatedTask, error) {
		raw, _ := json.Marshal(requests)
		return applyChatTasks(ctx, core, core.CreateCard, initial, "codex/s", "turn", string(raw))
	}
	for _, bad := range []chatTaskRequest{{Turn: "turn", Action: "move", Key: "OTHER-1", Column: req.Column}, {Turn: "turn", Action: "move", Key: c.Key, Column: "unknown"}, req} {
		if _, err := run(req, bad); err == nil {
			t.Fatal("invalid batch accepted")
		}
	}
	got, err := run(req)
	if err != nil || len(got) != 1 || got[0].MovedTo != req.Column || got[0].ID != c.ID {
		t.Fatal(got, err)
	}
	after := chatSnapshot(t, core, b.ID)
	if len(after.Cards) != 1 || after.Cards[0].ColumnID != flow.todo {
		t.Fatal(after.Cards)
	}
	req.Column = b.Columns[2].Name
	if _, err := run(req); err == nil || !strings.Contains(err.Error(), "已变更") {
		t.Fatal("expected stale move error", err)
	}
	initial = after
	req.Column = b.Columns[0].Name
	create := chatTaskRequest{Turn: "turn", Title: "new", Description: "another task", Acceptance: []string{"done"}, Risk: "low"}
	got, err = run(req, create)
	if err != nil || len(got) != 2 || got[0].ID != c.ID || got[1].ID == c.ID || got[1].MovedTo != "" {
		t.Fatal(got, err)
	}
}

// Legacy text fixtures exercise display decoding before calling the production typed executor.
func applyChatTasks(ctx context.Context, core dispatchCore, create chatCardCreator, initial *kanban.Snapshot, source, nonce, payload string) ([]chatCreatedTask, error) {
	requests, err := decodeChatTasks(payload)
	if err != nil {
		return nil, err
	}
	return applyChatTaskRequests(ctx, core, create, initial, source, nonce, requests)
}
