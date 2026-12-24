package desktop

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
)

// Fake Claude exercises the same private MCP result transport as production.
// Native output is only a process/session envelope; it is never the receipt.
const fakeClaudeScript = `#!/bin/sh
prompt=$(cat)
mode=""
session=""
mcp_config=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --permission-mode) mode="$2"; shift ;;
    --dangerously-skip-permissions) mode=dangerously-skip-permissions ;;
    --session-id|--resume) session="$2"; shift ;;
    --mcp-config) mcp_config="$2"; shift ;;
  esac
  shift
done
emit() {
  SLATE_FIXTURE_OUTCOME="$1" SLATE_FIXTURE_SESSION="$session" SLATE_FIXTURE_MCP="$mcp_config" python3 - <<'PYCODE'
import json,os,urllib.request
outcome=os.environ["SLATE_FIXTURE_OUTCOME"]
session=os.environ["SLATE_FIXTURE_SESSION"]
url=json.loads(os.environ["SLATE_FIXTURE_MCP"])["mcpServers"]["slate"]["url"]
assert url.startswith("http://127.0.0.1:"), "fixture must use only the private local transport"
result=dict(outcome=outcome)
summary="Reviewed by claude"
if outcome=="ready":
 summary="Implemented by claude"
 result.update(task_items=[dict(text="Add feature",done=True)],replies=[],delivery_scope=dict(kind="full",unverified=[],follow_up_of=[],regression_of=[],verifies=[]),decision_replies=[],runtime_screenshot_deferral=None)
 if "FAKE_CLAUDE_COMMIT_MESSAGE" in os.environ: result["commit_message"]=os.environ["FAKE_CLAUDE_COMMIT_MESSAGE"]
elif outcome=="passed":
 result["regression"]=[dict(kind="file",path="test-feature.sh",reason="")]
elif outcome=="failed":
 result.update(return_kind="defect",blockers=[dict(id="R1-01",text="Fixture test failed; correct feature.txt and rerun test-feature.sh")])
receipt=dict(summary=summary,solution="",evidence="Actual fixture checks",risks="",preview="",screenshots=[],tests=[],result=result)
request=urllib.request.Request(url,json.dumps(dict(jsonrpc="2.0",id=1,method="tools/call",params=dict(name="submit_result",arguments=receipt))).encode(),{"Content-Type":"application/json","Accept":"application/json, text/event-stream"})
data=json.load(urllib.request.urlopen(request,timeout=10))
assert "error" not in data and not data["result"].get("isError") and data["result"]["structuredContent"]["accepted"] is True,data
print(json.dumps(dict(type="result",subtype="success",is_error=False,session_id=session,result="Fixture finished through scoped MCP")),flush=True)
PYCODE
}
case "$prompt" in
  *"Slate preparation only."*) exit 0 ;;
  *"Independently review this branch"*) stage=review ;;
  *) stage=develop ;;
esac
printf '%s|%s|%s|%s\n' "$stage" "$mode" "$(pwd -P)" "$session" >> "$FAKE_CLAUDE_LOG"
case "$stage" in
  develop)
    printf '%s\n' "${FAKE_CLAUDE_CONTENT:-from claude}" > feature.txt
    if [ -n "$FAKE_CLAUDE_FAIL" ]; then exit 1; fi
    echo 'test -s feature.txt' > test-feature.sh
    sh test-feature.sh || exit 1
    emit ready ;;
  review)
    if ! sh test-feature.sh; then emit failed; exit $?; fi
    emit "${FAKE_CLAUDE_REVIEW:-passed}" ;;
esac
`

// installFakeClaude 把假的 claude 放进临时目录并排到 PATH 最前面，返回调用日志的路径。
// 派发代码通过 exec.CommandContext 启动它，和启动真实 claude 的路径完全相同。
func installFakeClaude(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("executable fixtures are POSIX shell scripts")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(fakeClaudeScript), 0o700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "calls.log")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_CLAUDE_LOG", log)
	return log
}

