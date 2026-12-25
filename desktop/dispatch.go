package desktop

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"slate-kanban/internal/core/kanban"
)

const (
	// dispatchMaxEngineers 是原来单侧调度规模，沿用它给两个角色的完成通知预留缓冲。
	dispatchMaxEngineers = 128
	// dispatchCompletionBuffer 容纳工程师同时结束派发的通知，不必与工人数量一一对应。
	dispatchCompletionBuffer = 2 * dispatchMaxEngineers
	dispatchLeaseMinutes     = 30
	// dispatchRefreshInterval 在没收到进程内看板通知时，定时重读数据库以应对共享库多实例。
	dispatchRefreshInterval = 10 * time.Second
)

// dispatchConfig 是桌面端的全局调度设置，工程师可以被多个看板招募。
type dispatchConfig struct {
	DualSessionProjects map[int64]bool               `json:"dual_session_projects,omitempty"` // legacy preference preserved for rollback, not scheduling
	DisabledProjects    map[int64]bool               `json:"disabled_projects,omitempty"`
	Verification        map[int64]verificationPolicy `json:"verification,omitempty"`
	Setup               *setupProgress               `json:"setup,omitempty"`
	Profiles            map[int64]dispatchProfile    `json:"profiles"`
	Enabled             bool                         `json:"enabled"`
}

type dispatchFlow struct {
	inbox, todo, dev, review, done int64
}

