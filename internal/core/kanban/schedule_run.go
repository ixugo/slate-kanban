package kanban

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"
)

type ScheduleAttempt struct {
	ID              int64      `json:"id" gorm:"primaryKey"`
	RunID           int64      `json:"run_id" gorm:"index:idx_schedule_attempt_run"`
	Number          int        `json:"number"`
	RecipeID        int64      `json:"recipe_id"`
	Status          string     `json:"status"`
	Success         *bool      `json:"success"`
	StartedAt       time.Time  `json:"started_at"`
	FinishedAt      *time.Time `json:"finished_at,omitempty"`
	ExecutionState  string     `json:"execution_state,omitempty"`
	ValidationState string     `json:"validation_state,omitempty"`
	DeliveryState   string     `json:"delivery_state,omitempty"`
	Report          string     `json:"report,omitempty"`
	Evidence        []string   `json:"evidence,omitempty" gorm:"serializer:json;type:text"`
	Error           string     `json:"error"`
}
type ScheduleRunDetail struct {
	ScheduleRun
	Attempts []ScheduleAttempt `json:"attempts"`
}

func normalizedMode(mode string) string {
	if mode == "" {
		return ScheduleModeCard
	}
	return mode
}
func normalizeRun(r *ScheduleRun) {
	if r.Status == "" {
		r.Status = "legacy"
		r.Success = nil
	}
	r.Mode = normalizedMode(r.Mode)
}
func (s *scheduler) signal() {
	if s.wake != nil {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}
func (s *scheduler) pendingCards(ctx context.Context, id int64) []int64 {
	var runs []ScheduleRun
	_ = s.db.WithContext(ctx).Where("schedule_id = ? AND status IN ?", id, []string{"awaiting_agent", "repairing"}).Find(&runs).Error
	cards := []int64{}
	for _, r := range runs {
		if r.RepairCardID > 0 {
			cards = append(cards, r.RepairCardID)
		} else if r.CardID > 0 {
			cards = append(cards, r.CardID)
		}
	}
	return cards
}
func (s *scheduler) holdCards(ctx context.Context, ids []int64, why string) {
	for _, id := range ids {
		card, err := s.core.GetCard(ctx, id)
		if err != nil {
			continue
		}
		human := true
		actor := AutomationActor("schedule")
		// Record the hold as a system event and do not impersonate a user.
		err = s.core.run(ctx, card.BoardID, func(u *unit) error {
			current, e := u.loadCard(ctx, card.BoardID, id)
			if e != nil {
				return e
			}
			if e = u.updateCard(ctx, actor, current, UpdateCardInput{HumanOnly: &human}); e != nil {
				return e
			}
			_, _, e = u.addComment(ctx, actor, current, why+"。暂停新的自动派发，已有执行需由用户核对。", "")
			return e
		})
		if err != nil {
			slog.Warn("暂停关联卡片失败", "card_id", id, "error", err)
		}
	}
}
func (s *scheduler) cancelPending(ctx context.Context, id int64, why string) {
	cards := s.pendingCards(ctx, id)

	if err := s.db.WithContext(ctx).Model(&ScheduleRun{}).Where("schedule_id = ? AND status IN ?", id, []string{"queued", "retry_wait", "awaiting_agent", "repairing"}).Updates(map[string]any{"status": "cancelled", "error": why, "finished_at": time.Now()}).Error; err != nil {
		slog.Warn("更新定时运行取消状态失败", "error", err)
	} else {
		s.holdCards(ctx, cards, why)
	}
}
func (s *scheduler) tick() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	var rows []ScheduledTask
	if err := s.db.Where("enabled = ? AND next_run <= ?", true, now).Find(&rows).Error; err != nil {
		slog.Warn("读取到期定时任务失败", "error", err)
		return
	}
	for _, row := range rows {
		err := s.db.Transaction(func(tx *gorm.DB) error {
			var active int64
			if err := tx.Model(&ScheduleRun{}).Where("schedule_id = ? AND status IN ?", row.ID, []string{"queued", "running", "retry_wait", "awaiting_agent", "repairing"}).Count(&active).Error; err != nil {
				return err
			}
			if active > 0 && row.RunAt != "" {
				return nil
			}
			updates := map[string]any{}
			if row.RunAt != "" {
				updates["enabled"] = false
				updates["next_run"] = time.Time{}
				updates["fired_at"] = now
			} else {
				spec, err := scheduleSpec(row.ScheduleInput)
				if err != nil {
					return err
				}
				updates["next_run"] = spec.Next(now)
			}
			claimed := tx.Model(&ScheduledTask{}).Where("id = ? AND next_run = ? AND enabled = ?", row.ID, row.NextRun, true).Updates(updates)
			if claimed.Error != nil {
				return claimed.Error
			}
			if claimed.RowsAffected != 1 {
				return nil
			}
			run := newScheduleRun(row, now, false)
			if active > 0 {
				run.Status = "skipped"
				run.Error = "已有运行或修复尚未完成"
				run.FinishedAt = &now
			}
			key := fmt.Sprintf("%d/%s", row.ID, row.NextRun.UTC().Format(time.RFC3339Nano))
			run.OccurrenceKey = &key
			return tx.Create(&run).Error
		})
		if err != nil {
			slog.Warn("登记定时任务运行失败", "schedule_id", row.ID, "error", err)
		}
	}
	s.signal()
}
func newScheduleRun(row ScheduledTask, now time.Time, manual bool) ScheduleRun {
	at := row.NextRun
	if manual {
		at = now
	}
	return ScheduleRun{ScheduleID: row.ID, ScheduleName: row.Name, Timezone: row.Timezone, BoardID: row.BoardID, Mode: normalizedMode(row.Mode), Status: "queued", ScheduledAt: &at, RanAt: now, PlanRevision: row.Revision, RecipeID: row.RecipeID, PlanTitle: row.Title, PlanDescription: row.Description, Manual: manual, ExecutionState: "pending", ValidationState: "pending", DeliveryState: "pending"}
}
func (s *scheduler) runLoop() {
	defer close(s.done)
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		case <-s.wake:
		}
		if s.ctx.Err() != nil {
			return
		}
		s.advanceAgentRuns()
		s.reconcileRecovery()
		for s.ctx.Err() == nil && s.processNext() {
		}
	}
}
func (s *scheduler) processNext() bool {
	s.mu.Lock()
	var run ScheduleRun
	now := time.Now()
	found := s.db.Where("status = ? OR (status = ? AND next_attempt_at <= ?)", "queued", "retry_wait", now).Order("id ASC").Limit(1).Find(&run)
	if found.Error != nil || found.RowsAffected == 0 {
		s.mu.Unlock()
		return false
	}
	// Take the attempt and durably record its identity before any effect.
	ctx, cancel := context.WithCancel(s.ctx)
	attempt := ScheduleAttempt{RunID: run.ID, Number: run.AttemptCount + 1, RecipeID: run.RecipeID, Status: "running", StartedAt: now}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		q := tx.Model(&ScheduleRun{}).Where("id = ? AND status = ?", run.ID, run.Status).Updates(map[string]any{"status": "running", "started_at": now, "attempt_count": attempt.Number, "next_attempt_at": nil})
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 {
			return errors.New("运行已领取")
		}
		return tx.Create(&attempt).Error
	})
	if err != nil {
		cancel()
		s.mu.Unlock()
		slog.Warn("领取运行失败", "error", err)
		return false
	}
	s.active[run.ID] = cancel
	s.mu.Unlock()
	run.AttemptCount = attempt.Number
	s.executeRun(ctx, run, attempt)
	cancel()
	s.mu.Lock()
	delete(s.active, run.ID)
	s.mu.Unlock()
	return true
}
func (s *scheduler) executeRun(ctx context.Context, r ScheduleRun, a ScheduleAttempt) {
	// New plans and repair candidates always reference a human-approved immutable recipe.
	if normalizedMode(r.Mode) == ScheduleModeCard {
		s.executeScheduledCard(ctx, r, a, false, ScheduleRecipe{})
		return
	}
	var recipe ScheduleRecipe
	if err := s.db.First(&recipe, r.RecipeID).Error; err != nil || recipe.ApprovedAt == nil || recipe.BoardID != r.BoardID || recipe.Kind != r.Mode {
		s.finishAttempt(r, a, failOutcome("failed", "执行定义不存在或未授权", false), ScheduleRecipe{})
		return
	}
	board, err := s.core.GetBoard(ctx, r.BoardID)
	if err != nil || board.ProjectPath != recipe.ProjectPath {
		s.finishAttempt(r, a, failOutcome("failed", "项目不存在或路径已变化", false), recipe)
		return
	}
	if r.Mode == ScheduleModeAgent && r.CardID == 0 {
		s.executeScheduledCard(ctx, r, a, true, recipe)
		return
	}
	out := executeRecipe(ctx, recipe, s.httpClient)
	if ctx.Err() != nil {
		out = failOutcome("interrupted", "运行已取消或服务退出，结果未确认", false)
	}
	s.finishAttempt(r, a, out, recipe)
}