// The catalog/settings fixtures only need a discoverable executable; the end
// to end flows also run its local HTTP client and therefore require Python.
func installFakeClaudeMCP(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("MCP fixture requires Python 3")
	}
	return installFakeClaude(t)
}

// claudeCall 是日志里的一次 claude 调用。
type claudeCall struct{ stage, mode, dir, session string }

// readClaudeCalls 读出假 claude 的全部调用记录，按发生顺序返回。
func readClaudeCalls(t *testing.T, log string) []claudeCall {
	t.Helper()
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var calls []claudeCall
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		parts := strings.Split(line, "|")
		if len(parts) != 4 {
			t.Fatalf("bad call log line %q", line)
		}
		calls = append(calls, claudeCall{parts[0], parts[1], parts[2], parts[3]})
	}
	return calls
}

// waitCardColumn 轮询到任务进入指定列且没有租约，超过 timeout 则报错。
func waitCardColumn(t *testing.T, core kanban.Core, id, column int64, timeout time.Duration) *kanban.CardDetail {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		card, err := core.GetCardDetail(t.Context(), id)
		if err == nil && (card.ColumnID == column || column == 0 && card.PendingAcceptance && card.Done) && !card.ClaimActive {
			return card
		}
		time.Sleep(100 * time.Millisecond)
	}
	card, _ := core.GetCardDetail(t.Context(), id)
	if card == nil {
		t.Fatalf("card %d did not reach column %d and could not be read", id, column)
	}
	for _, comment := range card.Comments {
		t.Logf("[%s] %.300s", comment.AuthorKind, strings.ReplaceAll(comment.Body, "\n", " "))
	}
	t.Fatalf("card did not reach column %d: it is in column %d, claim active=%v, branch=%q", column, card.ColumnID, card.ClaimActive, card.Branch)
	return nil
}

