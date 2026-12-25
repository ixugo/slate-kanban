package mcpapi

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"slate-kanban/internal/core/kanban"
)

type guardClaimIn struct {
	CardID       int64 `json:"card_id"`
	EngineerID   int64 `json:"engineer_id"`
	LeaseMinutes int   `json:"lease_minutes,omitempty"`
}
type guardResolveIn struct {
	CardID         int64                      `json:"card_id"`
	Version        int64                      `json:"version"`
	EngineerID     int64                      `json:"engineer_id"`
	FeedbackDigest string                     `json:"feedback_digest"`
	Decision       kanban.ReviewGuardDecision `json:"decision"`
}
type guardReleaseIn struct {
	CardID     int64  `json:"card_id"`
	Version    int64  `json:"version"`
	EngineerID int64  `json:"engineer_id"`
	Failure    string `json:"failure,omitempty"`
}

func (a API) registerReviewGuard(s *mcp.Server) {
	register(s, spec{name: "claim_review_guard", kind: kindWrite, desc: "独立调度守卫专用领取：第四次及以后真实审查失败，或初次+三次同会话程序校验均被拒绝或独立可执行续接预算耗尽、常规调度冻结时可领。独立会话沿用来源执行的同模型，默认高档；仅评估不研发。空结果表示不可领或旧第三轮已恢复。"}, a.claimReviewGuard)
	register(s, spec{name: "resolve_review_guard", kind: kindWrite, desc: "守卫专用结构化决定：continue 只放行一轮（新根因、目标、预算、来源、成功率），dependency 原子关联或创建阻塞任务，inbox 返回收件箱。不能审批/交付。"}, a.resolveReviewGuard)
	register(s, spec{name: "release_review_guard", kind: kindWrite, desc: "未确认守卫结论时释放本轮租约；宿主错误限定一次重试，重复错误如实安全归还收件箱。"}, a.releaseReviewGuard)
}
func (a API) claimReviewGuard(ctx context.Context, actor kanban.Actor, in guardClaimIn) (any, error) {
	detail, err := a.core.ClaimReviewGuard(ctx, actor, in.CardID, kanban.ClaimReviewGuardInput{EngineerID: in.EngineerID, LeaseMinutes: in.LeaseMinutes})
	if err != nil {
		return nil, err
	}
	if detail == nil {
		return map[string]any{"card": nil}, nil
	}
	return map[string]any{"card": taskOf(detail), "guard_lease_version": detail.ReviewLoop.GuardLeaseVersion, "guard_targets": detail.ReviewLoop.GuardTargets(), "feedback_digest": kanban.DispatchFeedbackDigest(detail.Comments, actor.Name)}, nil
}
func (a API) resolveReviewGuard(ctx context.Context, actor kanban.Actor, in guardResolveIn) (any, error) {
	return finished(a.core.ResolveReviewGuard(ctx, actor, in.CardID, kanban.ResolveReviewGuardInput{Version: in.Version, EngineerID: in.EngineerID, FeedbackDigest: in.FeedbackDigest, Decision: in.Decision}))
}
func (a API) releaseReviewGuard(ctx context.Context, actor kanban.Actor, in guardReleaseIn) (any, error) {
	return finished(a.core.ReleaseReviewGuard(ctx, actor, in.CardID, kanban.ReleaseReviewGuardInput{Version: in.Version, EngineerID: in.EngineerID, Failure: in.Failure}))
}
