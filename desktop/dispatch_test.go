package desktop

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"slate-kanban/internal/app"
	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/core/kanban/stores/kanbandb"
	"slate-kanban/internal/data"
)

func newDispatchTestBoard(t *testing.T, opts ...kanban.Option) (kanban.Core, kanban.Actor, *kanban.BoardDetail, dispatchFlow) {
	t.Helper()
	ctx := t.Context()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(dir, "project")
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatal(err)
	}

	// Keep commits made later in the linked worktrees independent of the
	// runner's global Git configuration (HOME is isolated below).
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "--local", "user.name", "Test"},
		{"config", "--local", "user.email", "test@example.local"},
		{"commit", "--allow-empty", "-m", "Initial"},
	} {
		if _, err := gitOutput(ctx, project, args...); err != nil {
			t.Fatal(err)
		}
	}

	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	configDir := filepath.Join(dir, "data")
	cfg, closeConfig, err := app.OpenConfig(configDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeConfig)
	database := filepath.Join(dir, "dispatch.sqlite")
	cfg.Data.Database.Dsn = database
	actualHome, err := os.UserHomeDir()
	if err != nil || actualHome != home || !filepath.IsAbs(database) || filepath.Dir(cfg.Data.Database.Dsn) != dir || cfg.Runtime.ConfigDir != configDir {
		t.Fatal("desktop dispatch test configuration escaped its temporary directory")
	}
	db, closeDB, err := data.SetupDB(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeDB)
	if _, err := os.Lstat(database); err != nil {
		t.Fatalf("expected isolated SQLite database: %v", err)
	}
	core := kanban.NewCore(kanbandb.NewDB(db).AutoMigrate(true), opts...)
	human := kanban.Actor{Kind: kanban.ActorHuman, Name: "tester"}
	board, err := core.CreateBoard(ctx, human, kanban.CreateBoardInput{Name: "Desktop workflow", Slug: "DISP", ProjectPath: project})
	if err != nil {
		t.Fatal(err)
	}
	// The dispatch suite also exercises a second developer.
	extra, err := core.CultivateEngineer(ctx, human, kanban.EngineerInput{Name: "Orion", Kind: kanban.EngineerDev, Prompt: "Develop"})
	if err != nil {
		t.Fatal(err)
	}
	board.Engineers, err = core.RecruitEngineer(ctx, human, board.ID, extra.ID, "Orion")
	if err != nil {
		t.Fatal(err)
	}
	board.Engineers[1], board.Engineers[2] = board.Engineers[2], board.Engineers[1]
	flow, err := templateFlow(board.Columns)
	if err != nil {
		t.Fatal(err)
	}
	return core, human, board, flow
}

// TestDesktopDispatchRunsDevelopmentThenReview 验证研发、审查的完整交接，并核对各阶段收到所选模型配置。
func TestDesktopDispatchRunsDevelopmentThenReview(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Implement", ColumnID: flow.todo})
	if err != nil {
		t.Fatal(err)
	}
	protected, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Manual", ColumnID: flow.dev, HumanOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	competing, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Claimed elsewhere", ColumnID: flow.dev, EngineerID: board.Engineers[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	other := kanban.Actor{Kind: kanban.ActorAgent, Name: "other-machine"}
	if _, err := core.ClaimCard(ctx, other, competing.ID, kanban.ClaimCardInput{EngineerID: board.Engineers[1].ID}); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	var concurrent atomic.Int32
	host := func(ctx context.Context, id dispatchProfile, dir, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if id != testDispatchProfile(id.Host) {
			t.Errorf("host did not receive the selected model and effort: %+v", id)
		}
		if concurrent.Add(1) != 1 {
			t.Error("same workflow card dispatched concurrently")
		}
		defer concurrent.Add(-1)
		if strings.Contains(prompt, "Outcome must be keywords.") {
			if !readOnly {
				t.Error("keyword extraction was given write capability")
			}
			return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
		}
		calls.Add(1)
		if !strings.Contains(prompt, `"title":"Implement"`) {
			t.Error("unexpected card dispatched")
		}
		if id.Host == "pi" {
			if readOnly {
				t.Error("formal review host cannot build or test in its disposable checkout")
			}
			return dispatchReply{Outcome: "passed", Items: "Regression N/A: text fixture only", Summary: "Review evidence"}, nil
		}
		if err := os.WriteFile(filepath.Join(dir, "feature.txt"), []byte("implementation"), 0o600); err != nil {
			return dispatchReply{}, err
		}
		for _, args := range [][]string{{"add", "feature.txt"}, {"-c", "user.name=Test", "-c", "user.email=test@example.local", "commit", "-m", "Implement"}} {
			if _, err := gitOutput(ctx, dir, args...); err != nil {
				return dispatchReply{}, err
			}
		}
		return dispatchReply{Outcome: "ready", Summary: "Isolated implementation", Items: "- [x] Implementation"}, nil
	}
	hosts := map[int64]string{
		board.Engineers[0].ID: "codex",
		board.Engineers[1].ID: "claude",
		board.Engineers[2].ID: "pi",
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	dispatch := dispatchRun{core: core, config: dispatchConfig{Profiles: testDispatchProfiles(hosts)}, host: host, installed: testInstalledHosts, update: func(int64, engineerStatus) {}}
	go func() {
		defer close(done)
		dispatch.run(runCtx)
	}()
	t.Cleanup(func() { cancel(); <-done })
	waitDesktopCheck(t, func() bool {
		got, err := core.GetCardDetail(ctx, card.ID)
		// A passed review completes the card; the review evidence stays as a comment.
		return err == nil && got.PendingAcceptance && got.Done && !got.ClaimActive &&
			strings.Contains(got.Description, "- [x] Implementation") && lastDesktopMarker(got) == completedReview
	})
	if got := calls.Load(); got != 2 {
		t.Fatalf("wanted the development and review phases only, got %d host calls", got)
	}
	finished, err := core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	visible, markers := 0, 0
	for _, c := range finished.Comments {
		if strings.Contains(c.Body, "Desktop") || strings.Contains(c.Body, "slate-desktop:") {
			t.Errorf("desktop comment carries auxiliary text: %q", c.Body)
		}
		if c.Body != "" {
			visible++
		}
		if commentMarker(c) != "" && c.Ext != "" {
			markers++
		}
	}
	if visible < 3 || markers < 4 {
		t.Errorf("expected handoff, review and merge text plus start and handoff and review markers, got %d visible comments, %d markers", visible, markers)
	}
	claims, err := core.ListActivity(ctx, board.ID, kanban.ActivityQuery{
		ActivityFilter: kanban.ActivityFilter{Types: []string{kanban.EventCardClaimed}},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantNames := map[int64]string{
		board.Engineers[0].ID: board.Engineers[0].Name,
		board.Engineers[2].ID: board.Engineers[2].Name,
	}
	desktopEngineers := make(map[int64]int)
	ordinaryClaim := false
	for _, event := range claims.Events {
		var payload struct {
			EngineerID   int64   `json:"engineer_id"`
			EngineerName *string `json:"engineer_name"`
		}
		if err := json.Unmarshal([]byte(event.Payload), &payload); err != nil {
			t.Fatal(err)
		}
		switch event.CardID {
		case card.ID:
			want, known := wantNames[payload.EngineerID]
			if event.Actor != want || !known || payload.EngineerName == nil || *payload.EngineerName != want {
				t.Errorf("desktop claim lost the actor or engineer display name: %+v", event)
			}
			desktopEngineers[payload.EngineerID]++
		case competing.ID:
			if event.Actor != other.Name || payload.EngineerName == nil || *payload.EngineerName != "" {
				t.Errorf("ordinary claim should keep the actor display name: %+v", event)
			}
			ordinaryClaim = true
		}
	}
	for id, name := range wantNames {
		if got := desktopEngineers[id]; got != 1 {
			t.Errorf("expected exactly one claim by %s for its stage, got %d", name, got)
		}
	}
	if len(desktopEngineers) != len(wantNames) || !ordinaryClaim {
		t.Fatalf("missing claim evidence: desktop engineers %v, ordinary claim %v", desktopEngineers, ordinaryClaim)
	}
	for _, check := range []struct{ id, column int64 }{{protected.ID, flow.dev}, {competing.ID, flow.dev}} {
		got, err := core.GetCardDetail(ctx, check.id)
		if err != nil || got.ColumnID != check.column {
			t.Fatalf("protected card changed: %v (%v)", got, err)
		}
	}
}

func waitDesktopCheck(t *testing.T, check func() bool) {
	t.Helper()
	timeout := time.After(8 * time.Second)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if check() {
			return
		}
		select {
		case <-timeout:
			t.Fatal("desktop dispatch did not reach the expected state")
		case <-ticker.C:
		}
	}
}

func TestDesktopDispatchClaimDoesNotStartTwiceOrReacquireOnHeartbeat(t *testing.T) {
	ctx := t.Context()
	now := time.Now()
	core, human, board, flow := newDispatchTestBoard(t, kanban.WithClock(func() time.Time { return now }))
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Lease", ColumnID: flow.dev})
	if err != nil {
		t.Fatal(err)
	}
	job := dispatchJob{engineer: *board.Engineers[0]}
	actor := job.actor()
	claim := kanban.ClaimCardInput{EngineerID: job.engineer.ID, LeaseMinutes: 5, DesktopDispatch: true}
	first, err := core.ClaimCard(ctx, actor, card.ID, claim)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.ClaimCard(ctx, actor, card.ID, claim); !errors.Is(err, kanban.ErrCardClaimed) {
		t.Fatalf("second dispatch by the same engineer should be rejected: %v", err)
	}

	renew := kanban.ClaimCardInput{EngineerID: job.engineer.ID, LeaseMinutes: 10, RenewOnly: true}
	latest, err := core.ClaimCard(ctx, actor, card.ID, renew)
	if err != nil {
		t.Fatal(err)
	}
	if latest.Version != first.Version || !latest.ClaimExpiresAt.After(*first.ClaimExpiresAt) {
		t.Fatalf("heartbeat should only extend the lease: %+v", latest)
	}

	now = *latest.ClaimExpiresAt
	if _, err := core.ClaimCard(ctx, actor, card.ID, renew); !errors.Is(err, kanban.ErrNotHolder) {
		t.Fatalf("heartbeat should not reacquire an expired lease: %v", err)
	}
	activity, err := core.ListActivity(ctx, board.ID, kanban.ActivityQuery{
		ActivityFilter: kanban.ActivityFilter{CardID: card.ID, Types: []string{kanban.EventCardClaimed}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := len(activity.Events); got != 1 {
		t.Fatalf("expected one claim event, got %d", got)
	}
}

// TestDesktopDispatchBackoffAndCancellation 验证宿主限流重试、退避及可取消行为。
func TestDesktopDispatchBackoffAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var attempts int
	run := dispatchRun{
		host: func(context.Context, dispatchProfile, string, string, bool, dispatchSession) (dispatchReply, error) {
			attempts++
			return dispatchReply{}, errProviderBackoff
		},
		update: func(_ int64, status engineerStatus) {
			if status.State != "unstable" {
				t.Fatalf("wrong status: %v", status)
			}
			if attempts == 2 {
				if time.Until(status.Retry) < 4*time.Minute {
					t.Fatalf("missing five-minute retry: %v", status)
				}
				cancel()
			}
		},
	}
	_, _, err := run.hostWithBackoff(ctx, dispatchJob{}, t.TempDir(), "", true, dispatchSession{}, nil, "plan")
	if attempts != 2 || !errors.Is(err, context.Canceled) {
		t.Fatalf("wrong retry behavior: %d %v", attempts, err)
	}
}

func TestDesktopDispatchBridgeRejectsCrossOrigin(t *testing.T) {
	d := &desktopDispatch{path: "/.slate-desktop/test"}
	handler := d.wrap("http://localhost:7070", http.NotFoundHandler())
	req := httptest.NewRequest(http.MethodPut, d.path, strings.NewReader(`{"enabled":true}`))
	req.Header.Set("Origin", "https://external.example")
	req.Header.Set("X-Slate-Desktop", "dispatch")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusForbidden {
		t.Fatalf("cross-origin request returned %d", res.Code)
	}
}

// TestDesktopDispatchPullServesManyEngineers 验证拉取模型下大规模空闲工程师都能领到绑定任务，
// 刷新快照后也会跳过人工专线和已完成列中的卡。
func TestDesktopDispatchPullServesManyEngineers(t *testing.T) {
	const count = dispatchMaxEngineers + 2
	snapshot := &kanban.Snapshot{BoardDetail: &kanban.BoardDetail{Board: &kanban.Board{}}}
	flow := dispatchFlow{inbox: 1, todo: 2, dev: 3, review: 4, done: 5}
	hosts := make(map[int64]string)
	for i := range count {
		id := int64(i + 1)
		hosts[id] = "codex"
		snapshot.Engineers = append(snapshot.Engineers, &kanban.Engineer{ID: id, Kind: kanban.EngineerDev})
		snapshot.Cards = append(snapshot.Cards, &kanban.CardView{Card: &kanban.Card{ID: id, ColumnID: flow.dev, EngineerID: id}})
	}
	d := dispatchRun{config: dispatchConfig{Profiles: testDispatchProfiles(hosts)}}
	active := make(map[int64]int64)
	for _, eng := range snapshot.Engineers {
		job, ok := d.pickDispatchJob([]dispatchBoard{{snapshot: snapshot, flow: flow}}, dispatchWorkRequest{engineer: *eng, profile: testDispatchProfile("codex")}, active, nil)
		if !ok {
			t.Fatalf("engineer %d should receive a card", eng.ID)
		}
		active[eng.ID] = job.id
	}
	if len(active) != count {
		t.Fatalf("expected every engineer to receive work: active=%d", len(active))
	}
	delete(active, int64(count))
	snapshot.Cards[0].ColumnID = flow.done
	idle := snapshot.Engineers[count-1]
	job, ok := d.pickDispatchJob([]dispatchBoard{{snapshot: snapshot, flow: flow}}, dispatchWorkRequest{engineer: *idle, profile: testDispatchProfile("codex")}, active, nil)
	if !ok || job.id != count {
		t.Fatalf("idle engineer should take the last open card: ok=%v id=%d want=%d", ok, job.id, count)
	}
	snapshot.Cards[dispatchMaxEngineers].HumanOnly = true
	eng := snapshot.Engineers[dispatchMaxEngineers]
	if _, ok := d.pickDispatchJob([]dispatchBoard{{snapshot: snapshot, flow: flow}}, dispatchWorkRequest{engineer: *eng, profile: testDispatchProfile("codex")}, map[int64]int64{}, nil); ok {
		t.Fatal("human-only card must not be dispatched")
	}
}

// TestDesktopDispatchPicksHigherPriorityFirst 验证同一工程师优先领取高优先级任务。
func TestDesktopDispatchPicksHigherPriorityFirst(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	low, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Low", ColumnID: flow.todo, Priority: 1})
	if err != nil {
		t.Fatal(err)
	}
	high, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "High", ColumnID: flow.todo, Priority: 3})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := core.BoardSnapshot(ctx, board.ID)
	if err != nil {
		t.Fatal(err)
	}
	d := dispatchRun{config: dispatchConfig{Profiles: testDispatchProfiles(map[int64]string{board.Engineers[0].ID: "codex"})}}
	req := dispatchWorkRequest{engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), deliver: make(chan dispatchJob, 1)}
	active := make(map[int64]int64)
	if !d.tryAssign(ctx, []dispatchBoard{{snapshot: snapshot, flow: flow}}, req, active, nil) {
		t.Fatal("expected a card")
	}
	job := <-req.deliver
	if job.id != high.ID {
		t.Fatalf("high priority card should win: got %d want %d", job.id, high.ID)
	}
	delete(active, board.Engineers[0].ID)
	snapshot.Cards = slices.DeleteFunc(snapshot.Cards, func(c *kanban.CardView) bool { return c.ID == high.ID })
	req = dispatchWorkRequest{engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), deliver: make(chan dispatchJob, 1)}
	if !d.tryAssign(ctx, []dispatchBoard{{snapshot: snapshot, flow: flow}}, req, active, nil) {
		t.Fatal("expected second card")
	}
	job = <-req.deliver
	if job.id != low.ID {
		t.Fatalf("remaining card should be low priority: got %d want %d", job.id, low.ID)
	}
}

// TestDesktopDispatchSamePriorityPrefersInProgress 验证优先级相同时先处理进行中的任务。
func TestDesktopDispatchSamePriorityPrefersInProgress(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	todoCard, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Todo", ColumnID: flow.todo, Priority: 2})
	if err != nil {
		t.Fatal(err)
	}
	devCard, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Dev", ColumnID: flow.dev, Priority: 2})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := core.BoardSnapshot(ctx, board.ID)
	if err != nil {
		t.Fatal(err)
	}
	d := dispatchRun{config: dispatchConfig{Profiles: testDispatchProfiles(map[int64]string{board.Engineers[0].ID: "codex"})}}
	req := dispatchWorkRequest{engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), deliver: make(chan dispatchJob, 1)}
	active := make(map[int64]int64)
	if !d.tryAssign(ctx, []dispatchBoard{{snapshot: snapshot, flow: flow}}, req, active, nil) {
		t.Fatal("expected a card")
	}
	job := <-req.deliver
	if job.id != devCard.ID {
		t.Fatalf("in-progress column should beat todo at same priority: got %d want %d", job.id, devCard.ID)
	}
	_ = todoCard
}