// A development template has five columns connected in workflow order.
// Require the template stage names as well, so a custom board is not dispatched
// just because it happens to contain five columns.
func templateFlow(columns []*kanban.Column) (dispatchFlow, error) {
	// An explicit stage mapping is opt-in and independent of translated names.
	// The desktop runner requires the five linked core stages; additional
	// manual stages can exist, but must not interrupt its automated chain.
	if slices.ContainsFunc(columns, func(c *kanban.Column) bool { return c.WorkflowStage != "" }) {
		stages := []string{"inbox", "todo", "development", "review", "done"}
		mapped := make([]*kanban.Column, len(stages))
		for _, col := range columns {
			i := slices.Index(stages, col.WorkflowStage)
			if i < 0 {
				continue
			}
			if mapped[i] != nil {
				return dispatchFlow{}, errDispatchTemplate
			}
			mapped[i] = col
		}
		for i, col := range mapped {
			last := i == len(mapped)-1
			if col == nil || col.IsDone != last || (!last && (mapped[i+1] == nil || col.NextColumnID != mapped[i+1].ID || col.Sort >= mapped[i+1].Sort)) {
				return dispatchFlow{}, errDispatchTemplate
			}
			if !last {
				for _, extra := range columns {
					if extra.HumanGate && col.Sort < extra.Sort && extra.Sort < mapped[i+1].Sort {
						return dispatchFlow{}, errDispatchTemplate
					}
				}
			}
		}
		return dispatchFlow{mapped[0].ID, mapped[1].ID, mapped[2].ID, mapped[3].ID, mapped[4].ID}, nil
	}
	names := [][]string{
		{"收件箱", "收件匣", "Inbox", "受信トレイ", "받은 편지함"},
		{"待办", "待辦", "To do", "未着手", "할 일"},
		{"进行中", "進行中", "In progress", "진행 중"},
		{"审查", "審查", "Review", "レビュー", "검토"},
		{"完成", "交付", "Done", "Delivered", "完了", "納品", "완료", "납품"},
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
	AddFencedReviewApproval(context.Context, kanban.Actor, int64, string, int64, int64, string, string, string, bool) (*kanban.CommentWriteResult, error)
	PrepareDispatch(context.Context, kanban.Actor, *kanban.CardDetail, kanban.DispatchPreparation) (*kanban.Card, []kanban.PreparationHit, error)
	DeferReview(context.Context, kanban.Actor, *kanban.CardDetail, int64, int64, int64, kanban.ReviewDeferral) ([]string, error)
	LastCorrection(context.Context, *kanban.CardDetail) (*kanban.CorrectionProof, error)
	StartTestRun(context.Context, kanban.Actor, kanban.StartTestInput) (kanban.TestRun, error)
	FinishTestRun(context.Context, kanban.Actor, kanban.FinishTestInput) (kanban.TestRun, error)
	DesktopPulse(int64, kanban.DispatchCapacity)
	PauseDesktop(bool)
	NoteDispatch(int64)
	SaveAttachment(context.Context, kanban.Actor, int64, []byte) (*kanban.Attachment, error)
	ListBoards(context.Context) ([]*kanban.Board, error)
	ListEngineers(context.Context) ([]*kanban.Engineer, error)
	LatestSeq(context.Context, int64) (int64, error)
	BoardSnapshot(context.Context, int64) (*kanban.Snapshot, error)
	ListEvents(context.Context, int64, int64, int) (*kanban.EventPage, error)
	SubscribeAll() (<-chan struct{}, func())
	GetCardDetail(context.Context, int64) (*kanban.CardDetail, error)
	ValidateDeliveryScopeLinks(context.Context, *kanban.CardDetail, *kanban.DeliveryScope) error
	ValidateReviewRootCauseProof(context.Context, kanban.Actor, *kanban.CardDetail, string, string) error
	ValidateReviewWait(context.Context, kanban.Actor, *kanban.CardDetail, string, *kanban.ReviewWait) error
	ClaimCard(context.Context, kanban.Actor, int64, kanban.ClaimCardInput) (*kanban.CardDetail, error)
	MoveCard(context.Context, kanban.Actor, int64, kanban.MoveCardInput) (*kanban.Card, error)
	UpdateCard(context.Context, kanban.Actor, int64, kanban.UpdateCardInput) (*kanban.Card, error)
	AddComment(context.Context, kanban.Actor, int64, string) (*kanban.CommentWriteResult, error)
	AddCommentWithExt(context.Context, kanban.Actor, int64, string, string) (*kanban.CommentWriteResult, error)
	FinishCardWithExt(context.Context, kanban.Actor, int64, kanban.FinishCardInput, string) (*kanban.CardDetail, error)
	ReleaseCard(context.Context, kanban.Actor, int64) (kanban.ReleaseCardSnapshot, error)
}

type engineerStatus struct {
	RoleID    int64     `json:"role_id,omitzero"`
	Nickname  string    `json:"nickname,omitempty"`
	Available bool      `json:"available"`
	State     string    `json:"state"`
	CardID    int64     `json:"card_id,omitzero"`
	CardKey   string    `json:"card_key,omitempty"`
	BoardID   int64     `json:"board_id,omitzero"`
	Retry     time.Time `json:"retry_at,omitzero"`
}

type dispatchJob struct {
	peers              *kanban.Snapshot // 只读派发快照，避免再次查询整板。
	id                 int64
	boardID            int64
	cardKey            string
	review             bool
	guard              bool
	guardProfiles      map[int64]dispatchProfile
	engineer           kanban.Engineer
	profile            dispatchProfile
	flow               dispatchFlow
	project            string
	projectDescription string
	// retries 是这张任务此前已经自动放行重试的次数，来自它被屏蔽时的记录。
	retries          int
	feedbackRecovery *reviewFeedbackRecovery
	dualRequested    bool
}

// dispatchBlock 记录故障后的任务版本和已发生的事件，区分新变化和迟到通知。
// retryAt 非零表示宿主故障或已证实的同会话新反馈可自动放行；retries 仅统计宿主故障次数。
// 两者都为零的屏蔽只能由任务的新变化解除。
type dispatchBlock struct {
	actor            string // blocked worker; its own progress/comments do not wake the card.
	version          int64
	seq              int64
	retryAt          time.Time
	retries          int
	feedbackRecovery *reviewFeedbackRecovery
}

type dispatchCompletion struct {
	job       dispatchJob
	block     *dispatchBlock
	cancelled <-chan struct{}
}

// dispatchSettingsUpdate 让配置保存等待调度循环完成 worker 调整，再向页面返回成功。
type dispatchSettingsUpdate struct {
	config  dispatchConfig
	applied chan struct{}
}

// dispatchWorkRequest 是空闲工程师向调度循环领取任务的握手。
// 工程师通过零缓冲 devWork/reviewWork 递交请求后阻塞，直到调度器在 deliver 上发来具体任务。
type dispatchWorkRequest struct {
	engineer  kanban.Engineer
	profile   dispatchProfile
	review    bool
	deliver   chan dispatchJob
	cancelled <-chan struct{}
}

// dispatchBoard 保存某个相关看板的最新快照，flow 为空时只用于核对已有租约。
type dispatchBoard struct {
	snapshot *kanban.Snapshot
	flow     dispatchFlow
}

type dispatchWorker struct {
	profile   dispatchProfile
	review    bool
	cancel    context.CancelFunc
	cancelled <-chan struct{}
	done      chan struct{}
}

// dispatchSchedule 由唯一的调度循环持有，跨看板共享任务占用和工程师名额。
type dispatchSchedule struct {
	reviewRisks     reviewCache
	mu              sync.Mutex
	boards          []dispatchBoard
	snapshots       map[int64]*kanban.Snapshot
	seq             map[int64]int64
	active          map[int64]int64
	peerActive      map[int64]bool
	activeChangeSeq map[int64]int64
	blocked         map[int64]*dispatchBlock
	flows           map[int64]dispatchFlow
	workers         map[int64]dispatchWorker
}

// eventSeqSnapshot 复制各看板事件游标，供后台补读协程与主循环并发使用。
func (s *dispatchSchedule) eventSeqSnapshot() map[int64]int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.seq)
}

