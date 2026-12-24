package mcpapi

import (
	"context"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"slate-kanban/internal/core/kanban"
)

type MergeRequest struct {
	CardID   int64  `json:"card_id"`
	Version  int64  `json:"version"`
	Approval int64  `json:"approval" jsonschema:"最新审查通过评论 ID"`
	Base     string `json:"base" jsonschema:"已审范围起点完整 SHA"`
	Head     string `json:"reviewed_head" jsonschema:"已审分支完整 SHA"`
}

type LocalTools struct {
	AfterFinish         func(context.Context, *kanban.CardDetail)
	VerifyReviewReceipt func(context.Context, kanban.Actor, int64, string, string, []RegressionReceipt) ([]RegressionReceipt, error)
	Correction          func(context.Context, kanban.Actor, int64) *kanban.CorrectionProof
	Verified            func(context.Context, kanban.Actor, int64, kanban.FinishCardInput) (string, error)
	Preflight           func(context.Context, kanban.Actor, int64) (any, error)
	Merge               func(context.Context, kanban.Actor, MergeRequest) (any, error)
	Terminal            func(context.Context, kanban.Actor, int64) (any, error)
}

type localKey struct{}

// WithLocalTools is mounted only behind the desktop loopback gate.
func WithLocalTools(next http.Handler, local LocalTools) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), localKey{}, local)))
	})
}

// register 只给桌面本地工作会话开放仓库和终端能力。
func (local LocalTools) register(s *mcp.Server) {
	if local.Preflight != nil {
		register(s, spec{name: "preflight_card", kind: kindRead, desc: "只读检查持有任务的目标、分叉点和共改文件，不代表批准合入。"}, func(ctx context.Context, actor kanban.Actor, in cardIn) (any, error) {
			return local.Preflight(ctx, actor, in.CardID)
		})
	}
	register(s, spec{name: "merge_card", kind: kindDestroy, desc: "在登记的主工作区变基并快进已审分支。需持有审查任务和最新审批，同仓库排队合并，自动暂存并恢复本地改动。执行本机启用的合并前后验证，通过后返回 merged_commits 供 finish_card，共改路径见可选 shared_paths。"}, local.Merge)
	register(s, spec{name: "get_card_terminal", kind: kindRead, desc: "读取进行中任务的当前终端输出快照。"}, func(ctx context.Context, actor kanban.Actor, in cardIn) (any, error) {
		return local.Terminal(ctx, actor, in.CardID)
	})
}
