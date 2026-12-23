package desktop

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

func mergeTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	got, err := gitOutput(t.Context(), dir, args...)
	if err != nil {
		t.Fatalf("git %v in %s: %v", args, dir, err)
	}
	return got
}

func mergeTestCommit(t *testing.T, dir, file, content string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	mergeTestGit(t, dir, "add", "--", file)
	mergeTestGit(t, dir, "commit", "-m", file)
	return mergeTestGit(t, dir, "rev-parse", "HEAD")
}

func newMergeTestCard(t *testing.T, core kanban.Core, human kanban.Actor, board *kanban.BoardDetail, flow dispatchFlow) (*kanban.Card, string) {
	t.Helper()
	card, err := core.CreateCard(t.Context(), human, board.ID, kanban.CreateCardInput{Title: "Local integration", ColumnID: flow.review})
	if err != nil {
		t.Fatal(err)
	}
	branch := "slate/" + strings.ToLower(card.Key) + "-task"
	card, err = core.UpdateCard(t.Context(), human, card.ID, kanban.UpdateCardInput{Branch: &branch, TargetBranch: mergeTestGit(t, board.ProjectPath, "branch", "--show-current"), BaseSHA: mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD"), Version: &card.Version})
	if err != nil {
		t.Fatal(err)
	}
	dir, err := taskWorktreePath(board.ProjectPath, card.Key)
	if err != nil {
		t.Fatal(err)
	}
	mergeTestGit(t, board.ProjectPath, "worktree", "add", "-b", branch, "--", dir, "HEAD")
	return card, dir
}

func setupMergeTest(t *testing.T) (kanban.Core, kanban.Actor, *kanban.BoardDetail, dispatchFlow) {
	t.Helper()
	core, human, board, flow := newDispatchTestBoard(t)
	mergeTestGit(t, board.ProjectPath, "config", "user.name", "Test")
	mergeTestGit(t, board.ProjectPath, "config", "user.email", "test@example.local")
	mergeTestGit(t, board.ProjectPath, "config", "commit.gpgsign", "false")
	return core, human, board, flow
}

// TestDesktopDispatchReviewIntegratesApprovedBranch 验证通过审查后将已审提交合入项目分支。
func TestDesktopDispatchReviewIntegratesApprovedBranch(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card, source := newMergeTestCard(t, core, human, board, flow)
	dependent, err := core.CreateCard(t.Context(), human, board.ID, kanban.CreateCardInput{Title: "Follow up", ColumnID: flow.todo, WaitsOn: []int64{card.ID}})
	if err != nil {
		t.Fatal(err)
	}
	mergeTestCommit(t, source, "feature.txt", "approved\n")
	mainBefore := mergeTestCommit(t, board.ProjectPath, "main.txt", "independent change\n")
	host, calls := newReviewHost("passed")
	run := dispatchRun{core: core, host: host, sessions: t.TempDir()}
	job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
	if err := run.handle(t.Context(), job, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(t.Context(), card.ID)
	if err != nil {
		t.Fatal(err)
	}
	head := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
	if !got.PendingAcceptance || !got.Done || !slices.Equal(got.MergedCommits, []string{head[:6]}) || got.ClaimActive {
		t.Fatalf("want integrated completion, got column=%d merged=%v claim=%v", got.ColumnID, got.MergedCommits, got.ClaimActive)
	}
	if calls.Load() != 1 || head == mainBefore || mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD^") != mainBefore {
		t.Fatalf("want one review and a linear integration, calls=%d head=%s", calls.Load(), head)
	}
	for file, want := range map[string]string{"feature.txt": "approved\n", "main.txt": "independent change\n"} {
		data, err := os.ReadFile(filepath.Join(board.ProjectPath, file))
		if err != nil || string(data) != want {
			t.Fatalf("%s: %q, %v", file, data, err)
		}
	}
	if _, err := os.Stat(source); !os.IsNotExist(err) || mergeTestGit(t, board.ProjectPath, "branch", "--list", card.Branch) != "" {
		t.Fatalf("integrated worktree or branch was not cleaned: %v", err)
	}
	next, err := core.GetCardDetail(t.Context(), dependent.ID)
	if err != nil || next.Waiting || got.ColumnID != flow.done {
		t.Fatal(next, err)
	}
	boards, err := core.ListBoards(t.Context())
	if err != nil || len(boards) != 1 || boards[0].ReviewCount != 1 {
		t.Fatal(boards, err)
	}
	accepted, err := core.ReviewDelivery(t.Context(), human, card.ID, kanban.DeliveryReviewInput{Decision: "approve", Version: &got.Version})
	if err != nil || accepted.PendingAcceptance || !accepted.DeliveryApproved || accepted.ColumnID != flow.done || !accepted.Done || !slices.Equal(accepted.MergedCommits, got.MergedCommits) || mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD") != head {
		t.Fatal(accepted, err)
	}
	boards, err = core.ListBoards(t.Context())
	if err != nil || len(boards) != 1 || boards[0].ReviewCount != 0 {
		t.Fatal(boards, err)
	}
	if _, err = core.ReviewDelivery(t.Context(), human, card.ID, kanban.DeliveryReviewInput{Decision: "approve", Version: &accepted.Version}); err == nil {
		t.Fatal("duplicate approval")
	}

}

// TestDesktopDispatchReviewRetainsDirtyMainAndResumes 验证主工作区有修改时保留现场，恢复后继续合并。
func TestDesktopDispatchReviewRetainsDirtyMainAndResumes(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card, source := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, source, "feature.txt", "approved\n")
	before := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
	dirty := filepath.Join(board.ProjectPath, "feature.txt")
	if err := os.WriteFile(dirty, []byte("local work"), 0o600); err != nil {
		t.Fatal(err)
	}
	host, calls := newReviewHost("passed")
	run := dispatchRun{core: core, host: host, sessions: t.TempDir()}
	job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
	if err := run.handle(t.Context(), job, nil); err == nil {
		t.Fatal("dirty main checkout must block integration")
	}
	got, err := core.GetCardDetail(t.Context(), card.ID)
	if err != nil || got.ColumnID != flow.review || len(got.MergedCommits) != 0 || mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD") != before {
		t.Fatalf("blocked merge advanced task or main: %v, %v", got, err)
	}
	if data, err := os.ReadFile(dirty); err != nil || string(data) != "local work" {
		t.Fatalf("local changes not preserved: %q %v", data, err)
	}
	if err := os.Remove(dirty); err != nil {
		t.Fatal(err)
	}
	if err := run.handle(t.Context(), job, nil); err != nil {
		t.Fatal(err)
	}
	got, err = core.GetCardDetail(t.Context(), card.ID)
	if err != nil || !got.PendingAcceptance || !got.Done || len(got.MergedCommits) != 1 || calls.Load() != 1 {
		t.Fatalf("approved merge was not resumed without another model call: %v, %v, calls=%d", got, err, calls.Load())
	}
}