// Serialize creation and linkage with pause, delete and cancel. A run can
// have been claimed before any card exists; recheck the durable state under
// the same lock used by those operations before creating an eligible card.
func (s *scheduler) executeScheduledCard(ctx context.Context, r ScheduleRun, a ScheduleAttempt, agent bool, recipe ScheduleRecipe) {
	s.mu.Lock()
	var current ScheduleRun
	var plan ScheduledTask
	err := s.db.WithContext(ctx).First(&current, r.ID).Error
	if err == nil {
		err = s.db.WithContext(ctx).First(&plan, r.ScheduleID).Error
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		s.mu.Unlock()
		if ctx.Err() != nil {
			s.finishAttempt(r, a, failOutcome("interrupted", "运行已取消或服务退出，结果未确认", false), recipe)
		} else {
			s.finishAttempt(r, a, failOutcome("failed", "无法读取定时运行状态", false), recipe)
		}
		return
	}
	eligible := err == nil && current.Status == "running" && plan.Revision == r.PlanRevision &&
		(plan.Enabled || (plan.RunAt != "" && plan.FiredAt != nil))
	if !eligible {
		now := time.Now()
		err := s.db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&ScheduleRun{}).Where("id = ? AND status = ?", r.ID, "running").Updates(map[string]any{"status": "cancelled", "success": nil, "error": "计划已暂停、删除或变更", "finished_at": now}).Error; err != nil {
				return err
			}
			return tx.Model(&ScheduleAttempt{}).Where("id = ?", a.ID).Updates(map[string]any{"status": "interrupted", "finished_at": now, "error": "运行已取消"}).Error
		})
		s.mu.Unlock()
		if err != nil {
			slog.Error("保存定时运行取消状态失败", "error", err)
		}
		return
	}
	card, err := s.createRunCard(ctx, r, false, agent)
	if err == nil {
		state := "triggered"
		if agent {
			state = "awaiting_agent"
		}
		s.finishCardAttempt(r, a, card.ID, state)
	}
	s.mu.Unlock()
	if err != nil {
		s.finishAttempt(r, a, failOutcome("failed", "无法创建看板任务", false), recipe)
	}
}

