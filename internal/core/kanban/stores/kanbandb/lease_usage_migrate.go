package kanbandb

import (
	"context"

	"slate-kanban/internal/core/kanban"

	"gorm.io/gorm"
)

// Snapshot existing completed and active cards once, before normal event pruning.
// Only the new column changes; card versions, timestamps and activity stay intact.
func (d DB) migrateLeaseUsage() error {
	return d.db.Transaction(func(tx *gorm.DB) error {
		core := kanban.NewCore(DB{db: tx})
		var cards []*kanban.Card
		return tx.Where("lease_usage = '' OR lease_usage IS NULL").
			Select("id", "board_id", "claimed_by", "claim_engineer_id", "claim_expires_at", "lease_usage").
			FindInBatches(&cards, 100, func(batch *gorm.DB, _ int) error {
				for _, card := range cards {
					if err := core.RestoreLegacyLeaseUsage(context.Background(), card); err != nil {
						return err
					}
					if err := tx.Model(card).Where("lease_usage = '' OR lease_usage IS NULL").
						Select("LeaseUsage").UpdateColumns(card).Error; err != nil {
						return err
					}
				}
				return nil
			}).Error
	})
}
