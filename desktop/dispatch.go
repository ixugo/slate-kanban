package desktop

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"slate-kanban/internal/core/kanban"
)

const (
	// dispatchMaxEngineers 是研发或审查一侧同时参与调度的工程师规模上限，
	// 也用来给完成通知通道留缓冲，避免 worker 交还时堵住调度循环。
	dispatchMaxEngineers = 128
	// dispatchCompletionBuffer 容纳工程师同时结束派发的通知，不必与工人数量一一对应。
	dispatchCompletionBuffer = 2 * dispatchMaxEngineers
	dispatchLeaseMinutes     = 30
	// dispatchRefreshInterval 在没收到进程内看板通知时，定时重读数据库以应对共享库多实例。
	dispatchRefreshInterval = 10 * time.Second
)

type dispatchConfig struct {
	BoardID int64            `json:"board_id"`
	Hosts   map[int64]string `json:"hosts"`
	Enabled bool             `json:"enabled"`
}

type dispatchFlow struct {
	inbox, todo, dev, review, done int64
}

// A development template has five columns connected in workflow order.
// Require the template stage names as well, so a custom board is not dispatched
// just because it happens to contain five columns.
func templateFlow(columns []*kanban.Column) (dispatchFlow, error) {
	names := [][]string{
		{"收件箱", "收件匣", "Inbox", "受信トレイ", "받은 편지함"},
		{"待办", "待辦", "To do", "未着手", "할 일"},
		{"进行中", "進行中", "In progress", "진행 중"},
		{"审查", "審查", "Review", "レビュー", "검토"},
		{"完成", "Done", "完了", "완료"},
	}
	if len(columns) != len(names) {
		return dispatchFlow{}, errDispatchTemplate
	}
	for i, col := range columns {
		last := i == len(columns)-1
		if !slices.Contains(names[i], col.Name) || col.IsDone != last || (!last && col.NextColumnID != columns[i+1].ID) {
			return dispatchFlow{}, errDispatchTemplate
		}
	}
	return dispatchFlow{columns[0].ID, columns[1].ID, columns[2].ID, columns[3].ID, columns[4].ID}, nil
}

var errDispatchTemplate = errors.New("desktop dispatch requires a development board template")

type dispatchCore interface {
	BoardSnapshot(context.Context, int64) (*kanban.Snapshot, error)
	ExportBoard(context.Context, kanban.Actor, int64) (*kanban.BoardExport, error)
	ListEvents(context.Context, int64, int64, int) (*kanban.EventPage, error)
	Subscribe(int64) (<-chan struct{}, func())
	GetCardDetail(context.Context, int64) (*kanban.CardDetail, error)
	ClaimCard(context.Context, kanban.Actor, int64, kanban.ClaimCardInput) (*kanban.CardDetail, error)
	MoveCard(context.Context, kanban.Actor, int64, kanban.MoveCardInput) (*kanban.Card, error)
	UpdateCard(context.Context, kanban.Actor, int64, kanban.UpdateCardInput) (*kanban.Card, error)
	AddComment(context.Context, kanban.Actor, int64, string) (*kanban.Comment, error)
	AddCommentWithExt(context.Context, kanban.Actor, int64, string, string) (*kanban.Comment, error)
	FinishCardWithExt(context.Context, kanban.Actor, int64, kanban.FinishCardInput, string) (*kanban.CardDetail, error)
	ReleaseCard(context.Context, kanban.Actor, int64) error
}

type engineerStatus struct {
	State  string    `json:"state"`
	CardID int64     `json:"card_id,omitzero"`
	Retry  time.Time `json:"retry_at,omitzero"`
}

type dispatchJob struct {
	id       int64
	review   bool
	engineer kanban.Engineer
	host     string
	flow     dispatchFlow
	project  string
}

type dispatchCompletion struct {
	job     dispatchJob
	block   bool
	recheck bool
}

// dispatchWorkRequest 是空闲工程师向调度循环领取任务的握手。
// 工程师通过零缓冲 devWork/reviewWork 递交请求后阻塞，直到调度器在 deliver 上发来具体任务。
type dispatchWorkRequest struct {
	engineer kanban.Engineer
	host     string
	review   bool
	deliver  chan dispatchJob
}

type dispatchRun struct {
	core        dispatchCore
	config      dispatchConfig
	host        dispatchHost
	text        func() desktopText
	sessions    string
	transcripts *dispatchTranscripts
	update      func(int64, engineerStatus)
	// renewEvery 是后台检查任务归属、续租约的间隔，零值用 dispatchRenewEvery；测试里调小以免干等。
	renewEvery time.Duration

	devWork, reviewWork chan dispatchWorkRequest
	completed           chan dispatchCompletion
}

