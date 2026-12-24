package mcpapi

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"slate-kanban/internal/core/kanban"
)

// AcceptanceCore is shared by the public MCP tools and the run-local adapter.
// No arbitrary card, actor, or filesystem capability is exposed.
type AcceptanceCore interface {
	GetAcceptanceMatrix(context.Context, int64, *kanban.AcceptanceTarget) (kanban.AcceptanceMatrix, error)
	PutAcceptanceCriterion(context.Context, kanban.Actor, int64, kanban.AcceptanceCriterion) error
	RecordAcceptanceEvidenceWithSource(context.Context, kanban.Actor, int64, []kanban.AcceptanceEvidenceInput, string) ([]kanban.AcceptanceEvidence, error)
	StartTestRun(context.Context, kanban.Actor, kanban.StartTestInput) (kanban.TestRun, error)
	FinishTestRun(context.Context, kanban.Actor, kanban.FinishTestInput) (kanban.TestRun, error)
	StartAcceptanceBatch(context.Context, kanban.Actor, kanban.StartAcceptanceBatchInput) ([]kanban.AcceptanceBatchStarted, error)
	FinishAcceptanceBatch(context.Context, kanban.Actor, kanban.FinishAcceptanceBatchInput) ([]kanban.AcceptanceBatchFinished, error)
}

type acceptanceScope struct {
	core  AcceptanceCore
	card  int64
	actor kanban.Actor
	check func(context.Context) error
	fence kanban.AcceptanceFence
}

// ScopeAcceptance is configured before serving the formal run, never during
// a receipt-only correction. The check fences the current dispatch snapshot.
func (t *ResultTool) ScopeAcceptance(core AcceptanceCore, card int64, actor kanban.Actor, fence kanban.AcceptanceFence, check func(context.Context) error) {
	t.acceptance = &acceptanceScope{core: core, card: card, actor: actor, check: check, fence: fence}
}
func (t *ResultTool) HasAcceptanceScope() bool { return t != nil && t.acceptance != nil }

func scopedAcceptanceTool[I any](s *mcp.Server, t *ResultTool, gate scopedOperationGate, name, desc string, write bool, card func(I) int64, call func(context.Context, I) (any, error)) {
	k := kindRead
	if write {
		k = kindWrite
	}
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: desc, Annotations: k.annotations()}, func(parent context.Context, _ *mcp.CallToolRequest, in I) (*mcp.CallToolResult, any, error) {
		ctx, cancel := context.WithTimeout(parent, 8*time.Second)
		defer cancel()
		release, err := gate.acquire(ctx)
		if err != nil {
			return nil, nil, err
		}
		defer release()
		t.mu.Lock()
		closed := t.sealed || t.terminal || len(t.accepted) != 0 || t.attempts >= t.limit
		t.mu.Unlock()
		if closed || card(in) != t.acceptance.card {
			return nil, nil, kanban.ErrInvalidInput
		}
		if err := t.acceptance.check(ctx); err != nil {
			return nil, nil, err
		}
		out, err := call(kanban.WithAcceptanceFence(ctx, t.acceptance.fence), in)
		return nil, out, err
	})
}

func (t *ResultTool) registerAcceptance(s *mcp.Server, gate scopedOperationGate) {
	a := t.acceptance
	if a == nil {
		return
	}
	scopedAcceptanceTool(s, t, gate, "get_acceptance_matrix", "Read current card acceptance evidence. Supply the complete actual target to identify reusable evidence.", false, func(in acceptanceMatrixIn) int64 { return in.CardID }, func(ctx context.Context, in acceptanceMatrixIn) (any, error) {
		m, err := a.core.GetAcceptanceMatrix(ctx, a.card, in.Target)
		if !in.History {
			m.History = nil
		}
		return m, err
	})
	scopedAcceptanceTool(s, t, gate, "start_acceptance_batch", "Atomically register missing assertions and start actual test runs immediately before execution. One real suite may bind additional_acceptance assertions sharing its target; only group separate runs which actually start together.", true, func(in kanban.StartAcceptanceBatchInput) int64 { return in.CardID }, func(ctx context.Context, in kanban.StartAcceptanceBatchInput) (any, error) {
		in.Desktop = true
		rows, err := a.core.StartAcceptanceBatch(ctx, a.actor, in)
		return map[string]any{"runs": rows}, err
	})
	scopedAcceptanceTool(s, t, gate, "finish_acceptance_batch", "Atomically finish recorded test UUIDs and attach actual observations and assertion evidence; For a real suite submit additional_evidence for each prebound assertion; report actual conclusions and real exit status, never invent test completion.", true, func(in kanban.FinishAcceptanceBatchInput) int64 { return in.CardID }, func(ctx context.Context, in kanban.FinishAcceptanceBatchInput) (any, error) {
		in.Desktop = true
		rows, err := a.core.FinishAcceptanceBatch(ctx, a.actor, in)
		return map[string]any{"runs": rows}, err
	})
	scopedAcceptanceTool(s, t, gate, "put_acceptance_criterion", "Register a stable assertion from the current task requirements.", true, func(in acceptanceCriterionIn) int64 { return in.CardID }, func(ctx context.Context, in acceptanceCriterionIn) (any, error) {
		return map[string]any{"criterion": in.Criterion}, a.core.PutAcceptanceCriterion(ctx, a.actor, a.card, in.Criterion)
	})
	scopedAcceptanceTool(s, t, gate, "start_test_run", "Record an actual test start; supply acceptance scope before running the test.", true, func(in kanban.StartTestInput) int64 { return in.CardID }, func(ctx context.Context, in kanban.StartTestInput) (any, error) {
		in.Desktop = true
		return a.core.StartTestRun(ctx, a.actor, in)
	})
	scopedAcceptanceTool(s, t, gate, "finish_test_run", "Record actual exit code or interruption for a run on this card.", true, func(in kanban.FinishTestInput) int64 { return in.CardID }, func(ctx context.Context, in kanban.FinishTestInput) (any, error) {
		in.Desktop = true
		return a.core.FinishTestRun(ctx, a.actor, in)
	})
	scopedAcceptanceTool(s, t, gate, "record_acceptance_evidence", "Atomically record real source_body observations and evidence referencing recorded tests on this card.", true, func(in acceptanceEvidenceBatchIn) int64 { return in.CardID }, func(ctx context.Context, in acceptanceEvidenceBatchIn) (any, error) {
		rows, err := a.core.RecordAcceptanceEvidenceWithSource(ctx, a.actor, a.card, in.Evidence, in.SourceBody)
		return map[string]any{"evidence": rows}, err
	})
}
