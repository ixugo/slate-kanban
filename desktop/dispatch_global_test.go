package desktop

import (
	"context"
	"maps"
	"strings"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
)

// TestDesktopDispatchUsesAllEngineerBoards 验证同一个工程师可以处理其他已招募他的研发看板上的任务。
func TestDesktopDispatchUsesAllEngineerBoards(t *testing.T) {
	core, human, board, _ := newDispatchTestBoard(t)
	ctx := t.Context()
	other, err := core.CreateBoard(ctx, human, kanban.CreateBoardInput{
		Name: "Second project", Slug: "SECOND", ProjectPath: board.ProjectPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	flow, err := templateFlow(other.Columns)
	if err != nil {
		t.Fatal(err)
	}
	card, err := core.CreateCard(ctx, human, other.ID, kanban.CreateCardInput{
		Title: "Report from second project", ColumnID: flow.todo, EngineerID: other.Engineers[0].ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	startDispatchFixture(t, core, board, func(_ context.Context, _ dispatchProfile, _, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if strings.Contains(prompt, "Outcome must be keywords.") {
			return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
		}
		if readOnly {
			return dispatchReply{Outcome: "plan", Summary: "Report plan"}, nil
		}
		return dispatchReply{Outcome: "reported", Summary: "Report delivered", Items: "- [x] Report"}, nil
	})
	waitDesktopCheck(t, func() bool {
		got, err := core.GetCardDetail(ctx, card.ID)
		return err == nil && got.ColumnID == flow.review && !got.ClaimActive
	})
}

// testDispatchProfile 为宿主夹具提供明确的模型和 effort，防止测试依赖用户的默认模型。
func testDispatchProfile(host string) dispatchProfile {
	return dispatchProfile{Host: host, Model: "fixture-model", Effort: "low"}
}

// testDispatchProfiles 将旧的工具夹具转换为具备明确模型的全局配置。
func testDispatchProfiles(hosts map[int64]string) map[int64]dispatchProfile {
	profiles := make(map[int64]dispatchProfile, len(hosts))
	for id, host := range hosts {
		profiles[id] = testDispatchProfile(host)
	}
	return profiles
}

// testInstalledHosts 在模拟宿主的调度用例中，避免依赖运行测试的机器是否安装工具。
func testInstalledHosts() map[string]bool {
	return map[string]bool{"codex": true, "claude": true, "pi": true, "on-my-pi": true}
}

// TestGlobalDispatchKeepsOneWorkerPerEngineer 验证同岗位跨项目并行、单成员并发上限，以及模型调整不打断当前任务、下一次派发使用新设置。
func TestGlobalDispatchKeepsOneWorkerPerEngineer(t *testing.T) {
	core, human, board, flow := newDispatchTestBoard(t)
	ctx := t.Context()
	other, err := core.CreateBoard(ctx, human, kanban.CreateBoardInput{
		Name: "Second project", Slug: "SECOND", ProjectPath: board.ProjectPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	otherFlow, err := templateFlow(other.Columns)
	if err != nil {
		t.Fatal(err)
	}
	dev := board.Engineers[0].ID
	second := board.Engineers[1].ID
	review := board.Engineers[2].ID
	create := func(boardID, column, engineer int64, title string, priority int) *kanban.Card {
		t.Helper()
		card, err := core.CreateCard(ctx, human, boardID, kanban.CreateCardInput{Title: title, ColumnID: column, EngineerID: engineer, Priority: priority})
		if err != nil {
			t.Fatal(err)
		}
		return card
	}
	low := create(board.ID, flow.dev, dev, "Low priority report", 1)
	high := create(board.ID, flow.todo, dev, "High priority report", 3)
	parallel := create(other.ID, otherFlow.todo, other.Engineers[0].ID, "Parallel report", 2)
	missing := create(board.ID, flow.dev, second, "Other engineer report", 2)

	config := dispatchConfig{Profiles: map[int64]dispatchProfile{
		dev:    {Host: "codex", Model: "model-a", Effort: "high"},
		second: {Host: "pi"},
		review: {Host: "on-my-pi", Model: "model-c", Effort: "low"},
	}}
	type attempt struct {
		profile dispatchProfile
		prompt  string
	}
	formal := make(chan attempt, 4)
	release := make(chan struct{})
	releasePi := make(chan struct{})
	changed := make(chan dispatchSettingsUpdate)
	started := make(chan int64, 100)
	run := dispatchRun{
		core: core, config: config, settings: changed,
		installed: func() map[string]bool { return map[string]bool{"codex": true, "pi": true} },
		update: func(id int64, status engineerStatus) {
			if status.State == "idle" {
				started <- id
			}
		},
		host: func(ctx context.Context, profile dispatchProfile, _, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
			if strings.Contains(prompt, "Outcome must be keywords.") {
				return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
			}
			if readOnly {
				return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
			}
			formal <- attempt{profile, prompt}
			if profile.Host == "pi" {
				select {
				case <-ctx.Done():
					return dispatchReply{}, ctx.Err()
				case <-releasePi:
					return dispatchReply{Outcome: "reported", Summary: "Done", Items: "- [x] Report"}, nil
				}
			}
			select {
			case <-ctx.Done():
				return dispatchReply{}, ctx.Err()
			case <-release:
				return dispatchReply{Outcome: "reported", Summary: "Done", Items: "- [x] Report"}, nil
			}
		},
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); run.run(runCtx) }()
	t.Cleanup(func() { cancel(); <-done })

	await := func() attempt {
		t.Helper()
		select {
		case got := <-formal:
			return got
		case <-time.After(8 * time.Second):
			t.Fatal("engineer did not start formal work")
			return attempt{}
		}
	}
	checkIdleCard := func(id int64) {
		t.Helper()
		card, err := core.GetCardDetail(ctx, id)
		if err != nil || card.ClaimActive {
			t.Fatalf("card %d unexpectedly claimed: %+v (%v)", id, card, err)
		}
	}
	a, b := await(), await()
	if a.profile != config.Profiles[dev] || b.profile != config.Profiles[dev] || !(strings.Contains(a.prompt, high.Title) && strings.Contains(b.prompt, parallel.Title) || strings.Contains(b.prompt, high.Title) && strings.Contains(a.prompt, parallel.Title)) {
		t.Fatal("expected two independent project workers using the same role and taking their highest priority tasks")
	}
	seen := map[int64]bool{<-started: true}
	seen[<-started] = true
	if !seen[dev] || !seen[other.Engineers[0].ID] {
		t.Fatal(seen)
	}
	select {
	case id := <-started:
		t.Fatal("unexpected worker", id)
	default:
	}
	checkIdleCard(low.ID)
	checkIdleCard(missing.ID)

	changeProfile := func(roleID int64, profile dispatchProfile) {
		t.Helper()
		next := dispatchConfig{Profiles: maps.Clone(config.Profiles)}
		next.Profiles[roleID] = profile
		config = next
		change := dispatchSettingsUpdate{config: next, applied: make(chan struct{})}
		select {
		case changed <- change:
		case <-time.After(8 * time.Second):
			t.Fatal("scheduler did not receive settings")
		}
		select {
		case <-change.applied:
		case <-time.After(8 * time.Second):
			t.Fatal("scheduler did not apply settings")
		}
	}
	changeProfile(second, dispatchProfile{Host: "pi", Model: "provider/model-b", Effort: "medium"})
	another := await()
	if another.profile != config.Profiles[second] || !strings.Contains(another.prompt, missing.Title) {
		t.Fatal("newly configured engineer did not receive its task with the selected profile")
	}
	changeProfile(second, dispatchProfile{Host: "pi"})
	current, err := core.GetCardDetail(ctx, missing.ID)
	if err != nil || !current.ClaimActive || current.ClaimEngineerID != second {
		t.Fatalf("clearing a profile interrupted current work: %+v (%v)", current, err)
	}
	changeProfile(dev, dispatchProfile{Host: "codex", Model: "new-model", Effort: "medium"})
	current, err = core.GetCardDetail(ctx, high.ID)
	if err != nil || !current.ClaimActive || current.ClaimEngineerID != dev {
		t.Fatalf("editing an active engineer interrupted its running worker: %+v (%v)", current, err)
	}
	checkIdleCard(low.ID)
	close(releasePi)
	close(release)
	last := await()
	if last.profile != config.Profiles[dev] || !strings.Contains(last.prompt, low.Title) {
		t.Fatal("first engineer's next task did not use the new profile")
	}
	waitDesktopCheck(t, func() bool {
		card, err := core.GetCardDetail(ctx, low.ID)
		return err == nil && card.ColumnID == flow.review && !card.ClaimActive
	})
}

// TestDispatchPickRequiresBoardMembership 验证全局取卡不会越过项目名册，并且其他项目中的有效租约也占用工程师。
func TestDispatchPickRequiresBoardMembership(t *testing.T) {
	eng := &kanban.Engineer{ID: 8, Kind: kanban.EngineerDev}
	other := &kanban.Engineer{ID: 9, Kind: kanban.EngineerDev}
	flow := dispatchFlow{todo: 2, dev: 3, review: 4}
	snapshot := func(id int64, engineer *kanban.Engineer, cards ...*kanban.CardView) dispatchBoard {
		return dispatchBoard{snapshot: &kanban.Snapshot{
			BoardDetail: &kanban.BoardDetail{Board: &kanban.Board{ID: id, Engineers: []*kanban.Engineer{engineer}}},
			Cards:       cards,
		}, flow: flow}
	}
	notMember := &kanban.CardView{Card: &kanban.Card{ID: 1, ColumnID: flow.todo, Priority: 3}}
	member := &kanban.CardView{Card: &kanban.Card{ID: 2, ColumnID: flow.dev}}
	boards := []dispatchBoard{snapshot(1, other, notMember), snapshot(2, eng, member)}
	run := dispatchRun{}
	req := dispatchWorkRequest{engineer: *eng, profile: testDispatchProfile("codex")}
	job, ok := run.pickDispatchJob(boards, req, nil, nil)
	if !ok || job.id != member.ID || job.boardID != 2 {
		t.Fatalf("picked work outside engineer membership: %+v", job)
	}
	claimed := &kanban.CardView{Card: &kanban.Card{ID: 3, ClaimEngineerID: eng.ID}, ClaimActive: true}
	boards = append(boards, snapshot(3, eng, claimed))
	if _, ok := run.pickDispatchJob(boards, req, nil, nil); ok {
		t.Fatal("globally busy engineer received another task")
	}
}