// 完整的自动派发：待办任务由调度器领取，研发工程师通过 exec 启动 claude 规划并写代码，
// 桌面端代为提交后交接到审查列；审查工程师再启动 claude 审查，通过后桌面端把提交合并进项目分支，
// 任务进入完成列并清理工作树和分支。全过程用生产代码里的 localDispatchHost，不替换任何一环。
func TestDesktopDispatchClaudeRunsFullFlowThroughMerge(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_COMMIT_MESSAGE", "feat: implement and verify fixture feature")
	log := installFakeClaudeMCP(t)
	ctx := t.Context()
	core, human, board, flow := setupMergeTest(t)
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Add feature file", ColumnID: flow.todo})
	if err != nil {
		t.Fatal(err)
	}
	dev, review := board.Engineers[0], board.Engineers[2]
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	run := dispatchRun{
		core:               core,
		config:             dispatchConfig{Profiles: testDispatchProfiles(map[int64]string{dev.ID: "claude", review.ID: "claude"})},
		host:               localDispatchHost,
		structuredReceipts: true,
		sessions:           t.TempDir(),
		update:             func(int64, engineerStatus) {},
	}
	go func() {
		defer close(done)
		run.run(runCtx)
	}()
	t.Cleanup(func() { cancel(); <-done })

	got := waitCardColumn(t, core, card.ID, 0, 60*time.Second)
	cancel()
	<-done

	head := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
	if !slices.Equal(got.MergedCommits, []string{head[:6]}) {
		t.Fatalf("merged commits %v, project head %s", got.MergedCommits, head)
	}
	if subject := mergeTestGit(t, board.ProjectPath, "log", "-1", "--format=%s"); subject != "feat: implement and verify fixture feature" {
		t.Fatalf("unexpected merged commit subject %q", subject)
	}
	if data, err := os.ReadFile(filepath.Join(board.ProjectPath, "feature.txt")); err != nil || string(data) != "from claude\n" {
		t.Fatalf("project branch lacks the merged file: %q %v", data, err)
	}
	worktree, err := taskWorktreePath(board.ProjectPath, card.Key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(worktree); !os.IsNotExist(err) || mergeTestGit(t, board.ProjectPath, "branch", "--list", got.Branch) != "" {
		t.Fatalf("task worktree or branch was not cleaned up: %v", err)
	}
	bodies := make([]string, len(got.Comments))
	for i, comment := range got.Comments {
		bodies[i] = comment.Body
	}
	for _, want := range []string{"Implemented by claude", "Reviewed by claude"} {
		if !slices.ContainsFunc(bodies, func(body string) bool { return strings.Contains(body, want) }) {
			t.Errorf("card comments lack %q: %q", want, bodies)
		}
	}

	calls := readClaudeCalls(t, log)
	wantStages := []string{"develop", "review"}
	wantModes := []string{"dangerously-skip-permissions", "dangerously-skip-permissions"}
	if len(calls) != len(wantStages) {
		t.Fatalf("want %d claude invocations, got %+v", len(wantStages), calls)
	}
	for i, call := range calls {
		if call.stage != wantStages[i] || call.mode != wantModes[i] {
			t.Errorf("call %d: want %s/%s, got %s/%s", i, wantStages[i], wantModes[i], call.stage, call.mode)
		}
	}
	if calls[0].dir != worktree {
		t.Errorf("development must run in the task worktree %q, ran in %q", worktree, calls[0].dir)
	}
	if calls[1].dir == worktree || calls[1].dir == board.ProjectPath {
		t.Errorf("review must run in a disposable checkout, ran in %q", calls[1].dir)
	}
	if calls[0].session == "" || calls[1].session == "" {
		t.Errorf("formal runs need a persisted session: %+v", calls)
	}
}

// claude 在研发中途异常退出：桌面端不能把半成品当作成果交接，也不要求人确认。
// 任务留在进行中并留一条说明，项目分支不受影响；半成品留在工作树里，
// 卡片有新变化后再次派发时先存成 WIP 提交，claude 在其上继续，最终交接并合并前先走审查。
func TestDesktopDispatchClaudeCrashResumesFromLeftoverWork(t *testing.T) {
	log := installFakeClaudeMCP(t)
	t.Setenv("FAKE_CLAUDE_FAIL", "1")
	ctx := t.Context()
	core, human, board, flow := setupMergeTest(t)
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Crashing run", ColumnID: flow.dev})
	if err != nil {
		t.Fatal(err)
	}
	mainBefore := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
	run := dispatchRun{core: core, host: localDispatchHost, sessions: t.TempDir(), structuredReceipts: true}
	job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, job, nil); !errors.Is(err, errUnconfirmedRun) {
		t.Fatalf("a crashed host must be reported as unconfirmed, got %v", err)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || got.ColumnID != flow.dev || got.ClaimActive || lastDesktopComment(got) != desktopTexts["en"].dispatchInterrupted {
		t.Fatalf("crashed run must leave a note and stay in development: err=%v card=%+v", err, got)
	}
	if mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD") != mainBefore {
		t.Error("project branch moved although development never finished")
	}
	worktree, err := taskWorktreePath(board.ProjectPath, card.Key)
	if err != nil {
		t.Fatal(err)
	}
	if status := mergeTestGit(t, worktree, "status", "--porcelain"); !strings.Contains(status, "feature.txt") {
		t.Fatalf("the crashed host's changes must stay in the worktree, status %q", status)
	}

	if calls := readClaudeCalls(t, log); len(calls) != 1 || calls[0].stage != "develop" {
		t.Fatalf("a crash before a resumable session exists must not open extra conversations: %+v", calls)
	}
	t.Setenv("FAKE_CLAUDE_FAIL", "")
	t.Setenv("FAKE_CLAUDE_CONTENT", "fixed by claude")
	if err := run.handle(ctx, job, nil); err != nil {
		t.Fatal(err)
	}
	got, err = core.GetCardDetail(ctx, card.ID)
	if err != nil || got.ColumnID != flow.review || lastDesktopMarker(got) != completedDevelopment {
		t.Fatalf("the resumed run must hand off to review: err=%v card=%+v", err, got)
	}
	if subjects := mergeTestGit(t, board.ProjectPath, "log", "--format=%s", mainBefore+".."+got.Branch); !strings.Contains(subjects, "chore: WIP ") {
		t.Fatalf("leftover work must be saved as a WIP commit, got %q", subjects)
	}
	if content := mergeTestGit(t, board.ProjectPath, "show", got.Branch+":feature.txt"); content != "fixed by claude" {
		t.Fatalf("the resumed run must build on the leftover work, got %q", content)
	}
	if calls := readClaudeCalls(t, log); len(calls) != 2 || calls[1].stage != "develop" {
		t.Errorf("want two development runs (one per dispatch), got %+v", calls)
	}
}

