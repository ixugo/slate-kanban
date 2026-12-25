package kanbandb_test

import (
	"slices"
	"strings"
	"testing"

	"gorm.io/gorm"

	"slate-kanban/internal/core/kanban/kanbantest"
	"slate-kanban/internal/core/kanban/stores/kanbandb"
)

// nullableAllowed 是允许为 NULL 的列：用 NULL 表示「没有这个时间」的时间戳，和 deleted_at 一类，
// Token 用量数字也是例外：0 表示提供商明确上报为零，NULL 表示未上报，不能混淆。
// 其余所有列一律非空，用 0 值、空串或 [] 表达没有。
var nullableAllowed = []string{
	"cards.due_at", "cards.started_at", "cards.finished_at", "cards.claim_expires_at", "cards.archived_at",
	"token_usage_runs.uncached_input_tokens", "token_usage_runs.input_tokens", "token_usage_runs.output_tokens",
	"token_usage_runs.reconciliation", "token_usage_runs.model_requests", "token_usage_runs.cache_read_tokens", "token_usage_runs.cache_write_tokens", "token_usage_runs.reasoning_tokens",
	"token_usage_runs.tool_calls", "token_usage_runs.mcp_calls", "token_usage_runs.command_calls",
	"token_usage_runs.other_tool_calls", "token_usage_runs.tool_input_bytes", "token_usage_runs.tool_output_bytes",
}

// TestNoNullableColumns 防回归：表结构同步以后，除了白名单里的列，不允许有可空列。
func TestNoNullableColumns(t *testing.T) {
	kanbantest.ForEachRawBackend(t, func(t *testing.T, raw *gorm.DB) {
		kanbandb.NewDB(raw).AutoMigrate(true)
		tables, err := raw.Migrator().GetTables()
		if err != nil {
			t.Fatal(err)
		}
		for _, table := range tables {
			if strings.HasPrefix(table, "sqlite_") {
				continue
			}
			types, err := raw.Migrator().ColumnTypes(table)
			if err != nil {
				t.Fatal(err)
			}
			for _, col := range types {
				if pk, ok := col.PrimaryKey(); ok && pk {
					continue
				}
				nullable, ok := col.Nullable()
				if ok && nullable && !slices.Contains(nullableAllowed, table+"."+col.Name()) {
					t.Errorf("%s.%s 允许 NULL：除了明确的白名单，列都应该 notNull 并用 0 值表达没有", table, col.Name())
				}
			}
		}
	})
}