// storeEventSeq 写回后台协程读到的新游标。
func (s *dispatchSchedule) storeEventSeq(id, seq int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq[id] = seq
}

type dispatchRun struct {
	structuredReceipts bool // production dispatch uses v2; legacy fixture/recovery parsing stays isolated
	verification       func(int64) verificationPolicy
	// Isolated opt-in: only trusted host config, never agent parameters.
	fixedAcceptancePlan func(int64, int64) []fixedGoCheck
	prepareHost         dispatchHost
	core                dispatchCore
	config              dispatchConfig
	host                dispatchHost
	text                func() desktopText
	sessions            string
	transcripts         *dispatchTranscripts
	update              func(int64, engineerStatus)
	// 配置变更不打断已领取任务，完成后才替换受影响的 worker。
	settings <-chan dispatchSettingsUpdate
	// installed 在测试中可替换为隔离夹具里的宿主可用性。
	installed func() map[string]bool
	// renewEvery 是后台检查任务归属、续租约的间隔，零值用 dispatchRenewEvery；测试里调小以免干等。
	renewEvery time.Duration
	// refreshEvery 是不依赖通知的定时刷新间隔，零值用 dispatchRefreshInterval；测试里调小以免干等。
	refreshEvery time.Duration
	// retryDelays 是宿主进程故障后依次自动放行重试的间隔，用完不再放行；零值用 dispatchBackoff。
	retryDelays []time.Duration

	devWork, reviewWork chan dispatchWorkRequest
	completed           chan dispatchCompletion
}