// 审查的 claude 判定不通过：任务退回进行中，桌面端不合并任何提交。
func TestDesktopDispatchClaudeReviewFailureReturnsTaskWithoutMerge(t *testing.T) {
	installFakeClaudeMCP(t)
	t.Setenv("FAKE_CLAUDE_REVIEW", "failed")
	ctx := t.Context()
	core, human, board, flow := setupMergeTest(t)
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Rejected work", ColumnID: flow.dev})
	if err != nil {
		t.Fatal(err)
	}
	mainBefore := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
	run := dispatchRun{core: core, host: localDispatchHost, sessions: t.TempDir(), structuredReceipts: true}
	devJob := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, devJob, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := core.GetCardDetail(ctx, card.ID); err != nil || got.ColumnID != flow.review {
		t.Fatalf("development must hand off to review: err=%v card=%+v", err, got)
	}
	reviewJob := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, reviewJob, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || got.ColumnID != flow.dev || len(got.MergedCommits) != 0 || got.ClaimActive {
		t.Fatalf("failed review must return the task unmerged: err=%v card=%+v", err, got)
	}
	if mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD") != mainBefore {
		t.Error("project branch moved although review failed")
	}
}

// 真实 claude 的完整流程：不替换任何一环，调度器领取任务后通过 exec 启动本机真实的 claude
// 规划、写文件，桌面端代提交并交接审查，审查的真实 claude 通过后合并进项目分支。
// 调用真实模型要登录账号、联网、耗时数分钟并消耗额度，所以只在 SLATE_E2E_CLAUDE=1 时运行：
//
//	SLATE_E2E_CLAUDE=1 go test ./desktop -run RealClaude -timeout 20m -v
//
// 默认用 haiku 模型降低成本，可用 SLATE_E2E_CLAUDE_MODEL 改。
func TestDesktopDispatchRealClaudeRunsFullFlowThroughMerge(t *testing.T) {
	if os.Getenv("SLATE_E2E_CLAUDE") != "1" {
		t.Skip("set SLATE_E2E_CLAUDE=1 to run the real claude end-to-end flow")
	}
	realClaude, err := exec.LookPath("claude")
	if err != nil {
		t.Skip("claude is not installed")
	}
	realHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	core, human, board, flow := setupMergeTest(t)
	// 看板夹具把 HOME 指到临时目录以隔离数据库；真实 claude 的登录信息在真实 HOME 下，需要还原。
	t.Setenv("HOME", realHome)
	t.Setenv("PATH", filepath.Dir(realClaude)+string(os.PathListSeparator)+os.Getenv("PATH"))
	model := os.Getenv("SLATE_E2E_CLAUDE_MODEL")
	if model == "" {
		model = "haiku"
	}

	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{
		Title:       "Create hello file",
		Description: "Create a file named hello.txt in the repository root whose content is exactly the single line: hello from claude\nChange nothing else.",
		ColumnID:    flow.todo,
	})
	if err != nil {
		t.Fatal(err)
	}
	dev, review := board.Engineers[0], board.Engineers[2]
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	run := dispatchRun{
		core:               core,
		config:             dispatchConfig{Profiles: map[int64]dispatchProfile{dev.ID: {Host: "claude", Model: model}, review.ID: {Host: "claude", Model: model}}},
		structuredReceipts: true,
		sessions:           t.TempDir(),
		host: func(ctx context.Context, host dispatchProfile, dir, prompt string, readOnly bool, session dispatchSession) (dispatchReply, error) {
			started := time.Now()
			reply, err := localDispatchHost(ctx, host, dir, prompt, readOnly, session)
			t.Logf("real %s run in %s (readOnly=%v, %s): outcome=%q err=%v summary=%.200q", host.Host, dir, readOnly, time.Since(started).Round(time.Second), reply.Outcome, err, reply.Summary)
			return reply, err
		},
		update: func(int64, engineerStatus) {},
	}
	go func() {
		defer close(done)
		run.run(runCtx)
	}()
	t.Cleanup(func() { cancel(); <-done })

	got := waitCardColumn(t, core, card.ID, 0, 10*time.Minute)
	cancel()
	<-done

	head := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
	if len(got.MergedCommits) == 0 || !strings.HasPrefix(head, got.MergedCommits[len(got.MergedCommits)-1]) {
		t.Fatalf("merged commits %v, project head %s", got.MergedCommits, head)
	}
	data, err := os.ReadFile(filepath.Join(board.ProjectPath, "hello.txt"))
	if err != nil || strings.TrimSpace(string(data)) != "hello from claude" {
		t.Fatalf("project branch lacks the file claude created: %q %v", data, err)
	}
	for _, comment := range got.Comments {
		t.Logf("[%s] %.200s", comment.AuthorKind, strings.ReplaceAll(comment.Body, "\n", " "))
	}
}