func (s *scheduler) createRunCard(ctx context.Context, r ScheduleRun, repair, agent bool) (*Card, error) {
	// Keep untrusted outputs out of the agent instructions. The failure reason
	// and evidence are independently persisted; the user can inspect the run.
	prefix := "schedule-run"
	if repair {
		prefix = "schedule-repair"
	}
	marker := fmt.Sprintf("<!-- slate-%s:%d -->", prefix, r.ID)
	actor := AutomationActor("schedule")
	var existing Card
	err := s.db.WithContext(ctx).Where("board_id = ? AND created_by = ? AND description LIKE ?", r.BoardID, actor.Name, "%"+marker+"%").First(&existing).Error
	if err == nil {
		return &existing, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	title, desc := r.PlanTitle, r.PlanDescription
	in := CreateCardInput{Title: title, Description: desc, HumanOnly: true}
	if repair || agent {
		board, err := s.core.GetBoard(ctx, r.BoardID)
		if err != nil {
			return nil, err
		}
		for _, col := range board.Columns {
			if col.WorkflowStage == "todo" || col.Name == "待办" || col.Name == "待辦" || strings.EqualFold(col.Name, "to do") || col.Name == "未着手" {
				in.ColumnID = col.ID
				break
			}
		}
		if in.ColumnID == 0 {
			return nil, invalidf("项目没有待办阶段")
		}
		in.HumanOnly = false
		in.Risk = "medium"
		if repair {
			in.Title = truncateRunes("修复定时任务 · "+r.ScheduleName, 200)
			in.Description = fmt.Sprintf("定时任务 #%d，原运行 #%d，审核执行定义 #%d。领取后使用 get_schedule_run 查看关联运行及验收结果，使用 propose_schedule_recipe 提交候选修复（repair_run_id；脚本内容 candidate_source）。定位业务脚本错误，在项目的隔离工作区提交候选修复。不要修改原验收规则或扩大权限。候选版本须经过独立验证及用户审核后才可生效；完成此卡不代表原运行成功。\n\n%s", r.ScheduleID, r.ID, r.RecipeID, marker)
		} else {
			in.Description = truncateRunes(desc, 19500) + "\n\n此任务源于定时计划；看板任务完成后仍需独立业务验收。\n" + marker
		}
	} else {
		in.Description = truncateRunes(desc, 19500) + "\n\n" + marker
	}
	var card *Card
	err = s.core.run(ctx, r.BoardID, func(u *unit) error { var e error; card, e = u.createCard(ctx, actor, r.BoardID, in); return e })
	return card, err
}
func (s *scheduler) finishCardAttempt(r ScheduleRun, a ScheduleAttempt, cardID int64, state string) {
	now := time.Now()
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		q := tx.Model(&ScheduleRun{}).Where("id = ? AND status = ?", r.ID, "running").Updates(map[string]any{"status": state, "card_id": cardID, "execution_state": "completed", "finished_at": now})
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 {
			return tx.Model(&ScheduleAttempt{}).Where("id = ?", a.ID).Updates(map[string]any{"status": "interrupted", "finished_at": now, "error": "运行已取消"}).Error
		}
		if err := tx.Model(&ScheduleAttempt{}).Where("id = ?", a.ID).Updates(map[string]any{"status": state, "execution_state": "completed", "finished_at": now}).Error; err != nil {
			return err
		}
		return tx.Model(&ScheduledTask{}).Where("id = ?", r.ScheduleID).Updates(map[string]any{"last_run": now, "last_card_id": cardID, "last_error": ""}).Error
	}); err != nil {
		slog.Error("保存定时任务执行记录失败", "error", err)
	}
}
func (s *scheduler) finishAttempt(r ScheduleRun, a ScheduleAttempt, out scheduleOutcome, recipe ScheduleRecipe) {
	now := time.Now()
	state := "success"
	passed := out.problem == ""
	var result *bool = &passed
	var retryAt *time.Time
	if passed && r.RepairCount > 0 {
		state = "repaired"
	}
	if !passed {
		state = "failed"
		if out.execution == "interrupted" {
			state = "interrupted"
			result = nil
		}
		if out.transient && r.AttemptCount < recipe.MaxAttempts && s.ctx.Err() == nil {
			// Only the built-in read-only function can be retried automatically.
			if recipe.Kind == ScheduleModeFunction {
				state = "retry_wait"
				next := now.Add(time.Duration(r.AttemptCount) * 5 * time.Second)
				retryAt = &next
				result = nil
			}
		}
	}
	attemptState := "success"
	var attemptSuccess *bool = &passed
	if !passed {
		attemptState = "failed"
		if out.execution == "interrupted" {
			attemptState = "interrupted"
			attemptSuccess = nil
		}
	}
	updates := map[string]any{"status": state, "success": result, "next_attempt_at": retryAt, "execution_state": out.execution, "validation_state": out.validation, "delivery_state": out.delivery, "report": out.report, "evidence": encodeEvidence(out.evidence), "error": out.problem, "finished_at": now, "repaired": state == "repaired"}
	s.mu.Lock()
	// Pause/delete/version changes never initiate another retry or recovery.
	var plan ScheduledTask
	exists := s.db.First(&plan, r.ScheduleID).Error == nil
	same := exists && plan.Revision == r.PlanRevision && (plan.Enabled || (!r.Manual && plan.RunAt != "" && plan.FiredAt != nil))
	if state == "retry_wait" && !same {
		updates["status"] = "interrupted"
		updates["next_attempt_at"] = nil
	}
	committed := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&ScheduleAttempt{}).Where("id = ?", a.ID).Updates(map[string]any{"status": attemptState, "success": attemptSuccess, "execution_state": out.execution, "validation_state": out.validation, "delivery_state": out.delivery, "report": out.report, "evidence": encodeEvidence(out.evidence), "error": out.problem, "finished_at": now}).Error; err != nil {
			return err
		}
		q := tx.Model(&ScheduleRun{}).Where("id = ? AND status = ?", r.ID, "running").Updates(updates)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 {
			return nil
		}
		committed = true
		planUpdates := map[string]any{"last_run": now, "last_error": out.problem}
		if same && !r.Manual {
			if passed {
				planUpdates["consecutive_failures"] = 0
				planUpdates["circuit_open"] = false
				// Promote only after the original run actually satisfies the same contract.
				if r.RepairCount > 0 && r.PreviousRecipeID > 0 {
					planUpdates["recipe_id"] = r.RecipeID
					planUpdates["revision"] = plan.Revision + 1
					planUpdates["updated_by"] = "schedule"
				}
			}
			if state == "failed" || (r.RepairCount > 0 && !passed && state == "interrupted") {
				failures := plan.ConsecutiveFailures + 1
				planUpdates["consecutive_failures"] = failures
				if r.RepairCount > 0 && r.PreviousRecipeID > 0 {
					// The original definition remains active until verified promotion.
					planUpdates["revision"] = plan.Revision + 1
					planUpdates["enabled"] = false
					planUpdates["next_run"] = time.Time{}
					planUpdates["circuit_open"] = true
				} else if failures >= 3 && !recipe.AllowRepair {
					planUpdates["enabled"] = false
					planUpdates["next_run"] = time.Time{}
					planUpdates["circuit_open"] = true
				}
			}
		}
		return tx.Model(&ScheduledTask{}).Where("id = ?", r.ScheduleID).Updates(planUpdates).Error
	})
	// Keep the failure and repair creation serialized with pause/delete.
	if err == nil && committed && state == "failed" && same && !r.Manual && recipe.AllowRepair && r.RepairCount < 1 && s.ctx.Err() == nil {
		r.Error = out.problem
		s.createRecovery(r)
	}

	s.mu.Unlock()
	if err != nil {
		slog.Error("保存业务验收记录失败", "error", err)
	}
	s.signal()
}

