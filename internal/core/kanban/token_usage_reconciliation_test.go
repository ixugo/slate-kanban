package kanban

import "testing"

func TestConfirmedNativePartialUsageCoverage(t *testing.T) {
	var totals UsageTotals
	totals.add(TokenUsage{Source: "claude.result_top_level", InputTokens: new(int64(100)), OutputTokens: new(int64(8)), CacheReadTokens: new(int64(90)), CacheWriteTokens: new(int64(0)), ModelRequests: new(int64(2))})
	totals.add(TokenUsage{Source: "claude.native_terminal_partial", InputTokens: new(int64(50)), OutputTokens: new(int64(4)), CacheReadTokens: new(int64(45)), CacheWriteTokens: new(int64(0)), ModelRequests: new(int64(1)), Reconciliation: &UsageReconciliation{Status: "conflict", Native: &ProviderUsageNumbers{Input: new(int64(50))}, CLIFinal: &ProviderUsageNumbers{Input: new(int64(20))}}})
	if totals.KnownRuns != 1 || totals.Runs != 2 || totals.NativePartialRuns != 1 || totals.ReconciliationConflictRuns != 1 || totals.Reported["input_tokens"] != 1 || *totals.InputTokens != 150 || *totals.OutputTokens != 12 || *totals.ModelRequests != 3 || *totals.AverageInputTokens != 50 || *totals.OrdinaryInputTokens != 15 {
		t.Fatalf("bad totals %+v", totals)
	}
}

func TestCodexNativePartialCoverage(t *testing.T) {
	var totals UsageTotals
	totals.add(TokenUsage{Source: "codex.native_terminal_partial", InputTokens: new(int64(20)), OutputTokens: new(int64(4)), CacheReadTokens: new(int64(10)), CacheWriteTokens: new(int64(0)), ModelRequests: new(int64(2))})
	if totals.KnownRuns != 0 || totals.NativePartialRuns != 1 || totals.InputTokens == nil || *totals.InputTokens != 20 || totals.Reported["input_tokens"] != 0 || totals.ModelRequests == nil || *totals.ModelRequests != 2 {
		t.Fatalf("partial totals %+v", totals)
	}
}
