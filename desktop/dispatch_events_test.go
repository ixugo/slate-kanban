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

// dispatchNoticeTestTimeout 短于调度轮询间隔，让测试能区分事件唤醒和轮询。
const dispatchNoticeTestTimeout = 5 * time.Second

// waitDispatchSignal 等待通知路径上的测试屏障。
func waitDispatchSignal(t *testing.T, signal <-chan struct{}, message string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(dispatchNoticeTestTimeout):
		t.Fatal(message)
	}
}

// dispatchEventPageCore 允许把同一事件重复送给观察者，模拟重复广播。
type dispatchEventPageCore struct {
	dispatchCore
	page *kanban.EventPage
}

// ListEvents 故意忽略游标，确保测试能检查观察者自身的事件去重。
func (c *dispatchEventPageCore) ListEvents(context.Context, int64, int64, int) (*kanban.EventPage, error) {
	return c.page, nil
}

// TestDesktopDispatchMoveWakeCoalesces 验证同一批移列只唤醒一次，旧事件重复送达也不会再次唤醒。
func TestDesktopDispatchMoveWakeCoalesces(t *testing.T) {
	ctx := t.Context()
	core := &dispatchEventPageCore{page: &kanban.EventPage{
		Latest: 11, Events: []*kanban.Event{{ID: 11, CardID: 2, Type: kanban.EventCardMoved, Payload: `{"to_id":2}`}},
	}}
	run := dispatchRun{core: core}
	observer := dispatchBoardObserver{wake: make(chan struct{}, 1)}
	boardID := int64(1)
	seq := run.readBoardChanges(ctx, boardID, 10, &observer, false)
	if seq != 11 || len(observer.wake) != 1 {
		t.Fatalf("expected one wake from the move, got cursor=%d wakes=%d", seq, len(observer.wake))
	}
	<-observer.wake
	// 调度循环已取到唤醒信号，尚未取走事件。最新目标要并入原批次。
	core.page = &kanban.EventPage{Latest: 13, Events: []*kanban.Event{
		{ID: 12, CardID: 2, Type: kanban.EventCardMoved, Payload: `{"to_id":3}`},
		{ID: 13, CardID: 2, Type: kanban.EventCardMoved, Payload: `{"to_id":"invalid"}`},
	}}
	seq = run.readBoardChanges(ctx, boardID, seq, &observer, false)
	if changes := observer.take(); seq != 13 || len(changes) != 1 || changes[2].toColumn != 3 || len(observer.wake) != 0 {
		t.Fatalf("move batch was not coalesced: cursor=%d changes=%v wakes=%d", seq, changes, len(observer.wake))
	}
	if got := run.readBoardChanges(ctx, boardID, seq, &observer, false); got != seq || len(observer.wake) != 0 {
		t.Fatalf("duplicate event advanced the cursor or woke the scheduler: cursor=%d wakes=%d", got, len(observer.wake))
	}
}

// TestDesktopDispatchMoveWakeAssignsWaitingDeveloper 用真实订阅验证两种目标列都能唤醒空闲研发。
func TestDesktopDispatchMoveWakeAssignsWaitingDeveloper(t *testing.T) {
	for _, target := range []string{"todo", "development"} {
		t.Run(target, func(t *testing.T) { verifyDispatchMoveWake(t, target == "todo") })
	}
}

// verifyDispatchMoveWake 保持宿主阻塞，只有看板事件能在测试超时前触发领取。
func verifyDispatchMoveWake(t *testing.T, toTodo bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	core, human, board, flow := newDispatchTestBoard(t)
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Moved by a person", ColumnID: flow.inbox})
	assigned := make(chan int64, 1)
	run := dispatchRun{
		core:      core,
		config:    dispatchConfig{Profiles: testDispatchProfiles(map[int64]string{board.Engineers[0].ID: "codex"})},
		installed: testInstalledHosts,
		sessions:  t.TempDir(),
		host: func(ctx context.Context, _ dispatchProfile, _, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
			if readOnly {
				return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
			}
			<-ctx.Done()
			return dispatchReply{}, ctx.Err()
		},
		update: func(_ int64, status engineerStatus) {
			if status.State == "working" {
				select {
				case assigned <- status.CardID:
				case <-ctx.Done():
				}
			}
		},
	}
	startDispatchRunFixture(t, &run)
	to := flow.dev
	if toTodo {
		to = flow.todo
	}
	if _, err := core.MoveCard(ctx, human, card.ID, kanban.MoveCardInput{ColumnID: to}); err != nil {
		t.Fatal(err)
	}
	assertNextDispatch(t, assigned, card.ID)
}

