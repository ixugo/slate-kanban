package kanban

import "testing"

func TestCacheRateOnlyCountsCompletedProviderReports(t *testing.T) {
	var total UsageTotals
	for _, usage := range []TokenUsage{
		{Source: "claude.result_top_level", InputTokens: new(int64(100)), CacheReadTokens: new(int64(70)), UncachedInputTokens: new(int64(30))},
		{Source: "claude.assistant_observed", InputTokens: new(int64(80)), CacheReadTokens: new(int64(0)), UncachedInputTokens: new(int64(80))},
		{Source: "claude.assistant_partial", InputTokens: new(int64(100)), CacheReadTokens: new(int64(50))},
		{Source: "pi.message_end_observed", InputTokens: new(int64(20)), CacheReadTokens: new(int64(10))},
		{Source: "codex.turn_completed", InputTokens: new(int64(10)), CacheReadTokens: new(int64(0))},
		{Source: "pi.agent_end", InputTokens: new(int64(20)), CacheReadTokens: new(int64(15))},
		{Source: "unknown", InputTokens: new(int64(100)), CacheReadTokens: new(int64(0))},
		{Source: "claude.result_top_level", InputTokens: new(int64(7))},
	} {
		total.add(usage)
	}
	if total.CacheEligibleRuns != 3 || *total.CacheEligibleInputTokens != 130 || *total.CacheEligibleReadTokens != 85 {
		t.Fatalf("cache coverage: runs=%d inputs=%v read=%v", total.CacheEligibleRuns, total.CacheEligibleInputTokens, total.CacheEligibleReadTokens)
	}
	if *total.InputTokens != 437 || *total.CacheReadTokens != 145 || total.KnownRuns != 8 || total.Sources["claude.assistant_observed"] != 1 {
		t.Fatalf("observation totals should remain visible: %+v", total)
	}
}
