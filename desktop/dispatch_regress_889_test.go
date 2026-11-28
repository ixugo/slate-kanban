package desktop

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
)

// claimContestCore 让第一次领取成功后挂起，第二次领取则返回已被领取。
type claimContestCore struct {
	dispatchCore
	start   chan struct{}
	release chan struct{}
	active  atomic.Bool
}

// ClaimCard 模拟两路派发同时抢租约：一路占住不放，另一路被拒绝。
func (c *claimContestCore) ClaimCard(ctx context.Context, actor kanban.Actor, id int64, in kanban.ClaimCardInput) (*kanban.CardDetail, error) {
	select {
	case <-c.start:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if c.active.Load() {
		return nil, kanban.ErrCardClaimed
	}
	card, err := c.dispatchCore.ClaimCard(ctx, actor, id, in)
	if err != nil {
		return card, err
	}
	c.active.Store(true)
	select {
	case <-c.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return card, err
}

// TestDesktopDispatchFailedClaimDoesNotReleaseLease 验证没抢到租约的路不会释放另一路已持有的租约。
func TestDesktopDispatchFailedClaimDoesNotReleaseLease(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Contest the lease", ColumnID: flow.dev})
	contest := &claimContestCore{
		dispatchCore: core, start: make(chan struct{}), release: make(chan struct{}),
	}
	job := dispatchJob{
		id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"),
		flow: flow, project: board.ProjectPath,
	}
	run := dispatchRun{
		core: contest, sessions: t.TempDir(),
		host: func(ctx context.Context, _ dispatchProfile, _, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
			if readOnly {
				return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
			}
			return dispatchReply{}, errors.New("fixture stop")
		},
	}
	var workers sync.WaitGroup
	workers.Add(2)
	for range 2 {
		go func() {
			defer workers.Done()
			<-contest.start
			_ = run.handle(ctx, job, nil)
		}()
	}
	close(contest.start)
	deadline := time.After(dispatchNoticeTestTimeout)
	for !contest.active.Load() {
		select {
		case <-deadline:
			t.Fatal("one dispatch did not claim the card")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	time.Sleep(50 * time.Millisecond)
	detail, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || !detail.ClaimActive || detail.ClaimEngineerID != board.Engineers[0].ID {
		t.Fatalf("failed claim path cleared the active lease while the holder still works: %+v, %v", detail, err)
	}
	close(contest.release)
	workers.Wait()
}

// flakyDetailCore 在租约释放后第一次读取详情时故意失败。
type flakyDetailCore struct {
	dispatchCore
	failAfterRelease atomic.Bool
	failures         atomic.Int32
}

// ReleaseCard 在释放成功后标记下一次 GetCardDetail 失败。
func (c *flakyDetailCore) ReleaseCard(ctx context.Context, actor kanban.Actor, id int64) (kanban.ReleaseCardSnapshot, error) {
	snap, err := c.dispatchCore.ReleaseCard(ctx, actor, id)
	if err == nil && snap.Changed {
		c.failAfterRelease.Store(true)
	}
	return snap, err
}

// GetCardDetail 在租约释放后的首次读取里注入一次错误。
func (c *flakyDetailCore) GetCardDetail(ctx context.Context, id int64) (*kanban.CardDetail, error) {
	if c.failAfterRelease.Load() {
		c.failAfterRelease.Store(false)
		c.failures.Add(1)
		return nil, errors.New("fixture detail read failed")
	}
	return c.dispatchCore.GetCardDetail(ctx, id)
}

// TestDesktopDispatchFailureBaselineSurvivesDetailReadFailure 验证补读失败时仍保留屏蔽基准，不会立刻重派故障卡。
func TestDesktopDispatchFailureBaselineSurvivesDetailReadFailure(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	failed := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Detail read fails", ColumnID: flow.dev, Priority: 2})
	probe := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Other work", ColumnID: flow.dev, Priority: 1})
	flaky := &flakyDetailCore{dispatchCore: core}
	assigned := make(chan int64, 4)
	var round atomic.Int32
	run := dispatchRun{
		core: flaky, config: dispatchConfig{Profiles: testDispatchProfiles(map[int64]string{board.Engineers[0].ID: "codex"})}, installed: testInstalledHosts,
		sessions: t.TempDir(),
		update: func(_ int64, status engineerStatus) {
			if status.State == "working" {
				select {
				case assigned <- status.CardID:
				case <-ctx.Done():
				}
			}
		},
		host: func(ctx context.Context, _ dispatchProfile, _, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
			if readOnly {
				return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
			}
			if round.Add(1) == 1 {
				return dispatchReply{}, errors.New("fixture host failed")
			}
			<-ctx.Done()
			return dispatchReply{}, ctx.Err()
		},
	}
	startDispatchRunFixture(t, &run)
	assertNextDispatch(t, assigned, failed.ID)
	assertNextDispatch(t, assigned, probe.ID)
	if flaky.failures.Load() == 0 {
		t.Fatal("baseline finalize never hit the injected detail read failure")
	}
}

// delayedReleaseCore 在故障留言写入后、释放租约前暂停，复现留言与释放之间的移列竞态。
type delayedReleaseCore struct {
	dispatchCore
	failureWritten chan struct{}
	allowRelease   chan struct{}
	note           string
	once           sync.Once
}

// AddComment 在故障说明落库时通知测试，并沿用真实序号。
func (c *delayedReleaseCore) AddComment(ctx context.Context, actor kanban.Actor, id int64, body string) (*kanban.CommentWriteResult, error) {
	written, err := c.dispatchCore.AddComment(ctx, actor, id, body)
	if err == nil && strings.Contains(body, c.note) {
		c.once.Do(func() { close(c.failureWritten) })
	}
	return written, err
}

// ReleaseCard 在测试放行前阻塞，留出人工移列的窗口。
func (c *delayedReleaseCore) ReleaseCard(ctx context.Context, actor kanban.Actor, id int64) (kanban.ReleaseCardSnapshot, error) {
	select {
	case <-c.allowRelease:
	case <-ctx.Done():
		return kanban.ReleaseCardSnapshot{}, ctx.Err()
	}
	return c.dispatchCore.ReleaseCard(ctx, actor, id)
}

// TestDesktopDispatchMoveBetweenFailureCommentAndReleaseRequeues 验证留言已落库、租约未释放前的人工移列不会被吞掉。
func TestDesktopDispatchMoveBetweenFailureCommentAndReleaseRequeues(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	failed := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Pause before release", ColumnID: flow.dev, Priority: 2})
	deliverEvents, blockRecorded := make(chan struct{}), make(chan struct{})
	observed := watchDispatchMove(core, failed.ID)
	observed.allowRead = deliverEvents
	delayed := &delayedReleaseCore{
		dispatchCore:   observed,
		failureWritten: make(chan struct{}),
		allowRelease:   make(chan struct{}),
		note:           desktopTexts["en"].dispatchInterrupted,
	}
	recordBlock := sync.OnceFunc(func() { close(blockRecorded) })
	assigned := make(chan int64, 4)
	run := dispatchRun{
		core: delayed, config: dispatchConfig{Profiles: testDispatchProfiles(map[int64]string{board.Engineers[0].ID: "codex"})}, installed: testInstalledHosts,
		sessions: t.TempDir(),
		update: func(_ int64, status engineerStatus) {
			if status.State == "working" {
				select {
				case assigned <- status.CardID:
				case <-ctx.Done():
				}
			}
			if status.State == "blocked" {
				recordBlock()
			}
		},
		host: func(ctx context.Context, _ dispatchProfile, _, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
			if readOnly {
				return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
			}
			return dispatchReply{}, errors.New("fixture host failed")
		},
	}
	startDispatchRunFixture(t, &run)
	assertNextDispatch(t, assigned, failed.ID)
	waitDispatchSignal(t, delayed.failureWritten, "failure note was not written before release")
	if _, err := core.MoveCard(ctx, human, failed.ID, kanban.MoveCardInput{ColumnID: flow.todo}); err != nil {
		t.Fatal(err)
	}
	close(delayed.allowRelease)
	waitDispatchSignal(t, blockRecorded, "worker did not record the failure")
	close(deliverEvents)
	assertNextDispatch(t, assigned, failed.ID)
}
