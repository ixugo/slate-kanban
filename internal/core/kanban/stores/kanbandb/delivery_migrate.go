package kanbandb

import (
	"gorm.io/gorm"
	"slate-kanban/internal/core/kanban"
)

// Only standard final column names are renamed. IDs, stage flags, rules,
// card placement, instructions and custom names are preserved.
func (d DB) renameDefaultDeliveryColumns() error {
	return d.db.Transaction(func(tx *gorm.DB) error {
		for old, name := range map[string]string{"完成": "交付", "Done": "Delivered", "完了": "納品", "완료": "납품"} {
			var columns []kanban.Column
			if err := tx.Where("is_done = ? AND name = ?", true, old).Find(&columns).Error; err != nil {
				return err
			}
			for _, col := range columns {
				var count int64
				if err := tx.Model(&kanban.Column{}).Where("board_id = ? AND name = ?", col.BoardID, name).Count(&count).Error; err != nil {
					return err
				}
				if count > 0 {
					continue
				}
				if err := tx.Model(&kanban.Column{}).Where("id = ?", col.ID).UpdateColumn("name", name).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// Move legacy receipts to their linked delivery column without replaying Git or rules.
func (d DB) migratePendingDeliveries() error {
	return d.db.Transaction(func(tx *gorm.DB) error {
		var rows []struct{ ID, SourceID, TargetID int64 }
		if err := tx.Table("cards AS c").Select("c.id, c.column_id AS source_id, dst.id AS target_id").
			Joins("JOIN board_columns AS src ON src.id=c.column_id AND src.board_id=c.board_id").
			Joins("JOIN board_columns AS dst ON dst.id=src.next_column_id AND dst.board_id=c.board_id").
			Where("c.pending_acceptance AND c.archived_at IS NULL AND NOT src.is_done AND dst.is_done").
			Order("c.position, c.id").Scan(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			var pos float64
			if err := tx.Model(&kanban.Card{}).Where("column_id=?", row.TargetID).Select("COALESCE(MAX(position),0)").Scan(&pos).Error; err != nil {
				return err
			}
			if err := tx.Model(&kanban.Card{}).Where("id=? AND column_id=? AND pending_acceptance", row.ID, row.SourceID).
				UpdateColumns(map[string]any{"column_id": row.TargetID, "position": pos + 1024, "version": gorm.Expr("version+1")}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
