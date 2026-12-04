package kanban

import (
	"context"
	"errors"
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
}
type ScheduledTask struct {
	ID            int64 `json:"id" gorm:"primaryKey"`
	ScheduleInput `gorm:"embedded"`
	UpdatedBy     string     `json:"updated_by"`
	UpdatedAt     time.Time  `json:"updated_at"`
	NextRun       time.Time  `json:"next_run"`
	LastRun       *time.Time `json:"last_run"`
	FiredAt       *time.Time `json:"fired_at,omitempty"`
	LastCardID    int64      `json:"last_card_id"`
	LastError     string     `json:"last_error"`
}
type ScheduleRun struct {
	ID           int64     `json:"id" gorm:"primaryKey"`
	ScheduleID   int64     `json:"schedule_id" gorm:"index"`
	ScheduleName string    `json:"schedule_name,omitempty"`
	Timezone     string    `json:"timezone,omitempty"`
	RanAt        time.Time `json:"ran_at"`
	CardID       int64     `json:"card_id"`
	Error        string    `json:"error"`
}
type scheduler struct {
	db    *gorm.DB
	mu    sync.Mutex
	clock *cron.Cron
	core  Core
}

func WithSchedules(db *gorm.DB) Option { return func(c *Core) { c.scheduler = &scheduler{db: db} } }
func (c Core) StartSchedules() (func(), error) {
	s := c.scheduler
	if s == nil {
		return func() {}, nil
	}
	if err := s.db.AutoMigrate(&ScheduledTask{}, &ScheduleRun{}); err != nil {
		return nil, err
	}
	s.core = c
	s.clock = cron.New(cron.WithChain(cron.Recover(cron.DefaultLogger)))
	_, err := s.clock.AddFunc("* * * * *", s.tick)
	if err != nil {
		return nil, err
	}
	s.clock.Start()
	return func() { <-s.clock.Stop().Done() }, nil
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
	row.ScheduleInput = in
	row.UpdatedBy = actor.Name
	row.UpdatedAt = time.Now()
	row.NextRun = next
	row.FiredAt = nil
	if !in.Enabled {
		row.NextRun = time.Time{}
	}
	err = s.db.WithContext(ctx).Save(&row).Error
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
	row.NextRun = next
	row.UpdatedBy = actor.Name
	row.UpdatedAt = time.Now()
	result := db.Model(&ScheduledTask{}).Where("id = ?", id).Updates(map[string]any{
		"enabled": row.Enabled, "next_run": row.NextRun, "updated_by": row.UpdatedBy, "updated_at": row.UpdatedAt,
	})
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, ErrScheduleNotFound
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
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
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
		return tx.Delete(&row).Error
	})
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
	err := c.scheduler.db.WithContext(ctx).Order("id DESC").Limit(100).Find(&rows).Error
	return rows, err
}
func (s *scheduler) tick() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	var rows []ScheduledTask
	if s.db.Where("enabled = ? AND next_run <= ?", true, now).Find(&rows).Error != nil {
		return
	}
	for _, row := range rows {
		updates := map[string]any{}
		if row.RunAt != "" {
			// A one-time schedule is consumed atomically, even after service restarts.
			updates["enabled"] = false
			updates["next_run"] = time.Time{}
			updates["fired_at"] = now
		} else {
			spec, err := scheduleSpec(row.ScheduleInput)
			if err != nil {
				continue
			}
			updates["next_run"] = spec.Next(now)
		}
		// Claim the occurrence before creating a card; competing instances cannot execute it twice.
		result := s.db.Model(&ScheduledTask{}).Where("id = ? AND next_run = ? AND enabled = ?", row.ID, row.NextRun, true).Updates(updates)
		if result.Error != nil || result.RowsAffected != 1 {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		var card *Card
		err := s.core.run(ctx, row.BoardID, func(u *unit) error {
			var createErr error
			card, createErr = u.createCard(ctx, AutomationActor("schedule"), row.BoardID, CreateCardInput{Title: row.Title, Description: row.Description, HumanOnly: true})
			return createErr
		})
		cancel()
		run := ScheduleRun{ScheduleID: row.ID, ScheduleName: row.Name, Timezone: row.Timezone, RanAt: now}
		if err != nil {
			run.Error = err.Error()
		} else {
			run.CardID = card.ID
		}
		s.db.Create(&run)
		s.db.Model(&ScheduledTask{}).Where("id = ?", row.ID).Updates(map[string]any{"last_run": now, "last_card_id": run.CardID, "last_error": run.Error})
	}
}