// createRecovery is called under the scheduler lock. The marker on the card
// ensures recovery after a crash between card creation and run linkage.
func (s *scheduler) createRecovery(r ScheduleRun) {
	card, err := s.createRunCard(s.ctx, r, true, false)
	updates := map[string]any{"recovery_attempted": true}
	if err == nil {
		updates["status"] = "repairing"
		updates["repair_card_id"] = card.ID
		updates["recovery_error"] = ""
	}
	if err != nil {
		updates["recovery_error"] = "无法创建修复任务，请人工处理"
		slog.Warn("生成修复任务失败", "run_id", r.ID, "error", err)
	}
	if err = s.db.Model(&ScheduleRun{}).Where("id = ? AND status = ?", r.ID, "failed").Updates(updates).Error; err != nil {
		slog.Error("保存修复卡关联失败", "error", err)
	}
}
func (s *scheduler) reconcileRecovery() {
	s.mu.Lock()
	defer s.mu.Unlock()
	var runs []ScheduleRun
	if err := s.db.Where("status = ? AND (recovery_attempted = ? OR recovery_attempted IS NULL) AND manual = ? AND repair_count < ? AND recipe_id > 0", "failed", false, false, 1).Limit(20).Find(&runs).Error; err != nil {
		return
	}
	for _, r := range runs {
		if s.ctx.Err() != nil {
			return
		}
		var p ScheduledTask
		var recipe ScheduleRecipe
		if s.db.First(&p, r.ScheduleID).Error != nil || p.Revision != r.PlanRevision || (!p.Enabled && (p.RunAt == "" || p.FiredAt == nil)) || s.db.First(&recipe, r.RecipeID).Error != nil || recipe.ApprovedAt == nil || !recipe.AllowRepair {
			_ = s.db.Model(&ScheduleRun{}).Where("id = ?", r.ID).Update("recovery_attempted", true).Error
			continue
		}
		s.createRecovery(r)
	}
}
func encodeEvidence(v []string) string {
	// GORM's map-based update bypasses serializer: explicitly persist JSON.
	if v == nil {
		return "[]"
	}
	b, _ := json.Marshal(v)
	return string(b)
}
func (s *scheduler) advanceAgentRuns() {
	s.mu.Lock()
	defer s.mu.Unlock()
	var runs []ScheduleRun
	if err := s.db.Where("status = ?", "awaiting_agent").Limit(100).Find(&runs).Error; err != nil {
		return
	}
	for _, r := range runs {
		card, err := s.core.GetCardDetail(s.ctx, r.CardID)
		if err != nil {
			if s.ctx.Err() == nil {
				_ = s.db.Model(&ScheduleRun{}).Where("id = ? AND status = ?", r.ID, "awaiting_agent").Updates(map[string]any{"status": "interrupted", "error": "关联任务无法读取", "finished_at": time.Now()}).Error
			}
			continue
		}
		if card.Done {
			_ = s.db.Model(&ScheduleRun{}).Where("id = ? AND status = ?", r.ID, "awaiting_agent").Updates(map[string]any{"status": "queued", "finished_at": nil}).Error
		}
	}
}