type mergeFinishFailure struct {
	dispatchCore
	fail bool
}

func (c *mergeFinishFailure) FinishCardWithExt(ctx context.Context, actor kanban.Actor, id int64, in kanban.FinishCardInput, ext string) (*kanban.CardDetail, error) {
	if c.fail && len(in.MergedCommits) > 0 {
		c.fail = false
		return nil, context.DeadlineExceeded
	}
	return c.dispatchCore.FinishCardWithExt(ctx, actor, id, in, ext)
}

// TestDesktopDispatchReviewResumesPublishedReceipt 验证恢复已经发布的合并回执时不重复集成。
func TestDesktopDispatchReviewResumesPublishedReceipt(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card, source := newMergeTestCard(t, core, human, board, flow)
	head := mergeTestCommit(t, source, "feature.txt", "approved\n")
	original, calls := newReviewHost("passed")
	// 审批同时带检查点，确保真实合并与重启续办均不会误判扩展字段。
	host := func(ctx context.Context, profile dispatchProfile, dir, prompt string, readOnly bool, session dispatchSession) (dispatchReply, error) {
		reply, err := original(ctx, profile, dir, prompt, readOnly, session)
		if reply.Outcome == "passed" {
			reply.Summary += "\nSlate test: run1 " + head + " arm test package 100 110 passed 0 normal log1"
		}
		return reply, err
	}
	run := dispatchRun{core: &mergeFinishFailure{dispatchCore: core, fail: true}, host: host, sessions: t.TempDir()}
	job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
	if err := run.handle(t.Context(), job, nil); err == nil {
		t.Fatal("simulated handoff failure was not reported")
	}
	published := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
	got, err := core.GetCardDetail(t.Context(), card.ID)
	if err != nil || got.ColumnID != flow.review || len(got.MergedCommits) != 0 {
		t.Fatalf("failed board handoff advanced card: %v, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(board.ProjectPath, "feature.txt")); err != nil {
		t.Fatal("Git integration did not reach main before failed handoff", err)
	}
	report, err := core.CardTestRuns(t.Context(), card.ID)
	if err != nil || len(report.Runs) != 1 || report.Runs[0].Revision != head {
		t.Fatal(report, err)
	}
	restarted := dispatchRun{core: core, host: host, sessions: run.sessions}
	if err := restarted.handle(t.Context(), job, nil); err != nil {
		t.Fatal(err)
	}
	got, err = core.GetCardDetail(t.Context(), card.ID)
	if err != nil || !got.PendingAcceptance || !got.Done || !slices.Equal(got.MergedCommits, []string{published[:6]}) || calls.Load() != 1 ||
		mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD") != published {
		t.Fatalf("published approval was not resumed exactly once: %v, %v, calls=%d", got, err, calls.Load())
	}
}

