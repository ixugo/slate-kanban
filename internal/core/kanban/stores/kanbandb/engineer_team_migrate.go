package kanbandb

import (
	"fmt"

	"gorm.io/gorm"
)

const (
	// legacyEngineerTable 是旧版「工程师属于看板」时的表名。
	legacyEngineerTable = "board_engineers"
	// engineerTable 是工程师独立于项目之后的表名。
	engineerTable = "engineers"
)

// renameLegacyEngineers 把旧版的 board_engineers 表改名为 engineers，必须在 AutoMigrate 之前执行。
// 直接改名而不是复制，工程师的主键原样保留，任务、领取和事件里按主键引用的地方都不用动。
// 新表已经存在（改名过或全新安装）时什么也不做。旧的 board_id、sort 列保留不删，它们都有默认值，不影响新写入。
func (d DB) renameLegacyEngineers() error {
	m := d.db.Migrator()
	if !m.HasTable(legacyEngineerTable) || m.HasTable(engineerTable) {
		return nil
	}
	if err := m.RenameTable(legacyEngineerTable, engineerTable); err != nil {
		return fmt.Errorf("工程师表改名: %w", err)
	}
	return nil
}

// migrateEngineerTeams 把旧版工程师上的 board_id 迁成团队成员关系，必须在 AutoMigrate 之后执行。
// 每位旧工程师在原看板的团队里保留原来的顺序，随后把他的 board_id 清零作为已迁移标记，
// 所以可以重复执行：之后用户解绑的成员不会在下次启动时被重新加回来。
func (d DB) migrateEngineerTeams() error {
	legacy := d.db.Migrator().HasColumn(engineerTable, "board_id")
	return d.db.Transaction(func(tx *gorm.DB) error {
		if legacy {
			const copySQL = `INSERT INTO board_team (board_id, engineer_id, sort, created_at)
SELECT board_id, id, sort, created_at FROM engineers WHERE board_id > 0
AND NOT EXISTS (SELECT 1 FROM board_team WHERE board_team.board_id = engineers.board_id AND board_team.engineer_id = engineers.id)`
			if err := tx.Exec(copySQL).Error; err != nil {
				return fmt.Errorf("迁移团队成员: %w", err)
			}
			if err := tx.Exec("UPDATE engineers SET board_id = 0 WHERE board_id > 0").Error; err != nil {
				return fmt.Errorf("标记团队成员已迁移: %w", err)
			}
		}
		// Empty nicknames identify pre-member-ID rows. Convert both card references
		// before filling them, so restarts cannot mistake a member ID for a role.
		for _, field := range []string{"engineer_id", "claim_engineer_id"} {
			query := fmt.Sprintf(`UPDATE cards SET %[1]s = COALESCE(
              (SELECT id FROM board_team WHERE board_id = cards.board_id AND engineer_id = cards.%[1]s AND nickname = ''), 0)
              WHERE %[1]s <> 0 AND board_id IN (SELECT board_id FROM board_team WHERE nickname = '')`, field)
			if err := tx.Exec(query).Error; err != nil {
				return fmt.Errorf("迁移任务成员: %w", err)
			}
		}
		if err := tx.Exec(`UPDATE board_team SET nickname = (SELECT name FROM engineers WHERE engineers.id = board_team.engineer_id), updated_at = created_at WHERE nickname = ''`).Error; err != nil {
			return err
		}
		if tx.Migrator().HasIndex("board_team", "idx_board_team_member") {
			return tx.Migrator().DropIndex("board_team", "idx_board_team_member")
		}
		return nil
	})
}
