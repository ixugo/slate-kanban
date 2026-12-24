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
	anchor string
	read   func(context.Context) (string, error)
	reads  int
}

func (t *ResultTool) ScopeTaskContext(anchor, prompt string, check func(context.Context) error) {
	if anchor != "" && prompt != "" && check != nil {
		t.ScopeTaskContextReader(anchor, func(ctx context.Context) (string, error) {
			if err := check(ctx); err != nil {
				return "", err
			}
			return prompt, nil
		})
	}
}

// ScopeTaskContextReader keeps read authority separate from the immutable
// submission fence. The callback must verify the current scoped lease and
// decide whether full context or a superseded notice is safe to disclose.
func (t *ResultTool) ScopeTaskContextReader(anchor string, read func(context.Context) (string, error)) {
	if anchor != "" && read != nil {
		t.taskContext = &scopedTaskContext{anchor: anchor, read: read}
	}
}
func (t *ResultTool) HasTaskContext() bool { return t != nil && t.taskContext != nil }

type taskContextIn struct {
	Anchor string `json:"anchor,omitempty"`
	Reason string `json:"reason" jsonschema:"Only when actual context was lost/compacted, feedback changed, or an instruction conflicts, explain why current task context is needed."`
}

func (t *ResultTool) registerTaskContext(s *mcp.Server, gate scopedOperationGate) {
	if !t.HasTaskContext() {
		return
	}
	sc := t.taskContext
	mcp.AddTool(s, &mcp.Tool{Name: "get_task_context", Description: "Recover the assigned task context after compaction or conflicting/new feedback. If the write fence is stale, returns a read-only superseded notice and safe feedback delta; never renews the lease or receipt authority. Omit anchor if unknown. Do not use routinely.", Annotations: kindRead.annotations()}, func(parent context.Context, _ *mcp.CallToolRequest, in taskContextIn) (*mcp.CallToolResult, any, error) {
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
		if closed {
			return nil, nil, kanban.ErrInvalidInput.WithMsg("task context is sealed; this invocation cannot read current task data")
		}
		if in.Anchor != "" && in.Anchor != sc.anchor {
			return nil, nil, kanban.ErrInvalidInput.WithMsg("context anchor mismatch; omit anchor when unknown, do not substitute the task key")
		}
		if strings.TrimSpace(in.Reason) == "" {
			return nil, nil, kanban.ErrInvalidInput.WithMsg("provide a nonempty reason for scoped context recovery")
		}

		// At most two redundant full recoveries within a single invocation.
		// If context is missing again, preserve work and return continue for
		// a fresh bounded operation rather than acting on invented context.
		if sc.reads >= 2 {
			return nil, nil, kanban.ErrInvalidInput.WithMsg("context recovery exhausted; preserve work, never guess. If the last response marked this invocation stale, finish without submitting; otherwise return continue")
		}
		prompt, e := sc.read(ctx)
		if e != nil {
			return nil, nil, e
		}
		sc.reads++
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: prompt}}}, nil, nil
	})
}