// 项目分支和任务分支改了同一处时，程序不会硬合并：任务带着冲突说明退回「进行中」，
// 项目分支原样不动，也不会再调用模型审查。
func TestDesktopDispatchReviewReturnsConflictToDevelopment(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card, source := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, source, "feature.txt", "branch\n")
	mainBefore := mergeTestCommit(t, board.ProjectPath, "feature.txt", "main\n")
	host, calls := newReviewHost("passed")
	run := dispatchRun{core: core, host: host, sessions: t.TempDir()}
	job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
	if err := run.handle(t.Context(), job, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(t.Context(), card.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ColumnID != flow.dev || len(got.MergedCommits) != 0 || got.ClaimActive || calls.Load() != 1 {
		t.Fatalf("conflict must return to development: column=%d merged=%v claim=%v calls=%d", got.ColumnID, got.MergedCommits, got.ClaimActive, calls.Load())
	}
	if mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD") != mainBefore || mergeTestGit(t, board.ProjectPath, "status", "--porcelain") != "" {
		t.Fatal("a conflicting integration must leave the project checkout untouched")
	}
	if !strings.Contains(lastDesktopComment(got), "feature.txt") || !strings.Contains(lastDesktopComment(got), mainBefore[:12]) || rebaseTarget(got) != mainBefore {
		t.Fatalf("conflict comment does not name the commit to rebase onto: %q", lastDesktopComment(got))
	}
}

// 冲突退回后，研发把分支变基到项目分支再交接，审查通过后程序合并成功。
// 变基改写了历史，研发交接不能再要求旧提交仍是祖先。
func TestDesktopDispatchConflictIsResolvedByRebaseAndMerged(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card, source := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, source, "feature.txt", "branch\n")
	mainTip := mergeTestCommit(t, board.ProjectPath, "feature.txt", "main\n")
	var rebased bool
	host := func(ctx context.Context, _ dispatchProfile, dir, prompt string, _ bool, _ dispatchSession) (dispatchReply, error) {
		switch {
		case strings.Contains(prompt, "Slate advisory planning only."):
			return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
		case strings.Contains(prompt, "Outcome must be ready, reported, blocked or continue."):
			rebased = true
			_, err := gitOutput(ctx, dir, "rebase", "-X", "theirs", mainTip)
			return dispatchReply{Outcome: "ready", Summary: "Rebased", Items: "- [x] resolved"}, err
		}
		return dispatchReply{Outcome: "passed", Items: "Regression N/A: text fixture only", Summary: "Evidence"}, nil
	}
	run := dispatchRun{core: core, host: host, sessions: t.TempDir()}
	review := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
	if err := run.handle(t.Context(), review, nil); err != nil {
		t.Fatal(err)
	}
	develop := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
	if err := run.handle(t.Context(), develop, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(t.Context(), card.ID)
	if err != nil || !rebased || got.ColumnID != flow.review {
		t.Fatalf("rebased development was not handed off to review: column=%d rebased=%v err=%v", got.ColumnID, rebased, err)
	}
	if err := run.handle(t.Context(), review, nil); err != nil {
		t.Fatal(err)
	}
	got, err = core.GetCardDetail(t.Context(), card.ID)
	if err != nil || !got.PendingAcceptance || !got.Done || len(got.MergedCommits) != 1 {
		t.Fatalf("resolved branch was not merged: %v, %v", got, err)
	}
	if data, err := os.ReadFile(filepath.Join(board.ProjectPath, "feature.txt")); err != nil || string(data) != "branch\n" {
		t.Fatalf("resolved content missing from the project branch: %q, %v", data, err)
	}
}