func (d *dispatchRun) run(ctx context.Context, snapshot *kanban.Snapshot) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// 领取侧用零缓冲：只有工程师主动要活时，调度器才查库并按优先级分配。
	d.devWork = make(chan dispatchWorkRequest)
	d.reviewWork = make(chan dispatchWorkRequest)
	d.completed = make(chan dispatchCompletion, dispatchCompletionBuffer)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer cancel()

	for _, engineer := range snapshot.Engineers {
		if d.config.Hosts[engineer.ID] == "" {
			continue
		}
		review := engineer.Kind == kanban.EngineerReview
		workCh := d.devWork
		if review {
			workCh = d.reviewWork
		}
		workers.Go(func() { d.worker(ctx, workCh, *engineer, d.config.Hosts[engineer.ID], review) })
	}

	changed, unsubscribe := d.core.Subscribe(d.config.BoardID)
	defer unsubscribe()
	// Subscribe before refreshing the initial snapshot to cover the gap.
	snapshot, err := d.core.BoardSnapshot(ctx, d.config.BoardID)
	if err != nil {
		return
	}
	seq := snapshot.Seq
	active := make(map[int64]int64)
	blockedVersion := make(map[int64]int64)
	var waitingDev, waitingReview []dispatchWorkRequest
	for {
		flow, err := templateFlow(snapshot.Columns)
		if err != nil {
			return
		}
		waitingDev, waitingReview = d.serveWaiting(ctx, snapshot, flow, waitingDev, waitingReview, active, blockedVersion)
		needSnapshot := false
		select {
		case <-ctx.Done():
			return
		case req := <-d.devWork:
			if !d.tryAssign(ctx, snapshot, flow, req, active, blockedVersion) {
				waitingDev = append(waitingDev, req)
			}
		case req := <-d.reviewWork:
			if !d.tryAssign(ctx, snapshot, flow, req, active, blockedVersion) {
				waitingReview = append(waitingReview, req)
			}
		case result := <-d.completed:
			delete(active, result.job.engineer.ID)
			if result.recheck {
				// A change may already have been consumed while the card
				// was active. Let the fresh snapshot schedule it again.
				delete(blockedVersion, result.job.id)
			} else if result.block || result.job.review {
				d.versionAfterRun(ctx, result.job, blockedVersion)
			}
			needSnapshot = true
		case <-changed:
			// 快照里带着 project_path，看板字段一改就要重拉，不能只等任务事件。
			needSnapshot = true
		case <-time.After(dispatchRefreshInterval):
			// Hub notifications are process-local. Check the event tail
			// when another desktop writes to a shared database.
			needSnapshot = true
		}
		for {
			page, err := d.core.ListEvents(ctx, d.config.BoardID, seq, 200)
			if err != nil {
				break
			}
			needSnapshot = needSnapshot || page.Truncated
			for _, ev := range page.Events {
				seq = ev.ID
				if ev.Type != kanban.EventCommentAdded || ev.ActorKind == string(kanban.ActorHuman) {
					needSnapshot = true
				}
				if ev.ActorKind == string(kanban.ActorHuman) {
					delete(blockedVersion, ev.CardID)
				}
			}
			if !page.HasMore {
				seq = max(seq, page.Latest)
				break
			}
		}
		if needSnapshot {
			if current, err := d.core.BoardSnapshot(ctx, d.config.BoardID); err == nil {
				snapshot = current
			}
			waitingDev, waitingReview = d.serveWaiting(ctx, snapshot, flow, waitingDev, waitingReview, active, blockedVersion)
		}
	}
}

// versionAfterRun 在一次派发结束后记下任务当前版本，调度器在版本变化前不再重复派发它，
// 避免失败或退回的任务被不停地重新领取。研发交接到审查列的任务例外，要让审查马上看到。
func (d *dispatchRun) versionAfterRun(ctx context.Context, job dispatchJob, blocked map[int64]int64) {
	card, err := d.core.GetCardDetail(ctx, job.id)
	// 合并冲突退回研发的任务要让研发立刻接手，不能按"审查退回"等人来动它。
	conflictReturned := err == nil && job.review && card.ColumnID == job.flow.dev && rebaseTarget(card) != ""
	if err == nil && !conflictReturned && (card.ColumnID == job.flow.dev || card.ColumnID == job.flow.todo || card.ColumnID == job.flow.review) {
		// Development handoff must be visible to a review worker immediately.
		if job.review || card.ColumnID != job.flow.review {
			blocked[job.id] = card.Version
		}
	}
}

// serveWaiting 在看板刷新后重试此前因无任务而挂起的领取请求。
func (d *dispatchRun) serveWaiting(ctx context.Context, snapshot *kanban.Snapshot, flow dispatchFlow, dev, review []dispatchWorkRequest, active map[int64]int64, blocked map[int64]int64) ([]dispatchWorkRequest, []dispatchWorkRequest) {
	return d.retainUnassigned(ctx, snapshot, flow, dev, active, blocked),
		d.retainUnassigned(ctx, snapshot, flow, review, active, blocked)
}

func (d *dispatchRun) retainUnassigned(ctx context.Context, snapshot *kanban.Snapshot, flow dispatchFlow, waiting []dispatchWorkRequest, active map[int64]int64, blocked map[int64]int64) []dispatchWorkRequest {
	if len(waiting) == 0 {
		return waiting
	}
	remaining := waiting[:0]
	for _, req := range waiting {
		if !d.tryAssign(ctx, snapshot, flow, req, active, blocked) {
			remaining = append(remaining, req)
		}
	}
	return remaining
}

