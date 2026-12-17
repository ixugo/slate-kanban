package kanbanapi

import (
	"context"

	"github.com/gin-gonic/gin"

	"slate-kanban/internal/core/kanban"
)

// engineerRoutes 注册工程师和项目团队的路由。工程师由人培养和修改，没有删除接口；
// 项目团队只能招募已有的工程师或解绑，不能在项目里修改工程师。
func (a API) engineerRoutes(r gin.IRouter) {
	r.GET("/engineers", route(a.listEngineers))
	r.POST("/engineers", route(a.cultivateEngineer))
	r.PATCH("/engineers/:engineer_id", route(a.updateEngineer))
	r.POST("/boards/:board_id/team", route(a.recruitEngineer))
	r.DELETE("/boards/:board_id/team/:engineer_id", route(a.unbindEngineer))
}

// engineerPath 是路径里的工程师编号。
type engineerPath struct {
	EngineerID int64 `uri:"engineer_id" json:"-" form:"-"`
}

// updateEngineerInput 是修改工程师的请求：路径里的编号加请求体里要改的字段。
type updateEngineerInput struct {
	engineerPath
	kanban.UpdateEngineerInput
}

// recruitEngineerInput 是招募的请求：路径里的看板编号加请求体里的工程师编号。
type recruitEngineerInput struct {
	boardPath
	EngineerID int64  `json:"engineer_id"`
	Nickname   string `json:"nickname"`
}

// unbindEngineerInput 是解绑的请求：路径里的看板编号和工程师编号。
type unbindEngineerInput struct {
	boardPath
	engineerPath
}

// listEngineers 返回全部工程师，雪藏的排在最后。
func (a API) listEngineers(ctx context.Context, _ kanban.Actor, _ *struct{}) ([]*kanban.Engineer, error) {
	return a.core.ListEngineers(ctx)
}

// cultivateEngineer 培养一位新工程师。
func (a API) cultivateEngineer(ctx context.Context, actor kanban.Actor, in *kanban.EngineerInput) (*kanban.Engineer, error) {
	return a.core.CultivateEngineer(ctx, actor, *in)
}

// updateEngineer 修改工程师的名称、类型、提示词、头像或雪藏状态。
func (a API) updateEngineer(ctx context.Context, actor kanban.Actor, in *updateEngineerInput) (*kanban.Engineer, error) {
	return a.core.UpdateEngineer(ctx, actor, in.EngineerID, in.UpdateEngineerInput)
}

// recruitEngineer 把已有的工程师招募进项目团队，返回招募后的团队。
func (a API) recruitEngineer(ctx context.Context, actor kanban.Actor, in *recruitEngineerInput) ([]*kanban.Engineer, error) {
	return a.core.RecruitEngineer(ctx, actor, in.BoardID, in.EngineerID, in.Nickname)
}

// unbindEngineer 把工程师从项目团队解绑，返回解绑后的团队；已经不在团队里也返回成功。
func (a API) unbindEngineer(ctx context.Context, actor kanban.Actor, in *unbindEngineerInput) ([]*kanban.Engineer, error) {
	return a.core.UnbindEngineer(ctx, actor, in.BoardID, in.EngineerID)
}
