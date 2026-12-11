package kanban

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/robfig/cron/v3"
	"gorm.io/gorm"
)

type ScheduleInput struct {
	Name        string `json:"name"`
	Expression  string `json:"expression,omitempty" jsonschema:"重复计划的五字段 Cron；一次性任务不填"`
	RunAt       string `json:"run_at,omitempty" jsonschema:"一次性任务的 RFC3339 时间，精确到分钟，例如 2026-12-05T09:00:00+08:00；重复计划不填"`
	Timezone    string `json:"timezone"`
	BoardID     int64  `json:"board_id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
	Mode        string `json:"mode,omitempty" jsonschema:"card（兼容模式）、script、function、agent"`
	RecipeID    int64  `json:"recipe_id,omitempty" jsonschema:"脚本/函数/Agent 使用已审核执行定义编号"`
}
type ScheduledTask struct {
	ID                  int64 `json:"id" gorm:"primaryKey"`
	ScheduleInput       `gorm:"embedded"`
	UpdatedBy           string     `json:"updated_by"`
	UpdatedAt           time.Time  `json:"updated_at"`
	NextRun             time.Time  `json:"next_run"`
	LastRun             *time.Time `json:"last_run"`
	FiredAt             *time.Time `json:"fired_at,omitempty"`
	LastCardID          int64      `json:"last_card_id"`
	LastError           string     `json:"last_error"`
	Revision            int64      `json:"revision"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	CircuitOpen         bool       `json:"circuit_open"`
}
type ScheduleRun struct {
	ID                int64      `json:"id" gorm:"primaryKey"`
	ScheduleID        int64      `json:"schedule_id" gorm:"index"`
	ScheduleName      string     `json:"schedule_name,omitempty"`
	Timezone          string     `json:"timezone,omitempty"`
	RanAt             time.Time  `json:"ran_at"`
	CardID            int64      `json:"card_id"`
	Error             string     `json:"error"`
	BoardID           int64      `json:"board_id"`
	Mode              string     `json:"mode,omitempty"`
	Status            string     `json:"status,omitempty" gorm:"index:idx_schedule_run_state"`
	Success           *bool      `json:"success"`
	OccurrenceKey     *string    `json:"-" gorm:"uniqueIndex"`
	ScheduledAt       *time.Time `json:"scheduled_at,omitempty"`
	StartedAt         *time.Time `json:"started_at,omitempty"`
	FinishedAt        *time.Time `json:"finished_at,omitempty"`
	PlanRevision      int64      `json:"plan_revision"`
	RecipeID          int64      `json:"recipe_id,omitempty"`
	RepairCardID      int64      `json:"repair_card_id,omitempty"`
	Repaired          bool       `json:"repaired"`
	Manual            bool       `json:"manual"`
	AttemptCount      int        `json:"attempt_count"`
	NextAttemptAt     *time.Time `json:"next_attempt_at,omitempty"`
	ExecutionState    string     `json:"execution_state,omitempty"`
	ValidationState   string     `json:"validation_state,omitempty"`
	DeliveryState     string     `json:"delivery_state,omitempty"`
	Report            string     `json:"report,omitempty"`
	Evidence          []string   `json:"evidence,omitempty" gorm:"serializer:json;type:text"`
	PlanTitle         string     `json:"plan_title,omitempty"`
	PlanDescription   string     `json:"plan_description,omitempty"`
	RepairCount       int        `json:"repair_count"`
	PreviousRecipeID  int64      `json:"previous_recipe_id,omitempty"`
	RecoveryAttempted bool       `json:"recovery_attempted"`
	RecoveryError     string     `json:"recovery_error,omitempty"`
}
type scheduler struct {
	db         *gorm.DB
	mu         sync.Mutex
	clock      *cron.Cron
	core       Core
	httpClient *http.Client // test-only injection; production uses fixed-source client
	ctx        context.Context
	cancel     context.CancelFunc
	done       chan struct{}
	wake       chan struct{}
	active     map[int64]context.CancelFunc
}

func WithSchedules(db *gorm.DB) Option { return func(c *Core) { c.scheduler = &scheduler{db: db} } }

