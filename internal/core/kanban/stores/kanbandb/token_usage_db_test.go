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
	row.ModelRequests = new(int64(2))
	row.ActualModel = "actual-model"
	if err := db.TokenUsage().SaveSnapshot(t.Context(), &row); err != nil {
		t.Fatal(err)
	}
	n := 0
	if err := db.TokenUsage().ForEach(t.Context(), kanban.TokenUsageRange{CardID: 3}, func(got kanban.TokenUsageRun) {
		n++
		if got.ID != row.ID || got.Revision != 2 || got.InputTokens == nil || *got.InputTokens != 125 || got.CacheReadTokens == nil || *got.CacheReadTokens != 0 || got.OutputTokens != nil || got.ModelRequests == nil || *got.ModelRequests != 2 || got.ActualModel != "actual-model" {
			t.Errorf("lost snapshot: %+v", got)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("duplicate run rows: %d", n)
	}
}

// Simulate a previously installed schema without the two new columns. The
// migration operates on a temporary SQLite database, never user records.
func TestTokenUsageLegacyMigrationPreservesUnknown(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old-usage.sqlite")
	raw, err := orm.New(sqlite.Open(path), orm.Config{MaxIdleConns: 1, MaxOpenConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := raw.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	db := kanbandb.NewDB(raw).AutoMigrate(true)
	row := kanban.TokenUsageRun{ID: uuid.NewString(), BoardID: 1, CardID: 3, Host: "claude", Model: "sonnet", Phase: "review", Revision: 1, StartedAt: time.Now().UTC(), TokenUsage: kanban.TokenUsage{Source: "claude.result_top_level", InputTokens: new(int64(100))}}
	if err := db.TokenUsage().SaveSnapshot(t.Context(), &row); err != nil {
		t.Fatal(err)
	}
	for _, col := range []string{"model_requests", "actual_model", "reconciliation"} {
		if err := raw.Exec("ALTER TABLE token_usage_runs DROP COLUMN " + col).Error; err != nil {
			t.Fatal(err)
		}
	}
	db = kanbandb.NewDB(raw).AutoMigrate(true)
	if err := db.TokenUsage().ForEach(t.Context(), kanban.TokenUsageRange{CardID: 3}, func(got kanban.TokenUsageRun) {
		if got.Reconciliation != nil || got.ModelRequests != nil || got.ActualModel != "" || got.Model != "sonnet" || got.InputTokens == nil || *got.InputTokens != 100 {
			t.Fatalf("old record fabricated model telemetry: %+v", got)
		}
	}); err != nil {
		t.Fatal(err)
	}
	row.Revision = 2
	row.ModelRequests = new(int64(95))
	row.ActualModel = "deepseek-v4.1-flash"
	row.Reconciliation = &kanban.UsageReconciliation{Status: "conflict", NativeTerminalRequests: 1, Native: &kanban.ProviderUsageNumbers{Input: new(int64(110))}}
	if err := db.TokenUsage().SaveSnapshot(t.Context(), &row); err != nil {
		t.Fatal(err)
	}
	row.Revision = 1
	row.ModelRequests = nil
	row.ActualModel = ""
	row.Reconciliation = nil
	if err := db.TokenUsage().SaveSnapshot(t.Context(), &row); err != nil {
		t.Fatal(err)
	}
	if err := db.TokenUsage().ForEach(t.Context(), kanban.TokenUsageRange{CardID: 3}, func(got kanban.TokenUsageRun) {
		if got.Reconciliation == nil || got.Reconciliation.Status != "conflict" || *got.Reconciliation.Native.Input != 110 || got.ModelRequests == nil || *got.ModelRequests != 95 || got.ActualModel != "deepseek-v4.1-flash" {
			t.Fatalf("stale callback changed new metadata: %+v", got)
		}
	}); err != nil {
		t.Fatal(err)
	}
}
