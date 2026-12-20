package mcpapi

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"slate-kanban/internal/core/kanban"
)

type dispatchIn struct {
	BoardID int64 `json:"board_id" jsonschema:"当前看板编号"`
}

// registerDispatch 把心跳报告限制在工作视图，管理视图只读状态。
func (a API) registerDispatch(s *mcp.Server, v view) {
	register(s, spec{name: "get_dispatch_status", kind: kindRead, desc: "只读本板调度心跳、最近领取、可领数量及每卡限制。unknown 为未观测，expired 为心跳过期。"}, a.dispatchStatus)
	if v == viewAgent {
		register(s, spec{name: "dispatch_heartbeat", kind: kindWrite, desc: "正在守候此板的工作调度者报告心跳；服务端计时，两分钟无信号标为过期，不领取或续租。"}, a.dispatchHeartbeat)
	}
}

// dispatchStatus 保留与网页相同的只读查询语义。
func (a API) dispatchStatus(ctx context.Context, _ kanban.Actor, in dispatchIn) (any, error) {
	return a.core.DispatchStatus(ctx, in.BoardID)
}

// dispatchHeartbeat 由服务端确定来源和时间，不接受代理上报其他调度器的状态。
func (a API) dispatchHeartbeat(ctx context.Context, actor kanban.Actor, in dispatchIn) (any, error) {
	if err := a.core.DispatchHeartbeat(ctx, actor, in.BoardID); err != nil {
		return nil, err
	}
	return okOut{OK: true}, nil
}

// keepDispatchAlive 只在调度者明确声明的阻塞等待期间更新，连接取消时结束。
func (a API) keepDispatchAlive(ctx context.Context, actor kanban.Actor, board int64) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := a.core.DispatchHeartbeat(ctx, actor, board); err != nil {
				return
			}
		}
	}
}