// WithScheduleHTTPClient injects a fixture transport for integration tests. Application wiring never sets it.
func WithScheduleHTTPClient(client *http.Client) Option {
	return func(c *Core) {
		if c.scheduler != nil {
			c.scheduler.httpClient = client
		}
	}
}
func (c Core) StartSchedules() (func(), error) {
	s := c.scheduler
	if s == nil {
		return func() {}, nil
	}
	if err := s.db.AutoMigrate(&ScheduledTask{}, &ScheduleRun{}, &ScheduleAttempt{}, &ScheduleRecipe{}); err != nil {
		return nil, err
	}
	s.core = c
	// A running process cannot be safely replayed when its outcome is unknown.
	if err := s.db.Model(&ScheduleRun{}).Where("status = ?", "running").Updates(map[string]any{"status": "interrupted", "success": nil, "error": "服务中断，结果未确认", "finished_at": time.Now()}).Error; err != nil {
		return nil, err
	}
	if err := s.db.Model(&ScheduleAttempt{}).Where("status = ?", "running").Updates(map[string]any{"status": "interrupted", "error": "服务中断，结果未确认", "finished_at": time.Now()}).Error; err != nil {
		return nil, err
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.done = make(chan struct{})
	s.wake = make(chan struct{}, 1)
	s.active = map[int64]context.CancelFunc{}
	s.clock = cron.New(cron.WithChain(cron.Recover(cron.DefaultLogger)))
	_, err := s.clock.AddFunc("* * * * *", s.tick)
	if err != nil {
		return nil, err
	}
	s.clock.Start()
	go s.runLoop()
	s.tick()
	return func() { <-s.clock.Stop().Done(); s.cancel(); <-s.done }, nil
}
func validateSchedule(in ScheduleInput, now time.Time) (time.Time, error) {
	if strings.TrimSpace(in.Name) == "" || len(in.Name) > 200 || strings.TrimSpace(in.Title) == "" || len(in.Title) > 200 || len(in.Description) > 20000 || in.BoardID <= 0 {
		return time.Time{}, ErrInvalidInput
	}
	if in.Timezone == "" || strings.ContainsAny(in.Timezone, " \t\r\n") {
		return time.Time{}, invalidf("无效时区")
	}
	if _, err := time.LoadLocation(in.Timezone); err != nil {
		return time.Time{}, invalidf("无效时区")
	}
	if (in.Expression == "") == (in.RunAt == "") {
		return time.Time{}, invalidf("重复计划 expression 和一次性计划 run_at 必须二选一")
	}
	if in.RunAt != "" {
		at, err := time.Parse(time.RFC3339, in.RunAt)
		if err != nil || at.Second() != 0 || at.Nanosecond() != 0 {
			return time.Time{}, invalidf("一次性计划须使用 RFC3339 时间，精确到分钟")
		}
		if in.Enabled && !at.After(now) {
			return time.Time{}, invalidf("一次性计划的时间必须晚于当前时间")
		}
		return at, nil
	}
	spec, err := scheduleSpec(in)
	if err != nil {
		return time.Time{}, err
	}
	next := spec.Next(now)
	if next.IsZero() {
		return time.Time{}, invalidf("没有未来执行时间")
	}
	return next, nil
}

func scheduleSpec(in ScheduleInput) (cron.Schedule, error) {
	if strings.Contains(in.Expression, "TZ=") || len(in.Expression) > 100 {
		return nil, ErrInvalidInput
	}
	spec, err := cron.ParseStandard("CRON_TZ=" + in.Timezone + " " + in.Expression)
	if err != nil {
		return nil, invalidf("无效 Cron 表达式")
	}
	return spec, nil
}
func (c Core) SaveSchedule(ctx context.Context, actor Actor, id int64, in ScheduleInput) (*ScheduledTask, error) {
	if err := requireAgent(actor); err != nil {
		return nil, err
	}
	if c.scheduler == nil {
		return nil, ErrInvalidInput
	}
	in.Expression = strings.TrimSpace(in.Expression)
	in.Mode = normalizedMode(in.Mode)
	in.RunAt = strings.TrimSpace(in.RunAt)
	next, err := validateSchedule(in, time.Now())
	if err != nil {
		return nil, err
	}
	if _, err = c.GetBoard(ctx, in.BoardID); err != nil {
		return nil, err
	}
	s := c.scheduler
	s.mu.Lock()
	defer s.mu.Unlock()
	row := ScheduledTask{}
	if id != 0 {
		if err = s.db.WithContext(ctx).First(&row, id).Error; err != nil {
			return nil, err
		}
	}
	if in.Mode != ScheduleModeCard {
		recipe, err := s.approvedRecipe(ctx, in)
		if err != nil {
			return nil, err
		}
		if recipe.RepairRunID != 0 && recipe.ID != row.RecipeID {
			return nil, invalidf("候选修复须使用关联修复流程")
		}
	} else if in.RecipeID != 0 {
		return nil, invalidf("创建任务模式不使用执行定义")
	}
	row.Revision++
	row.ConsecutiveFailures = 0
	row.CircuitOpen = false
	row.ScheduleInput = in
	row.UpdatedBy = actor.Name
	row.UpdatedAt = time.Now()
	row.NextRun = next
	row.FiredAt = nil
	if !in.Enabled {
		row.NextRun = time.Time{}
	}
	err = s.db.WithContext(ctx).Save(&row).Error
	if err == nil && id != 0 {
		s.cancelPending(ctx, id, "计划版本已变化")
	}
	return &row, err
}

// SetScheduleEnabled is the only human update operation. Resuming computes
// the next future occurrence, rather than replaying time spent paused.
func (c Core) SetScheduleEnabled(ctx context.Context, actor Actor, id int64, enabled bool) (*ScheduledTask, error) {
	if err := requireHuman(actor); err != nil {
		return nil, err
	}
	if id <= 0 || c.scheduler == nil {
		return nil, ErrScheduleNotFound
	}
	s := c.scheduler
	s.mu.Lock()
	defer s.mu.Unlock()
	db := s.db.WithContext(ctx)
	var row ScheduledTask
	if err := db.First(&row, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrScheduleNotFound
		}
		return nil, err
	}
	if row.Enabled == enabled {
		return &row, nil
	}
	next := time.Time{}
	if enabled {
		if normalizedMode(row.Mode) != ScheduleModeCard {
			in := row.ScheduleInput
			in.Enabled = true
			if _, err := s.approvedRecipe(ctx, in); err != nil {
				return nil, err
			}
		}
		if row.RunAt != "" {
			at, err := time.Parse(time.RFC3339, row.RunAt)
			if err != nil || row.FiredAt != nil || !at.After(time.Now()) {
				return nil, ErrScheduleExpired
			}
		}
		in := row.ScheduleInput
		in.Enabled = true
		var err error
		next, err = validateSchedule(in, time.Now())
		if err != nil {
			return nil, err
		}
		if _, err = c.GetBoard(ctx, row.BoardID); err != nil {
			return nil, err
		}
	}
	row.Enabled = enabled
	// Invalidate work that was claimed before a pause/resume even when the
	// plan is enabled again before that worker reaches its next side effect.
	row.Revision++
	if enabled {
		row.ConsecutiveFailures = 0
		row.CircuitOpen = false
	}
	row.NextRun = next
	row.UpdatedBy = actor.Name
	row.UpdatedAt = time.Now()
	result := db.Model(&ScheduledTask{}).Where("id = ?", id).Updates(map[string]any{
		"enabled": row.Enabled, "revision": row.Revision, "next_run": row.NextRun, "updated_by": row.UpdatedBy, "updated_at": row.UpdatedAt, "consecutive_failures": row.ConsecutiveFailures, "circuit_open": row.CircuitOpen,
	})
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, ErrScheduleNotFound
	}
	if !enabled {
		s.cancelPending(ctx, id, "用户暂停计划")
	}
	return &row, nil
}