// tryAssign 按当前快照为一位工程师选出任务并写入握手通道；成功时记下 active，失败表示暂时无活可干。
func (d *dispatchRun) tryAssign(ctx context.Context, snapshot *kanban.Snapshot, flow dispatchFlow, req dispatchWorkRequest, active map[int64]int64, blocked map[int64]int64) bool {
	job, ok := d.pickDispatchJob(snapshot, flow, req, active, blocked)
	if !ok {
		return false
	}
	select {
	case req.deliver <- job:
		active[req.engineer.ID] = job.id
		return true
	case <-ctx.Done():
		return true
	}
}

// pickDispatchJob 从快照里挑出一张该工程师可领的任务：优先级高的在前，
// 同优先级时进行中先于待办，再按列内位置和编号稳定排序。
func (d *dispatchRun) pickDispatchJob(snapshot *kanban.Snapshot, flow dispatchFlow, req dispatchWorkRequest, active map[int64]int64, blockedVersion map[int64]int64) (dispatchJob, bool) {
	if active[req.engineer.ID] != 0 {
		return dispatchJob{}, false
	}
	busy := make(map[int64]bool)
	for _, card := range snapshot.Cards {
		if card.ClaimActive {
			busy[card.ClaimEngineerID] = true
		}
	}
	if busy[req.engineer.ID] {
		return dispatchJob{}, false
	}
	var columns []int64
	if req.review {
		columns = []int64{flow.review}
	} else {
		columns = []int64{flow.dev, flow.todo}
	}
	var candidates []*kanban.CardView
	columnOK := make(map[int64]bool, len(columns))
	for _, col := range columns {
		columnOK[col] = true
	}
	for _, card := range snapshot.Cards {
		if !columnOK[card.ColumnID] {
			continue
		}
		version, blocked := blockedVersion[card.ID]
		if card.Waiting || card.HumanOnly || card.ClaimActive ||
			(blocked && version == card.Version) ||
			slices.ContainsFunc(snapshot.Engineers, func(e *kanban.Engineer) bool { return active[e.ID] == card.ID }) {
			continue
		}
		if !req.review && card.EngineerID != 0 && card.EngineerID != req.engineer.ID {
			continue
		}
		candidates = append(candidates, card)
	}
	if len(candidates) == 0 {
		return dispatchJob{}, false
	}
	slices.SortFunc(candidates, func(a, b *kanban.CardView) int {
		return compareDispatchCards(a, b, flow)
	})
	card := candidates[0]
	return dispatchJob{
		id: card.ID, review: req.review, engineer: req.engineer, host: req.host,
		flow: flow, project: snapshot.ProjectPath,
	}, true
}

// compareDispatchCards 定义桌面自动调度的任务排序，与 MCP NextCard 的语义无关。
func compareDispatchCards(a, b *kanban.CardView, flow dispatchFlow) int {
	if a.Priority != b.Priority {
		return cmp.Compare(b.Priority, a.Priority)
	}
	aDev := a.ColumnID == flow.dev
	bDev := b.ColumnID == flow.dev
	if aDev != bDev {
		if aDev {
			return -1
		}
		if bDev {
			return 1
		}
	}
	if a.Position != b.Position {
		return cmp.Compare(a.Position, b.Position)
	}
	return cmp.Compare(a.ID, b.ID)
}

func (d *dispatchRun) worker(ctx context.Context, workCh chan<- dispatchWorkRequest, engineer kanban.Engineer, host string, review bool) {
	for {
		req := dispatchWorkRequest{
			engineer: engineer,
			host:     host,
			review:   review,
			deliver:  make(chan dispatchJob),
		}
		select {
		case <-ctx.Done():
			return
		case workCh <- req:
		}
		var job dispatchJob
		select {
		case <-ctx.Done():
			return
		case job = <-req.deliver:
		}
		if ctx.Err() != nil {
			return
		}
		d.update(job.engineer.ID, engineerStatus{State: "working", CardID: job.id})
		err := d.handle(ctx, job)
		recheck := errors.Is(err, errDispatchPlanSuperseded)
		block := err != nil && !errors.Is(err, context.Canceled) && !recheck
		status := engineerStatus{State: "idle"}
		if block {
			status = engineerStatus{State: "blocked", CardID: job.id}
		}
		d.update(job.engineer.ID, status)
		select {
		case d.completed <- dispatchCompletion{job: job, block: block, recheck: recheck}:
		case <-ctx.Done():
			return
		}
	}
}

// actor 返回这位工程师在看板上留下记录时使用的身份，名字就是工程师名。
// 每个 worker 只处理自己的工程师，所以领取、移列和评论都直接记在这位工程师名下。
func (j dispatchJob) actor() kanban.Actor {
	return kanban.Actor{Kind: kanban.ActorAgent, Name: j.engineer.Name}
}
