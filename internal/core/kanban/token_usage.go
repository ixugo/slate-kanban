package kanban

import (
	"context"
	"slices"
	"strings"
	"time"
)

// TokenUsage only contains numeric telemetry, not prompts or tool contents.
// Input includes cache read/write; output includes reasoning where reported by
// the provider. A nil field is unknown, which differs from a reported zero.
type TokenUsage struct {
	UncachedInputTokens *int64 `json:"uncached_input_tokens"`
	InputTokens         *int64 `json:"input_tokens"`
	OutputTokens        *int64 `json:"output_tokens"`
	CacheReadTokens     *int64 `json:"cache_read_tokens"`
	CacheWriteTokens    *int64 `json:"cache_write_tokens"`
	ReasoningTokens     *int64 `json:"reasoning_tokens"`
	ModelRequests       *int64 `json:"model_requests"`
	ActualModel         string `json:"actual_model,omitempty" gorm:"size:256;not null;default:''"`
	ToolCalls           *int64 `json:"tool_calls"`
	MCPCalls            *int64 `json:"mcp_calls"`
	CommandCalls        *int64 `json:"command_calls"`
	OtherToolCalls      *int64 `json:"other_tool_calls"`
	ToolInputBytes      *int64 `json:"tool_input_bytes"`
	ToolOutputBytes     *int64 `json:"tool_output_bytes"`
	Source              string `json:"source,omitempty" gorm:"size:64;not null;default:''"`
	// Numeric-only audit of independent meter observations; not summed into
	// user totals. Older rows have no reconciliation and remain unchanged.
	Reconciliation *UsageReconciliation `json:"-" gorm:"serializer:json;type:text"`
}

// ProviderUsageNumbers contains only independently reported counts. Nil is
// unknown. No raw native identity, model content or credential is retained.
type ProviderUsageNumbers struct {
	Input      *int64 `json:"input_tokens"`
	Ordinary   *int64 `json:"ordinary_input_tokens"`
	CacheRead  *int64 `json:"cache_read_tokens"`
	CacheWrite *int64 `json:"cache_write_tokens"`
	Output     *int64 `json:"output_tokens"`
}

type UsageReconciliation struct {
	Status                 string                `json:"status"` // matched, native_only_partial, conflict, cli_partial_native
	NativeObservedRequests int64                 `json:"native_observed_requests"`
	NativeTerminalRequests int64                 `json:"native_terminal_requests"`
	NativeAttemptRecords   int64                 `json:"native_attempt_records"`
	NativeComplete         bool                  `json:"native_complete"`
	Native                 *ProviderUsageNumbers `json:"native,omitempty"`
	CLIFinal               *ProviderUsageNumbers `json:"cli_final,omitempty"`
	CostCurrent            *ProviderUsageNumbers `json:"cost_current,omitempty"`
	CostPrevious           *ProviderUsageNumbers `json:"cost_previous,omitempty"`
	CostDelta              *ProviderUsageNumbers `json:"cost_delta,omitempty"`
}

// TokenUsageRun is one native CLI invocation, including retries. UUIDs are
// unrelated to provider credentials/session IDs. Revisions replace cumulative
// observations without ever adding the same observation twice.
type TokenUsageRun struct {
	ID         string    `gorm:"primaryKey;size:36"`
	BoardID    int64     `gorm:"not null;index:idx_usage_board_time,priority:1"`
	CardID     int64     `gorm:"not null;index:idx_usage_card_time,priority:1"`
	Phase      string    `gorm:"size:32;not null"`
	Host       string    `gorm:"size:32;not null"`
	Model      string    `gorm:"size:256;not null;default:''"`
	StartedAt  time.Time `gorm:"not null;index;index:idx_usage_board_time,priority:2;index:idx_usage_card_time,priority:2"`
	Revision   int64     `gorm:"not null"`
	TokenUsage `gorm:"embedded"`
}

func (*TokenUsageRun) TableName() string { return "token_usage_runs" }