func (c Core) ManualScheduleRun(ctx context.Context, actor Actor, id int64) (*ScheduleRun, error) {
	if err := requireHuman(actor); err != nil {
		return nil, err
	}
	if c.scheduler == nil || id <= 0 {
		return nil, ErrScheduleNotFound
	}
	s := c.scheduler
	s.mu.Lock()
	defer s.mu.Unlock()
	var row ScheduledTask
	if err := s.db.WithContext(ctx).First(&row, id).Error; err != nil {
		return nil, err
	}
	if normalizedMode(row.Mode) == ScheduleModeCard || normalizedMode(row.Mode) == ScheduleModeAgent {
		return nil, invalidf("手动试跑仅支持脚本或函数")
	}
	in := row.ScheduleInput
	in.Enabled = true
	if _, err := s.approvedRecipe(ctx, in); err != nil {
		return nil, err
	}
	var count int64
	if err := s.db.Model(&ScheduleRun{}).Where("schedule_id = ? AND status IN ?", id, []string{"queued", "running", "retry_wait", "awaiting_agent", "repairing"}).Count(&count).Error; err != nil {
		return nil, err
	}
	if count > 0 {
		return nil, invalidf("已有运行或修复尚未完成")
	}
	r := newScheduleRun(row, time.Now(), true)
	if err := s.db.WithContext(ctx).Create(&r).Error; err != nil {
		return nil, err
	}
	s.signal()
	return &r, nil
}
func (c Core) CancelScheduleRun(ctx context.Context, actor Actor, id int64) error {
	if err := requireHuman(actor); err != nil {
		return err
	}
	if c.scheduler == nil || id <= 0 {
		return ErrScheduleNotFound
	}
	s := c.scheduler
	s.mu.Lock()
	defer s.mu.Unlock()
	var row ScheduleRun
	if err := s.db.WithContext(ctx).First(&row, id).Error; err != nil {
		return err
	}
	q := s.db.WithContext(ctx).Model(&ScheduleRun{}).Where("id = ? AND status IN ?", id, []string{"queued", "running", "retry_wait", "awaiting_agent", "repairing"}).Updates(map[string]any{"status": "cancelled", "success": nil, "finished_at": time.Now(), "error": "用户取消运行", "next_attempt_at": nil})
	if q.Error != nil {
		return q.Error
	}
	if q.RowsAffected == 0 {
		return invalidf("运行已经结束")
	}
	if cancel := s.active[id]; cancel != nil {
		cancel()
	}
	if row.RepairCardID > 0 {
		s.holdCards(ctx, []int64{row.RepairCardID}, "用户取消运行")
	} else if row.Status == "awaiting_agent" && row.CardID > 0 {
		s.holdCards(ctx, []int64{row.CardID}, "用户取消运行")
	}
	return nil
}
func (c Core) GetScheduleRun(ctx context.Context, actor Actor, id int64) (*ScheduleRunDetail, error) {
	if err := actor.Validate(); err != nil {
		return nil, err
	}
	if c.scheduler == nil || id <= 0 {
		return nil, ErrScheduleNotFound
	}
	var r ScheduleRun
	if err := c.scheduler.db.WithContext(ctx).First(&r, id).Error; err != nil {
		return nil, err
	}
	if actor.IsAgent() {
		if r.RepairCardID == 0 {
			return nil, ErrHumanOnly
		}
		card, err := c.GetCard(ctx, r.RepairCardID)
		if err != nil || card.ClaimedBy != actor.Name || card.ClaimExpiresAt == nil || !card.ClaimExpiresAt.After(time.Now()) {
			return nil, ErrHumanOnly
		}
	}
	normalizeRun(&r)
	rows := []ScheduleAttempt{}
	if err := c.scheduler.db.WithContext(ctx).Where("run_id = ?", id).Order("number ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	if actor.IsAgent() {
		r.Report = ""
		for i := range rows {
			rows[i].Report = ""
		}
	}
	return &ScheduleRunDetail{ScheduleRun: r, Attempts: rows}, nil
}

