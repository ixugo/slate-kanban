package kanban

import (
	"context"
	"sync"
	"time"
)

// 容许两次常规的 50 秒守候周期。过期只说明未收到心跳，不代表没有任务。
const dispatchTTL = 2 * time.Minute

// DispatchCapacity 是桌面调度实际选人时的本板状态，不保留其他项目的任务信息。
type DispatchCapacity struct {
	Reviews  map[int64]*ReviewRisk
	Ready    map[int64]bool
	Busy     map[int64]bool
	Blocked  map[int64]int64
	Reserved map[int64]bool
	Valid    bool
}

// 每板只保存最近的桌面和 MCP 两份信号，服务重启后回到未知。
type dispatchPulse struct {
	desktop, mcp, assigned time.Time
	capacity               DispatchCapacity
}

type dispatchTracker struct {
	mu     sync.Mutex
	paused bool
	boards map[int64]dispatchPulse
}

// DispatchRow 只传本板的任务 ID，避免泄露其他项目的占用明细。
type DispatchRow struct {
	WaitSeconds *int64      `json:"wait_seconds,omitempty"`
	Risk        *ReviewRisk `json:"risk,omitempty"`
	CardID      int64       `json:"card_id"`
	Reason      string      `json:"reason"`
}

// DispatchReport 分开呈现心跳、派发和领取三个独立信号。
type DispatchReport struct {
	Desktop      string        `json:"desktop"`
	DesktopAt    *time.Time    `json:"desktop_at,omitempty"`
	MCP          string        `json:"mcp"`
	MCPAt        *time.Time    `json:"mcp_at,omitempty"`
	LastDispatch *time.Time    `json:"last_dispatch,omitempty"`
	LastClaim    *time.Time    `json:"last_claim,omitempty"`
	Eligible     int           `json:"eligible"`
	Queue        []DispatchRow `json:"queue"`
}

// DesktopPulse 仅由本机派发循环调用，接管本轮只读快照。
func (c Core) DesktopPulse(board int64, capacity DispatchCapacity) {
	t := c.dispatch
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.boards[board]
	p.desktop, p.capacity = c.now().UTC(), capacity
	t.boards[board] = p
	t.paused = false
}

// NoteDispatch 在任务实际送给执行者后记录时间，与后续领取分开。
func (c Core) NoteDispatch(board int64) {
	t := c.dispatch
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.boards[board]
	p.assigned = c.now().UTC()
	t.boards[board] = p
}

// PauseDesktop 记录本机明确停用，不影响独立 MCP 调度。
func (c Core) PauseDesktop(paused bool) {
	t := c.dispatch
	t.mu.Lock()
	defer t.mu.Unlock()
	t.paused = paused
}

// forgetDispatch 随项目移除临时状态。
func (c Core) forgetDispatch(board int64) {
	c.dispatch.mu.Lock()
	defer c.dispatch.mu.Unlock()
	delete(c.dispatch.boards, board)
}

// DispatchHeartbeat 只让工作身份报告自身活动，拒绝客户端指定时间、状态和桌面身份。
func (c Core) DispatchHeartbeat(ctx context.Context, actor Actor, board int64) error {
	if err := requireAgent(actor); err != nil {
		return err
	}
	if board <= 0 {
		return invalidf("看板编号必须是正数")
	}
	if _, err := c.store.Board().GetByID(ctx, board); err != nil {
		return mapNotFound(err, ErrBoardNotFound, "读取看板")
	}
	t := c.dispatch
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.boards[board]
	p.mcp = c.now().UTC()
	t.boards[board] = p
	return nil
}

// pulseState 区别从未观测和最后一次信号超时。
func pulseState(at, now time.Time) (string, *time.Time) {
	if at.IsZero() {
		return "unknown", nil
	}
	if now.Sub(at) >= dispatchTTL {
		return "expired", &at
	}
	return "online", &at
}