// run 为全局名册里的每个可用工程师启动 worker，并用观察者衔接全看板事件订阅。
// 订阅信号只能由观察者读取：信号通道容量为 1，主循环若也读，会抢走信号，
// 观察者就要等到下一次定时轮询才发现移列。主循环只响应观察者合并后的唤醒和定时刷新。
func (d *dispatchRun) run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer cancel()
	d.devWork = make(chan dispatchWorkRequest)
	d.reviewWork = make(chan dispatchWorkRequest)
	d.completed = make(chan dispatchCompletion, dispatchCompletionBuffer)
	changed, unsubscribe := d.core.SubscribeAll()
	defer unsubscribe()

	observer := &dispatchBoardObserver{wake: make(chan struct{}, 1)}
	schedule := dispatchSchedule{
		seq: make(map[int64]int64), active: make(map[int64]int64),
		activeChangeSeq: make(map[int64]int64),
		blocked:         make(map[int64]*dispatchBlock),
		flows:           make(map[int64]dispatchFlow),
		snapshots:       make(map[int64]*kanban.Snapshot),
		workers:         make(map[int64]dispatchWorker),
	}
	var waitingDev, waitingReview []dispatchWorkRequest
	peerDone := make(chan int64)
	schedule.mu.Lock()
	d.refresh(ctx, &schedule, &workers)
	d.launchPeerLanes(ctx, &schedule, &workers, peerDone)
	d.reportDispatch(&schedule)
	schedule.mu.Unlock()
	refreshEvery := cmp.Or(d.refreshEvery, dispatchRefreshInterval)
	refreshTick := time.NewTicker(refreshEvery)
	defer refreshTick.Stop()
	eventTick := time.NewTicker(refreshEvery)
	defer eventTick.Stop()
	var observing sync.WaitGroup
	observing.Go(func() { d.pollBoardEvents(ctx, changed, eventTick, &schedule, observer) })
	// 预检只读待审快照，关闭调度时与事件监听一起收尾。
	observing.Go(func() { schedule.watchReviewQueue(ctx) })
	defer observing.Wait()
	for {
		var applied chan struct{}
		select {
		case <-ctx.Done():
			return
		case req := <-d.devWork:
			waitingDev = append(waitingDev, req)
		case req := <-d.reviewWork:
			waitingReview = append(waitingReview, req)
		case id := <-peerDone:
			delete(schedule.peerActive, id)
		case result := <-d.completed:
			schedule.mu.Lock()
			d.complete(&schedule, result)
			schedule.mu.Unlock()
		case change := <-d.settings:
			d.config, applied = change.config, change.applied
		case <-refreshTick.C:
		case <-observer.wake:
			schedule.mu.Lock()
			schedule.applyBoardChanges(observer.take())
			schedule.mu.Unlock()
		}
		schedule.mu.Lock()
		d.refresh(ctx, &schedule, &workers)
		d.launchPeerLanes(ctx, &schedule, &workers, peerDone)
		waitingDev = d.retainUnassigned(ctx, schedule.boards, waitingDev, schedule.active, schedule.blocked, schedule.peerActive)
		waitingReview = d.retainUnassigned(ctx, schedule.boards, waitingReview, schedule.active, schedule.blocked, schedule.peerActive)
		for _, board := range schedule.boards {
			fillDispatchBlocks(board.snapshot, schedule.blocked)
		}
		d.reportDispatch(&schedule)
		schedule.mu.Unlock()
		if applied != nil {
			close(applied)
		}
	}
}

// pollBoardEvents 在后台按订阅和定时器补读各看板事件，主循环只处理合并后的唤醒批次。
func (d *dispatchRun) pollBoardEvents(ctx context.Context, changed <-chan struct{}, ticker *time.Ticker, schedule *dispatchSchedule, observer *dispatchBoardObserver) {
	for {
		periodic := false
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-ticker.C:
			periodic = true
		}
		for boardID, seq := range schedule.eventSeqSnapshot() {
			next := d.readBoardChanges(ctx, boardID, seq, observer, periodic)
			schedule.storeEventSeq(boardID, next)
		}
	}
}

// complete 释放完成的工程师名额，并按事件序号核对故障屏蔽是否已被新变化取代。
func (d *dispatchRun) complete(schedule *dispatchSchedule, result dispatchCompletion) {
	worker, exists := schedule.workers[result.job.engineer.ID]
	if !exists || worker.cancelled != result.cancelled {
		return
	}
	delete(schedule.active, result.job.engineer.ID)
	id := result.job.id
	if result.block == nil || result.block.supersededBy(schedule.activeChangeSeq[id]) {
		delete(schedule.blocked, id)
	} else {
		schedule.blocked[id] = result.block
	}
	delete(schedule.activeChangeSeq, id)
}

// applyBoardChanges 按各看板流程规则处理合并后的事件批次，解开或记录人工干预。
func (s *dispatchSchedule) applyBoardChanges(changes dispatchCardChanges) {
	if len(changes) == 0 {
		return
	}
	byBoard := make(map[int64]dispatchCardChanges)
	for id, change := range changes {
		for boardID, snapshot := range s.snapshots {
			if !slices.ContainsFunc(snapshot.Cards, func(c *kanban.CardView) bool { return c.ID == id }) {
				continue
			}
			if byBoard[boardID] == nil {
				byBoard[boardID] = make(dispatchCardChanges)
			}
			byBoard[boardID][id] = change
			break
		}
	}
	for boardID, subset := range byBoard {
		names := make(map[int64]string)
		if snapshot := s.snapshots[boardID]; snapshot != nil {
			for _, engineer := range snapshot.Engineers {
				names[engineer.ID] = engineer.Name
			}
		}
		subset.apply(s.flows[boardID], s.active, names, s.activeChangeSeq, s.blocked)
	}
}