// TestDesktopDispatchOldMoveKeepsFailureBlocked 验证故障或缺少交付提交时，迟到的移列不会造成重复派发。
func TestDesktopDispatchOldMoveKeepsFailureBlocked(t *testing.T) {
	t.Run("host error", func(t *testing.T) { verifyDispatchOldMove(t, false) })
	t.Run("missing commit", func(t *testing.T) { verifyDispatchOldMove(t, true) })
}

// verifyDispatchOldMove 用下一张卡确认故障已处理，再放行旧移列，并检查下一次领取是否仍跳过故障卡。
func verifyDispatchOldMove(t *testing.T, missingCommit bool) {
	t.Helper()
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	failed := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Failed development", ColumnID: flow.todo, Priority: 2})
	probe := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Pause for event delivery", ColumnID: flow.dev})
	deliverEvents, finishProbe := make(chan struct{}), make(chan struct{})
	probeRunning := make(chan struct{})
	observed := watchDispatchMove(core, failed.ID)
	observed.allowRead = deliverEvents
	assigned := make(chan int64)
	run := dispatchRun{
		core:     observed,
		config:   dispatchConfig{Profiles: testDispatchProfiles(map[int64]string{board.Engineers[0].ID: "codex"})},
		sessions: t.TempDir(), installed: testInstalledHosts,
		host: faultDispatchHost(missingCommit, finishProbe, probeRunning),
		update: func(_ int64, status engineerStatus) {
			if status.State == "working" {
				select {
				case assigned <- status.CardID:
				case <-ctx.Done():
				}
			}
		},
	}
	startDispatchRunFixture(t, &run)
	assertNextDispatch(t, assigned, failed.ID)
	assertNextDispatch(t, assigned, probe.ID)
	note := desktopTexts["en"].dispatchInterrupted
	if missingCommit {
		note = desktopTexts["en"].dispatchUndelivered
	}
	detail, err := core.GetCardDetail(ctx, failed.ID)
	if err != nil || detail.ColumnID != flow.dev || detail.ClaimActive || lastDesktopComment(detail) != note {
		t.Fatalf("failed run did not release the claim and record the failure: %+v, %v", detail, err)
	}
	close(deliverEvents)
	waitDispatchSignal(t, observed.seen, "scheduler did not read the old move after the failure")
	waitDispatchSignal(t, probeRunning, "probe did not reach the host")
	next := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Another available task", ColumnID: flow.dev})
	close(finishProbe)
	assertNextDispatch(t, assigned, next.ID)
	// 人把任务移回研发列后，可以重新领取这张已暂停的任务。
	for _, to := range []int64{flow.inbox, flow.todo} {
		if _, err := core.MoveCard(ctx, human, failed.ID, kanban.MoveCardInput{ColumnID: to}); err != nil {
			t.Fatal(err)
		}
	}
	assertNextDispatch(t, assigned, failed.ID)
}

// faultDispatchHost 让指定任务出错，其他卡片等待旧事件处理完后正常交接。
func faultDispatchHost(missingCommit bool, proceed <-chan struct{}, running chan struct{}) dispatchHost {
	// This fixture has one worker. The first non-planning run is the failed
	// card (asserted by the caller). Its title may appear in later history.
	first := true
	notify := sync.OnceFunc(func() { close(running) })
	return func(ctx context.Context, _ dispatchProfile, _, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		switch {
		case strings.Contains(prompt, "Outcome must be keywords."):
			return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
		case readOnly:
			return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
		case first:
			first = false
			if missingCommit {
				return dispatchReply{Outcome: outcomeReady, Summary: "Claims to have implemented", Items: "- [x] Implement"}, nil
			}
			return dispatchReply{}, errors.New("fixture host failed")
		}
		notify()
		select {
		case <-proceed:
			return dispatchReply{Outcome: outcomeReported, Summary: "Report", Items: "- [x] Report"}, nil
		case <-ctx.Done():
			return dispatchReply{}, ctx.Err()
		}
	}
}