// TestDesktopDispatchSecondEngineerWaitsWhileCardIsActive 验证一张已分配任务不会再发给第二位工程师。
func TestDesktopDispatchSecondEngineerWaitsWhileCardIsActive(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Shared", ColumnID: flow.dev})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := core.BoardSnapshot(ctx, board.ID)
	if err != nil {
		t.Fatal(err)
	}
	d := dispatchRun{core: core, config: dispatchConfig{Profiles: testDispatchProfiles(map[int64]string{
		board.Engineers[0].ID: "codex",
		board.Engineers[1].ID: "codex",
	})}}
	active := make(map[int64]int64)
	req1 := dispatchWorkRequest{engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), deliver: make(chan dispatchJob, 1)}
	if !d.tryAssign(ctx, []dispatchBoard{{snapshot: snapshot, flow: flow}}, req1, active, nil) {
		t.Fatal("first engineer should receive the card")
	}
	if job := <-req1.deliver; job.id != card.ID {
		t.Fatalf("unexpected card %d", job.id)
	}
	req2 := dispatchWorkRequest{engineer: *board.Engineers[1], profile: testDispatchProfile("codex"), deliver: make(chan dispatchJob, 1)}
	if d.tryAssign(ctx, []dispatchBoard{{snapshot: snapshot, flow: flow}}, req2, active, nil) {
		t.Fatal("second engineer must not receive the same card while the first is active")
	}
}

// TestDesktopDispatchWorkerExitsOnCancelWhileWaiting 验证等待取卡的工程师可随调度取消退出。
func TestDesktopDispatchWorkerExitsOnCancelWhileWaiting(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	d := dispatchRun{
		devWork: make(chan dispatchWorkRequest),
		update:  func(int64, engineerStatus) {},
	}
	eng := kanban.Engineer{ID: 1, Name: "Orion", Kind: kanban.EngineerDev}
	done := make(chan struct{})
	go func() {
		d.worker(ctx, d.devWork, eng, testDispatchProfile("codex"), false)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not exit after cancel while blocked on work request")
	}
}

// TestDesktopDispatchReviewReturnRequeuesDevelopment 验证审查退回后，研发在移列事件已读后能立即接手。
// 合并场景先同步完成审查退回，再用全局调度跑研发侧，事件时序仍由 deliverEvents 闸门控制。
func TestDesktopDispatchReviewReturnRequeuesDevelopment(t *testing.T) {
	t.Run("event before completion", func(t *testing.T) { verifyReviewReturnDispatch(t, false) })
	t.Run("completion before event", func(t *testing.T) { verifyReviewReturnDispatch(t, true) })
}

// verifyReviewReturnDispatch 核对审查退回研发后，全局选取逻辑能让研发立即接手；事件闸门两种顺序仍由 dispatch_events_test 覆盖。
func verifyReviewReturnDispatch(t *testing.T, completionFirst bool) {
	t.Helper()
	_ = completionFirst
	ctx := t.Context()
	core, human, board, flow := setupMergeTest(t)
	card, source := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, source, "feature.txt", "branch\n")
	dev, review := board.Engineers[0], board.Engineers[2]
	run := dispatchRun{core: core, host: reviewReworkHostLegacy("failed", nil), sessions: t.TempDir()}
	if err := run.handle(ctx, dispatchJob{
		id: card.ID, boardID: board.ID, review: true, engineer: *review,
		profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath,
	}, nil); err != nil {
		t.Fatal(err)
	}
	snapshot, err := core.BoardSnapshot(ctx, board.ID)
	if err != nil {
		t.Fatal(err)
	}
	picker := dispatchRun{core: core}
	req := dispatchWorkRequest{engineer: *dev, profile: testDispatchProfile("codex"), deliver: make(chan dispatchJob, 1)}
	if !picker.tryAssign(ctx, []dispatchBoard{{snapshot: snapshot, flow: flow}}, req, map[int64]int64{}, map[int64]*dispatchBlock{}) {
		t.Fatal("development should pick up review-returned card")
	}
	job := <-req.deliver
	if job.id != card.ID || job.review {
		t.Fatalf("wrong job: %+v", job)
	}
	detail, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || detail.ColumnID != flow.dev {
		t.Fatalf("card should stay in development: %+v err=%v", detail, err)
	}
	claims, err := core.ListActivity(ctx, card.BoardID, kanban.ActivityQuery{ActivityFilter: kanban.ActivityFilter{Types: []string{kanban.EventCardClaimed}}})
	if err != nil || len(claims.Events) != 1 || claims.Events[0].CardID != card.ID {
		t.Fatalf("expected one review claim before dev pickup: %+v", claims.Events)
	}
}

// reviewReworkHostLegacy 返回指定的审查结论；研发接手后阻塞到取消，避免测试重复派发。
func reviewReworkHostLegacy(outcome string, _ chan struct{}) dispatchHost {
	return func(ctx context.Context, profile dispatchProfile, _, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if readOnly {
			return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
		}
		if profile.Host == "pi" {
			return dispatchReply{Outcome: outcome, Items: "Regression N/A: text fixture only", Summary: "Review evidence"}, nil
		}
		<-ctx.Done()
		return dispatchReply{}, ctx.Err()
	}
}

