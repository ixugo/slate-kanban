package mcpapi

import (
	"context"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"slate-kanban/internal/core/kanban"
)

type saveScheduleIn struct {
	ID int64 `json:"id,omitempty" jsonschema:"0 创建，非零完整替换已有定时任务；停用用 enabled=false"`
	kanban.ScheduleInput
}

func (a API) registerScheduleTools(s *mcp.Server) {
	register(s, spec{"list_schedules", "查看定时任务。", kindRead}, func(ctx context.Context, _ kanban.Actor, _ struct{}) (any, error) {
		rows, err := a.core.ListSchedules(ctx)
		return map[string]any{"schedules": rows}, err
	})
	register(s, spec{"save_schedule", "仅 AI 可创建或完整替换定时任务。重复计划填写 expression（五字段 Cron：分 时 日 月 周）；一次性计划填写 run_at（RFC3339，精确到分钟，触发后自动停用）；两者二选一。timezone 为 IANA 时区如 Asia/Shanghai，enabled 控制启停。每次触发创建 human_only 待审核看板任务；服务需运行，停机后恢复仅执行一次，不补齐所有漏跑。", kindWrite}, func(ctx context.Context, actor kanban.Actor, in saveScheduleIn) (any, error) {
		return a.core.SaveSchedule(ctx, actor, in.ID, in.ScheduleInput)
	})
}
