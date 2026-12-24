package kanbanapi_test

import (
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"slate-kanban/internal/core/kanban"
)

func TestTokenUsageRESTSummary(t *testing.T) {
	s := newStack(t)
	b1 := s.newBoard(t, "USAGEONE")
	b2 := s.newBoard(t, "USAGETWO")
	c1 := s.newCard(t, b1, b1.pickup(t).ID, "One")
	c2 := s.newCard(t, b2, b2.pickup(t).ID, "Two")
	ctx := t.Context()
	prev := time.Date(2026, 1, 10, 23, 59, 59, 0, time.Local)
	next := prev.Add(time.Second)
	save := func(row kanban.TokenUsageRun) {
		if err := s.db.TokenUsage().SaveSnapshot(ctx, &row); err != nil {
			t.Error(err)
		}
	}
	row := kanban.TokenUsageRun{ID: uuid.NewString(), BoardID: b1.ID, CardID: c1.ID, Phase: "development", Host: "codex", Model: "gpt", StartedAt: prev.UTC(), Revision: 1, TokenUsage: kanban.TokenUsage{InputTokens: new(int64(100)), OutputTokens: new(int64(30)), CacheReadTokens: new(int64(50)), ReasoningTokens: new(int64(10)), Source: "codex.turn_completed"}}
	save(row)
	save(row)
	stale := row
	row.Revision = 2
	row.InputTokens = new(int64(120))
	save(row)
	save(stale)
	// Concurrent independent attempts write disjoint IDs; replay never increments.
	var wg sync.WaitGroup
	for _, phase := range []string{"review", "context"} {
		wg.Go(func() {
			r := kanban.TokenUsageRun{ID: uuid.NewString(), BoardID: b1.ID, CardID: c1.ID, Host: "claude", Phase: phase, StartedAt: next.UTC(), Revision: 1, TokenUsage: kanban.TokenUsage{InputTokens: new(int64(10)), CacheReadTokens: new(int64(0)), CacheWriteTokens: new(int64(5)), OutputTokens: new(int64(1)), Source: "claude.result_top_level"}}
			save(r)
			save(r)
		})
	}
	wg.Wait()
	// A crashed invocation has useful tool observations and a provisional
	// token snapshot for diagnostics, but no authoritative provider total.
	save(kanban.TokenUsageRun{ID: uuid.NewString(), BoardID: b1.ID, CardID: c1.ID, Phase: "review", Host: "claude", StartedAt: next.UTC(), Revision: 1, TokenUsage: kanban.TokenUsage{Source: "claude.assistant_observed", InputTokens: new(int64(999999)), OutputTokens: new(int64(111)), CacheReadTokens: new(int64(10)), ToolCalls: new(int64(3))}})
	save(kanban.TokenUsageRun{ID: uuid.NewString(), BoardID: b2.ID, CardID: c2.ID, Phase: "review", Host: "pi", StartedAt: next.UTC(), Revision: 1})
	read := func(path string) kanban.TokenUsageSummary {
		return decode[kanban.TokenUsageSummary](t, s.human(t, http.MethodGet, path, nil))
	}
	got := read("/usage?all=1&to=2026-01-11")
	if got.Total.Runs != 5 || got.Total.KnownRuns != 3 || *got.Total.InputTokens != 140 || *got.Total.OutputTokens != 32 || *got.Total.CacheReadTokens != 50 || *got.Total.CacheWriteTokens != 10 || *got.Total.ReasoningTokens != 10 || *got.Total.CacheEligibleInputTokens != 140 || got.Total.CacheEligibleRuns != 3 || got.Total.Reported["reasoning_tokens"] != 1 || len(got.Days) != 2 || got.Days[0].Day != "2026-01-10" || got.Days[0].Usage.Runs != 1 || got.Days[1].Usage.Runs != 4 || len(got.Groups) != 4 || got.Total.Reported["input_tokens"] != 3 || got.Total.Sources["claude.assistant_observed"] != 1 || *got.Total.ToolCalls != 3 {
		t.Fatalf("bad summary: %+v / %+v / %+v", got.Total, got.Days, got.Groups)
	}
	card := read("/usage?card_id=" + id(c1.ID) + "&to=2026-01-11")
	if card.Total.Runs != 4 || card.Total.KnownRuns != 3 || len(card.Groups) != 3 {
		t.Fatalf("card scope: %+v", card)
	}
	day := read("/usage?board_id=" + id(b1.ID) + "&from=2026-01-11&to=2026-01-11")
	if day.Total.Runs != 3 || *day.Total.InputTokens != 20 || len(day.Days) != 1 || day.Total.ReasoningTokens != nil || day.Total.KnownRuns != 2 || *day.Total.ToolCalls != 3 {
		t.Fatalf("day: %+v", day)
	}
	unknown := read("/usage?board_id=" + id(b2.ID) + "&from=2026-01-11&to=2026-01-11")
	if unknown.Total.Runs != 1 || unknown.Total.KnownRuns != 0 || unknown.Total.InputTokens != nil {
		t.Fatalf("missing provider data: %+v", unknown)
	}
	wantFail(t, "wrong board", s.human(t, http.MethodGet, "/usage?board_id="+id(b2.ID)+"&card_id="+id(c1.ID), nil), http.StatusNotFound, "ErrCardNotFound")
	wantFail(t, "bad date", s.human(t, http.MethodGet, "/usage?from=2026-02-30", nil), http.StatusBadRequest, "ErrInvalidInput")
}

// This uses the same local test database as the other REST contract tests.
func TestTokenUsageRESTRequestsAndActualModel(t *testing.T) {
	s := newStack(t)
	b := s.newBoard(t, "REQUSAGE")
	c := s.newCard(t, b, b.pickup(t).ID, "Requests")
	day := time.Date(2026, 1, 10, 13, 0, 0, 0, time.Local)
	for _, usage := range []kanban.TokenUsage{
		{Source: "claude.result_top_level", ActualModel: "deepseek-v4.1-flash", ModelRequests: new(int64(95)), InputTokens: new(int64(9000)), CacheReadTokens: new(int64(6000)), CacheWriteTokens: new(int64(1000)), OutputTokens: new(int64(123))},
		{Source: "claude.result_top_level", InputTokens: new(int64(7000)), CacheReadTokens: new(int64(0)), OutputTokens: new(int64(10))},
	} {
		row := kanban.TokenUsageRun{ID: uuid.NewString(), BoardID: b.ID, CardID: c.ID, Phase: "development", Host: "claude", Model: "sonnet", StartedAt: day.UTC(), Revision: 1, TokenUsage: usage}
		if err := s.db.TokenUsage().SaveSnapshot(t.Context(), &row); err != nil {
			t.Fatal(err)
		}
	}
	got := decode[kanban.TokenUsageSummary](t, s.human(t, http.MethodGet, "/usage?all=1&to=2026-01-10", nil))
	if got.Total.ModelRequests == nil || *got.Total.ModelRequests != 95 || got.Total.AverageInputTokens == nil || *got.Total.AverageInputTokens != 94 ||
		got.Total.OrdinaryInputTokens == nil || *got.Total.OrdinaryInputTokens != 2000 || got.Total.Reported["model_requests"] != 1 ||
		len(got.Groups) != 2 || got.Groups[0].ActualModel != "" || got.Groups[1].ActualModel != "deepseek-v4.1-flash" || got.Groups[1].Model != "sonnet" {
		t.Fatalf("new usage API contract: %+v / %+v", got.Total, got.Groups)
	}
}
