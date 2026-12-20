package desktop

import "slate-kanban/internal/core/kanban"

// reportDispatch 从派发循环采集状态，不依赖页面访问。每轮按看板扫描一次卡片和工程师。
func (d *dispatchRun) reportDispatch(s *dispatchSchedule) {
	for id, snap := range s.snapshots {
		capacity := kanban.DispatchCapacity{
			Ready: map[int64]bool{}, Busy: map[int64]bool{}, Reserved: map[int64]bool{}, Blocked: map[int64]int64{},
			Valid: s.flows[id].dev != 0, Reviews: map[int64]*kanban.ReviewRisk{},
		}
		for _, e := range snap.Engineers {
			_, ok := s.workers[e.ID]
			capacity.Ready[e.ID] = ok
			if job := s.active[e.ID]; job != 0 {
				capacity.Busy[e.ID] = true
				capacity.Reserved[job] = true
			}
		}
		for _, v := range snap.Cards {
			if risk := s.reviewRisks[v.ID]; risk != nil && risk.project == snap.ProjectPath && risk.branch == v.Branch && risk.targetBranch == v.TargetBranch && risk.base == v.BaseSHA {
				capacity.Reviews[v.ID] = &risk.ReviewRisk
			}
			if b := s.blocked[v.ID]; b != nil && !b.retryDue() && (b.version == 0 || b.version >= v.Version) {
				capacity.Blocked[v.ID] = v.Version
			}
		}
		d.core.DesktopPulse(id, capacity)
	}
}