// refresh 按项目成员刷新工程师，再读取相关看板快照与新增事件；单个项目不可用不会阻塞其他项目。
func (d *dispatchRun) refresh(ctx context.Context, schedule *dispatchSchedule, workers *sync.WaitGroup) {
	// 调用方持有 schedule.mu。
	previous := schedule.snapshots
	schedule.boards = nil
	schedule.snapshots = make(map[int64]*kanban.Snapshot)
	boards, err := d.core.ListBoards(ctx)
	if err != nil {
		return
	}
	// The global switch owns this run. Remove disabled projects before both
	// worker reconciliation and candidate selection, including review jobs.
	if len(d.config.DisabledProjects) > 0 {
		boards = slices.DeleteFunc(slices.Clone(boards), func(b *kanban.Board) bool {
			return d.config.DisabledProjects[b.ID]
		})
	}
	d.refreshWorkers(ctx, schedule, workers, boards)
	seen := make(map[int64]bool)
	for _, board := range boards {
		seen[board.ID] = true
		snapshot, err := d.currentSnapshot(ctx, board, previous[board.ID])
		if err != nil {
			continue
		}
		schedule.snapshots[board.ID] = snapshot
		flow := dispatchBoardFlow(snapshot)
		schedule.flows[board.ID] = flow
		if _, ok := schedule.seq[board.ID]; !ok {
			schedule.seq[board.ID] = snapshot.Seq
		}
		if !slices.ContainsFunc(board.Engineers, func(e *kanban.Engineer) bool {
			_, ok := schedule.workers[e.ID]
			return ok
		}) {
			continue
		}
		if flow.dev == 0 {
			continue
		}
		schedule.boards = append(schedule.boards, dispatchBoard{snapshot: snapshot, flow: flow})
	}
	maps.DeleteFunc(schedule.seq, func(id int64, _ int64) bool { return !seen[id] })
	for id := range schedule.flows {
		if !seen[id] {
			delete(schedule.flows, id)
		}
	}
	for id := range schedule.snapshots {
		if !seen[id] {
			delete(schedule.snapshots, id)
		}
	}
}

// A heartbeat changes expiry without emitting an event. Refresh once the
// cached deadline is reached, even on a completely idle board.
func (d *dispatchRun) currentSnapshot(ctx context.Context, b *kanban.Board, prior *kanban.Snapshot) (*kanban.Snapshot, error) {
	if prior != nil && prior.ProjectPath == b.ProjectPath && prior.UpdatedAt.Equal(b.UpdatedAt) {
		deadline := slices.ContainsFunc(prior.Cards, func(c *kanban.CardView) bool {
			return c.ClaimActive && (c.ClaimExpiresAt == nil || !c.ClaimExpiresAt.After(time.Now()))
		})
		if !deadline {
			if seq, err := d.core.LatestSeq(ctx, b.ID); err == nil && seq == prior.Seq {
				next := *prior
				details := *prior.BoardDetail
				details.Board = b
				next.BoardDetail = &details
				return &next, nil
			}
		}
	}
	return d.core.BoardSnapshot(ctx, b.ID)
}

// dispatchBoardFlow 只允许本机项目目录可访问、列结构仍符合研发模板的看板参与取卡。
func dispatchBoardFlow(snapshot *kanban.Snapshot) dispatchFlow {
	flow, err := templateFlow(snapshot.Columns)
	if err != nil || !filepath.IsAbs(snapshot.ProjectPath) {
		return dispatchFlow{}
	}
	info, err := os.Stat(snapshot.ProjectPath)
	if err != nil || !info.IsDir() {
		return dispatchFlow{}
	}
	return flow
}

