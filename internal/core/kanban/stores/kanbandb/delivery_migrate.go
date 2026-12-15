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

// Older releases displayed pending cards in delivery but persisted them in review.
// Move only unambiguous, already delivered receipts. Do not replay rules or Git.
func (d DB) migratePendingDeliveries() error {
	return d.db.Transaction(func(tx *gorm.DB) error {
		// Older human decisions were recorded only in comments. Never infer
		// approval from a merge or reuse a decision for a new pending delivery.
		const approved = "%<!-- slate-delivery-review:approved -->"
		const returned = "%<!-- slate-delivery-review:returned -->"
		lastDecision := tx.Table("comments").Select("MAX(id)").
			Where("author_kind = ? AND (body LIKE ? OR body LIKE ?)", kanban.ActorHuman, approved, returned).
			Group("card_id")
		// A legacy approval could move the card into delivery once. Moving
		// out and back again starts a new review, even with the same branch.
		accepted := tx.Table("comments AS decision").Select("decision.card_id").
			Where("decision.id IN (?) AND decision.body LIKE ?", lastDecision, approved).
			Where("(SELECT COUNT(*) FROM events e WHERE e.card_id = decision.card_id AND e.type = ? AND e.created_at >= decision.created_at) <= 1", kanban.EventCardMoved)
		if err := tx.Model(&kanban.Card{}).
			Where("NOT delivery_approved AND NOT pending_acceptance AND id IN (?)", accepted).
			Where("column_id IN (?)", tx.Table("board_columns").Select("id").Where("is_done")).
			UpdateColumn("delivery_approved", true).Error; err != nil {
			return err
		}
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
