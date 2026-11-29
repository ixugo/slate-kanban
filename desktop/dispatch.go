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
	LatestSeq(context.Context, int64) (int64, error)
	ListEvents(context.Context, int64, int64, int) (*kanban.EventPage, error)
	Subscribe(int64) (<-chan struct{}, func())
	GetCardDetail(context.Context, int64) (*kanban.CardDetail, error)
	ClaimCard(context.Context, kanban.Actor, int64, kanban.ClaimCardInput) (*kanban.CardDetail, error)
	MoveCard(context.Context, kanban.Actor, int64, kanban.MoveCardInput) (*kanban.Card, error)
	UpdateCard(context.Context, kanban.Actor, int64, kanban.UpdateCardInput) (*kanban.Card, error)
	AddComment(context.Context, kanban.Actor, int64, string) (*kanban.Comment, error)
	AddCommentWithExt(context.Context, kanban.Actor, int64, string, string) (*kanban.Comment, error)
	FinishCardWithExt(context.Context, kanban.Actor, int64, kanban.FinishCardInput, string) (*kanban.CardDetail, error)
	ReleaseCard(context.Context, kanban.Actor, int64) (kanban.ReleaseCardSnapshot, error)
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
	job   dispatchJob
	block *dispatchBlock
}

// dispatchBlock 记录故障后的任务版本和已发生的事件，区分新变化和迟到通知。
type dispatchBlock struct {
	version int64
	seq     int64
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

// run 在同一生命周期内启动工程师和看板事件订阅，退出时等待它们停止。
func (d *dispatchRun) run(ctx context.Context, snapshot *kanban.Snapshot) {
	ctx, cancel := context.WithCancel(ctx)
	// 领取侧用零缓冲：只有工程师主动要活时，调度器才查库并按优先级分配。
	d.devWork = make(chan dispatchWorkRequest)
	d.reviewWork = make(chan dispatchWorkRequest)
	d.completed = make(chan dispatchCompletion, dispatchCompletionBuffer)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()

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
	observer := dispatchBoardObserver{wake: make(chan struct{}, 1)}
	workers.Go(func() { d.observeBoard(ctx, changed, seq, &observer) })
	d.schedule(ctx, snapshot, &observer)
}

// schedule 统一维护任务占位和故障版本，收到完成或看板变化通知后重读快照。
func (d *dispatchRun) schedule(ctx context.Context, snapshot *kanban.Snapshot, observer *dispatchBoardObserver) {
	active := make(map[int64]int64)
	blocked := make(map[int64]*dispatchBlock)
	activeChangeSeq := make(map[int64]int64)
	var waitingDev, waitingReview []dispatchWorkRequest
	var flow dispatchFlow
	for {
		if snapshot != nil {
			var err error
			flow, err = templateFlow(snapshot.Columns)
			if err != nil {
				return
			}
			waitingDev, waitingReview = d.serveWaiting(ctx, snapshot, flow, waitingDev, waitingReview, active, blocked)
		}
		select {
		case <-ctx.Done():
			return
		case req := <-d.devWork:
			waitingDev = append(waitingDev, req)
			continue
		case req := <-d.reviewWork:
			waitingReview = append(waitingReview, req)
			continue
		case result := <-d.completed:
			delete(active, result.job.engineer.ID)
			id := result.job.id
			if result.block == nil || result.block.supersededBy(activeChangeSeq[id]) {
				delete(blocked, id)
			} else {
				blocked[id] = result.block
			}
			delete(activeChangeSeq, id)
		case <-observer.wake:
			observer.take().apply(flow, active, activeChangeSeq, blocked)
		}
		current, err := d.core.BoardSnapshot(ctx, d.config.BoardID)
		// 读取失败时保留等待请求，下一次通知或周期刷新后用最新快照选卡。
		if err != nil {
			snapshot = nil
			continue
		}
		snapshot = current
		fillDispatchBlocks(snapshot, blocked)
	}
}

// stampFailureBaseline 在故障说明刚写入数据库后记下当时的事件序号，供完成通知核对。
func (d *dispatchRun) stampFailureBaseline(ctx context.Context, baseline **dispatchBlock) {
	if baseline == nil || *baseline != nil {
		return
	}
	block := new(dispatchBlock)
	if seq, err := d.core.LatestSeq(ctx, d.config.BoardID); err == nil {
		block.seq = seq
	}
	*baseline = block
}

// finalizeFailureBaseline 用故障留言时刻的事件序号和租约释放事务后的版本拼出屏蔽基准。
// 序号只认留言落库那一刻，以免完成通知排队期间的人工移列抬高基准、吞掉解封机会。
func (d *dispatchRun) finalizeFailureBaseline(ctx context.Context, job dispatchJob, baseline *dispatchBlock, snap kanban.ReleaseCardSnapshot) *dispatchBlock {
	block := baseline
	if block == nil {
		block = new(dispatchBlock)
		if snap.Changed {
			block.seq = snap.EventSeq
		}
	}
	if snap.Changed {
		block.version = snap.Version
	}
	if block.version == 0 && block.seq == 0 {
		return nil
	}
	card, err := d.core.GetCardDetail(ctx, job.id)
	if err != nil || !job.matches(card) {
		return nil
	}
	if block.version == 0 {
		block.version = card.Version
	}
	return block
}

// fillDispatchBlocks 用首个可用快照补齐故障时没读到的基准，最多遍历看板任务一次。
func fillDispatchBlocks(snapshot *kanban.Snapshot, blocked map[int64]*dispatchBlock) {
	if len(blocked) == 0 {
		return
	}
	for _, card := range snapshot.Cards {
		if block := blocked[card.ID]; block != nil {
			block.version = cmp.Or(block.version, card.Version)
			block.seq = cmp.Or(block.seq, snapshot.Seq)
		}
	}
}

// serveWaiting 在看板刷新后重试此前因无任务而挂起的领取请求。
func (d *dispatchRun) serveWaiting(ctx context.Context, snapshot *kanban.Snapshot, flow dispatchFlow, dev, review []dispatchWorkRequest, active map[int64]int64, blocked map[int64]*dispatchBlock) ([]dispatchWorkRequest, []dispatchWorkRequest) {
	return d.retainUnassigned(ctx, snapshot, flow, dev, active, blocked),
		d.retainUnassigned(ctx, snapshot, flow, review, active, blocked)
}

// retainUnassigned 遍历一轮空闲工程师的请求，保留没领到任务的请求供下次刷新。
func (d *dispatchRun) retainUnassigned(ctx context.Context, snapshot *kanban.Snapshot, flow dispatchFlow, waiting []dispatchWorkRequest, active map[int64]int64, blocked map[int64]*dispatchBlock) []dispatchWorkRequest {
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
func (d *dispatchRun) tryAssign(ctx context.Context, snapshot *kanban.Snapshot, flow dispatchFlow, req dispatchWorkRequest, active map[int64]int64, blocked map[int64]*dispatchBlock) bool {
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
func (d *dispatchRun) pickDispatchJob(snapshot *kanban.Snapshot, flow dispatchFlow, req dispatchWorkRequest, active map[int64]int64, blocked map[int64]*dispatchBlock) (dispatchJob, bool) {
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
		block := blocked[card.ID]
		if card.Waiting || card.HumanOnly || card.ClaimActive ||
			(block != nil && (block.version == 0 || card.Version <= block.version)) ||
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

// worker 逐张领取并执行任务，在交回占位前记录需要暂停派发的故障版本。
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
		var block *dispatchBlock
		err := d.handle(ctx, job, &block)
		result := dispatchCompletion{job: job, block: block}
		status := engineerStatus{State: "idle"}
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, errDispatchPlanSuperseded) {
			status = engineerStatus{State: "blocked", CardID: job.id}
		}
		d.update(job.engineer.ID, status)
		select {
		case d.completed <- result:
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