type TokenUsageFilter struct {
	BoardID, CardID int64
	From, To        string
	All             bool
}
type TokenUsageRange struct {
	BoardID, CardID int64
	Start, End      time.Time // inclusive start, exclusive end; zero start = all history
}
type TokenUsageStorer interface {
	SaveSnapshot(context.Context, *TokenUsageRun) error
	ForEach(context.Context, TokenUsageRange, func(TokenUsageRun)) error
}

// RecordTokenUsage is an internal telemetry writer, never exposed as a mutation
// endpoint. Invocation failure or unavailable usage does not affect scheduling.
func (c Core) RecordTokenUsage(ctx context.Context, run *TokenUsageRun) error {
	if run == nil || len(run.ID) != 36 || run.BoardID <= 0 || run.CardID <= 0 || run.Revision < 0 || run.StartedAt.IsZero() {
		return ErrInvalidInput
	}
	return c.store.TokenUsage().SaveSnapshot(ctx, run)
}

type UsageTotals struct {
	TokenUsage
	Runs                       int64            `json:"runs"`
	KnownRuns                  int64            `json:"known_runs"`
	Reported                   map[string]int64 `json:"reported"`
	Sources                    map[string]int64 `json:"sources"`
	NativePartialRuns          int64            `json:"native_partial_runs,omitempty"`
	ReconciliationConflictRuns int64            `json:"reconciliation_conflict_runs,omitempty"`
	CacheEligibleRuns          int64            `json:"cache_eligible_runs"`
	CacheEligibleInputTokens   *int64           `json:"cache_eligible_input_tokens"`
	CacheEligibleReadTokens    *int64           `json:"cache_eligible_read_tokens"`
	OrdinaryInputTokens        *int64           `json:"ordinary_input_tokens"`
	AverageInputTokens         *int64           `json:"average_input_tokens"`
	AverageEligibleRuns        int64            `json:"average_eligible_runs"`
	averageEligibleInput       int64
	averageEligibleRequests    int64
}
type UsageDay struct {
	Day   string      `json:"day"`
	Usage UsageTotals `json:"usage"`
}
type UsageGroup struct {
	BoardID     int64       `json:"board_id"`
	Phase       string      `json:"phase"`
	Host        string      `json:"host"`
	Model       string      `json:"model"`
	ActualModel string      `json:"actual_model"`
	Usage       UsageTotals `json:"usage"`
}
type TokenUsageSummary struct {
	From     string       `json:"from"`
	To       string       `json:"to"`
	Timezone string       `json:"timezone"`
	Total    UsageTotals  `json:"total"`
	Days     []UsageDay   `json:"days"`
	Groups   []UsageGroup `json:"groups"`
}

func addKnown(dst **int64, src *int64) {
	if src == nil || *src < 0 {
		return
	}
	if *dst == nil {
		*dst = new(int64)
	}
	**dst += *src
}