// DispatchStatus 仅读取本板真实领取事件和当前队列，读取不会更新调度心跳。
func (c Core) DispatchStatus(ctx context.Context, id int64) (*DispatchReport, error) {
	if id <= 0 {
		return nil, invalidf("看板编号必须是正数")
	}
	s, err := c.BoardSnapshot(ctx, id)
	if err != nil {
		return nil, err
	}
	events, err := c.store.Event().ListBefore(ctx, id, 0, ActivityFilter{Types: []string{EventCardClaimed}}, 1)
	if err != nil {
		return nil, wrapDB("获取最近领取", err)
	}
	t := c.dispatch
	t.mu.Lock()
	p, paused := t.boards[id], t.paused
	t.mu.Unlock()
	now := c.now()
	r := &DispatchReport{Queue: []DispatchRow{}}
	r.Desktop, r.DesktopAt = pulseState(p.desktop, now)
	r.MCP, r.MCPAt = pulseState(p.mcp, now)
	if paused {
		r.Desktop = "paused"
	}
	if !p.assigned.IsZero() {
		r.LastDispatch = &p.assigned
	}
	if len(events) > 0 {
		r.LastClaim = &events[0].CreatedAt
	}
	r.collect(s, p.capacity, now)
	return r, nil
}

// collect 按本板快照计算候选任务数，不把候选数当成可同时执行的名额数。复杂度 O(卡数×名册人数)。
func (r *DispatchReport) collect(s *Snapshot, p DispatchCapacity, now time.Time) {
	cols := map[int64]string{}
	for _, col := range s.Columns {
		stage := col.WorkflowStage
		if stage == "" {
			for _, locale := range templateTexts {
				switch col.Name {
				case locale.Columns[textTodo].Name:
					stage = "todo"
				case locale.Columns[textDoing].Name:
					stage = "development"
				case locale.Columns[textReview].Name:
					stage = "review"
				}
			}
		}
		cols[col.ID] = stage
	}
	busy := map[int64]bool{}
	for _, v := range s.Cards {
		if v.ClaimActive {
			busy[v.ClaimEngineerID] = true
		}
	}
	for _, v := range s.Cards {
		stage := cols[v.ColumnID]
		if v.Done || stage != "todo" && stage != "development" && stage != "review" {
			continue
		}
		reason := r.reason(v, p, now)
		if reason == "" {
			reason = r.workerReason(v, s.Engineers, busy, p, stage == "review")
		}
		if reason == "ready" {
			r.Eligible++
		}
		row := DispatchRow{CardID: v.ID, Reason: reason}
		if stage == "review" && !v.ClaimActive && reason != "assigned" {
			if v.ColumnEnteredMS > 0 {
				seconds := max(int64(0), now.Unix()-v.ColumnEnteredMS/1000)
				row.WaitSeconds = &seconds
			}
			if r.Desktop == "online" {
				row.Risk = p.Reviews[v.ID]
			}
		}
		r.Queue = append(r.Queue, row)
	}
}

// reason 优先展示当前卡确定的限制，桌面快照过期后不使用旧屏蔽。
func (r *DispatchReport) reason(v *CardView, p DispatchCapacity, now time.Time) string {
	switch {
	case v.ClaimActive:
		return "claimed"
	case v.HumanOnly || v.HumanGate || v.PendingAcceptance:
		return "human"
	case v.ReviewLoopBlocked():
		return "backoff"
	case v.Waiting:
		return "waiting"
	case v.AutoClaimAfter > now.UnixMilli():
		return "backoff"
	case r.Desktop == "online" && p.Reserved[v.ID]:
		return "assigned"
	case r.Desktop == "online" && r.MCP != "online" && !p.Valid:
		return "unavailable"
	case r.Desktop == "online" && p.Blocked[v.ID] >= v.Version && p.Blocked[v.ID] != 0:
		return "backoff"
	}
	return ""
}

// workerReason 仅在本机调度独立运行时采用桌面配置。其他情况按看板名册判断可领取性。
func (r *DispatchReport) workerReason(v *CardView, team []*Engineer, busy map[int64]bool, p DispatchCapacity, review bool) string {
	local := r.Desktop == "online" && r.MCP != "online"
	matched := false
	for _, e := range team {
		if review != (e.Kind == EngineerReview) || !review && v.EngineerID != 0 && v.EngineerID != e.ID {
			continue
		}
		if local && !p.Ready[e.ID] {
			continue
		}
		matched = true
		if !busy[e.ID] && (!local || !p.Busy[e.ID]) {
			return "ready"
		}
	}
	if matched {
		return "busy"
	}
	if local || len(team) > 0 {
		return "no_worker"
	}
	return "ready"
}