// stampFailureBaseline 在故障说明事务提交后记下该评论对应的事件序号。
func (d *dispatchRun) stampFailureBaseline(eventSeq int64, baseline **dispatchBlock) {
	if baseline == nil || *baseline != nil || eventSeq <= 0 {
		return
	}
	*baseline = &dispatchBlock{seq: eventSeq}
}

// bindFailureBaseline 把留言事务的事件序号与租约释放事务的版本拼成屏蔽基准。
// 详情暂时读不到时保留已有字段，留给 fillDispatchBlocks 用下一次快照补齐。
func (d *dispatchRun) bindFailureBaseline(ctx context.Context, job dispatchJob, baseline *dispatchBlock, snap kanban.ReleaseCardSnapshot, formalInput *kanban.CardDetail, formalSeq int64) *dispatchBlock {
	block := baseline
	if block == nil {
		block = new(dispatchBlock)
		if snap.Changed {
			block.seq = snap.EventSeq
		}
	}
	block.actor = job.actor().Name
	if snap.Changed {
		block.version = snap.Version
	}
	if block.version == 0 && block.seq == 0 {
		return nil
	}
	card, err := d.core.GetCardDetail(ctx, job.id)
	if err != nil {
		// The failure note may have committed after actionable feedback.
		// Keep the earlier formal-input cursor on a transient read failure
		// so the observer can replay an unseen external event.
		if formalInput != nil && formalSeq > 0 {
			block.seq = min(cmp.Or(block.seq, formalSeq), formalSeq)
		}
		return block
	}
	if formalInput != nil && !sameDispatchFeedback(formalInput.Comments, card.Comments, job.actor().Name) {
		return nil
	}
	if !job.matches(card) {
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

// refreshWorkers distinguishes a real roster removal from a temporary
// executable/model discovery failure. Running tasks keep their original
// profile; changes take effect before the next task is assigned.
func (d *dispatchRun) refreshWorkers(ctx context.Context, schedule *dispatchSchedule, workers *sync.WaitGroup, boards []*kanban.Board) {
	availability := d.installed
	if availability == nil {
		availability = desktopHostAvailability
	}
	installed := availability()
	roster := make(map[int64]*kanban.Engineer)
	profiles := make(map[int64]dispatchProfile)
	ready := make(map[int64]bool)
	for _, board := range boards {
		for _, e := range board.Engineers {
			profile := d.config.Profiles[cmp.Or(e.RoleID, e.ID)]
			roster[e.ID] = e
			profiles[e.ID] = profile
			ready[e.ID] = profile.available(ctx, installed)
		}
	}
	for id, worker := range schedule.workers {
		e := roster[id]
		rosterChanged := e == nil || worker.review != (e.Kind == kanban.EngineerReview)
		// A profile change or transient probe failure cannot interrupt a
		// running host. On completion active is cleared before reconciliation,
		// so the old worker is canceled before it can receive another task.
		if !rosterChanged && (schedule.active[id] != 0 || (worker.profile == profiles[id] && ready[id])) {
			continue
		}
		if rosterChanged {
			slog.Info("desktop dispatch worker removed or changed role", "engineer_id", id, "card_id", schedule.active[id])
		}
		worker.cancel()
		<-worker.done
		delete(schedule.workers, id)
		delete(schedule.active, id)
		d.update(id, engineerStatus{State: "idle"})
	}
	for id, engineer := range roster {
		if _, ok := schedule.workers[id]; !ok && ready[id] {
			schedule.workers[id] = d.startWorker(ctx, workers, *engineer, profiles[id])
		}
	}
}

// startWorker 只启动对应工程师的一个领取协程，等待结束后才允许替换配置。
func (d *dispatchRun) startWorker(ctx context.Context, workers *sync.WaitGroup, engineer kanban.Engineer, profile dispatchProfile) dispatchWorker {
	ctx, cancel := context.WithCancel(ctx)
	worker := dispatchWorker{
		profile: profile, review: engineer.Kind == kanban.EngineerReview,
		cancel: cancel, cancelled: ctx.Done(), done: make(chan struct{}),
	}
	workCh := d.devWork
	if worker.review {
		workCh = d.reviewWork
	}
	d.update(engineer.ID, engineerStatus{State: "idle"})
	workers.Go(func() {
		defer close(worker.done)
		d.worker(ctx, workCh, engineer, profile, worker.review)
	})
	return worker
}

// retainUnassigned 在看板刷新后重试此前因无任务而挂起的领取请求。
func (d *dispatchRun) retainUnassigned(ctx context.Context, boards []dispatchBoard, waiting []dispatchWorkRequest, active map[int64]int64, blocked map[int64]*dispatchBlock, peerReserved ...map[int64]bool) []dispatchWorkRequest {
	if len(waiting) == 0 {
		return waiting
	}
	remaining := waiting[:0]
	for _, req := range waiting {
		if !d.tryAssign(ctx, boards, req, active, blocked, peerReserved...) {
			remaining = append(remaining, req)
		}
	}
	return remaining
}

// tryAssign 按最新快照为一位工程师选任务，成功时记下全局占用；取消的请求直接移除。
func (d *dispatchRun) tryAssign(ctx context.Context, boards []dispatchBoard, req dispatchWorkRequest, active map[int64]int64, blocked map[int64]*dispatchBlock, peerReserved ...map[int64]bool) bool {
	select {
	case <-req.cancelled:
		return true
	default:
	}
	job, ok := d.pickDispatchJob(boards, req, active, blocked, peerReserved...)
	if !ok {
		return false
	}
	select {
	case req.deliver <- job:
		active[req.engineer.ID] = job.id
		if d.core != nil {
			d.core.NoteDispatch(job.boardID)
		}
		return true
	case <-req.cancelled:
		return true
	case <-ctx.Done():
		return true
	}
}

// pickDispatchJob 跨工程师加入的看板比较优先级、进行中状态、位置与编号，任务和工程师占用都全局排除。
func (d *dispatchRun) pickDispatchJob(boards []dispatchBoard, req dispatchWorkRequest, active map[int64]int64, blocked map[int64]*dispatchBlock, peerReserved ...map[int64]bool) (dispatchJob, bool) {
	if active[req.engineer.ID] != 0 {
		return dispatchJob{}, false
	}
	reserved := make(map[int64]bool, len(active))
	for _, cardID := range active {
		reserved[cardID] = true
	}
	for _, peers := range peerReserved {
		for id, running := range peers {
			if running {
				reserved[id] = true
			}
		}
	}
	var best *kanban.CardView
	var job dispatchJob
	for _, board := range boards {
		snapshot := board.snapshot
		if slices.ContainsFunc(snapshot.Cards, func(card *kanban.CardView) bool {
			return card.ClaimActive && card.ClaimEngineerID == req.engineer.ID
		}) {
			return dispatchJob{}, false
		}
		if board.flow.dev == 0 {
			continue
		}
		index := slices.IndexFunc(snapshot.Engineers, func(e *kanban.Engineer) bool {
			return e.ID == req.engineer.ID && (e.Kind == kanban.EngineerReview) == req.review
		})
		if index < 0 {
			continue
		}
		for _, card := range snapshot.Cards {
			_, guardSupported := d.core.(reviewGuardCore)
			guard := guardSupported && req.review && dispatchGuardAvailable(card, board.flow, reserved)
			if !guard && !dispatchCardAvailable(card, board.flow, req, snapshot.Engineers, reserved, blocked) {
				continue
			}
			if best == nil || (guard && !job.guard) || guard == job.guard && compareDispatchCards(card, board.flow, best, job.flow) < 0 {
				best = card
				job = dispatchJob{
					id: card.ID, boardID: snapshot.ID, cardKey: card.Key, peers: snapshot,
					review: req.review, guard: guard, guardProfiles: maps.Clone(d.config.Profiles), engineer: *snapshot.Engineers[index], profile: req.profile,
					feedbackRecovery: blockFeedbackRecovery(blocked[card.ID], card.Version), flow: board.flow, project: snapshot.ProjectPath, projectDescription: snapshot.Description, retries: blockRetries(blocked[card.ID]),
				}
			}
		}
	}
	// Determine the new card's protocol from the selected board's recruited
	// roles, not a saved per-project choice. Existing cards use their pin.
	if best != nil && !job.review && best.ColumnID == job.flow.todo {
		job.dualRequested = dualRoleTeam(context.Background(), job.peers.Engineers, d.config.Profiles)
	}
	return job, best != nil
}

// dispatchCardAvailable 保留原来的阶段、依赖、人工专线、工程师绑定和失败版本过滤规则；
// 宿主进程故障造成的屏蔽到点后也放行一次。
func dispatchCardAvailable(card *kanban.CardView, flow dispatchFlow, req dispatchWorkRequest, team []*kanban.Engineer, reserved map[int64]bool, blocked map[int64]*dispatchBlock) bool {
	if req.review {
		if card.ColumnID != flow.review {
			return false
		}
	} else if card.ColumnID != flow.dev && card.ColumnID != flow.todo {
		return false
	}
	block := blocked[card.ID]
	if recovery := blockFeedbackRecovery(block, card.Version); recovery != nil &&
		(!recovery.sameReviewer(dispatchJob{review: req.review, engineer: req.engineer}) || recovery.profile.Host != req.profile.Host || recovery.profile.Model != req.profile.Model || req.profile.Effort != "" && recovery.profile.Effort != req.profile.Effort) {
		return false
	}
	return kanban.FreshDispatchEligible(card, time.Now()) && !reserved[card.ID] &&
		(block == nil || (block.version != 0 && card.Version > block.version) || block.retryDue()) &&
		kanban.DispatchEngineerMatches(card.Card, &req.engineer, team, req.review)
}

// compareDispatchCards maps the desktop workflow into the shared automatic dispatch order.
func compareDispatchCards(a *kanban.CardView, aFlow dispatchFlow, b *kanban.CardView, bFlow dispatchFlow) int {
	return kanban.CompareDispatchCards(a.Card, a.ColumnID == aFlow.review, a.ColumnID == aFlow.dev,
		b.Card, b.ColumnID == bFlow.review, b.ColumnID == bFlow.dev)
}

// worker 反复领取并执行任务；始终只持有一张卡，取消时三个等待位置均可退出。
func (d *dispatchRun) worker(ctx context.Context, workCh chan<- dispatchWorkRequest, engineer kanban.Engineer, profile dispatchProfile, review bool) {
	for {
		req := dispatchWorkRequest{
			engineer: engineer, profile: profile, review: review,
			deliver: make(chan dispatchJob), cancelled: ctx.Done(),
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
		d.update(job.engineer.ID, job.status("working"))
		var block *dispatchBlock
		err := d.handle(ctx, job, &block)
		result := dispatchCompletion{job: job, block: block, cancelled: ctx.Done()}
		status := engineerStatus{State: "idle"}
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, errDispatchSuperseded) {
			slog.Warn("desktop dispatch did not complete", "card_id", job.id, "board_id", job.boardID, "failure_code", dispatchFailureCode(err), "error", err)
			status = job.blockedStatus(block)
		}
		d.update(job.engineer.ID, status)
		select {
		case d.completed <- result:
		case <-ctx.Done():
			return
		}
	}
}

// status 保留运行中的任务所属看板和任务编号，供全局调度页面展示。
func (j dispatchJob) status(state string) engineerStatus {
	return engineerStatus{RoleID: j.engineer.RoleID, Nickname: j.engineer.Name, State: state, CardID: j.id, BoardID: j.boardID, CardKey: j.cardKey}
}

// blockedStatus 生成故障后的工程师状态；已排自动放行的故障带上下次重试时间，页面在状态后显示它。
func (j dispatchJob) blockedStatus(block *dispatchBlock) engineerStatus {
	status := j.status("blocked")
	if block != nil {
		status.Retry = block.retryAt
	}
	return status
}

// actor 返回这位工程师在看板上留下记录时使用的身份，名字就是工程师名。
func (j dispatchJob) actor() kanban.Actor {
	if j.guard {
		return kanban.Actor{Kind: kanban.ActorAgent, Name: "scheduler-guard:" + strconv.FormatInt(j.engineer.ID, 10)}
	}
	return kanban.Actor{Kind: kanban.ActorAgent, Name: j.engineer.Name}
}
