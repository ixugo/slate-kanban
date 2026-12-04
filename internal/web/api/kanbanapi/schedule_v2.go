package kanbanapi

import (
	"context"

	"github.com/gin-gonic/gin"
	"slate-kanban/internal/core/kanban"
)

type scheduleRunPath struct {
	RunID int64 `uri:"run_id" json:"-" form:"-"`
}
type scheduleRecipePath struct {
	RecipeID int64 `uri:"recipe_id" json:"-" form:"-"`
}
type scheduleRepairInput struct {
	scheduleRunPath
	RecipeID int64 `json:"recipe_id"`
}

func (a API) scheduleV2Routes(r gin.IRouter) {
	r.GET("/schedule-recipes", route(func(ctx context.Context, actor kanban.Actor, _ *struct{}) ([]kanban.ScheduleRecipe, error) {
		return a.core.ListScheduleRecipes(ctx, actor, 0)
	}))
	r.GET("/schedule-recipes/:recipe_id", route(func(ctx context.Context, actor kanban.Actor, in *scheduleRecipePath) (*kanban.RecipeDetail, error) {
		return a.core.GetScheduleRecipe(ctx, actor, in.RecipeID)
	}))
	r.POST("/schedule-recipes/:recipe_id/approve", route(func(ctx context.Context, actor kanban.Actor, in *scheduleRecipePath) (*kanban.ScheduleRecipe, error) {
		return a.core.ApproveScheduleRecipe(ctx, actor, in.RecipeID)
	}))
	r.POST("/schedule-recipes/:recipe_id/test", route(func(ctx context.Context, actor kanban.Actor, in *scheduleRecipePath) (*kanban.ScheduleRecipe, error) {
		return a.core.TestScheduleRecipe(ctx, actor, in.RecipeID)
	}))
	r.POST("/schedules/:schedule_id/run", route(func(ctx context.Context, actor kanban.Actor, in *schedulePath) (*kanban.ScheduleRun, error) {
		return a.core.ManualScheduleRun(ctx, actor, in.ScheduleID)
	}))
	r.GET("/schedule-runs/:run_id", route(func(ctx context.Context, actor kanban.Actor, in *scheduleRunPath) (*kanban.ScheduleRunDetail, error) {
		return a.core.GetScheduleRun(ctx, actor, in.RunID)
	}))
	r.POST("/schedule-runs/:run_id/cancel", route(func(ctx context.Context, actor kanban.Actor, in *scheduleRunPath) (empty, error) {
		return empty{}, a.core.CancelScheduleRun(ctx, actor, in.RunID)
	}))
	r.POST("/schedule-runs/:run_id/repair", route(func(ctx context.Context, actor kanban.Actor, in *scheduleRepairInput) (*kanban.ScheduleRun, error) {
		return a.core.ApplyScheduleRepair(ctx, actor, in.RunID, in.RecipeID)
	}))
}