func (t *UsageTotals) add(u TokenUsage) {
	t.Runs++
	finalReport := providerFinalReport(u.Source)
	nativePartial := u.Source == "claude.native_terminal_partial" || u.Source == "codex.native_terminal_partial"
	countedReport := finalReport || nativePartial
	if nativePartial {
		t.NativePartialRuns++
	}
	if u.Reconciliation != nil && u.Reconciliation.Status == "conflict" {
		t.ReconciliationConflictRuns++
	}
	if finalReport {
		for _, n := range []*int64{u.InputTokens, u.UncachedInputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheWriteTokens, u.ReasoningTokens} {
			if n != nil && *n >= 0 {
				t.KnownRuns++
				break
			}
		}
	}
	if t.Reported == nil {
		t.Reported = make(map[string]int64)
	}
	if t.Sources == nil {
		t.Sources = make(map[string]int64)
	}
	source := u.Source
	if source == "" {
		source = "unknown"
	}
	t.Sources[source]++
	for _, f := range []struct {
		name  string
		dst   **int64
		src   *int64
		token bool
	}{
		{"input_tokens", &t.InputTokens, u.InputTokens, true},
		{"uncached_input_tokens", &t.UncachedInputTokens, u.UncachedInputTokens, true},
		{"output_tokens", &t.OutputTokens, u.OutputTokens, true},
		{"cache_read_tokens", &t.CacheReadTokens, u.CacheReadTokens, true},
		{"cache_write_tokens", &t.CacheWriteTokens, u.CacheWriteTokens, true},
		{"reasoning_tokens", &t.ReasoningTokens, u.ReasoningTokens, true},
		{"model_requests", &t.ModelRequests, u.ModelRequests, true},
		{"tool_calls", &t.ToolCalls, u.ToolCalls, false},
		{"mcp_calls", &t.MCPCalls, u.MCPCalls, false},
		{"command_calls", &t.CommandCalls, u.CommandCalls, false},
		{"other_tool_calls", &t.OtherToolCalls, u.OtherToolCalls, false},
		{"tool_input_bytes", &t.ToolInputBytes, u.ToolInputBytes, false},
		{"tool_output_bytes", &t.ToolOutputBytes, u.ToolOutputBytes, false},
	} {
		if f.token && !countedReport {
			continue
		}
		if f.src != nil && *f.src >= 0 {
			addKnown(f.dst, f.src)
			if !f.token || finalReport {
				t.Reported[f.name]++
			}
		}
	}
	// Ordinary input is derived per run, never by subtracting independently
	// covered aggregate counters. Missing components remain unknown.
	if countedReport && u.InputTokens != nil && u.CacheReadTokens != nil && u.CacheWriteTokens != nil &&
		*u.InputTokens >= 0 && *u.CacheReadTokens >= 0 && *u.CacheWriteTokens >= 0 &&
		*u.CacheReadTokens <= *u.InputTokens && *u.CacheWriteTokens <= *u.InputTokens-*u.CacheReadTokens {
		ordinary := *u.InputTokens - *u.CacheReadTokens - *u.CacheWriteTokens
		addKnown(&t.OrdinaryInputTokens, &ordinary)
		if finalReport {
			t.Reported["ordinary_input_tokens"]++
		}
	}
	// The average uses exactly the same runs for numerator and denominator.
	// Do not divide all recorded input by a partly observed request count.
	if countedReport && u.InputTokens != nil && *u.InputTokens >= 0 && u.ModelRequests != nil && *u.ModelRequests > 0 {
		t.AverageEligibleRuns++
		t.averageEligibleInput += *u.InputTokens
		t.averageEligibleRequests += *u.ModelRequests
		t.AverageInputTokens = new(t.averageEligibleInput / t.averageEligibleRequests)
		if finalReport {
			t.Reported["average_input_tokens"]++
		}
	}
	if countedReport && u.InputTokens != nil && u.CacheReadTokens != nil && *u.CacheReadTokens >= 0 && *u.CacheReadTokens <= *u.InputTokens {
		if finalReport {
			t.CacheEligibleRuns++
		}
		addKnown(&t.CacheEligibleInputTokens, u.InputTokens)
		addKnown(&t.CacheEligibleReadTokens, u.CacheReadTokens)
	}
}

// Final provider event counters and explicitly confirmed partial native
// terminal subsets contribute to user-visible token totals.
// Interim observations remain persisted for diagnostics and source coverage;
// tool observations are independently aggregated and not attributed to tokens.
func providerFinalReport(source string) bool {
	switch source {
	case "claude.result_top_level", "codex.turn_completed", "pi.agent_end":
		return true
	default:
		return false
	}
}

const usageDate = "2006-01-02"