func TestDesktopDispatchReviewBlocksDeliveryWithoutNewCommits(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card, _ := newMergeTestCard(t, core, human, board, flow)
	host, _ := newReviewHost("passed")
	run := dispatchRun{core: core, host: host, sessions: t.TempDir()}
	job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
	if err := run.handle(t.Context(), job, nil); err == nil {
		t.Fatal("expected a missing merge receipt error")
	}
	got, err := core.GetCardDetail(t.Context(), card.ID)
	if err != nil || got.PendingAcceptance || got.Done || got.ColumnID != flow.review || len(got.MergedCommits) != 0 {
		t.Fatalf("task without commits must stay in review: %v, %v", got, err)
	}
}

// 审批之后任务分支又有了新提交，旧审批作废，必须重新审查而不是合并没审过的代码。
func TestDesktopDispatchReviewReviewsAgainWhenBranchMovedAfterApproval(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card, source := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, source, "feature.txt", "approved\n")
	dirty := filepath.Join(board.ProjectPath, "feature.txt")
	if err := os.WriteFile(dirty, []byte("local work"), 0o600); err != nil {
		t.Fatal(err)
	}
	host, calls := newReviewHost("passed")
	run := dispatchRun{core: core, host: host, sessions: t.TempDir()}
	job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
	if err := run.handle(t.Context(), job, nil); err == nil {
		t.Fatal("dirty main checkout must block integration")
	}
	if err := os.Remove(dirty); err != nil {
		t.Fatal(err)
	}
	mergeTestCommit(t, source, "more.txt", "unreviewed\n")
	if err := run.handle(t.Context(), job, nil); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("a moved branch must be reviewed again, formal reviews = %d", calls.Load())
	}
}

// Simulate stopping dispatch after Git has merged, before the database records
// the receipt. The integration is already irreversible; canceling the worker
// must not leave a completed Git merge without its card receipt or cleanup.
type cancelOnMergeReceipt struct {
	dispatchCore
	cancel context.CancelFunc
}

func (c cancelOnMergeReceipt) FinishCardWithExt(ctx context.Context, actor kanban.Actor, id int64, in kanban.FinishCardInput, ext string) (*kanban.CardDetail, error) {
	if len(in.MergedCommits) > 0 {
		c.cancel()
	}
	return c.dispatchCore.FinishCardWithExt(ctx, actor, id, in, ext)
}

func TestDesktopDispatchMergeReceiptSurvivesStop(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card, source := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, source, "feature.txt", "approved\n")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	host, _ := newReviewHost("passed")
	run := dispatchRun{core: cancelOnMergeReceipt{core, cancel}, host: host, sessions: t.TempDir()}
	job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, job, nil); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() == nil {
		t.Fatal("fixture did not stop dispatch while recording receipt")
	}
	got, err := core.GetCardDetail(t.Context(), card.ID)
	if err != nil || !got.PendingAcceptance || !got.Done || len(got.MergedCommits) == 0 {
		t.Fatalf("missing merge receipt: %+v, %v", got, err)
	}
	if _, err := os.Stat(source); !os.IsNotExist(err) {
		t.Fatalf("merged worktree was not cleaned: %v", err)
	}
}

