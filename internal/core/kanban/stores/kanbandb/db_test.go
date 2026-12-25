package kanbandb_test

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"gorm.io/gorm"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/core/kanban/kanbantest"
	"slate-kanban/internal/core/kanban/stores/kanbandb"
)

// TestAutoMigrateIsRepeatable 验证表结构迁移可以重复执行。
// 本项目每次启动都会迁移一次，所以第二次、第三次执行必须是无害的空操作。
func TestAutoMigrateIsRepeatable(t *testing.T) {
	kanbantest.ForEachRawBackend(t, func(t *testing.T, raw *gorm.DB) {
		db := kanbandb.NewDB(raw)
		for range 3 {
			db.AutoMigrate(true)
		}
	})
}

// TestAutoMigrateDisabledDoesNothing 验证关闭迁移时不会建表。
func TestAutoMigrateDisabledDoesNothing(t *testing.T) {
	kanbantest.ForEachRawBackend(t, func(t *testing.T, raw *gorm.DB) {
		kanbandb.NewDB(raw).AutoMigrate(false)
		if raw.Migrator().HasTable("boards") {
			t.Fatal("关闭迁移时不应该创建 boards 表")
		}
	})
}

// TestBeginRollback 验证事务可以开启并回滚，回滚后连接被释放，后续还能继续开启新事务。
// 只有一个连接的 SQLite 上，如果回滚没有释放连接，第二次开启事务会永远阻塞。
func TestBeginRollback(t *testing.T) {
	kanbantest.ForEachRawBackend(t, func(t *testing.T, raw *gorm.DB) {
		db := kanbandb.NewDB(raw).AutoMigrate(true)
		for range 2 {
			tx, err := db.Begin()
			if err != nil {
				t.Fatalf("开启事务失败: %v", err)
			}
			if err := tx.Rollback(); err != nil {
				t.Fatalf("回滚失败: %v", err)
			}
		}
	})
}

