package kanban

import "testing"

func TestProviderFinalReportsOnlyForTokenTotals(t *testing.T) {
	var total UsageTotals
	for _, usage := range []TokenUsage{
		{Source: "claude.result_top_level", InputTokens: new(int64(100)), CacheReadTokens: new(int64(70)), UncachedInputTokens: new(int64(30))},
		{Source: "claude.assistant_observed", InputTokens: new(int64(80)), CacheReadTokens: new(int64(0)), UncachedInputTokens: new(int64(80)), OutputTokens: new(int64(9)), ReasoningTokens: new(int64(2)), CacheWriteTokens: new(int64(3)), ToolCalls: new(int64(4)), ToolInputBytes: new(int64(123))},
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
	if *total.InputTokens != 137 || *total.CacheReadTokens != 85 || total.KnownRuns != 4 || total.Sources["claude.assistant_observed"] != 1 || total.OutputTokens != nil || total.ReasoningTokens != nil || total.CacheWriteTokens != nil || *total.UncachedInputTokens != 30 || total.Reported["input_tokens"] != 4 || total.Reported["output_tokens"] != 0 {
		t.Fatalf("only final provider counters may contribute: %+v", total)
	}
	if *total.ToolCalls != 4 || *total.ToolInputBytes != 123 || total.Reported["tool_calls"] != 1 || total.Runs != 8 {
		t.Fatalf("tool observations and run coverage should remain available: %+v", total)
	}
}
func TestProviderFinalNullAndZero(t *testing.T) {
	var total UsageTotals
	total.add(TokenUsage{Source: "claude.assistant_observed", InputTokens: new(int64(100)), OutputTokens: new(int64(10))})
	total.add(TokenUsage{Source: "claude.result_top_level"})
	if total.KnownRuns != 0 || total.InputTokens != nil || total.OutputTokens != nil || total.Reported["input_tokens"] != 0 || total.Sources["claude.result_top_level"] != 1 {
		t.Fatalf("missing final usage cannot borrow provisional counters: %+v", total)
	}
	total.add(TokenUsage{Source: "codex.turn_completed", OutputTokens: new(int64(0))})
	if total.KnownRuns != 1 || total.InputTokens != nil || total.OutputTokens == nil || *total.OutputTokens != 0 || total.Reported["output_tokens"] != 1 {
		t.Fatalf("actual reported zero is not missing: %+v", total)
	}
}

func TestUsageOrdinaryInputAndAverageSameRunCoverage(t *testing.T) {
	var total UsageTotals
	total.add(TokenUsage{Source: "claude.result_top_level", InputTokens: new(int64(10000)), CacheReadTokens: new(int64(6000)), CacheWriteTokens: new(int64(1000)), ModelRequests: new(int64(2)), OutputTokens: new(int64(100))})
	total.add(TokenUsage{Source: "claude.result_top_level", InputTokens: new(int64(8000)), CacheReadTokens: new(int64(3000)), CacheWriteTokens: new(int64(0)), ModelRequests: new(int64(1)), OutputTokens: new(int64(200))})
	total.add(TokenUsage{Source: "codex.turn_completed", InputTokens: new(int64(999999)), CacheReadTokens: new(int64(100)), ModelRequests: nil})
	total.add(TokenUsage{Source: "pi.agent_end", ModelRequests: new(int64(99))})
	total.add(TokenUsage{Source: "claude.assistant_observed", InputTokens: new(int64(500)), CacheReadTokens: new(int64(0)), CacheWriteTokens: new(int64(0)), ModelRequests: new(int64(15))})
	total.add(TokenUsage{Source: "claude.result_top_level", InputTokens: new(int64(10)), CacheReadTokens: new(int64(9)), CacheWriteTokens: new(int64(9))})
	if total.OrdinaryInputTokens == nil || *total.OrdinaryInputTokens != 8000 || total.Reported["ordinary_input_tokens"] != 2 {
		t.Fatalf("ordinary must use complete nonnegative components per run: %+v", total)
	}
	if total.ModelRequests == nil || *total.ModelRequests != 102 || total.Reported["model_requests"] != 3 {
		t.Fatalf("request counts must be final only: %+v", total)
	}
	if total.AverageInputTokens == nil || *total.AverageInputTokens != 6000 || total.AverageEligibleRuns != 2 || total.Reported["average_input_tokens"] != 2 {
		t.Fatalf("average must use same input/request coverage: %+v", total)
	}
}

func TestUsageOrdinaryInputUnknownNotZero(t *testing.T) {
	var total UsageTotals
	total.add(TokenUsage{Source: "claude.result_top_level", InputTokens: new(int64(10)), CacheReadTokens: new(int64(10)), UncachedInputTokens: new(int64(0))})
	if total.OrdinaryInputTokens != nil || total.AverageInputTokens != nil || total.ModelRequests != nil {
		t.Fatal("missing cache writes and request counts are unknown")
	}
	total.add(TokenUsage{Source: "claude.result_top_level", InputTokens: new(int64(10)), CacheReadTokens: new(int64(10)), CacheWriteTokens: new(int64(0)), ModelRequests: new(int64(1))})
	if total.OrdinaryInputTokens == nil || *total.OrdinaryInputTokens != 0 || total.AverageInputTokens == nil || *total.AverageInputTokens != 10 {
		t.Fatal("reported zero is distinct from unknown")
	}
}
