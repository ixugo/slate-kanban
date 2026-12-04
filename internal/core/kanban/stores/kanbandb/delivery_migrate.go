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