func (c Core) ApplyScheduleRepair(ctx context.Context, actor Actor, runID, recipeID int64) (*ScheduleRun, error) {
	if err := requireHuman(actor); err != nil {
		return nil, err
	}
	if c.scheduler == nil || runID <= 0 || recipeID <= 0 {
		return nil, ErrScheduleNotFound
	}
	s := c.scheduler
	s.mu.Lock()
	defer s.mu.Unlock()
	var run ScheduleRun
	if err := s.db.WithContext(ctx).First(&run, runID).Error; err != nil {
		return nil, err
	}
	if run.Status != "repairing" || run.RepairCount >= 1 {
		return nil, invalidf("运行不处于可修复状态")
	}
	var recipe, orig ScheduleRecipe
	if err := s.db.First(&recipe, recipeID).Error; err != nil {
		return nil, err
	}
	if err := s.db.First(&orig, run.RecipeID).Error; err != nil {
		return nil, err
	}
	if recipe.RepairRunID != runID || recipe.ApprovedAt == nil || recipe.TestPassed == nil || !*recipe.TestPassed || !sameRepairScope(orig, recipe) {
		return nil, invalidf("需要同范围、已批准且独立测试通过的候选版本")
	}
	var plan ScheduledTask
	if err := s.db.First(&plan, run.ScheduleID).Error; err != nil {
		return nil, err
	}
	if plan.Revision != run.PlanRevision || (!plan.Enabled && (plan.RunAt == "" || plan.FiredAt == nil)) {
		return nil, invalidf("计划已暂停、删除或变更")
	}
	// Stage the candidate on this run only. A cancellation or crash cannot
	// accidentally publish an unverified definition for future occurrences.
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Model(&ScheduleRun{}).Where("id = ? AND status = ?", runID, "repairing").Updates(map[string]any{"status": "queued", "success": nil, "recipe_id": recipeID, "repair_count": run.RepairCount + 1, "previous_recipe_id": run.RecipeID, "finished_at": nil, "error": ""})
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 {
			return invalidf("运行已变更")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err = s.db.First(&run, runID).Error; err != nil {
		return nil, err
	}
	s.signal()
	return &run, nil
}
