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
	register(s, spec{"save_schedule", "仅 AI 可创建或完整替换定时任务。重复计划填写 expression（五字段 Cron：分 时 日 月 周）；一次性计划填写 run_at（RFC3339，精确到分钟，触发后自动停用）；两者二选一。timezone 为 IANA 时区如 Asia/Shanghai，enabled 控制启停。mode=card（默认）仅生成待审核任务；script/function/agent 必须关联已审核 recipe_id。业务成功由独立验收判断。若执行定义未审核，先保存 enabled=false 的草稿；服务需运行，停机后恢复仅执行一次，不补齐所有漏跑。", kindWrite}, func(ctx context.Context, actor kanban.Actor, in saveScheduleIn) (any, error) {
		return a.core.SaveSchedule(ctx, actor, in.ID, in.ScheduleInput)
	})
	register(s, spec{"propose_schedule_recipe", "提议版本化执行定义，由用户审核后启用。script 指定项目内相对路径 .py/.js/.sh；函数 json_file/https_json 读取授权数据，agent 使用同一确定性校验函数。contract 至少有 required_fields/true_field/items_field/freshness_field 之一。修复候选指定 repair_run_id，需要领取关联修复卡，保留同一业务验收合同。", kindWrite}, func(ctx context.Context, actor kanban.Actor, in kanban.ScheduleRecipeInput) (any, error) {
		return a.core.ProposeScheduleRecipe(ctx, actor, in)
	})
	register(s, spec{"list_schedule_recipes", "按项目查看执行定义和审核状态。", kindRead}, func(ctx context.Context, actor kanban.Actor, in struct {
		BoardID int64 `json:"board_id"`
	}) (any, error) { rows, err := a.core.ListScheduleRecipes(ctx, actor, in.BoardID); return map[string]any{"recipes": rows}, err })
	register(s, spec{"get_schedule_run", "查看已领取关联修复任务的运行及验收证据。Agent 不可修改成功状态。", kindRead}, func(ctx context.Context, actor kanban.Actor, in struct {
		RunID int64 `json:"run_id"`
	}) (any, error) { return a.core.GetScheduleRun(ctx, actor, in.RunID) })
}