func TestProjectDispatchRequiresBothSwitches(t *testing.T) {
	log := installFakeClaudeMCP(t)
	ctx := t.Context()
	core, human, board, flow := setupMergeTest(t)
	dir := t.TempDir()
	d := newDesktopDispatch(core, dir, nil)
	t.Cleanup(d.close)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Add feature file", ColumnID: flow.todo})
	must(err)
	for _, e := range []*kanban.Engineer{board.Engineers[0], board.Engineers[2]} {
		id := e.RoleID
		if id == 0 {
			id = e.ID
		}
		must(d.setProfile(ctx, id, dispatchProfile{Host: "claude", Model: "sonnet", Effort: "high"}))
	}
	if d.config.DisabledProjects[board.ID] || d.cancel != nil {
		t.Fatal("expected project on, global off")
	}
	must(d.toggleProject(ctx, board.ID, false))
	if d.cancel != nil {
		t.Fatal("project switch started global dispatcher")
	}
	must(d.toggle(ctx, true))
	d.close()
	restored := newDesktopDispatch(core, dir, nil)
	t.Cleanup(restored.close)
	if !restored.config.Enabled || !restored.config.DisabledProjects[board.ID] {
		t.Fatal("switches not restored")
	}
	other, err := core.CreateBoard(ctx, human, kanban.CreateBoardInput{Name: "Other", Slug: "OTHER"})
	must(err)
	if restored.config.DisabledProjects[other.ID] {
		t.Fatal("new project disabled")
	}
	must(restored.toggleProject(ctx, other.ID, false))
	detail, err := core.GetCardDetail(ctx, card.ID)
	must(err)
	if _, statErr := os.Stat(log); detail.ClaimActive || detail.ColumnID != flow.todo || !os.IsNotExist(statErr) {
		t.Fatal("paused project ran")
	}
	must(restored.toggleProject(ctx, board.ID, true))
	waitCardColumn(t, core, card.ID, 0, 30*time.Second)
	if !restored.config.DisabledProjects[other.ID] {
		t.Fatal("other switch overwritten")
	}
}
