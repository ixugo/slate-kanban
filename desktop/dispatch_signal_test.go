package desktop

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"slate-kanban/internal/core/kanban"
)

// dispatchSignalGateCore 把观察者读事件的第一次调用拦在中途，并在故障说明落库后停住，
// 让测试能在"说明已提交、租约还没释放"的窗口里插入人工移列，再在主循环刷新完之后放行观察者。
type dispatchSignalGateCore struct {
	dispatchCore
	cardID int64
	note   string
	// commentSaved 在故障说明提交后关闭；releaseComment 关闭后才让说明之后的租约释放继续。
	commentSaved, releaseComment chan struct{}
	// readPaused 在观察者拿到第一页事件后关闭；resumeRead 关闭后才让它返回。
	readPaused, resumeRead chan struct{}
	// releasedSeen 在快照里第一次看到目标任务位于 todo 且没有租约时关闭。
	releasedSeen         chan struct{}
	todo                 int64
	savedOnce, pauseOnce sync.Once
	seenOnce             sync.Once
}

// AddComment 在故障说明提交后停住，直到测试放行。
func (c *dispatchSignalGateCore) AddComment(ctx context.Context, actor kanban.Actor, id int64, body string) (*kanban.CommentWriteResult, error) {
	result, err := c.dispatchCore.AddComment(ctx, actor, id, body)
	if err == nil && id == c.cardID && body == c.note {
		c.savedOnce.Do(func() { close(c.commentSaved) })
		select {
		case <-c.releaseComment:
		case <-ctx.Done():
		}
	}
	return result, err
}

// ListEvents 只在第一次读到事件页后停住，之后的读取保持真实行为。
func (c *dispatchSignalGateCore) ListEvents(ctx context.Context, boardID, seq int64, limit int) (*kanban.EventPage, error) {
	page, err := c.dispatchCore.ListEvents(ctx, boardID, seq, limit)
	c.pauseOnce.Do(func() {
		close(c.readPaused)
		select {
		case <-c.resumeRead:
		case <-ctx.Done():
		}
	})
	return page, err
}

// BoardSnapshot 记录主循环何时刷新到"已移到待办且租约已释放"的任务。
func (c *dispatchSignalGateCore) BoardSnapshot(ctx context.Context, boardID int64) (*kanban.Snapshot, error) {
	snapshot, err := c.dispatchCore.BoardSnapshot(ctx, boardID)
	if err != nil {
		return nil, err
	}
	for _, card := range snapshot.Cards {
		if card.ID == c.cardID && card.ColumnID == c.todo && !card.ClaimActive {
			c.seenOnce.Do(func() { close(c.releasedSeen) })
		}
	}
	return snapshot, err
}

// TestDesktopDispatchObserverKeepsMoveSignalWhileReading 复现主循环抢走订阅信号的故障：
// 研发故障并留下说明后，人在租约释放前把任务拖回待办；此时观察者还在读更早的事件页。
// 主循环刷新快照不能吞掉"有新事件"的信号，否则观察者要等到 10 秒轮询才发现移列，任务白白停住。
func TestDesktopDispatchObserverKeepsMoveSignalWhileReading(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Move during observer read", ColumnID: flow.dev, Priority: 2})
	gate := &dispatchSignalGateCore{
		dispatchCore: core, cardID: card.ID, note: desktopTexts["en"].dispatchInterrupted, todo: flow.todo,
		commentSaved: make(chan struct{}), releaseComment: make(chan struct{}),
		readPaused: make(chan struct{}), resumeRead: make(chan struct{}), releasedSeen: make(chan struct{}),
	}
	allowRelease, allowRead := sync.OnceFunc(func() { close(gate.releaseComment) }), sync.OnceFunc(func() { close(gate.resumeRead) })
	defer allowRelease()
	defer allowRead()
	assigned := make(chan int64, 4)
	var formal atomic.Int32
	run := dispatchRun{
		core:     gate,
		config:   dispatchConfig{Profiles: testDispatchProfiles(map[int64]string{board.Engineers[0].ID: "codex"})},
		sessions: t.TempDir(), installed: testInstalledHosts,
		update: func(_ int64, status engineerStatus) {
			if status.State == "working" {
				select {
				case assigned <- status.CardID:
				case <-ctx.Done():
				}
			}
		},
		host: func(ctx context.Context, _ dispatchProfile, _, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
			switch {
			case strings.Contains(prompt, "Outcome must be keywords."):
				return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
			case readOnly:
				return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
			case formal.Add(1) == 1:
				return dispatchReply{}, errors.New("fixture host failed")
			}
			<-ctx.Done()
			return dispatchReply{}, ctx.Err()
		},
	}
	startDispatchRunFixture(t, &run)
	assertNextDispatch(t, assigned, card.ID)
	waitDispatchSignal(t, gate.readPaused, "observer did not start reading events")
	waitDispatchSignal(t, gate.commentSaved, "failure note was not saved")
	if _, err := core.MoveCard(ctx, human, card.ID, kanban.MoveCardInput{ColumnID: flow.todo}); err != nil {
		t.Fatal(err)
	}
	allowRelease()
	waitDispatchSignal(t, gate.releasedSeen, "scheduler did not refresh the moved and released card")
	allowRead()
	assertNextDispatch(t, assigned, card.ID)
}
