package kanban

import (
	"cmp"
	"context"
	"slices"
	"time"
)

// GuardUsage contains only actual per-invocation provider counters. Nil means
// unknown, not zero. It is internal to the scheduler, never a shared MCP tool.
type GuardUsageRun struct {
	StartedAt  time.Time `json:"started_at"`
	Phase      string    `json:"phase"`
	Ordinary   *int64    `json:"ordinary_input"`
	CacheRead  *int64    `json:"cache_read"`
	CacheWrite *int64    `json:"cache_write"`
	Output     *int64    `json:"output"`
}

type GuardUsage struct {
	Runs       int64            `json:"recorded_runs"`
	Recent     []GuardUsageRun  `json:"recent_runs"`
	Ordinary   *int64           `json:"reported_ordinary_input_sum"`
	CacheRead  *int64           `json:"reported_cache_read_sum"`
	CacheWrite *int64           `json:"reported_cache_write_sum"`
	Output     *int64           `json:"reported_output_sum"`
	Coverage   map[string]int64 `json:"reported_runs_by_counter"`
}

// ReadGuardUsage stays card-scoped even when an old invocation has missing
// counters. Recent rows are bounded; aggregate coverage includes older rows.
func (c Core) ReadGuardUsage(ctx context.Context, cardID int64) (GuardUsage, error) {
	card, err := c.GetCard(ctx, cardID)
	if err != nil {
		return GuardUsage{}, err
	}
	var totals UsageTotals
	out := GuardUsage{Recent: []GuardUsageRun{}}
	err = c.store.TokenUsage().ForEach(ctx, TokenUsageRange{BoardID: card.BoardID, CardID: cardID}, func(row TokenUsageRun) {
		totals.add(row.TokenUsage)
		var single UsageTotals
		single.add(row.TokenUsage)
		out.Recent = append(out.Recent, GuardUsageRun{row.StartedAt, row.Phase, single.OrdinaryInputTokens, single.CacheReadTokens, single.CacheWriteTokens, single.OutputTokens})
		slices.SortFunc(out.Recent, func(a, b GuardUsageRun) int { return cmp.Compare(b.StartedAt.UnixNano(), a.StartedAt.UnixNano()) })
		if len(out.Recent) > 24 {
			out.Recent = out.Recent[:24]
		}
	})
	if err != nil {
		return GuardUsage{}, err
	}
	out.Runs = totals.Runs
	out.Ordinary = totals.OrdinaryInputTokens
	out.CacheRead = totals.CacheReadTokens
	out.CacheWrite = totals.CacheWriteTokens
	out.Output = totals.OutputTokens
	out.Coverage = map[string]int64{}
	for _, k := range []string{"ordinary_input_tokens", "cache_read_tokens", "cache_write_tokens", "output_tokens"} {
		out.Coverage[k] = totals.Reported[k]
	}
	return out, nil
}