// assertReviewReturnClaim 核对审查和返工各领取一次，且无人为评论介入。
func assertReviewReturnClaim(t *testing.T, core kanban.Core, card *kanban.Card, reviewID, devColumn int64) {
	t.Helper()
	ctx := t.Context()
	detail, err := core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.ColumnID != devColumn || !detail.ClaimActive || detail.ClaimEngineerID == reviewID {
		t.Fatalf("returned card was not claimed by development: column=%d, active=%v, engineer=%d", detail.ColumnID, detail.ClaimActive, detail.ClaimEngineerID)
	}
	if slices.ContainsFunc(detail.Comments, func(c *kanban.Comment) bool { return c.AuthorKind == string(kanban.ActorHuman) }) {
		t.Fatal("rework should not require a human comment")
	}
	claims, err := core.ListActivity(ctx, card.BoardID, kanban.ActivityQuery{ActivityFilter: kanban.ActivityFilter{Types: []string{kanban.EventCardClaimed}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(claims.Events) != 2 || claims.Events[0].CardID != card.ID || claims.Events[1].CardID != card.ID {
		t.Fatalf("expected exactly one review and one development claim, got %+v", claims.Events)
	}
}

// TestDesktopDispatchReviewReturnUnblocksAfterHumanComment 验证人工补充评论后，被挂起的审查任务可以重新领取。
func TestDesktopDispatchReviewReturnUnblocksAfterHumanComment(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Review me", ColumnID: flow.review})
	if err != nil {
		t.Fatal(err)
	}
	reviewEng := board.Engineers[2]
	d := dispatchRun{core: core, config: dispatchConfig{Profiles: testDispatchProfiles(map[int64]string{reviewEng.ID: "pi"})}}
	snapshot, err := core.BoardSnapshot(ctx, board.ID)
	if err != nil {
		t.Fatal(err)
	}
	blocked := map[int64]*dispatchBlock{}
	active := map[int64]int64{}
	req := dispatchWorkRequest{engineer: *reviewEng, profile: testDispatchProfile("pi"), review: true, deliver: make(chan dispatchJob, 1)}
	if !d.tryAssign(ctx, []dispatchBoard{{snapshot: snapshot, flow: flow}}, req, active, blocked) {
		t.Fatal("review card should be assignable")
	}
	job := <-req.deliver
	detail, _ := core.GetCardDetail(ctx, card.ID)
	blocked[job.id] = &dispatchBlock{version: detail.Version}
	delete(active, reviewEng.ID)
	snapshot, _ = core.BoardSnapshot(ctx, board.ID)
	wait := dispatchWorkRequest{engineer: *reviewEng, profile: testDispatchProfile("pi"), review: true, deliver: make(chan dispatchJob, 1)}
	if d.tryAssign(ctx, []dispatchBoard{{snapshot: snapshot, flow: flow}}, wait, active, blocked) {
		t.Fatal("failed review should stay blocked until card changes")
	}
	if _, err := core.AddComment(ctx, human, card.ID, "Please rework."); err != nil {
		t.Fatal(err)
	}
	delete(blocked, card.ID)
	snapshot, _ = core.BoardSnapshot(ctx, board.ID)
	wait = dispatchWorkRequest{engineer: *reviewEng, profile: testDispatchProfile("pi"), review: true, deliver: make(chan dispatchJob, 1)}
	if !d.tryAssign(ctx, []dispatchBoard{{snapshot: snapshot, flow: flow}}, wait, active, blocked) {
		t.Fatal("human comment should clear blocked version")
	}
}

// TestDesktopDispatchMergeConflictReturnedToDevIsImmediate 验证冲突退回研发后立即恢复领取。
func TestDesktopDispatchMergeConflictReturnedToDevIsImmediate(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card, source := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, source, "feature.txt", "branch\n")
	mainBefore := mergeTestCommit(t, board.ProjectPath, "feature.txt", "main\n")
	host, _ := newReviewHost("passed")
	run := dispatchRun{core: core, host: host, sessions: t.TempDir()}
	reviewJob := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
	if err := run.handle(t.Context(), reviewJob, nil); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	d := dispatchRun{core: core}
	snapshot, err := core.BoardSnapshot(ctx, board.ID)
	if err != nil {
		t.Fatal(err)
	}
	detail, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || detail.ColumnID != flow.dev || rebaseTarget(detail) != mainBefore {
		t.Fatalf("expected conflict return to dev with rebase target: %+v err=%v", detail, err)
	}
	blocked := map[int64]*dispatchBlock{}
	req := dispatchWorkRequest{engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), deliver: make(chan dispatchJob, 1)}
	if !d.tryAssign(ctx, []dispatchBoard{{snapshot: snapshot, flow: flow}}, req, map[int64]int64{}, blocked) {
		t.Fatal("dev engineer should pick up conflict-returned card")
	}
	if got := <-req.deliver; got.id != card.ID {
		t.Fatalf("wrong card %d", got.id)
	}
}

// TestDesktopDispatchHostAdaptersWithExecutables 验证四种宿主能通过隔离可执行程序返回合格回执。
func TestDesktopDispatchHostAdaptersWithExecutables(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable fixtures are POSIX shell scripts")
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	reply := `{"outcome":"plan","summary":"Fixture","items":""}`
	fixtures := map[string]string{
		"codex": `#!/bin/sh
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--output-last-message" ]; then
    printf '%s' '` + reply + `' > "$2"
    exit 0
  fi
  shift
done
exit 1
`,
		"claude": `#!/bin/sh
printf '%s' '{"is_error":false,"result":"{\"outcome\":\"plan\",\"summary\":\"Fixture\",\"items\":\"\"}"}'
`,
		"pi": `#!/bin/sh
for arg in "$@"; do
  case "$arg" in
    @*) test -f "${arg#@}" || exit 1; printf '%s' '` + reply + `'; exit 0 ;;
  esac
done
exit 1
`,
	}
	fixtures["omp"] = fixtures["pi"]
	for name, content := range fixtures {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, host := range []string{"codex", "claude", "pi", "on-my-pi"} {
		t.Run(host, func(t *testing.T) {
			output, err := localDispatchHost(t.Context(), testDispatchProfile(host), dir, "test prompt", true, dispatchSession{})
			if err != nil || output.Outcome != "plan" || output.Summary != "Fixture" {
				t.Fatalf("invalid %s receipt: %#v (%v)", host, output, err)
			}
		})
	}
}

// 可写运行拿到一个放在系统临时目录里的私有 GOCACHE（运行时存在且可写，结束后删除）；只读运行不改环境。
func TestLocalDispatchHostGivesWritableRunsAPrivateGoCache(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable fixtures are POSIX shell scripts")
	}
	bin, checkout := t.TempDir(), t.TempDir()
	t.Setenv("HOME", bin)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	const userCache = "/user/own/go-cache"
	t.Setenv("GOCACHE", userCache)
	script := `#!/bin/sh
state=missing
if [ -d "$GOCACHE" ]; then
  state=dir
  touch "$GOCACHE/probe" || exit 1
fi
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--output-last-message" ]; then
    printf '{"outcome":"plan","summary":"%s %s","items":""}' "$GOCACHE" "$state" > "$2"
    exit 0
  fi
  shift
done
exit 1
`
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(readOnly bool) (cache, state string) {
		t.Helper()
		reply, err := localDispatchHost(t.Context(), testDispatchProfile("codex"), checkout, "prompt", readOnly, dispatchSession{})
		if err != nil {
			t.Fatal(err)
		}
		cache, state, _ = strings.Cut(reply.Summary, " ")
		return cache, state
	}
	if cache, state := run(true); cache != userCache || state != "missing" {
		t.Fatalf("a read-only run must keep the caller's environment, got %q %q", cache, state)
	}
	cache, state := run(false)
	if state != "dir" || cache == userCache || strings.HasPrefix(cache, checkout) {
		t.Fatalf("a writable run needs an existing private cache outside the checkout, got %q %q", cache, state)
	}
	if _, err := os.Stat(cache); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the private cache was not removed after the run: %v", err)
	}
}

// TestLocalDispatchHostPassesExpectedCLIFlags 断言传给 Codex 和 Claude 的命令行：
// 研发和审查（可写）不用旧沙箱参数，改用 dangerously 开关；规划（只读）仍用只读限制且不带 dangerously。
func TestLocalDispatchHostPassesExpectedCLIFlags(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable fixtures are POSIX shell scripts")
	}
	bin, work := t.TempDir(), t.TempDir()
	t.Setenv("HOME", bin)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	log := filepath.Join(bin, "argv.log")
	codex := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %q
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--output-last-message" ]; then
    printf '{"outcome":"plan","summary":"ok","items":""}' > "$2"
    exit 0
  fi
  shift