// TestLocalMCPReviewedMerge 验证本地合并权限和回执，确保共改路径能被调用方看到。
func TestLocalMCPReviewedMerge(t *testing.T) {
	core, human, b, flow := setupMergeTest(t)
	content := "first" + strings.Repeat("\nmiddle", 10) + "\nlast"
	mergeTestCommit(t, b.ProjectPath, "shared", content)
	card, source := newMergeTestCard(t, core, human, b, flow)
	mergeTestCommit(t, source, "shared", strings.Replace(content, "first", "reviewed", 1))
	mergeTestCommit(t, b.ProjectPath, "shared", strings.Replace(content, "last", "target", 1))
	head := mergeTestCommit(t, source, "feature", "new")
	actor := kanban.Actor{Kind: kanban.ActorAgent, Name: "tester"}
	held, err := core.ClaimCard(t.Context(), actor, card.ID, kanban.ClaimCardInput{EngineerID: b.Engineers[2].ID})
	if err != nil {
		t.Fatal(err)
	}
	proof, err := core.AddComment(t.Context(), actor, card.ID, approvalLine(card.BaseSHA, head))
	if err != nil {
		t.Fatal(err)
	}
	in := mcpapi.MergeRequest{CardID: card.ID, Version: held.Version, Approval: proof.ID, Base: card.BaseSHA, Head: head}
	logs := &dispatchTranscripts{}
	tools := localAgentTools(core, logs, nil)
	run, stop := logs.start(t.Context(), dispatchTranscriptKey{b.ID, card.ID}, "review", testDispatchProfile("pi"))
	run.Value(dispatchTranscriptContextKey{}).(*dispatchTranscript).Write([]byte("live output"))
	if _, err := tools.Terminal(t.Context(), kanban.Actor{Kind: kanban.ActorAgent, Name: "another"}, card.ID); err == nil {
		t.Fatal("unrelated account read terminal")
	}
	if snap, err := tools.Terminal(t.Context(), actor, card.ID); err != nil || snap.(map[string]any)["text"] != "live output" {
		t.Fatal(snap, err)
	}
	stop(nil)
	if _, err := tools.Terminal(t.Context(), actor, card.ID); err == nil {
		t.Fatal("returned finished terminal")
	}
	if _, err = tools.Merge(t.Context(), human, in); err == nil {
		t.Fatal("non-holder merged")
	}
	dirty := filepath.Join(b.ProjectPath, "unsaved")
	if err = os.WriteFile(dirty, []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := tools.Merge(t.Context(), actor, in)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(result.(integrationReceipt).SharedPaths, []string{"shared"}) || len(result.(integrationReceipt).MergedCommits) != 1 || mergeTestGit(t, b.ProjectPath, "show", "HEAD:feature") != "new" {
		t.Fatal(result)
	}
	if data, err := os.ReadFile(dirty); err != nil || string(data) != "local" {
		t.Fatal(err, string(data))
	}
}

func TestDispatchRequiresCompleteDependencyDetails(t *testing.T) {
	job := dispatchJob{flow: dispatchFlow{todo: 1}}
	card := &kanban.CardDetail{CardView: &kanban.CardView{Card: &kanban.Card{ColumnID: 1, WaitsOn: []int64{2}}}}
	if job.matches(card) {
		t.Fatal("missing dependency")
	}
	card.Dependencies = []*kanban.CardRef{{ID: 2}}
	if job.matches(card) {
		t.Fatal("unfinished dependency")
	}
	card.Dependencies[0].Done = true
	if !job.matches(card) {
		t.Fatal("finished dependency")
	}
}

// TestApprovalWithTestRuns 验证检查点不干扰审批，同时拒绝篡改字段、错误类型和大小写混淆。
func TestApprovalWithTestRuns(t *testing.T) {
	c := &kanban.CardDetail{CardView: &kanban.CardView{Card: &kanban.Card{}}}
	x := &kanban.Comment{ID: 1, AuthorKind: "agent"}
	c.Comments = []*kanban.Comment{x}
	proof := approvalProof(c, "base", "head")
	x.Ext = fmt.Sprintf(`{%q:%q,"proof":%q,"test_runs":["run1"]}`, markerExtKey, reviewApproved, proof)
	if !validApproval(c, 1, "base", "head") {
		t.Fatal("检查点干扰审批")
	}
	valid := x.Ext
	for _, pair := range [][2]string{{proof, "forged"}, {markerExtKey, "Desktop_Marker"}, {"proof", "Proof"}, {reviewApproved, "invalid"}, {fmt.Sprintf("%q", proof), "[]"}, {fmt.Sprintf("%q", reviewApproved), "true"}} {
		x.Ext = strings.Replace(valid, pair[0], pair[1], 1)
		if validApproval(c, 1, "base", "head") {
			t.Fatal(pair)
		}
	}
}