// assertNextDispatch 检查工程师接到的下一张卡，防止更高优先级的故障卡被提前重派。
func assertNextDispatch(t *testing.T, assigned <-chan int64, want int64) {
	t.Helper()
	select {
	case id := <-assigned:
		if id != want {
			t.Fatalf("dispatched card %d, want %d", id, want)
		}
	case <-time.After(dispatchNoticeTestTimeout):
		t.Fatalf("card %d was not dispatched", want)
	}
}

// TestDesktopDispatchMoveBeforeFailureCompletionRequeues 验证故障留言和租约释放已落库后、完成通知排队前的人工移列仍能唤醒重派。
func TestDesktopDispatchMoveBeforeFailureCompletionRequeues(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	failed := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Race on failure", ColumnID: flow.dev, Priority: 2})
	createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Lower priority", ColumnID: flow.dev, Priority: 1})
	deliverEvents, blockRecorded, moved := make(chan struct{}), make(chan struct{}), make(chan struct{})
	observed := watchDispatchMove(core, failed.ID)
	observed.allowRead = deliverEvents
	recordBlock := sync.OnceFunc(func() { close(blockRecorded) })
	assigned := make(chan int64, 4)
	run := dispatchRun{
		core:     observed,
		config:   dispatchConfig{Profiles: testDispatchProfiles(map[int64]string{board.Engineers[0].ID: "codex"})},
		sessions: t.TempDir(), installed: testInstalledHosts,
		update: func(_ int64, status engineerStatus) {
			if status.State == "working" {
				select {
				case assigned <- status.CardID:
				case <-ctx.Done():
				}
			}
			if status.State == "blocked" {
				recordBlock()
				select {
				case <-moved:
				case <-ctx.Done():
				}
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
	waitDispatchSignal(t, blockRecorded, "worker did not record the failure")
	if _, err := core.MoveCard(ctx, human, failed.ID, kanban.MoveCardInput{ColumnID: flow.todo}); err != nil {
		t.Fatal(err)
	}
	close(moved)
	close(deliverEvents)
	assertNextDispatch(t, assigned, failed.ID)
}

// TestDesktopDispatchCommentBeforeFailureCompletionRequeues 验证故障后新增的评论可以先于完成通知到达。
func TestDesktopDispatchCommentBeforeFailureCompletionRequeues(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Retry with feedback", ColumnID: flow.dev})
	deliverEvents, blockRecorded, restarted := make(chan struct{}), make(chan struct{}), make(chan struct{})
	observed := watchDispatchHumanComment(core, card.ID)
	observed.allowRead = deliverEvents
	recordBlock := sync.OnceFunc(func() { close(blockRecorded) })
	var formal atomic.Int32
	run := dispatchRun{
		core:     observed,
		config:   dispatchConfig{Profiles: testDispatchProfiles(map[int64]string{board.Engineers[0].ID: "codex"})},
		sessions: t.TempDir(), installed: testInstalledHosts,
		update: func(_ int64, status engineerStatus) {
			if status.State == "blocked" {
				recordBlock()
				select {
				case <-observed.seen:
				case <-ctx.Done():
				}
			}
		},
		host: func(ctx context.Context, _ dispatchProfile, _, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
			if readOnly {
				return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
			}
			if formal.Add(1) == 1 {
				return dispatchReply{}, errors.New("fixture host failed")
			}
			close(restarted)
			<-ctx.Done()
			return dispatchReply{}, ctx.Err()
		},
	}
	startDispatchRunFixture(t, &run)
	waitDispatchSignal(t, blockRecorded, "worker did not record the failure")
	if _, err := core.AddComment(ctx, human, card.ID, "Please retry."); err != nil {
		t.Fatal(err)
	}
	close(deliverEvents)
	waitDispatchSignal(t, restarted, "new comment was lost while the failure completion was pending")
}
