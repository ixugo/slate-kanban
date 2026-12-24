package desktop

import (
	"context"
	"encoding/json/v2"
	"sync"
	"time"

	"slate-kanban/internal/core/kanban"
)

// dispatchBoardObserver 合并尚未处理的看板变化。一个待处理批次只写一次唤醒信号。
type dispatchBoardObserver struct {
	wake    chan struct{}
	mu      sync.Mutex
	pending dispatchCardChanges
}

type dispatchCardChange struct {
	toColumn int64
	moveSeq  int64
	humanSeq int64
	agentSeq map[string]int64 // latest substantive comment of each distinct agent
}

type dispatchCardChanges map[int64]dispatchCardChange

// notify 按任务合并新事件，调度循环忙时只更新待处理批次，不等待它接收信号。
// 合并的开销与本批变化涉及的任务数成正比。
func (o *dispatchBoardObserver) notify(changes dispatchCardChanges) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.pending != nil {
		for id, change := range changes {
			previous := o.pending[id]
			if change.moveSeq > previous.moveSeq {
				previous.moveSeq, previous.toColumn = change.moveSeq, change.toColumn
			}
			previous.humanSeq = max(previous.humanSeq, change.humanSeq)
			for actor, seq := range change.agentSeq {
				if previous.agentSeq == nil {
					previous.agentSeq = make(map[string]int64)
				}
				previous.agentSeq[actor] = max(previous.agentSeq[actor], seq)
			}
			o.pending[id] = previous
		}
		return
	}
	o.pending = changes
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

// take 把已经唤醒调度循环的批次交给它处理，让后续变化可以再次唤醒。
func (o *dispatchBoardObserver) take() dispatchCardChanges {
	o.mu.Lock()
	defer o.mu.Unlock()
	changes := o.pending
	o.pending = nil
	return changes
}

// observeBoard 订阅进程内通知，按事件序号补读。定期刷新用于识别其他进程的写入和到期租约。
func (d *dispatchRun) observeBoard(ctx context.Context, boardID int64, changed <-chan struct{}, seq int64, observer *dispatchBoardObserver) {
	refresh := time.Tick(dispatchRefreshInterval)
	for {
		periodic := false
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-refresh:
			periodic = true
		}
		seq = d.readBoardChanges(ctx, boardID, seq, observer, periodic)
	}
}

// readBoardChanges 逐页消费新事件，重复广播只读游标之后的增量。
// 使用看板服务的默认分页大小，单次读 200 条，整轮处理开销与新事件数成正比。
func (d *dispatchRun) readBoardChanges(ctx context.Context, boardID, seq int64, observer *dispatchBoardObserver, refresh bool) int64 {
	changes := make(dispatchCardChanges)
	for {
		page, err := d.core.ListEvents(ctx, boardID, seq, 0)
		if err != nil {
			// 事件暂时读不到时仍重查当前快照，保留游标供下次补读。
			refresh = true
			break
		}
		refresh = refresh || page.Truncated
		for _, ev := range page.Events {
			if ev.ID <= seq {
				continue
			}
			seq = ev.ID
			if ev.Type == kanban.EventCommentAdded && ev.ActorKind != string(kanban.ActorHuman) && ev.ActorKind != string(kanban.ActorAgent) {
				continue
			}
			refresh = true
			changes.record(ev)
		}
		if !page.HasMore {
			seq = max(seq, page.Latest)
			break
		}
	}
	if refresh {
		observer.notify(changes)
	}
	return seq
}

// record 保存调度需要处理的移列目标和人工操作，其他事件只触发快照刷新。
func (changes dispatchCardChanges) record(ev *kanban.Event) {
	if ev.CardID <= 0 {
		return
	}
	human := ev.ActorKind == string(kanban.ActorHuman)
	change := changes[ev.CardID]
	if ev.Type == kanban.EventCardMoved {
		var move struct {
			ToID int64 `json:"to_id"`
		}
		if err := json.Unmarshal([]byte(ev.Payload), &move); err != nil || move.ToID <= 0 {
			return
		}
		change.toColumn, change.moveSeq = move.ToID, ev.ID
	} else if ev.Type == kanban.EventCommentAdded && ev.ActorKind == string(kanban.ActorAgent) && ev.Actor != "" {
		// The core emits this event only for nonempty comments; empty operational
		// markers do not wake blocked work.
		if change.agentSeq == nil {
			change.agentSeq = make(map[string]int64)
		}
		change.agentSeq[ev.Actor] = max(change.agentSeq[ev.Actor], ev.ID)
	} else if !human {
		return
	}
	if human {
		change.humanSeq = ev.ID
	}
	changes[ev.CardID] = change
}

// recheckSeq 取人工操作、研发移入事件及其他 Agent 的新反馈。
// 同一失败宿主自己的说明和进度绝不作为重新派发原因。
func (change dispatchCardChange) recheckSeq(flow dispatchFlow, worker string) int64 {
	seq := change.humanSeq
	if change.toColumn == flow.dev || change.toColumn == flow.todo {
		seq = max(seq, change.moveSeq)
	}
	if worker != "" {
		for actor, eventSeq := range change.agentSeq {
			if actor != worker {
				seq = max(seq, eventSeq)
			}
		}
	}
	return seq
}

// supersededBy 判断变化是否发生在故障之后，避免旧移列或旧评论重复启动任务。
func (block *dispatchBlock) supersededBy(seq int64) bool {
	return block.seq > 0 && seq > block.seq
}

// retryDue 判断宿主进程故障造成的屏蔽是否已到自动放行的时间；没有排期的屏蔽永远不到点。
func (block *dispatchBlock) retryDue() bool {
	return !block.retryAt.IsZero() && !time.Now().Before(block.retryAt)
}

// blockRetries 返回屏蔽记录里已经自动放行的次数，任务没有被屏蔽时为零。
func blockRetries(block *dispatchBlock) int {
	if block == nil {
		return 0
	}
	return block.retries
}

// apply 解除已结束任务的屏蔽，并保留活跃任务的新变化供完成通知核对。
// 处理开销与活跃任务数及本批变化涉及的任务数成正比。
func (changes dispatchCardChanges) apply(flow dispatchFlow, active map[int64]int64, names map[int64]string, activeChangeSeq map[int64]int64, blocked map[int64]*dispatchBlock) {
	if len(changes) == 0 {
		return
	}
	for engineerID, id := range active {
		if seq := changes[id].recheckSeq(flow, names[engineerID]); seq > activeChangeSeq[id] {
			activeChangeSeq[id] = seq
		}
	}
	for id, change := range changes {
		if block := blocked[id]; block != nil && block.supersededBy(change.recheckSeq(flow, block.actor)) {
			delete(blocked, id)
		}
	}
}

func blockFeedbackRecovery(block *dispatchBlock, version int64) *reviewFeedbackRecovery {
	if block == nil || block.version != version || !block.retryDue() {
		return nil
	}
	return block.feedbackRecovery
}
