package kanbandb_test

import (
	"testing"
	"time"

	"gorm.io/gorm"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/core/kanban/kanbantest"
	"slate-kanban/internal/core/kanban/stores/kanbandb"
)

// legacyEngineerRow 对应工程师还属于看板时的 board_engineers 表结构。
type legacyEngineerRow struct {
	ID        int64     `gorm:"primaryKey"`
	BoardID   int64     `gorm:"column:board_id;notNull;default:0"`
	Name      string    `gorm:"column:name;size:30;notNull;default:''"`
	Kind      string    `gorm:"column:kind;size:16;notNull;default:'dev'"`
	Prompt    string    `gorm:"column:prompt;type:text;notNull;default:''"`
	Avatar    string    `gorm:"column:avatar;size:32;notNull;default:''"`
	Sort      int64     `gorm:"column:sort;notNull;default:0"`
	CreatedAt time.Time `gorm:"column:created_at;notNull;default:CURRENT_TIMESTAMP"`
	UpdatedAt time.Time `gorm:"column:updated_at;notNull;default:CURRENT_TIMESTAMP"`
}

func (legacyEngineerRow) TableName() string { return "board_engineers" }

// TestAutoMigrateEngineerTeamsKeepsIDsAndBoards 验证旧数据迁移：工程师主键原样保留，
// 在原看板的团队里保持原顺序；迁移可重复执行，用户解绑的成员不会在下次迁移时被加回来。
func TestAutoMigrateEngineerTeamsKeepsIDsAndBoards(t *testing.T) {
	kanbantest.ForEachRawBackend(t, func(t *testing.T, raw *gorm.DB) {
		if err := raw.AutoMigrate(new(legacyEngineerRow)); err != nil {
			t.Fatal(err)
		}
		rows := []*legacyEngineerRow{
			{BoardID: 1, Name: "甲", Prompt: "p", Sort: 2},
			{BoardID: 1, Name: "乙", Prompt: "p", Sort: 1},
			{BoardID: 2, Name: "甲", Prompt: "p", Sort: 1},
		}
		for _, r := range rows {
			if err := raw.Create(r).Error; err != nil {
				t.Fatal(err)
			}
		}

		ctx := t.Context()
		store := kanbandb.NewDB(raw).AutoMigrate(true)
		one, err := store.Engineer().ListByBoard(ctx, 1)
		if err != nil || len(one) != 2 || one[0].ID != rows[1].ID || one[1].ID != rows[0].ID {
			t.Fatalf("看板 1 的团队应保留原主键和顺序: %+v %v", one, err)
		}
		two, err := store.Engineer().ListByBoard(ctx, 2)
		if err != nil || len(two) != 1 || two[0].ID != rows[2].ID {
			t.Fatalf("看板 2 的团队不对: %+v %v", two, err)
		}
		if all, err := store.Engineer().List(ctx); err != nil || len(all) != 3 {
			t.Fatalf("三位工程师都应保留: %+v %v", all, err)
		}

		fresh := &kanban.Engineer{Name: "新人", Kind: kanban.EngineerDev, Prompt: "p"}
		if err := store.Engineer().Create(ctx, fresh); err != nil || fresh.ID <= rows[2].ID {
			t.Fatalf("迁移后新培养的工程师主键应接在旧主键之后: %+v %v", fresh, err)
		}

		if removed, err := store.Engineer().Unbind(ctx, 1, rows[0].ID); err != nil || !removed {
			t.Fatalf("解绑失败: %v %v", removed, err)
		}
		store.AutoMigrate(true)
		if one, _ = store.Engineer().ListByBoard(ctx, 1); len(one) != 1 || one[0].ID != rows[1].ID {
			t.Fatalf("再次迁移不应把已解绑的成员加回来: %+v", one)
		}
	})
}

// An engineer could be bound to multiple projects before member IDs were used.
func TestMigrateRoleReferencesPerProject(t *testing.T) {
	kanbantest.ForEachRawBackend(t, func(t *testing.T, raw *gorm.DB) {
		if err := raw.AutoMigrate(&kanban.Engineer{}, &kanban.Card{}); err != nil {
			t.Fatal(err)
		}
		for _, sql := range []string{
			"CREATE TABLE board_team (id integer primary key, board_id integer not null, engineer_id integer not null, sort integer not null default 0, created_at timestamp not null default CURRENT_TIMESTAMP)",
			"CREATE UNIQUE INDEX idx_board_team_member ON board_team (board_id,engineer_id)",
			"INSERT INTO engineers(id,name) VALUES (7,'Atlas')",
			"INSERT INTO board_team(id,board_id,engineer_id) VALUES (31,1,7),(42,2,7)",
		} {
			if err := raw.Exec(sql).Error; err != nil {
				t.Fatal(err)
			}
		}
		for _, bid := range []int64{1, 2} {
			if err := raw.Create(&kanban.Card{Key: []string{"", "A-1", "B-1"}[bid], BoardID: bid, EngineerID: 7, ClaimEngineerID: 7, Number: 1}).Error; err != nil {
				t.Fatal(err)
			}
		}
		store := kanbandb.NewDB(raw).AutoMigrate(true)
		if err := store.Engineer().Bind(t.Context(), &kanban.BoardEngineer{BoardID: 1, EngineerID: 7, Nickname: "Ivy"}); err != nil {
			t.Fatal(err)
		}
		store.AutoMigrate(true)
		for bid, mid := range map[int64]int64{1: 31, 2: 42} {
			var card kanban.Card
			if err := raw.Where("board_id = ?", bid).First(&card).Error; err != nil || card.EngineerID != mid || card.ClaimEngineerID != mid {
				t.Fatal(err, card.EngineerID, card.ClaimEngineerID)
			}
			var member kanban.BoardEngineer
			if err := raw.First(&member, mid).Error; err != nil || member.Nickname != "Atlas" || member.UpdatedAt.IsZero() {
				t.Fatal(err, member)
			}
		}
	})
}