done
exit 1
`, log)
	claude := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %q
printf '{"is_error":false,"result":"{\\"outcome\\":\\"plan\\",\\"summary\\":\\"ok\\",\\"items\\":\\"\\"}"}'
`, log)
	for name, content := range map[string]string{"codex": codex, "claude": claude} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	invoke := func(host string, readOnly bool) string {
		t.Helper()
		if err := os.WriteFile(log, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := localDispatchHost(t.Context(), testDispatchProfile(host), work, "prompt", readOnly, dispatchSession{}); err != nil {
			t.Fatalf("%s readOnly=%v: %v", host, readOnly, err)
		}
		raw, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	assert := func(host string, readOnly bool, must, mustNot []string) {
		t.Helper()
		joined := invoke(host, readOnly)
		for _, s := range must {
			if !strings.Contains(joined, s) {
				t.Errorf("%s readOnly=%v: argv %q must contain %q", host, readOnly, joined, s)
			}
		}
		for _, s := range mustNot {
			if strings.Contains(joined, s) {
				t.Errorf("%s readOnly=%v: argv %q must not contain %q", host, readOnly, joined, s)
			}
		}
	}
	assert("codex", true,
		[]string{`sandbox_mode="read-only"`, "--model fixture-model", `model_reasoning_effort="low"`},
		[]string{"workspace-write", "dangerously-bypass-approvals-and-sandbox"})
	assert("codex", false,
		[]string{"--dangerously-bypass-approvals-and-sandbox", "--model fixture-model", `model_reasoning_effort="low"`},
		[]string{"workspace-write", `sandbox_mode="read-only"`, "sandbox_mode"})
	assert("claude", true,
		[]string{"--permission-mode", "plan", "--model fixture-model", "--effort low"},
		[]string{"dangerously-skip-permissions", "acceptEdits"})
	assert("claude", false,
		[]string{"--dangerously-skip-permissions", "--model fixture-model", "--effort low"},
		[]string{"acceptEdits", "workspace-write", "dangerously-bypass"})
}

// TestDesktopDispatchFindsVersionedHomebrewNode 验证 Finder 环境下可找到 Homebrew 安装的版本化 Node.js。
func TestDesktopDispatchFindsVersionedHomebrewNode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable fixtures are POSIX shell scripts")
	}
	core, human, board, flow := newDispatchTestBoard(t)
	card, err := core.CreateCard(t.Context(), human, board.ID, kanban.CreateCardInput{Title: "Implement", ColumnID: flow.dev})
	if err != nil {
		t.Fatal(err)
	}
	prefix := t.TempDir()
	bin := filepath.Join(prefix, "bin")
	nodeBin := filepath.Join(prefix, "opt", "node@22", "bin")
	for _, dir := range []string{bin, nodeBin} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	launcher := `#!/bin/sh
case ":$PATH:" in
  *":$SLATE_FIXTURE_NODE_DIR:"*) exec "$SLATE_FIXTURE_NODE_DIR/node" "$@" ;;
esac
exit 127
`
	// 可执行文件探测也会启动该夹具，只有临时看板的专属任务树能写入并提交。
	launcherRuntime := `#!/bin/sh
[ -n "$SLATE_FIXTURE_TASK_TREE" ] && [ "$(pwd -P)" = "$SLATE_FIXTURE_TASK_TREE" ] && [ -f .git ] || exit 1
case "$*" in
  *read-only*) reply='{"outcome":"plan","summary":"Setup plan","items":""}' ;;
  *)
    printf '%s' 'dispatch integration' > feature.txt
    git add feature.txt && git -c user.name=Test -c user.email=test@example.local commit -m Implement || exit 1
    reply='{"outcome":"ready","summary":"Setup complete\nSlate scope: {\"kind\":\"full\"}","items":"- [x] Implementation"}' ;;
esac
while [ "$#" -gt 1 ]; do
  if [ "$1" = '--output-last-message' ]; then
    printf '%s' "$reply" > "$2"
    exit 0
  fi
  shift
done
exit 1
`
	for file, script := range map[string]string{filepath.Join(bin, "codex"): launcher, filepath.Join(nodeBin, "node"): launcherRuntime} {
		if err := os.WriteFile(file, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", strings.Join([]string{bin, "/usr/bin", "/bin"}, string(os.PathListSeparator)))
	t.Setenv("SLATE_FIXTURE_NODE_DIR", nodeBin)
	taskDir, err := taskWorktreePath(board.ProjectPath, card.Key)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SLATE_FIXTURE_TASK_TREE", taskDir)
	// 在临时非任务目录复现宿主探测，确保拒绝发生在写文件之前。
	probe := exec.CommandContext(t.Context(), filepath.Join(nodeBin, "node"), "--version")
	probe.Dir = prefix
	if err := probe.Run(); err == nil {
		t.Fatal("夹具不应接受非任务目录")
	}
	if _, err := os.Stat(filepath.Join(prefix, "feature.txt")); !os.IsNotExist(err) {
		t.Fatal("夹具越界写入", err)
	}
	run := dispatchRun{core: core, host: localDispatchHost}
	job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err := run.handle(t.Context(), job, nil); err != nil {
		t.Fatalf("restricted PATH dispatch failed: %v", err)
	}
	got, err := core.GetCardDetail(t.Context(), card.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ColumnID != flow.review || got.ClaimActive || got.Branch == "" || !strings.Contains(got.Description, "- [x] Implementation") {
		t.Fatalf("expected an unclaimed task with a branch and task items in review: %+v", got.Card)
	}
	if commit, err := gitOutput(t.Context(), board.ProjectPath, "show", got.Branch+":feature.txt"); err != nil || commit != "dispatch integration" {
		t.Fatalf("branch content %q, error %v", commit, err)
	}
}

// TestDesktopDispatchExplainsPreparationFailure 验证准备宿主失败时留下可定位的说明。
func TestDesktopDispatchExplainsPreparationFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable fixtures are POSIX shell scripts")
	}
	for _, tt := range []struct {
		name, script, want string
		worktree           bool
	}{
		{
			name: "missing-node", want: "找不到 Node.js",
			script: `printf '%s\n' 'env: node: No such file or directory' 'private provider diagnostic' >&2; exit 127`,
		},
		{
			name: "invalid-execution", want: "没有给出可确认的结果",
			script: `printf '%s\n' 'private provider diagnostic' >&2; exit 1`,
		},
		{
			name: "worktree", want: "无法准备任务工作树", worktree: true,
			script: `while [ "$#" -gt 1 ]; do
  if [ "$1" = '--output-last-message' ]; then
    printf '%s' '{"outcome":"plan","summary":"Plan accepted","items":""}' > "$2"
    exit 0
  fi
  shift
done
exit 1`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			core, human, board, flow := newDispatchTestBoard(t)
			card, err := core.CreateCard(t.Context(), human, board.ID, kanban.CreateCardInput{Title: "Implement", ColumnID: flow.dev})
			if err != nil {
				t.Fatal(err)
			}
			if tt.worktree {
				dir, err := taskWorktreePath(board.ProjectPath, card.Key)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			bin := t.TempDir()
			t.Setenv("PATH", strings.Join([]string{bin, "/usr/bin", "/bin"}, string(os.PathListSeparator)))
			if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\n"+tt.script+"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			run := dispatchRun{core: core, host: localDispatchHost, text: func() desktopText { return desktopTexts["zh-CN"] }}
			job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
			if err := run.handle(t.Context(), job, nil); err == nil {
				t.Fatal("expected preparation failure")
			}
			got, err := core.GetCardDetail(t.Context(), card.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.ClaimActive || got.ColumnID != flow.dev || tt.worktree != (got.Branch == "") {
				t.Fatalf("expected unclaimed, safely prepared development task: %+v", got.Card)
			}
			if len(got.Comments) == 0 {
				t.Fatal("expected a preparation failure comment")
			}
			comment := got.Comments[len(got.Comments)-1].Body
			if !strings.Contains(comment, tt.want) || strings.Contains(comment, "private provider diagnostic") {
				t.Fatalf("unexpected failure comment: %q", comment)
			}
		})
	}
}

// TestDesktopDispatchResumesOnlySameTaskAndStage 验证四种宿主仅续接同任务同阶段会话，并传递更新后的模型和 effort。
func TestDesktopDispatchResumesOnlySameTaskAndStage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable fixtures are POSIX shell scripts")
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	// 模拟四种 CLI 的会话协议，同时验证首次运行和续接都收到当前工程师的模型与 effort。
	const thread = "8f15b56c-cdc3-45e5-8feb-e3b8dd62fd33"
	codex := `#!/bin/sh
resume=no
last=''
readonly=no
model=''
effort=''
while [ "$#" -gt 0 ]; do
  case "$1" in
    resume) resume=yes ;;
    --model) model="$2"; shift ;;
    model_reasoning_effort=*) effort="$1" ;;
    'sandbox_mode="read-only"') readonly=yes ;;
    --output-last-message) last="$2"; shift ;;
    ` + thread + `) test "$resume" = yes || exit 2 ;;
  esac
  shift
done
test "$readonly" = yes || exit 2
test "$model" = "$SLATE_TEST_MODEL" && test "$effort" = "model_reasoning_effort=\"$SLATE_TEST_EFFORT\"" || exit 2
printf '%s\n' '{"type":"thread.started","thread_id":"` + thread + `"}'
printf '{"outcome":"ready","summary":"%s","items":""}' "$resume" > "$last"
`
	claude := `#!/bin/sh
resume=no
id=''
mode=''
model=''
effort=''
while [ "$#" -gt 0 ]; do
  case "$1" in
    --model) model="$2"; shift ;;
    --effort) effort="$2"; shift ;;
    --resume) resume=yes; id="$2"; shift ;;
    --session-id) id="$2"; shift ;;
    --permission-mode) mode="$2"; shift ;;
    --dangerously-skip-permissions) mode=dangerously-skip-permissions ;;
    --name) test "$2" = "DISP-42 · review" || exit 2; shift ;;
  esac
  shift
done
test -n "$id" && test "$mode" = plan || exit 2
test "$model" = "$SLATE_TEST_MODEL" && test "$effort" = "$SLATE_TEST_EFFORT" || exit 2
printf '{"is_error":false,"session_id":"%s","result":"{\\"outcome\\":\\"ready\\",\\"summary\\":\\"%s\\",\\"items\\":\\"\\"}"}' "$id" "$resume"
`
	pi := `#!/bin/sh
resume=no
scope=''
tools=''
model=''
effort=''
while [ "$#" -gt 0 ]; do
  case "$1" in
    --model) model="$2"; shift ;;
    --thinking) effort="$2"; shift ;;
    --continue) resume=yes ;;
    --session-dir) scope="$2"; shift ;;
    --tools) tools="$2"; shift ;;
    --name) test "$2" = "DISP-42 · review" || exit 2; shift ;;
  esac
  shift
done
test -d "$scope" && test "$tools" = read,grep,find,ls || exit 2
test "$model" = "$SLATE_TEST_MODEL" && test "$effort" = "$SLATE_TEST_EFFORT" || exit 2
if [ "$resume" = yes ]; then
  test -f "$scope/prior" || exit 2
else
  test ! -f "$scope/prior" || exit 2
  touch "$scope/prior"
fi
printf '{"outcome":"ready","summary":"%s","items":""}' "$resume"
`
	for name, content := range map[string]string{"codex": codex, "claude": claude, "pi": pi, "omp": pi} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, host := range []string{"codex", "claude", "pi", "on-my-pi"} {
		t.Run(host, func(t *testing.T) {
			job := dispatchJob{profile: testDispatchProfile(host), project: dir, review: true}
			root := filepath.Join(dir, "sessions")
			run := func(want string) {
				session, err := taskDispatchSession(root, job, "DISP-42")
				if err != nil {
					t.Fatal(err)
				}
				t.Setenv("SLATE_TEST_MODEL", job.profile.Model)
				t.Setenv("SLATE_TEST_EFFORT", job.profile.Effort)
				reply, err := localDispatchHost(t.Context(), job.profile, dir, "review", true, session)
				if err != nil || reply.Summary != want {
					t.Fatalf("expected resume=%s, got %#v (%v)", want, reply, err)
				}
			}
			run("no")
			job.profile.Model, job.profile.Effort = "updated-model", "high"
			run("yes")
			review, err := taskDispatchSession(root, job, "DISP-42")
			if err != nil {
				t.Fatal(err)
			}
			job.review = false
			dev, err := taskDispatchSession(root, job, "DISP-42")
			if err != nil {
				t.Fatal(err)
			}
			if dev.dir == review.dir || dev.name == review.name {
				t.Fatal("review would resume a development session")
			}
		})
	}
}

// 宿主执行期间人评论了任务，随后宿主出错：宿主没看到新评论，所以按"人改了任务"立即重排，
// 不留需要人确认的状态；正常停止时只留一条说明，写在人工评论之后。
func TestDesktopDispatchHumanCommentDuringFailedRunRequeuesOrLeavesNote(t *testing.T) {
	for _, tc := range []struct {
		name string
		stop bool
	}{{"host error", false}, {"graceful stop", true}} {
		t.Run(tc.name, func(t *testing.T) {
			verifyFailedRunAfterHumanComment(t, tc.stop)
		})
	}
}

// verifyFailedRunAfterHumanComment 验证失败执行期间收到人工评论后的续做行为。
func verifyFailedRunAfterHumanComment(t *testing.T, stopAfterComment bool) {
	t.Helper()
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Uncertain implementation", ColumnID: flow.dev})
	if err != nil {
		t.Fatal(err)
	}
	watched := watchDispatchHumanComment(core, card.ID)
	seen := watched.seen
	reached := make(chan struct{})
	var count atomic.Int32
	host := func(ctx context.Context, _ dispatchProfile, dir, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		attempt := count.Add(1)
		if readOnly {
			return dispatchReply{Outcome: "plan", Summary: "Prepared plan"}, nil
		}
		if attempt == 1 {
			if _, err := core.AddComment(ctx, human, card.ID, "Follow-up while the host is executing."); err != nil {
				return dispatchReply{}, err
			}
			select {
			case <-seen:
			case <-ctx.Done():
				return dispatchReply{}, ctx.Err()
			}
			close(reached)
			if stopAfterComment {
				<-ctx.Done()
				return dispatchReply{}, ctx.Err()
			}
			return dispatchReply{}, errUnconfirmedRun
		}
		if err := os.WriteFile(filepath.Join(dir, "done.txt"), []byte("done"), 0o600); err != nil {
			return dispatchReply{}, err
		}
		return dispatchReply{Outcome: outcomeReady, Summary: "Finished with the follow-up", Items: "- [x] Done"}, nil
	}
	stop := startDispatchFixture(t, watched, board, host)
	if stopAfterComment {
		select {
		case <-reached:
		case <-time.After(3 * time.Second):
			t.Fatal("host did not read the follow-up event")
		}
		stop()
		waitDesktopCheck(t, func() bool {
			current, err := core.GetCardDetail(ctx, card.ID)
			return err == nil && !current.ClaimActive && lastDesktopComment(current) == desktopTexts["en"].dispatchCanceled
		})
		if count.Load() != 1 {
			t.Fatalf("expected one execution, got %d host calls", count.Load())
		}
		return
	}
	waitDesktopCheck(t, func() bool {
		current, err := core.GetCardDetail(ctx, card.ID)
		return err == nil && current.ColumnID == flow.review && !current.ClaimActive && lastDesktopMarker(current) == completedDevelopment
	})
	if count.Load() != 2 {
		t.Fatalf("expected a second execution after the follow-up, got %d host calls", count.Load())
	}
}

// startDispatchRunFixture 启动真实调度循环，并在用例结束时等待订阅和工程师退出。
func startDispatchRunFixture(t *testing.T, dispatch *dispatchRun) func() {
	t.Helper()
	if dispatch.installed == nil {
		dispatch.installed = testInstalledHosts
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatch.run(ctx)
	}()
	stop := func() { cancel(); <-done }
	t.Cleanup(stop)
	return stop
}

// startDispatchFixture 启动隔离的全局调度夹具，配置指定研发工程师并返回清理函数。
func startDispatchFixture(t *testing.T, core dispatchCore, board *kanban.BoardDetail, host dispatchHost) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	dispatch := dispatchRun{
		core: core, config: dispatchConfig{Profiles: testDispatchProfiles(map[int64]string{board.Engineers[0].ID: "codex"})},
		host: host, installed: testInstalledHosts, update: func(int64, engineerStatus) {},
	}
	go func() {
		defer close(done)
		dispatch.run(ctx)
	}()
	stop := func() { cancel(); <-done }
	t.Cleanup(stop)
	return stop
}

// dispatchObservedCore 在指定事件读到后标记快照刷新，可选地延迟事件读取以控制通知时序。
type dispatchObservedCore struct {
	dispatchCore
	match       func(*kanban.Event) bool
	allowRead   <-chan struct{}
	seen        chan struct{}
	eventSeq    atomic.Int64
	snapshotSeq atomic.Int64
	once        sync.Once
}

// watchDispatchHumanComment 观察指定任务的人工评论，让宿主可等到调度器看见新要求。
func watchDispatchHumanComment(core dispatchCore, cardID int64) *dispatchObservedCore {
	return &dispatchObservedCore{dispatchCore: core, seen: make(chan struct{}), match: func(ev *kanban.Event) bool {
		return ev.CardID == cardID && ev.Type == kanban.EventCommentAdded && ev.ActorKind == string(kanban.ActorHuman)
	}}
}