// DeleteSchedule removes the plan, not the cards or execution history it
// already generated. Preserve the name on older run records before removal.
func (c Core) DeleteSchedule(ctx context.Context, actor Actor, id int64) error {
	if err := requireHuman(actor); err != nil {
		return err
	}
	if id <= 0 || c.scheduler == nil {
		return ErrScheduleNotFound
	}
	s := c.scheduler
	s.mu.Lock()
	defer s.mu.Unlock()
	cards := s.pendingCards(ctx, id)
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row ScheduledTask
		if err := tx.First(&row, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrScheduleNotFound
			}
			return err
		}
		if err := tx.Model(&ScheduleRun{}).Where("schedule_id = ? AND (schedule_name = '' OR schedule_name IS NULL)", id).Updates(map[string]any{"schedule_name": row.Name, "timezone": row.Timezone}).Error; err != nil {
			return err
		}
		if err := tx.Model(&ScheduleRun{}).Where("schedule_id = ? AND status IN ?", id, []string{"queued", "retry_wait", "awaiting_agent", "repairing"}).Updates(map[string]any{"status": "cancelled", "finished_at": time.Now(), "error": "用户删除计划"}).Error; err != nil {
			return err
		}
		return tx.Delete(&row).Error
	})
	if err == nil {
		s.holdCards(ctx, cards, "用户删除定时计划")
	}
	return err
}

func (c Core) ListSchedules(ctx context.Context) ([]ScheduledTask, error) {
	rows := []ScheduledTask{}
	if c.scheduler == nil {
		return rows, nil
	}
	err := c.scheduler.db.WithContext(ctx).Order("id DESC").Find(&rows).Error
	return rows, err
}
func (c Core) ScheduleRuns(ctx context.Context) ([]ScheduleRun, error) {
	rows := []ScheduleRun{}
	if c.scheduler == nil {
		return rows, nil
	}
	err := c.scheduler.db.WithContext(ctx).Omit("report", "evidence", "plan_description").Order("id DESC").Limit(100).Find(&rows).Error
	for i := range rows {
		normalizeRun(&rows[i])
	}
	return rows, err
}
