package kanbanapi

import (
	"context"

	"github.com/gin-gonic/gin"
	"slate-kanban/internal/core/kanban"
)

type schedulePath struct {
	ScheduleID int64 `uri:"schedule_id" json:"-" form:"-"`
}
type scheduleEnabledInput struct {
	schedulePath
	Enabled *bool `json:"enabled"`
}

func (a API) scheduleRoutes(r gin.IRouter) {
	a.scheduleV2Routes(r)
	r.GET("/schedules", route(func(ctx context.Context, _ kanban.Actor, _ *struct{}) ([]kanban.ScheduledTask, error) {
		return a.core.ListSchedules(ctx)
	}))
	r.GET("/schedule-runs", route(func(ctx context.Context, _ kanban.Actor, _ *struct{}) ([]kanban.ScheduleRun, error) {
		return a.core.ScheduleRuns(ctx)
	}))
	r.PATCH("/schedules/:schedule_id/enabled", route(func(ctx context.Context, actor kanban.Actor, in *scheduleEnabledInput) (*kanban.ScheduledTask, error) {
		if in.Enabled == nil {
			return nil, kanban.ErrInvalidInput.WithMsg("enabled is required")
		}
		return a.core.SetScheduleEnabled(ctx, actor, in.ScheduleID, *in.Enabled)
	}))
	r.DELETE("/schedules/:schedule_id", route(func(ctx context.Context, actor kanban.Actor, in *schedulePath) (empty, error) {
		return empty{}, a.core.DeleteSchedule(ctx, actor, in.ScheduleID)
	}))
}