// watchDispatchMove 观察指定任务的移列，让测试能确定移列事件已被读取。
func watchDispatchMove(core dispatchCore, cardID int64) *dispatchObservedCore {
	return &dispatchObservedCore{dispatchCore: core, seen: make(chan struct{}), match: func(ev *kanban.Event) bool {
		return ev.CardID == cardID && ev.Type == kanban.EventCardMoved
	}}
}

// ListEvents 保留真实事件查询，仅按测试需要拦住读入或记录事件到达。
func (c *dispatchObservedCore) ListEvents(ctx context.Context, boardID, seq int64, limit int) (*kanban.EventPage, error) {
	if c.allowRead != nil {
		select {
		case <-c.allowRead:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	page, err := c.dispatchCore.ListEvents(ctx, boardID, seq, limit)
	if err == nil {
		for _, event := range page.Events {
			if c.match(event) {
				c.eventSeq.CompareAndSwap(0, event.ID)
				break
			}
		}
	}
	return page, err
}

// An event may already be in the scheduler's snapshot before ListEvents
// returns. A successful cursor check then reuses it without another fetch.
func (c *dispatchObservedCore) observeSnapshot(seq int64) {
	if target := c.eventSeq.Load(); target > 0 && seq >= target {
		c.once.Do(func() { close(c.seen) })
	}
}

func (c *dispatchObservedCore) LatestSeq(ctx context.Context, boardID int64) (int64, error) {
	seq, err := c.dispatchCore.LatestSeq(ctx, boardID)
	if err == nil && seq == c.snapshotSeq.Load() {
		c.observeSnapshot(seq)
	}
	return seq, err
}

func (c *dispatchObservedCore) BoardSnapshot(ctx context.Context, boardID int64) (*kanban.Snapshot, error) {
	snapshot, err := c.dispatchCore.BoardSnapshot(ctx, boardID)
	if err == nil {
		c.snapshotSeq.Store(snapshot.Seq)
		c.observeSnapshot(snapshot.Seq)
	}
	return snapshot, err
}

// 上一个工作进程崩溃，只留下开始标记（租约已过期）：桌面端不需要任何人确认，直接再次派发。
// 宿主又失败时只留一条说明，并等卡片有新变化再派发，不会被坏宿主不停重试。
func TestDesktopDispatchCrashedExecutionResumesWithoutConfirmation(t *testing.T) {
	ctx := t.Context()
	now := time.Now()
	core, human, board, flow := newDispatchTestBoard(t, kanban.WithClock(func() time.Time { return now }))
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Crash recovery", ColumnID: flow.dev})
	if err != nil {
		t.Fatal(err)
	}
	previous := kanban.Actor{Kind: kanban.ActorAgent, Name: "desktop-prior"}
	job := dispatchJob{id: card.ID, engineer: *board.Engineers[0]}
	if _, err := core.ClaimCard(ctx, previous, card.ID, kanban.ClaimCardInput{EngineerID: job.engineer.ID, LeaseMinutes: 30}); err != nil {
		t.Fatal(err)
	}
	if _, err := core.AddCommentWithExt(ctx, previous, card.ID, "", markerExt(job.startedMarker())); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Hour) // The old worker never ran its cleanup.
	var calls atomic.Int32
	host := func(_ context.Context, _ dispatchProfile, _, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		calls.Add(1)
		if readOnly {
			return dispatchReply{Outcome: "plan", Summary: "Resumed without confirmation"}, nil
		}
		return dispatchReply{}, errUnconfirmedRun
	}
	startDispatchFixture(t, core, board, host)
	interrupted := func() bool {
		current, err := core.GetCardDetail(ctx, card.ID)
		return err == nil && !current.ClaimActive && lastDesktopComment(current) == desktopTexts["en"].dispatchInterrupted
	}
	waitDesktopCheck(t, interrupted)
	time.Sleep(100 * time.Millisecond)
	// 第一次执行和用完次数的自动重跑。
	if want := int32(1 + dispatchUnconfirmedRetries); calls.Load() != want {
		t.Fatalf("expected %d failed executions, got %d host calls", 1+dispatchUnconfirmedRetries, calls.Load())
	}
	if _, err := core.AddComment(ctx, human, card.ID, "Please try again."); err != nil {
		t.Fatal(err)
	}
	waitDesktopCheck(t, func() bool { return calls.Load() == 2*int32(1+dispatchUnconfirmedRetries) })
}

func TestDesktopDispatchProviderRefusalLeavesNoteOnlyWhenWorktreeChanged(t *testing.T) {
	for _, dirty := range []bool{false, true} {
		name := "unchanged worktree"
		if dirty {
			name = "changed worktree"
		}
		t.Run(name, func(t *testing.T) { verifyProviderRefusal(t, dirty) })
	}
}

// verifyProviderRefusal 验证宿主拒绝执行时依据工作树变化选择恢复处理。
func verifyProviderRefusal(t *testing.T, dirty bool) {
	t.Helper()
	core, human, board, flow := newDispatchTestBoard(t)
	card, err := core.CreateCard(t.Context(), human, board.ID, kanban.CreateCardInput{Title: "Provider limit", ColumnID: flow.dev})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var attempts int
	run := dispatchRun{
		core: core,
		host: func(_ context.Context, _ dispatchProfile, dir, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
			if readOnly {
				return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
			}
			attempts++
			if dirty {
				if err := os.WriteFile(filepath.Join(dir, "partial.txt"), []byte("partial"), 0o600); err != nil {
					return dispatchReply{}, err
				}
			}
			return dispatchReply{}, errProviderBackoff
		},
		update: func(_ int64, status engineerStatus) {
			if status.State == "unstable" && attempts == 2 {
				if time.Until(status.Retry) < 4*time.Minute {
					t.Errorf("missing formal retry delay: %v", status)
				}
				cancel()
			}
		},
	}
	job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	err = run.handle(ctx, job, nil)
	wantAttempts, wantNote, wantErr := 2, false, error(context.Canceled)
	if dirty {
		wantAttempts, wantNote, wantErr = 1, true, errUnconfirmedRun
	}
	if attempts != wantAttempts || !errors.Is(err, wantErr) {
		t.Fatalf("attempts=%d err=%v", attempts, err)
	}
	got, err := core.GetCardDetail(t.Context(), card.ID)
	if err != nil || got.ClaimActive || (lastDesktopComment(got) == desktopTexts["en"].dispatchInterrupted) != wantNote {
		t.Fatalf("incorrect state after provider refusal: %v", err)
	}
}

// 宿主改完文件但沙箱不允许它提交时，桌面端要代为提交；没有任何交付则仍视为失败。
func TestDispatchCommitCommitsPendingChanges(t *testing.T) {
	ctx := t.Context()
	repo := t.TempDir()
	t.Setenv("HOME", repo)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, args := range [][]string{{"init", "-b", "task"}, {"-c", "user.name=T", "-c", "user.email=t@e.l", "commit", "--allow-empty", "-m", "Initial"}} {
		if _, err := gitOutput(ctx, repo, args...); err != nil {
			t.Fatal(err)
		}
	}
	before, err := gitOutput(ctx, repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dispatchCommit(ctx, repo, "task", before, "SLATE-1 nothing"); err == nil {
		t.Fatal("clean tree without a new commit was accepted")
	}
	if _, err := dispatchCommit(ctx, repo, "other", before, "SLATE-1 wrong branch"); err == nil {
		t.Fatal("wrong branch was accepted")
	}
	if err := os.WriteFile(filepath.Join(repo, "feature.txt"), []byte("done\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	head, err := dispatchCommit(ctx, repo, "task", before, "SLATE-1 feature")
	if err != nil || head == before {
		t.Fatalf("pending change was not committed: head=%q err=%v", head, err)
	}
	if status, _ := gitOutput(ctx, repo, "status", "--porcelain"); status != "" {
		t.Fatalf("worktree still dirty: %q", status)
	}
	if subject, _ := gitOutput(ctx, repo, "log", "-1", "--format=%s"); subject != "SLATE-1 feature" {
		t.Fatalf("unexpected subject %q", subject)
	}
}

func TestDispatchReadyCommitRejectsUnprovenSavedWork(t *testing.T) {
	ctx := t.Context()
	repo := t.TempDir()
	t.Setenv("HOME", repo)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	git := func(args ...string) string {
		t.Helper()
		got, err := gitOutput(ctx, repo, args...)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	git("init", "-b", "task")
	git("-c", "user.name=T", "-c", "user.email=t@e.l", "commit", "--allow-empty", "-m", "Initial")
	base := git("rev-parse", "HEAD")
	git("-c", "user.name=T", "-c", "user.email=t@e.l", "commit", "--allow-empty", "-m", "Empty")
	empty := git("rev-parse", "HEAD")
	if _, err := dispatchReadyCommit(ctx, repo, "task", empty, empty, base, "No change"); err == nil {
		t.Fatal("empty historical commit cannot hand off")
	}
	if err := os.WriteFile(filepath.Join(repo, "feature.txt"), []byte("done"), 0o600); err != nil {
		t.Fatal(err)
	}
	head, err := dispatchCommit(ctx, repo, "task", empty, "feature")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ branch, baseline string }{{"other", base}, {"task", ""}, {"task", head}, {"task", "missing"}} {
		if _, err := dispatchReadyCommit(ctx, repo, tc.branch, head, head, tc.baseline, "No change"); err == nil {
			t.Fatalf("unproven saved work was accepted: %+v", tc)
		}
	}
	if got, err := dispatchReadyCommit(ctx, repo, "task", head, head, base, "No change"); err != nil || got != head {
		t.Fatalf("confirmed saved work was rejected: %q %v", got, err)
	}
}

// 宿主声明任务不需要改仓库时，分支、提交和工作树都原样不动才算数；任何一项变了都不能当作无改动交付。
func TestDispatchUnchanged(t *testing.T) {
	ctx := t.Context()
	git := func(t *testing.T, repo string, args ...string) {
		t.Helper()
		if _, err := gitOutput(ctx, repo, append([]string{"-c", "user.name=T", "-c", "user.email=t@e.l"}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	write := func(t *testing.T, repo, name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, tt := range map[string]struct {
		change  func(t *testing.T, repo string)
		wantErr bool
	}{
		"原样不动":    {func(*testing.T, string) {}, false},
		"新增未跟踪文件": {func(t *testing.T, repo string) { write(t, repo, "new.txt", "new\n") }, true},
		"修改已跟踪文件": {func(t *testing.T, repo string) { write(t, repo, "base.txt", "changed\n") }, true},
		"多出一个提交":  {func(t *testing.T, repo string) { git(t, repo, "commit", "--allow-empty", "-m", "Extra") }, true},
		"换到别的分支":  {func(t *testing.T, repo string) { git(t, repo, "switch", "-c", "other") }, true},
	} {
		t.Run(name, func(t *testing.T) {
			repo := t.TempDir()
			t.Setenv("HOME", repo)
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			git(t, repo, "init", "-b", "task")
			write(t, repo, "base.txt", "base\n")
			git(t, repo, "add", "base.txt")
			git(t, repo, "commit", "-m", "Initial")
			before, err := gitOutput(ctx, repo, "rev-parse", "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			tt.change(t, repo)
			if err := dispatchUnchanged(ctx, repo, "task", before); (err != nil) != tt.wantErr {
				t.Fatalf("wantErr=%v got %v", tt.wantErr, err)
			}
		})
	}
}

// 审查副本是游离 HEAD 的检出：提交没变且工作树干净才算原样不动，不要求停在某个分支上；
// 被 .gitignore 忽略的文件不算改动，其余任何新增、修改和提交都不行。
func TestCheckoutUnchanged(t *testing.T) {
	ctx := t.Context()
	git := func(t *testing.T, repo string, args ...string) {
		t.Helper()
		if _, err := gitOutput(ctx, repo, append([]string{"-c", "user.name=T", "-c", "user.email=t@e.l"}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	write := func(t *testing.T, repo, name, content string) {
		t.Helper()
		path := filepath.Join(repo, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, tt := range map[string]struct {
		change  func(t *testing.T, repo string)
		wantErr bool
	}{
		"原样不动":       {func(*testing.T, string) {}, false},
		"只多出被忽略的文件":  {func(t *testing.T, repo string) { write(t, repo, "build.log", "ignored\n") }, false},
		"新增未跟踪文件":    {func(t *testing.T, repo string) { write(t, repo, "new.txt", "new\n") }, true},
		"未跟踪文件在新目录里": {func(t *testing.T, repo string) { write(t, repo, "cache/new.txt", "new\n") }, true},
		"修改已跟踪文件":    {func(t *testing.T, repo string) { write(t, repo, "base.txt", "changed\n") }, true},
		"多出一个提交":     {func(t *testing.T, repo string) { git(t, repo, "commit", "--allow-empty", "-m", "Extra") }, true},
	} {
		t.Run(name, func(t *testing.T) {
			repo := t.TempDir()
			t.Setenv("HOME", repo)
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			git(t, repo, "init", "-b", "task")
			write(t, repo, "base.txt", "base\n")
			write(t, repo, ".gitignore", "*.log\n")
			git(t, repo, "add", "base.txt", ".gitignore")
			git(t, repo, "commit", "-m", "Initial")
			git(t, repo, "checkout", "--detach")
			before, err := gitOutput(ctx, repo, "rev-parse", "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			tt.change(t, repo)
			if err := checkoutUnchanged(ctx, repo, before); (err != nil) != tt.wantErr {
				t.Fatalf("wantErr=%v got %v", tt.wantErr, err)
			}
		})
	}
}

// 提交说明只取标题首行，并限制在固定长度内。
func TestDispatchCommitMessage(t *testing.T) {
	if got := dispatchCommitMessage("SLATE-9", "标题\n第二行"); got != "feat: 标题" {
		t.Fatalf("unexpected message %q", got)
	}
	if got := dispatchCommitMessage("SLATE-9", strings.Repeat("长", 200)); len([]rune(got)) != maxCommitSubjectRunes {
		t.Fatalf("message not truncated: %d runes", len([]rune(got)))
	}
}

// 保存被拒绝时，桥接接口要返回稳定的原因标识，前端据此显示具体提示。
func TestDesktopDispatchBridgeReportsRejectionCode(t *testing.T) {
	core, _, board, _ := newDispatchTestBoard(t)
	d := newDesktopDispatch(core, t.TempDir(), nil)
	t.Cleanup(d.close)
	handler := d.wrap("http://localhost:7070", http.NotFoundHandler())
	id := board.Engineers[0].ID
	for name, test := range map[string]struct {
		method, query, body, code string
	}{
		"no available engineer": {http.MethodPut, "", `{"enabled":true}`, "host"},
		"unknown tool":          {http.MethodPatch, fmt.Sprintf("?engineer_id=%d", id), `{"host":"unknown","model":"m"}`, "profile"},
		"invalid model":         {http.MethodPatch, fmt.Sprintf("?engineer_id=%d", id), `{"host":"codex","model":"--other-flag"}`, "profile"},
		"unknown effort":        {http.MethodPatch, fmt.Sprintf("?engineer_id=%d", id), `{"host":"claude","model":"sonnet","effort":"ultra"}`, "profile"},
		"unknown engineer":      {http.MethodPatch, "?engineer_id=999999", `{"host":"codex","model":"m"}`, "engineer"},
	} {
		req := httptest.NewRequest(test.method, d.path+test.query, strings.NewReader(test.body))
		req.Header.Set("Origin", "http://localhost:7070")
		req.Header.Set("X-Slate-Desktop", "dispatch")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		var body map[string]string
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if res.Code != http.StatusBadRequest || body["code"] != test.code {
			t.Errorf("%s: status %d body %v, want code %q", name, res.Code, body, test.code)
		}
	}
}

// lastDesktopMarker 返回任务最后一条评论带的派发标记，没有评论时返回空串。
func lastDesktopMarker(card *kanban.CardDetail) string {
	if len(card.Comments) == 0 {
		return ""
	}
	return commentMarker(card.Comments[len(card.Comments)-1])
}

// lastDesktopComment 返回任务最后一条评论的正文，没有评论时返回空串。
func lastDesktopComment(card *kanban.CardDetail) string {
	if len(card.Comments) == 0 {
		return ""
	}
	return card.Comments[len(card.Comments)-1].Body
}

// 审查结论 passed 时桌面端把任务移入完成列；waiting 表示要人补验，
// 留言后把任务移进收件箱等人处理，不停放在审查列。
func TestDesktopDispatchReviewOutcomeMovesCard(t *testing.T) {
	for _, tt := range []struct {
		outcome string
		column  func(dispatchFlow) int64
	}{
		{"passed", func(f dispatchFlow) int64 { return f.done }},
		{"waiting", func(f dispatchFlow) int64 { return f.inbox }},
	} {
		t.Run(tt.outcome, func(t *testing.T) {
			ctx := t.Context()
			core, human, board, flow := newDispatchTestBoard(t)
			if _, err := gitOutput(ctx, board.ProjectPath, "branch", "task-branch"); err != nil {
				t.Fatal(err)
			}
			card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Review me", ColumnID: flow.review, Branch: "task-branch"})
			if err != nil {
				t.Fatal(err)
			}
			formal := false
			run := dispatchRun{core: core, sessions: t.TempDir()}
			run.host = func(ctx context.Context, id dispatchProfile, dir, prompt string, readOnly bool, s dispatchSession) (dispatchReply, error) {
				formal = true
				if readOnly {
					t.Error("review host cannot build or test in its disposable checkout")
				}
				return dispatchReply{Outcome: tt.outcome, Summary: "Evidence"}, nil
			}
			job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
			if err := run.handle(ctx, job, nil); err != nil {
				t.Fatal(err)
			}
			got, err := core.GetCardDetail(ctx, card.ID)
			if err != nil || !formal || got.ColumnID != tt.column(flow) || got.PendingAcceptance != (tt.outcome == "passed") || got.ClaimActive ||
				lastDesktopMarker(got) != completedReview || lastDesktopComment(got) != "Evidence" {
				t.Fatalf("unexpected review result: formal=%v column=%d claim=%v err=%v", formal, got.ColumnID, got.ClaimActive, err)
			}
		})
	}
}

// newReviewHost 返回审查用的假宿主：正式审查阶段按顺序回放 outcomes
// （用完后一直回最后一个），同时记下正式审查被调用的次数，用来核对任务有没有被（重新）审查。
func newReviewHost(outcomes ...string) (dispatchHost, *atomic.Int32) {
	var formal atomic.Int32
	host := func(_ context.Context, _ dispatchProfile, _, prompt string, _ bool, _ dispatchSession) (dispatchReply, error) {
		n := int(formal.Add(1))
		return dispatchReply{Outcome: outcomes[min(n, len(outcomes))-1], Items: "Regression N/A: text fixture only", Summary: "Evidence"}, nil
	}
	return host, &formal
}

// 审查给出 waiting 后任务移进收件箱；人把它放回审查列，不用再留任何评论，
// 桌面端就会重新审查，这次通过则任务进入完成列。
func TestDesktopDispatchReviewRunsAgainWhenHumanRequeues(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	if _, err := gitOutput(ctx, board.ProjectPath, "branch", "task-branch"); err != nil {
		t.Fatal(err)
	}
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Review me", ColumnID: flow.review, Branch: "task-branch"})
	if err != nil {
		t.Fatal(err)
	}
	host, formal := newReviewHost("waiting", "passed")
	run := dispatchRun{core: core, sessions: t.TempDir(), host: host}
	job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}

	if err := run.handle(ctx, job, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ColumnID != flow.inbox {
		t.Fatalf("a waiting review must hand the card to the inbox: column=%d, want %d", got.ColumnID, flow.inbox)
	}
	if _, err := core.MoveCard(ctx, human, card.ID, kanban.MoveCardInput{ColumnID: flow.review}); err != nil {
		t.Fatal(err)
	}
	if err := run.handle(ctx, job, nil); err != nil {
		t.Fatalf("a card the human put back into review must be reviewed again without a comment: %v", err)
	}
	got, err = core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	if formal.Load() != 2 || !got.PendingAcceptance || !got.Done || got.ClaimActive {
		t.Fatalf("unexpected second review: formal=%d column=%d claim=%v", formal.Load(), got.ColumnID, got.ClaimActive)
	}
}

// 旧版本留下的停放状态：任务在审查列，最后一条派发标记是已审查，之后没有人评论。
// 升级后桌面端要自己把它拉起来重审，而不是显示待核对、等人评论。
func TestDesktopDispatchReviewPullsCardParkedByOlderVersion(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	if _, err := gitOutput(ctx, board.ProjectPath, "branch", "task-branch"); err != nil {
		t.Fatal(err)
	}
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Review me", ColumnID: flow.review, Branch: "task-branch"})
	if err != nil {
		t.Fatal(err)
	}
	reviewer := kanban.Actor{Kind: kanban.ActorAgent, Name: board.Engineers[2].Name}
	if _, err := core.AddCommentWithExt(ctx, reviewer, card.ID, "Earlier evidence", markerExt(completedReview)); err != nil {
		t.Fatal(err)
	}
	host, formal := newReviewHost("passed")
	run := dispatchRun{core: core, sessions: t.TempDir(), host: host}
	job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}

	if err := run.handle(ctx, job, nil); err != nil {
		t.Fatalf("a review parked by an older version was not pulled: %v", err)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	if formal.Load() != 1 || !got.PendingAcceptance || !got.Done || got.ClaimActive {
		t.Fatalf("unexpected pulled review: formal=%d column=%d claim=%v", formal.Load(), got.ColumnID, got.ClaimActive)
	}
}

// renewCountingCore 统计桌面端后台续租的次数（只续租的领取请求），用来核对租约有没有在续。
type renewCountingCore struct {
	dispatchCore
	renewals atomic.Int32
}

// ClaimCard 先数一下只续租的请求，再交给真正的实现。
func (c *renewCountingCore) ClaimCard(ctx context.Context, actor kanban.Actor, id int64, in kanban.ClaimCardInput) (*kanban.CardDetail, error) {
	if in.RenewOnly {
		c.renewals.Add(1)
	}
	return c.dispatchCore.ClaimCard(ctx, actor, id, in)
}

// Keep the response open for several heartbeat periods after the lease is
// cleared, as happens with a slow post-transaction detail read.
func (c *renewCountingCore) FinishCardWithExt(ctx context.Context, actor kanban.Actor, id int64, in kanban.FinishCardInput, ext string) (*kanban.CardDetail, error) {
	card, err := c.dispatchCore.FinishCardWithExt(ctx, actor, id, in, ext)
	if err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(80 * time.Millisecond):
		return card, nil
	}
}

// stallGitCommonDir 在 PATH 最前面放一个 git 包装脚本：查 git 公共目录时先睡 delay 秒再交给真 git，
// 模拟「访问项目目录被系统授权弹窗卡住」。
func stallGitCommonDir(t *testing.T, delay string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("包装脚本只在类 Unix 系统上可用")
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncase \"$*\" in\n*--git-common-dir*) sleep " + delay + " ;;\nesac\nexec '" + strings.ReplaceAll(realGit, "'", `'\''`) + "' \"$@\"\n"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// 第一次访问项目目录就可能被系统卡很久（例如 macOS 弹出文稿目录授权，人不在就一直等）。
// 后台续租必须在这之前就启动，否则卡住期间租约悄悄过期，一恢复整次派发就被中止。
func TestDesktopDispatchRenewsLeaseWhileProjectAccessIsBlocked(t *testing.T) {
	ctx := t.Context()
	// 时钟拨慢 25 分钟：领取后租约只剩约 5 分钟，后台马上需要续租。
	core, human, board, flow := newDispatchTestBoard(t, kanban.WithClock(func() time.Time { return time.Now().Add(-25 * time.Minute) }))
	if _, err := gitOutput(ctx, board.ProjectPath, "branch", "task-branch"); err != nil {
		t.Fatal(err)
	}
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Review me", ColumnID: flow.review, Branch: "task-branch"})
	if err != nil {
		t.Fatal(err)
	}
	stallGitCommonDir(t, "0.5")
	counting := &renewCountingCore{dispatchCore: core}
	run := dispatchRun{core: counting, sessions: t.TempDir(), renewEvery: 20 * time.Millisecond}
	run.host = func(_ context.Context, _ dispatchProfile, _, prompt string, _ bool, _ dispatchSession) (dispatchReply, error) {
		if counting.renewals.Load() == 0 {
			t.Error("lease was not renewed while the first project access was blocked")
		}
		return dispatchReply{Outcome: "passed", Items: "Regression N/A: text fixture only", Summary: "Evidence"}, nil
	}
	job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, job, nil); err != nil {
		t.Fatal(err)
	}
}

// 开工前的检查碰上上下文已取消（例如租约失效，后台续租中止了本次派发）时，
// 按「任务在准备期间变了」处理，调度器会马上重新安排；否则审查任务会被当成已处理而停放，要人去触发。
func TestDesktopDispatchInputCheckTreatsCancelAsSuperseded(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Review me", ColumnID: flow.review})
	if err != nil {
		t.Fatal(err)
	}
	job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
	if _, err := core.ClaimCard(ctx, job.actor(), card.ID, kanban.ClaimCardInput{EngineerID: job.engineer.ID, LeaseMinutes: dispatchLeaseMinutes}); err != nil {
		t.Fatal(err)
	}
	snapshotBeforeCancel, err := core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	run := dispatchRun{core: core}
	if _, err := run.checkDispatchInputs(canceled, job, snapshotBeforeCancel); !errors.Is(err, errDispatchSuperseded) {
		t.Fatalf("a canceled plan check must count as superseded, got %v", err)
	}
}

// 审查副本对宿主是可写的，跑完后桌面端要核对副本原样不动：留下文件或多出提交，
// 都说明审查过程不可信，不能据此把任务移入完成列；任务留在审查列，并留下待人核对的恢复留言。
func TestDesktopDispatchReviewRejectsChangedCheckout(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, dir string){
		"留下未跟踪文件": func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "stray.txt"), []byte("left behind"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"多出提交": func(t *testing.T, dir string) {
			if _, err := gitOutput(t.Context(), dir, "-c", "user.name=Test", "-c", "user.email=test@example.local", "commit", "--allow-empty", "-m", "Extra"); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			core, human, board, flow := newDispatchTestBoard(t)
			if _, err := gitOutput(ctx, board.ProjectPath, "branch", "task-branch"); err != nil {
				t.Fatal(err)
			}
			card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Review me", ColumnID: flow.review, Branch: "task-branch"})
			if err != nil {
				t.Fatal(err)
			}
			run := dispatchRun{core: core, sessions: t.TempDir()}
			run.host = func(_ context.Context, _ dispatchProfile, dir, prompt string, _ bool, _ dispatchSession) (dispatchReply, error) {
				change(t, dir)
				return dispatchReply{Outcome: "passed", Items: "Regression N/A: text fixture only", Summary: "Evidence"}, nil
			}
			job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
			if err := run.handle(ctx, job, nil); err == nil {
				t.Fatal("a review that changed its checkout was accepted")
			}
			got, err := core.GetCardDetail(ctx, card.ID)
			if err != nil || got.ColumnID != flow.review || got.ClaimActive || lastDesktopComment(got) != desktopTexts["en"].dispatchInterrupted {
				t.Fatalf("unexpected state after rejected review: err=%v card=%+v", err, got)
			}
		})
	}
}

// 新版本把派发标记放在评论扩展字段里，旧版本写在正文末行。取标记时两者都要认；
// 扩展字段存在时不再回头读正文，正文里的标记文字不能冒充。
func TestCommentMarkerReadsExtAndLegacyBody(t *testing.T) {
	job := dispatchJob{}
	for name, tt := range map[string]struct {
		comment *kanban.Comment
		want    string
	}{
		"扩展字段里的开始标记": {&kanban.Comment{Body: "", Ext: markerExt(job.startedMarker())}, job.startedMarker()},
		"旧版正文末行的标记":  {&kanban.Comment{Body: "note\n" + completedDevelopment}, completedDevelopment},
		"正文末行不能冒充标记": {&kanban.Comment{Body: "hello\n" + completedDevelopment, Ext: markerExt(job.startedMarker())}, job.startedMarker()},
		"扩展字段没有标记":   {&kanban.Comment{Body: "hello\n" + completedDevelopment, Ext: `{"other":"x"}`}, ""},
	} {
		if got := commentMarker(tt.comment); got != tt.want {
			t.Errorf("%s: got %q, want %q", name, got, tt.want)
		}
	}
}

// countCardEvents 统计看板活动里某个任务的某类事件有几条，用来核对领取、释放有没有重复。
func countCardEvents(t *testing.T, core kanban.Core, boardID, cardID int64, eventType string) int {
	t.Helper()
	page, err := core.ListActivity(t.Context(), boardID, kanban.ActivityQuery{
		ActivityFilter: kanban.ActivityFilter{Types: []string{eventType}, CardID: cardID},
	})
	if err != nil {
		t.Fatal(err)
	}
	return len(page.Events)
}

// 任务不需要改仓库时（例如只要求在评论区输出内容），宿主回 reported 也能正常交接：
// 摘要原样发成交接评论，任务进入审查列，分支上没有新提交；从待办开始的整个过程只领取一次，也没有中途释放。
func TestDesktopDispatchReportedOutcomeHandsOffWithoutCommit(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "在评论区输出当前时间", ColumnID: flow.todo})
	if err != nil {
		t.Fatal(err)
	}
	const answer = "当前时间：2026-11-25 09:52:20（北京时间）"
	run := dispatchRun{core: core, sessions: t.TempDir(), text: func() desktopText { return desktopTexts["zh-CN"] }}
	run.host = func(_ context.Context, _ dispatchProfile, _, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if readOnly {
			return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
		}
		return dispatchReply{Outcome: "reported", Summary: answer, Items: "- [x] 输出当前时间"}, nil
	}
	job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, job, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || got.ColumnID != flow.review || got.ClaimActive || got.Branch == "" ||
		lastDesktopMarker(got) != completedDevelopment || lastDesktopComment(got) != answer ||
		!strings.Contains(got.Description, "## 任务项\n\n- [x] 输出当前时间") {
		t.Fatalf("unexpected hand-off: err=%v card=%+v", err, got)
	}
	base, baseErr := gitOutput(ctx, board.ProjectPath, "rev-parse", "main")
	tip, tipErr := gitOutput(ctx, board.ProjectPath, "rev-parse", got.Branch)
	if baseErr != nil || tipErr != nil || base != tip {
		t.Fatalf("reported hand-off must not add commits: main=%q branch=%q errs=%v %v", base, tip, baseErr, tipErr)
	}
	if claimed := countCardEvents(t, core, board.ID, card.ID, kanban.EventCardClaimed); claimed != 1 {
		t.Errorf("want exactly one claim event, got %d", claimed)
	}
	if released := countCardEvents(t, core, board.ID, card.ID, kanban.EventCardReleased); released != 0 {
		t.Errorf("hand-off must not write a release event, got %d", released)
	}
}

// 宿主声称不需要改仓库，工作树里却留下了文件：结果不可信，不能进审查，
// 任务留在进行中，桌面端留下待人核对的恢复留言。
func TestDesktopDispatchReportedOutcomeRejectsChangedWorktree(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Report only", ColumnID: flow.dev})
	if err != nil {
		t.Fatal(err)
	}
	run := dispatchRun{core: core, sessions: t.TempDir()}
	run.host = func(_ context.Context, _ dispatchProfile, dir, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if readOnly {
			return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
		}
		if err := os.WriteFile(filepath.Join(dir, "stray.txt"), []byte("left behind"), 0o600); err != nil {
			return dispatchReply{}, err
		}
		return dispatchReply{Outcome: "reported", Summary: "Nothing to change", Items: "- [x] Report"}, nil
	}
	job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, job, nil); err == nil {
		t.Fatal("a reported hand-off with a changed worktree was accepted")
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || got.ColumnID != flow.dev || got.ClaimActive || lastDesktopComment(got) != desktopTexts["en"].dispatchUndelivered {
		t.Fatalf("unexpected state after rejected report: err=%v card=%+v", err, got)
	}
}

// TestDispatchValidationPlan 覆盖研发和审查两个阶段，避免宿主重复启动已覆盖的长测或跳过独立审核。
func TestDispatchValidationPlan(t *testing.T) {
	card := &kanban.CardDetail{CardView: &kanban.CardView{Card: &kanban.Card{Key: "DISP-1"}}}
	for _, review := range []bool{false, true} {
		{
			prompt := dispatchPrompt(dispatchJob{review: review}, card, "", "English")
			for _, rule := range []string{"actual caller", "final outcome", "time boundaries", "never defer", "shared paths", "stable final revision", "equivalent in-flight", "tested binary", "baseline", "first confirmed blocker", "independent verification"} {
				if !strings.Contains(prompt, rule) {
					t.Errorf("review=%t missing %q", review, rule)
				}
			}
		}
	}
}

// 提示词要把结果怎么回到看板讲清楚：摘要会被桌面端发成评论、不改仓库的任务回 reported、
// 实时信息自己用命令取、评审遇到无改动交接时去卡片上核对。
func TestDispatchPromptIdentifiesMainWorkspaceForMissingLocalConfig(t *testing.T) {
	card := &kanban.CardDetail{CardView: &kanban.CardView{Card: &kanban.Card{Key: "DISP-1", Title: "Verify UI"}}}
	project := filepath.Join(t.TempDir(), "main workspace")
	for _, review := range []bool{false, true} {
		prompt := dispatchPrompt(dispatchJob{project: project, review: review}, card, "", "English")
		for _, want := range []string{
			fmt.Sprintf("Main project workspace: %q.", project),
			"Never modify the main project workspace",
			"copy only the required missing file",
			"git check-ignore",
			"Do not overwrite existing files",
			"Do not commit or disclose credentials",
			"Review: remove only local files you copied",
		} {
			if !strings.Contains(prompt, want) {
				t.Errorf("review=%v: prompt missing %q", review, want)
			}
		}
	}
}

// TestDispatchPromptExplainsHowResultsReachTheBoard 核对各阶段提示，确保交付和审查都要求实际运行截图。
func TestDispatchPromptExplainsHowResultsReachTheBoard(t *testing.T) {
	engineer := kanban.Engineer{Name: "Atlas", Prompt: "Be careful."}
	card := &kanban.CardDetail{CardView: &kanban.CardView{Card: &kanban.Card{Key: "DISP-1", Title: "Report time"}}}
	for name, tt := range map[string]struct {
		job dispatchJob

		want    []string
		missing []string
	}{
		"development": {
			job: dispatchJob{engineer: engineer},
			want: []string{
				"Outcome must be ready, reported, blocked or continue.", "posts your summary on the card as a comment",
				"a shell command like date", "Return " + outcomeReported, "ready or reported result, items has one checked Markdown checkbox",
				"<!-- slate-delivery:solution -->", "precise programming terminology", "root cause", "一项一句", "Figma MCP",
				"for the desktop to commit", "Do not return " + outcomeReady, "proposal without implementation",
				"运行截图", "Figma", "slate-upload:shot.png",
				"before editing", "human return", "- [x] R1-01",
			},
			missing: []string{"Slate advisory planning only.", "Regression file:", "related regressions"},
		},
		"review": {
			job: dispatchJob{engineer: engineer, review: true},
			want: []string{
				"Outcome must be passed, failed, waiting or continue.", "no repository change", "posts your summary on the card as a comment",
				"rerun all related regressions", "Regression reuse:", "Regression file:", "disposable checkout", "build and run tests", "rejects the review",
				"运行截图", "Figma", "slate-upload:shot.png",
				"real user actions", "all unresolved blockers", "- [ ] R1-01 阻塞",
				"slate-delivery:evidence", "slate-delivery:risks", "slate-delivery:preview",
			},
			missing: []string{"Slate advisory planning only.", "return reported", "read-only", "slate-delivery:solution", "slate-delivery:result", "precise programming terminology"},
		},
	} {
		prompt := dispatchPrompt(tt.job, card, "[]", desktopTexts["en"].dispatchOutputLanguage)
		for _, want := range []string{"#167", "评论 ID 801"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("%s prompt lacks reference format %q", name, want)
			}
		}
		for _, want := range tt.want {
			if !strings.Contains(prompt, want) {
				t.Errorf("%s prompt lacks %q", name, want)
			}
		}
		for _, missing := range tt.missing {
			if strings.Contains(prompt, missing) {
				t.Errorf("%s prompt must not contain %q", name, missing)
			}
		}
	}
}

// 宿主执行期间人评论了任务：宿主已完成的改动要存成提交，任务带着暂缓标记重新排队，
// 不能要求人贴恢复码；下一轮在同一个工作树上接着做，最后一并交接。
func TestDesktopDispatchHumanCommentDuringRunKeepsWorkAndRequeues(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Edited while running", ColumnID: flow.dev})
	if err != nil {
		t.Fatal(err)
	}
	var formal atomic.Int32
	run := dispatchRun{core: core, sessions: t.TempDir(), text: func() desktopText { return desktopTexts["zh-CN"] }}
	run.host = func(ctx context.Context, _ dispatchProfile, dir, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if readOnly {
			return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
		}
		if formal.Add(1) == 1 {
			if err := os.WriteFile(filepath.Join(dir, "first.txt"), []byte("first"), 0o600); err != nil {
				return dispatchReply{}, err
			}
			if _, err := core.AddComment(ctx, human, card.ID, "Please also handle the second case."); err != nil {
				return dispatchReply{}, err
			}
			return dispatchReply{Outcome: outcomeReady, Summary: "First pass", Items: "- [x] Done"}, nil
		}
		if err := os.WriteFile(filepath.Join(dir, "second.txt"), []byte("second"), 0o600); err != nil {
			return dispatchReply{}, err
		}
		return dispatchReply{Outcome: outcomeReady, Summary: "Second pass", Items: "- [x] Done"}, nil
	}
	job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, job, nil); !errors.Is(err, errDispatchSuperseded) {
		t.Fatalf("want superseded, got %v", err)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || got.ColumnID != flow.dev || got.ClaimActive || got.Branch == "" ||
		lastDesktopMarker(got) != job.deferredMarker() {
		t.Fatalf("task must be requeued without recovery code: err=%v card=%+v", err, got)
	}
	if saved, err := gitOutput(ctx, board.ProjectPath, "ls-tree", "-r", "--name-only", got.Branch); err != nil || saved != "first.txt" {
		t.Fatalf("first pass must be committed on the task branch: %q %v", saved, err)
	}
	if err := run.handle(ctx, job, nil); err != nil {
		t.Fatal(err)
	}
	got, err = core.GetCardDetail(ctx, card.ID)
	if err != nil || got.ColumnID != flow.review || lastDesktopMarker(got) != completedDevelopment {
		t.Fatalf("second pass must hand off: err=%v card=%+v", err, got)
	}
	if files, err := gitOutput(ctx, board.ProjectPath, "ls-tree", "-r", "--name-only", got.Branch); err != nil || files != "first.txt\nsecond.txt" {
		t.Fatalf("both passes must be on the branch: %q %v", files, err)
	}
}

// 上一轮执行没有被确认，工作树里留下了未提交改动（宿主的半成品，或人手动改的文件）。
// 下一次派发不要求任何确认：先把这些改动存成 WIP 提交，宿主在其上继续并交接。
func TestDesktopDispatchResumeSavesLeftoverWork(t *testing.T) {
	for _, tc := range []struct {
		name    string
		crashes int // 执行阶段开头连续崩溃几次
	}{{"crashed host", dispatchUnconfirmedRetries + 1}, {"manual edit", 0}, {"recovers after one crash", 1}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			core, human, board, flow := newDispatchTestBoard(t)
			card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Interrupted run", ColumnID: flow.dev})
			if err != nil {
				t.Fatal(err)
			}
			var formal atomic.Int32
			run := dispatchRun{core: core, sessions: t.TempDir(), text: func() desktopText { return desktopTexts["zh-CN"] }}
			run.host = func(_ context.Context, _ dispatchProfile, dir, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
				if readOnly {
					return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
				}
				name := "second.txt"
				if int(formal.Add(1)) <= tc.crashes {
					name = "leftover.txt"
				}
				if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
					return dispatchReply{}, err
				}
				if name == "leftover.txt" {
					return dispatchReply{}, errUnconfirmedRun
				}
				return dispatchReply{Outcome: outcomeReady, Summary: "Resumed", Items: "- [x] Done"}, nil
			}
			job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
			want := "leftover.txt\nsecond.txt"
			if tc.crashes > dispatchUnconfirmedRetries {
				if err := run.handle(ctx, job, nil); !errors.Is(err, errUnconfirmedRun) {
					t.Fatalf("a crashed host must be unconfirmed, got %v", err)
				}
			} else if tc.crashes == 0 {
				// 人手动在任务工作树里留下一个未提交文件：先建出工作树。
				dir, err := taskWorktreePath(board.ProjectPath, "DISP-1")
				if err != nil {
					t.Fatal(err)
				}
				branch := "slate/disp-1-manual"
				if _, err := gitOutput(ctx, board.ProjectPath, "worktree", "add", "-b", branch, "--", dir, "HEAD"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "leftover.txt"), []byte("manual"), 0o600); err != nil {
					t.Fatal(err)
				}
				if _, err := core.UpdateCard(ctx, human, card.ID, kanban.UpdateCardInput{Branch: &branch}); err != nil {
					t.Fatal(err)
				}
			}
			if err := run.handle(ctx, job, nil); err != nil {
				t.Fatal(err)
			}
			got, err := core.GetCardDetail(ctx, card.ID)
			if err != nil || got.ColumnID != flow.review || lastDesktopMarker(got) != completedDevelopment {
				t.Fatalf("resumed run must hand off: err=%v card=%+v", err, got)
			}
			if files, err := gitOutput(ctx, board.ProjectPath, "ls-tree", "-r", "--name-only", got.Branch); err != nil || files != want {
				t.Fatalf("leftover and new work must both be on the branch: %q %v", files, err)
			}
			// 自动重跑在原工作树上接着做，半成品随最终交付一起提交，不会单独存 WIP。
			inPlace := tc.crashes > 0 && tc.crashes <= dispatchUnconfirmedRetries
			if subjects, err := gitOutput(ctx, board.ProjectPath, "log", "--format=%s", "-3", got.Branch); err != nil || (!inPlace && !strings.Contains(subjects, "chore: WIP ")) {
				t.Fatalf("leftover work must be saved as a WIP commit: %q %v", subjects, err)
			}
		})
	}
}

// Card data 给宿主时必须带上描述和全部评论，评论按 id 升序，方便宿主按时间读完整上下文。
func TestDispatchCardDataIncludesDescriptionAndComments(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	const desc = "需求正文"
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Card data", Description: desc, ColumnID: flow.todo})
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"first human note", "second human note", "third note"} {
		if _, err := core.AddComment(ctx, human, card.ID, body); err != nil {
			t.Fatal(err)
		}
	}
	detail, err := core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := dispatchCardDataForHost(detail)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Description string `json:"description"`
		Comments    []struct {
			ID   int64  `json:"id"`
			Body string `json:"body"`
		} `json:"comments"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Description != desc {
		t.Fatalf("description missing: %q", payload.Description)
	}
	if len(payload.Comments) != len(detail.Comments) {
		t.Fatalf("comments count %d, want %d", len(payload.Comments), len(detail.Comments))
	}
	for i := 1; i < len(payload.Comments); i++ {
		if payload.Comments[i].ID <= payload.Comments[i-1].ID {
			t.Fatalf("comments not sorted by id: %+v", payload.Comments)
		}
	}
	for i, comment := range detail.Comments {
		if payload.Comments[i].Body != comment.Body {
			t.Fatalf("comment %d body %q, want %q", i, payload.Comments[i].Body, comment.Body)
		}
	}
}

// 宿主回报 ready 却没有新提交时不能进审查，应留在进行中并说明未真正交付。
func TestDesktopDispatchReadyWithoutCommitStaysInDev(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "No commit", ColumnID: flow.dev})
	if err != nil {
		t.Fatal(err)
	}
	run := dispatchRun{core: core, sessions: t.TempDir(), text: func() desktopText { return desktopTexts["zh-CN"] }}
	run.host = func(_ context.Context, _ dispatchProfile, _, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if readOnly {
			return dispatchReply{Outcome: "plan", Summary: "Plan only"}, nil
		}
		return dispatchReply{Outcome: outcomeReady, Summary: "仅有方案、没有实现", Items: "- [x] 实现功能"}, nil
	}
	job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, job, nil); !errors.Is(err, errUnconfirmedRun) {
		t.Fatalf("want undelivered, got %v", err)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || got.ColumnID != flow.dev || got.ClaimActive || lastDesktopComment(got) != desktopTexts["zh-CN"].dispatchUndelivered {
		t.Fatalf("ready without commit must stay in dev: err=%v card=%+v", err, got)
	}
}

// 已失败的研发轮次可能已实现功能；续领时 WIP 被保存，新的 Agent 只需复验。
func TestDesktopDispatchReadyWithSavedWork(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Resume existing implementation", ColumnID: flow.dev})
	if err != nil {
		t.Fatal(err)
	}
	var attempts int
	run := dispatchRun{core: core, sessions: t.TempDir(), text: func() desktopText { return desktopTexts["zh-CN"] }}
	run.host = func(ctx context.Context, _ dispatchProfile, dir, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if readOnly {
			return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
		}
		attempts++
		if attempts == 1 {
			if err := os.WriteFile(filepath.Join(dir, "feature.txt"), []byte("implemented"), 0o600); err != nil {
				return dispatchReply{}, err
			}
			return dispatchReply{Outcome: "blocked", Summary: "Only independent verification was missing"}, nil
		}
		if status, err := gitOutput(ctx, dir, "status", "--porcelain"); err != nil || status != "" {
			t.Fatalf("saved work must be clean: %q %v", status, err)
		}
		if got, err := os.ReadFile(filepath.Join(dir, "feature.txt")); err != nil || string(got) != "implemented" {
			t.Fatalf("saved feature missing: %q %v", got, err)
		}
		return dispatchReply{Outcome: outcomeReady, Summary: "Verified existing implementation", Items: "- [x] Implementation"}, nil
	}
	job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, job, nil); !errors.Is(err, errDispatchBlocked) {
		t.Fatalf("first run must be blocked: %v", err)
	}
	if err := run.handle(ctx, job, nil); err != nil {
		t.Fatalf("verified existing implementation must hand off: %v", err)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || got.ColumnID != flow.review || lastDesktopMarker(got) != completedDevelopment {
		t.Fatalf("resumed card did not enter review: %v %+v", err, got)
	}
	if count, err := gitOutput(ctx, board.ProjectPath, "rev-list", "--count", got.BaseSHA+".."+got.Branch); err != nil || count != "1" {
		t.Fatalf("handoff should not manufacture a second commit: %q %v", count, err)
	}
}

// 任务项未全部勾选完成时视为研发未完成，不能进审查。
func TestDesktopDispatchUncheckedItemsStaysInDev(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Partial", ColumnID: flow.dev})
	if err != nil {
		t.Fatal(err)
	}
	run := dispatchRun{core: core, sessions: t.TempDir(), text: func() desktopText { return desktopTexts["en"] }}
	run.host = func(_ context.Context, _ dispatchProfile, dir, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if readOnly {
			return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
		}
		if err := os.WriteFile(filepath.Join(dir, "done.txt"), []byte("ok"), 0o600); err != nil {
			return dispatchReply{}, err
		}
		return dispatchReply{Outcome: outcomeReady, Summary: "Half done", Items: "- [x] A\n- [ ] B"}, nil
	}
	job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, job, nil); !errors.Is(err, errUnconfirmedRun) {
		t.Fatalf("want undelivered, got %v", err)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || got.ColumnID != flow.dev || got.ClaimActive || lastDesktopComment(got) != desktopTexts["en"].dispatchUndelivered {
		t.Fatalf("unchecked items must stay in dev: err=%v card=%+v", err, got)
	}
}
