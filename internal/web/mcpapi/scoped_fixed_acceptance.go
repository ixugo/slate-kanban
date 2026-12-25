package mcpapi

import (
	"context"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A local, pre-authorized fixed plan only. The input intentionally contains
// no command, path, arguments, outcome or exit status.
func (t *ResultTool) ScopeFixedAcceptance(run func(context.Context) (any, error)) {
	if t != nil && t.acceptance != nil && run != nil {
		t.fixedAcceptance = run
	}
}
func (t *ResultTool) HasFixedAcceptance() bool {
	return t != nil && t.acceptance != nil && t.fixedAcceptance != nil
}
func (t *ResultTool) registerFixedAcceptance(s *mcp.Server, gate scopedOperationGate) {
	if !t.HasFixedAcceptance() {
		return
	}
	scopedAcceptanceTool(s, t, gate, "run_fixed_acceptance", "Run the pre-authorized fixed independent Go test plan for this clean review checkout once. Slate records real process outcomes and configured assertions; no arguments. If unavailable or not all tests pass, inspect and use the normal independent proof workflow. This does not approve the card.", true, func(struct{}) int64 { return 0 }, func(ctx context.Context, _ struct{}) (any, error) { return t.fixedAcceptance(ctx) })
}