// TestAutoMigrateWebhookModesPreservesOldEmptyFilters checks both legacy interpretations of [].
func TestAutoMigrateWebhookModesPreservesOldEmptyFilters(t *testing.T) {
	kanbantest.ForEachRawBackend(t, func(t *testing.T, raw *gorm.DB) {
		store := kanbandb.NewDB(raw).AutoMigrate(true)
		ctx := t.Context()
		var hooks [2]kanban.Webhook
		for i := range hooks {
			hook := &hooks[i]
			hook.Enabled = true
			hook.StrictFilters = i != 0
			hook.Normalize()
			if err := store.Webhook().Create(ctx, hook); err != nil {
				t.Fatal(err)
			}
		}
		if err := raw.Exec("ALTER TABLE webhooks DROP COLUMN strict_filter_modes").Error; err != nil {
			t.Fatal(err)
		}
		store.AutoMigrate(true)
		event := &kanban.Event{Type: kanban.EventCardClaimed, ActorKind: "agent"}
		for i, hook := range hooks {
			got, err := store.Webhook().GetByID(ctx, hook.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.StrictFilterModes != (kanban.WebhookFilterModes{}) || kanban.WebhookMatchesEventForTest(got, event) != (i == 0) {
				t.Fatalf("迁移后旧筛选模式变化: %+v", got)
			}
		}
	})
}

func TestDefaultDeliveryColumnMigrationPreservesIdentity(t *testing.T) {
	kanbantest.ForEachRawBackend(t, func(t *testing.T, raw *gorm.DB) {
		store := kanbandb.NewDB(raw).AutoMigrate(true)
		rows := []kanban.Column{
			{BoardID: 10, Name: "完成", IsDone: true, Sort: 1, Instruction: "keep instruction", WorkflowStage: "done"},
			{BoardID: 10, Name: "Custom archive", IsDone: true, Sort: 2},
			{BoardID: 11, Name: "Done", IsDone: true, Sort: 1},
			{BoardID: 11, Name: "Delivered", IsDone: false, Sort: 2},
			{BoardID: 12, Name: "完成", IsDone: false, Sort: 1},
		}
		for i := range rows {
			if err := raw.Create(&rows[i]).Error; err != nil {
				t.Fatal(err)
			}
		}
		for range 2 {
			store.AutoMigrate(true)
		}
		for i, want := range []string{"交付", "Custom archive", "Done", "Delivered", "完成"} {
			var got kanban.Column
			if err := raw.First(&got, rows[i].ID).Error; err != nil {
				t.Fatal(err)
			}
			if got.Name != want || got.ID != rows[i].ID || got.IsDone != rows[i].IsDone || got.Instruction != rows[i].Instruction || got.WorkflowStage != rows[i].WorkflowStage {
				t.Fatalf("migration changed identity or custom names: %+v", got)
			}
		}
	})
}

func TestMigratePendingDeliveryOnlyOnce(t *testing.T) {
	kanbantest.ForEachRawBackend(t, func(t *testing.T, raw *gorm.DB) {
		db := kanbandb.NewDB(raw).AutoMigrate(true)
		b := newBoard(t, db.Board(), "MIG")
		done := &kanban.Column{BoardID: b.ID, Name: "Custom delivery", IsDone: true}
		if err := db.Column().Create(t.Context(), done); err != nil {
			t.Fatal(err)
		}
		review := &kanban.Column{BoardID: b.ID, Name: "Technical", NextColumnID: done.ID, WorkflowStage: "review"}
		if err := db.Column().Create(t.Context(), review); err != nil {
			t.Fatal(err)
		}
		pending := &kanban.Card{BoardID: b.ID, ColumnID: review.ID, Number: 1, Key: "MIG-1", PendingAcceptance: true, Version: 7, MergedCommits: []string{"abc123"}}
		active := &kanban.Card{BoardID: b.ID, ColumnID: review.ID, Number: 2, Key: "MIG-2", Version: 3}
		for _, card := range []*kanban.Card{pending, active} {
			if err := db.Card().Create(t.Context(), card); err != nil {
				t.Fatal(err)
			}
		}
		for range 2 {
			db.AutoMigrate(true)
		}
		moved, err := db.Card().GetByID(t.Context(), pending.ID)
		if err != nil || moved.ColumnID != done.ID || moved.Version != 8 || !moved.PendingAcceptance || len(moved.MergedCommits) != 1 || moved.MergedCommits[0] != "abc123" {
			t.Fatal(moved, err)
		}
		unchanged, err := db.Card().GetByID(t.Context(), active.ID)
		if err != nil || unchanged.ColumnID != review.ID || unchanged.Version != 3 {
			t.Fatal(unchanged, err)
		}
	})
}

func TestLegacyHumanReviewMigration(t *testing.T) {
	kanbantest.ForEachRawBackend(t, func(t *testing.T, raw *gorm.DB) {
		db := kanbandb.NewDB(raw).AutoMigrate(true)
		b := newBoard(t, db.Board(), "LEG")
		done := &kanban.Column{BoardID: b.ID, Name: "Delivery", IsDone: true}
		if err := db.Column().Create(t.Context(), done); err != nil {
			t.Fatal(err)
		}
		for i, key := range []string{"LEG-1", "LEG-2", "LEG-3", "LEG-4", "LEG-5"} {
			card := &kanban.Card{BoardID: b.ID, ColumnID: done.ID, Number: int64(i + 1), Key: key, PendingAcceptance: i == 2}
			if err := db.Card().Create(t.Context(), card); err != nil {
				t.Fatal(err)
			}
			comment := &kanban.Comment{BoardID: b.ID, CardID: card.ID, AuthorKind: "human", Body: "审核通过\n\n<!-- slate-delivery-review:approved -->"}
			if i == 3 {
				comment.AuthorKind = "agent"
			}
			if err := db.Comment().Create(t.Context(), comment); err != nil {
				t.Fatal(err)
			}
			if i == 4 {
				for range 2 {
					if err := raw.Create(&kanban.Event{CardID: card.ID, BoardID: b.ID, Type: kanban.EventCardMoved, CreatedAt: comment.CreatedAt.Add(time.Hour)}).Error; err != nil {
						t.Fatal(err)
					}
				}
			}
			if i == 1 {
				comment.ID = 0
				comment.Body = "<!-- slate-delivery-review:returned -->"
				if err := db.Comment().Create(t.Context(), comment); err != nil {
					t.Fatal(err)
				}
			}
			db.AutoMigrate(true)
			got, err := db.Card().GetByID(t.Context(), card.ID)
			if err != nil || got.DeliveryApproved != (i == 0) {
				t.Fatal(key, got, err)
			}
		}
	})
}

// assertNoDeliveryScope 检查数据库不用 NULL，且旧卡和清空后的卡片都不向客户端传递范围。
func assertNoDeliveryScope(t *testing.T, raw *gorm.DB, card *kanban.Card) {
	t.Helper()
	var saved string
	if err := raw.Raw("SELECT delivery_scope FROM cards WHERE id = ?", card.ID).Row().Scan(&saved); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	if saved != "" || card.DeliveryScope != nil || bytes.Contains(data, []byte(`"delivery_scope":`)) {
		t.Fatalf("交付范围应未设置，实际存储 %q，接口 %s", saved, data)
	}
}

// TestDeliveryScopeUpgrade 在隔离库检查无范围的旧卡升级、写入和清空，防止升级丢值或泄露空对象。
func TestDeliveryScopeUpgrade(t *testing.T) {
	kanbantest.ForEachRawBackend(t, func(t *testing.T, raw *gorm.DB) {
		db := kanbandb.NewDB(raw).AutoMigrate(true)
		card := &kanban.Card{Title: "已有任务", Key: "LEGACY-1", Number: 1, Version: 1}
		if err := db.Card().Create(t.Context(), card); err != nil {
			t.Fatal(err)
		}
		assertNoDeliveryScope(t, raw, card)
		if err := raw.Migrator().DropColumn(&kanban.Card{}, "DeliveryScope"); err != nil {
			t.Fatal(err)
		}
		if raw.Migrator().HasColumn(&kanban.Card{}, "DeliveryScope") {
			t.Fatal("未模拟旧表")
		}
		db.AutoMigrate(true)
		old, err := db.Card().GetByID(t.Context(), card.ID)
		if err != nil || old.Title != card.Title || old.DeliveryScope != nil {
			t.Fatal(old, err)
		}
		assertNoDeliveryScope(t, raw, old)
		old.DeliveryScope = &kanban.DeliveryScope{Kind: "prototype"}
		if err := db.Card().Save(t.Context(), old); err != nil {
			t.Fatal(err)
		}
		db.AutoMigrate(true)
		got, err := db.Card().GetByID(t.Context(), card.ID)
		if err != nil || got.DeliveryScope == nil || got.DeliveryScope.Kind != "prototype" {
			t.Fatal(got, err)
		}
		got.DeliveryScope = nil
		if err := db.Card().Save(t.Context(), got); err != nil {
			t.Fatal(err)
		}
		got, err = db.Card().GetByID(t.Context(), card.ID)
		if err != nil {
			t.Fatal(err)
		}
		assertNoDeliveryScope(t, raw, got)
	})
}

// TestEvidenceTypeUpgrade 确保旧表补列后保持自动判断，并能保存人工指定的证据类型。
func TestEvidenceTypeUpgrade(t *testing.T) {
	kanbantest.ForEachRawBackend(t, func(t *testing.T, raw *gorm.DB) {
		db := kanbandb.NewDB(raw).AutoMigrate(true)
		c := &kanban.Card{Key: "LEGACY-1", Title: "原任务", Number: 1, Version: 1}
		if err := db.Card().Create(t.Context(), c); err != nil {
			t.Fatal(err)
		}
		if err := raw.Migrator().DropColumn(&kanban.Card{}, "EvidenceType"); err != nil {
			t.Fatal(err)
		}
		db.AutoMigrate(true)
		old, err := db.Card().GetByID(t.Context(), c.ID)
		if err != nil || old.EvidenceType != "auto" {
			t.Fatal(old, err)
		}
		old.EvidenceType = "mixed"
		if err := db.Card().Save(t.Context(), old); err != nil {
			t.Fatal(err)
		}
		db.AutoMigrate(true)
		got, err := db.Card().GetByID(t.Context(), c.ID)
		if err != nil || got.EvidenceType != "mixed" {
			t.Fatal(got, err)
		}
	})
}

// TestPeerLaneUpgrade verifies existing cards stay unclaimed by the independent
// clarification scheduler and that a persisted current lane survives migration.
func TestPeerLaneUpgrade(t *testing.T) {
	kanbantest.ForEachRawBackend(t, func(t *testing.T, raw *gorm.DB) {
		db := kanbandb.NewDB(raw).AutoMigrate(true)
		c := &kanban.Card{Key: "LEGACY-PEER-1", Title: "原任务", Number: 1, Version: 5}
		if err := db.Card().Create(t.Context(), c); err != nil {
			t.Fatal(err)
		}
		if err := raw.Migrator().DropColumn(&kanban.Card{}, "PeerLane"); err != nil {
			t.Fatal(err)
		}
		db.AutoMigrate(true)
		old, err := db.Card().GetByID(t.Context(), c.ID)
		if err != nil || old.PeerLane != nil || old.Version != 5 || old.Title != c.Title {
			t.Fatal(old, err)
		}
		old.PeerLane = &kanban.PeerLaneState{Phase: "dev", QuestionID: 7, Head: "candidate"}
		if err := db.Card().Save(t.Context(), old); err != nil {
			t.Fatal(err)
		}
		db.AutoMigrate(true)
		got, err := db.Card().GetByID(t.Context(), c.ID)
		if err != nil || got.PeerLane == nil || got.PeerLane.QuestionID != 7 || got.PeerLane.Head != "candidate" {
			t.Fatal(got, err)
		}
		got.PeerLane = nil
		if err := db.Card().Save(t.Context(), got); err != nil {
			t.Fatal(err)
		}
		var stored string
		if err := raw.Model(&kanban.Card{}).Where("id = ?", c.ID).Pluck("peer_lane", &stored).Error; err != nil || stored != "" {
			t.Fatal(stored, err)
		}
		cleared, err := db.Card().GetByID(t.Context(), c.ID)
		if err != nil || cleared.PeerLane != nil {
			t.Fatal(cleared, err)
		}
	})
}
