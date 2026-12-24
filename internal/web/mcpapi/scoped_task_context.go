package mcpapi

import (
	"context"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"slate-kanban/internal/core/kanban"
)

// Current role context is a run-local read capability, not a shared board tool.
type scopedTaskContext struct {
	anchor, prompt string
	check          func(context.Context) error
	reads          int
}

func (t *ResultTool) ScopeTaskContext(anchor, prompt string, check func(context.Context) error) {
	if anchor != "" && prompt != "" && check != nil {
		t.taskContext = &scopedTaskContext{anchor: anchor, prompt: prompt, check: check}
	}
}
func (t *ResultTool) HasTaskContext() bool { return t != nil && t.taskContext != nil }

type taskContextIn struct {
	Anchor string `json:"anchor,omitempty"`
	Reason string `json:"reason" jsonschema:"Only when actual context was lost/compacted or an instruction conflicts, explain why full current task context is needed."`
}

func (t *ResultTool) registerTaskContext(s *mcp.Server, gate scopedOperationGate) {
	if !t.HasTaskContext() {
		return
	}
	sc := t.taskContext
	mcp.AddTool(s, &mcp.Tool{Name: "get_task_context", Description: "Recover the full currently assigned card, current role and authoritative operating contract only when the prior task context has been lost or compacted. Do not use routinely. The tool returns current data, never authority from old comments.", Annotations: kindRead.annotations()}, func(parent context.Context, _ *mcp.CallToolRequest, in taskContextIn) (*mcp.CallToolResult, any, error) {
		ctx, cancel := context.WithTimeout(parent, 8*time.Second)
		defer cancel()
		release, e := gate.acquire(ctx)
		if e != nil {
			return nil, nil, e
		}
		defer release()
		t.mu.Lock()
		closed := t.sealed || t.terminal || len(t.accepted) != 0
		t.mu.Unlock()
		if closed || in.Anchor != "" && in.Anchor != sc.anchor || strings.TrimSpace(in.Reason) == "" {
			return nil, nil, kanban.ErrInvalidInput
		}
		if e = sc.check(ctx); e != nil {
			return nil, nil, e
		}
		// At most two redundant full recoveries within a single invocation.
		// If context is missing again, preserve work and return continue for
		// a fresh bounded operation rather than acting on invented context.
		if sc.reads >= 2 {
			return nil, nil, kanban.ErrInvalidInput.WithMsg("context recovery exhausted; preserve work and return continue instead of guessing")
		}
		sc.reads++
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: sc.prompt}}}, nil, nil
	})
}
