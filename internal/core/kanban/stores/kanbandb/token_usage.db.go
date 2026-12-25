package kanbandb

import (
	"context"

	"gorm.io/gorm/clause"
	"slate-kanban/internal/core/kanban"
)

type TokenUsage DB

func (d TokenUsage) SaveSnapshot(ctx context.Context, row *kanban.TokenUsageRun) error {
	// An old callback or repeated revision may never replace a newer snapshot.
	// The conflict guard also fixes the immutable invocation identity.
	return d.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"revision", "uncached_input_tokens", "input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens", "reasoning_tokens", "model_requests", "actual_model", "tool_calls", "mcp_calls", "command_calls", "other_tool_calls", "tool_input_bytes", "tool_output_bytes", "source", "reconciliation"}),
		Where:     clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "token_usage_runs.revision < excluded.revision"}}},
	}).Create(row).Error
}

func (d TokenUsage) ForEach(ctx context.Context, filter kanban.TokenUsageRange, fn func(kanban.TokenUsageRun)) error {
	q := d.db.WithContext(ctx).Model(&kanban.TokenUsageRun{})
	if filter.CardID > 0 {
		q = q.Where("card_id = ?", filter.CardID)
	}
	if filter.BoardID > 0 {
		q = q.Where("board_id = ?", filter.BoardID)
	}
	if !filter.Start.IsZero() {
		q = q.Where("started_at >= ?", filter.Start.UTC())
	}
	if !filter.End.IsZero() {
		q = q.Where("started_at < ?", filter.End.UTC())
	}
	rows, err := q.Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var row kanban.TokenUsageRun
		if err := q.ScanRows(rows, &row); err != nil {
			return err
		}
		fn(row)
	}
	return rows.Err()
}
