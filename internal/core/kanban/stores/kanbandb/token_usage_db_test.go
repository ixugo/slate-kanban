package kanbandb_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"github.com/ixugo/goddd/pkg/orm"
	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/core/kanban/stores/kanbandb"
)

func TestTokenUsageSnapshotSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	open := func() (kanbandb.DB, func()) {
		raw, err := orm.New(sqlite.Open(path), orm.Config{MaxIdleConns: 1, MaxOpenConns: 1})
		if err != nil {
			t.Fatal(err)
		}
		sqlDB, err := raw.DB()
		if err != nil {
			t.Fatal(err)
		}
		return kanbandb.NewDB(raw).AutoMigrate(true), func() { _ = sqlDB.Close() }
	}
	db, closeDB := open()
	row := kanban.TokenUsageRun{ID: uuid.NewString(), BoardID: 1, CardID: 3, Phase: "development", Host: "codex", StartedAt: time.Now().UTC(), Revision: 1, TokenUsage: kanban.TokenUsage{InputTokens: new(int64(100)), CacheReadTokens: new(int64(0))}}
	if err := db.TokenUsage().SaveSnapshot(t.Context(), &row); err != nil {
		t.Fatal(err)
	}
	closeDB()
	db, closeDB = open()
	defer closeDB()
	row.Revision = 2
	row.InputTokens = new(int64(125))
	if err := db.TokenUsage().SaveSnapshot(t.Context(), &row); err != nil {
		t.Fatal(err)
	}
	n := 0
	if err := db.TokenUsage().ForEach(t.Context(), kanban.TokenUsageRange{CardID: 3}, func(got kanban.TokenUsageRun) {
		n++
		if got.ID != row.ID || got.Revision != 2 || got.InputTokens == nil || *got.InputTokens != 125 || got.CacheReadTokens == nil || *got.CacheReadTokens != 0 || got.OutputTokens != nil {
			t.Errorf("lost snapshot: %+v", got)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("duplicate run rows: %d", n)
	}
}