// TokenUsageSummary only exposes aggregated counters to the authenticated
// user. Historic usage is kept when cards/boards are removed for accounting.
func (c Core) TokenUsageSummary(ctx context.Context, actor Actor, in TokenUsageFilter) (*TokenUsageSummary, error) {
	if err := requireHuman(actor); err != nil {
		return nil, err
	}
	if in.CardID < 0 || in.BoardID < 0 {
		return nil, ErrInvalidInput
	}
	if in.CardID > 0 {
		card, err := c.store.Card().GetByID(ctx, in.CardID)
		if err != nil {
			return nil, mapNotFound(err, ErrCardNotFound, "读取用量任务")
		}
		if in.BoardID != 0 && card.BoardID != in.BoardID {
			return nil, ErrCardNotFound
		}
		in.BoardID = card.BoardID
	} else if in.BoardID > 0 {
		if _, err := c.store.Board().GetByID(ctx, in.BoardID); err != nil {
			return nil, mapNotFound(err, ErrBoardNotFound, "读取用量看板")
		}
	}
	now := c.now().In(time.Local)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	var start, end time.Time
	if in.From != "" {
		var err error
		start, err = time.ParseInLocation(usageDate, in.From, time.Local)
		if err != nil {
			return nil, ErrInvalidInput.WithMsg("from 必须是 YYYY-MM-DD")
		}
	} else if !in.All && in.CardID == 0 {
		start = day.AddDate(0, 0, -29)
	}
	end = day
	if in.To != "" {
		var err error
		end, err = time.ParseInLocation(usageDate, in.To, time.Local)
		if err != nil {
			return nil, ErrInvalidInput.WithMsg("to 必须是 YYYY-MM-DD")
		}
	}
	// Prevent overflowing the natural day interval. For a caller supplying
	// only a historic end date, choose the 30 days ending there.
	if end.Year() >= 9999 {
		return nil, ErrInvalidInput
	}
	if in.From == "" && !in.All && in.CardID == 0 {
		start = end.AddDate(0, 0, -29)
	}
	if !start.IsZero() && start.After(end) {
		return nil, ErrInvalidInput.WithMsg("from 不能晚于 to")
	}
	out := &TokenUsageSummary{To: end.Format(usageDate), Timezone: time.Local.String(), Days: []UsageDay{}, Groups: []UsageGroup{}}
	if out.Timezone == "Local" {
		out.Timezone = now.Format("MST (Z07:00)")
	}
	out.Total.Reported = map[string]int64{}
	out.Total.Sources = map[string]int64{}
	if !start.IsZero() {
		out.From = start.Format(usageDate)
	}
	days := map[string]*UsageTotals{}
	type groupKey struct {
		board                           int64
		phase, host, model, actualModel string
	}
	groups := map[groupKey]*UsageTotals{}
	err := c.store.TokenUsage().ForEach(ctx, TokenUsageRange{BoardID: in.BoardID, CardID: in.CardID, Start: start, End: end.AddDate(0, 0, 1)}, func(row TokenUsageRun) {
		key := row.StartedAt.In(time.Local).Format(usageDate)
		if days[key] == nil {
			days[key] = new(UsageTotals)
		}
		group := groupKey{row.BoardID, row.Phase, row.Host, row.Model, row.ActualModel}
		if groups[group] == nil {
			groups[group] = new(UsageTotals)
		}
		out.Total.add(row.TokenUsage)
		days[key].add(row.TokenUsage)
		groups[group].add(row.TokenUsage)
	})
	if err != nil {
		return nil, wrapDB("读取 Token 用量", err)
	}
	for key, v := range days {
		out.Days = append(out.Days, UsageDay{key, *v})
	}
	for key, v := range groups {
		out.Groups = append(out.Groups, UsageGroup{BoardID: key.board, Phase: key.phase, Host: key.host, Model: key.model, ActualModel: key.actualModel, Usage: *v})
	}
	slices.SortFunc(out.Days, func(a, b UsageDay) int { return strings.Compare(a.Day, b.Day) })
	slices.SortFunc(out.Groups, func(a, b UsageGroup) int {
		if a.BoardID < b.BoardID {
			return -1
		}
		if a.BoardID > b.BoardID {
			return 1
		}
		for _, pair := range [][2]string{{a.Phase, b.Phase}, {a.Host, b.Host}, {a.Model, b.Model}, {a.ActualModel, b.ActualModel}} {
			if n := strings.Compare(pair[0], pair[1]); n != 0 {
				return n
			}
		}
		return 0
	})
	return out, nil
}
