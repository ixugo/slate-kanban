package mcpapi

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"slate-kanban/internal/core/kanban"
)

// Current role context is a run-local read capability, not a shared board tool.
type scopedTaskContext struct {
	anchor    string
	read      func(context.Context) (string, bool, error)
	fullReads int
	reads     int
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
		t.ScopeTaskContextStateReader(anchor, func(ctx context.Context) (string, bool, error) { body, err := read(ctx); return body, false, err })
	}
}

// ScopeTaskContextStateReader must mark superseded (stale) responses so
// even the cheapest status check retains the real stop-and-reclaim notice.
func (t *ResultTool) ScopeTaskContextStateReader(anchor string, read func(context.Context) (string, bool, error)) {
	if anchor != "" && read != nil {
		t.taskContext = &scopedTaskContext{anchor: anchor, read: read}
	}
}
func (t *ResultTool) HasTaskContext() bool { return t != nil && t.taskContext != nil }

type taskContextIn struct {
	Anchor string `json:"anchor,omitempty" jsonschema:"Use the current anchor for a cheap feedback/status check; omit when unknown"`
	Full   bool   `json:"full,omitempty" jsonschema:"True only when authoritative task details were actually lost; default check returns unchanged or current stale feedback"`
	Reason string `json:"reason" jsonschema:"Only when actual context was lost/compacted, feedback changed, or an instruction conflicts, explain why current task context is needed."`
}

func (t *ResultTool) registerTaskContext(s *mcp.Server, gate scopedOperationGate) {
	if !t.HasTaskContext() {
		return
	}
	sc := t.taskContext
	mcp.AddTool(s, &mcp.Tool{Name: "get_task_context", Description: "Check assigned task context for changed feedback using the current anchor; unchanged returns a short notice. For actual lost/compacted required details use full=true. If the write fence is stale, returns the read-only superseded notice and safe feedback delta; never renews lease or receipt authority. Omit anchor if unknown. Do not use routinely.", Annotations: kindRead.annotations()}, func(parent context.Context, _ *mcp.CallToolRequest, in taskContextIn) (*mcp.CallToolResult, any, error) {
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

		// Checks are cheap but bounded and always revalidate authority.
		// Legacy first unanchored recovery still returns full context.
		if sc.reads >= 8 {
			return nil, nil, kanban.ErrInvalidInput.WithMsg("context checks exhausted; preserve work, never guess; return continue or finish without submitting if stale")
		}
		prompt, stale, e := sc.read(ctx)
		if e != nil {
			return nil, nil, e
		}
		sc.reads++
		if stale {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: prompt}}}, nil, nil
		}
		full := in.Full || in.Anchor == "" && sc.fullReads == 0
		if full {
			if sc.fullReads >= 2 {
				return nil, nil, kanban.ErrInvalidInput.WithMsg("full context recovery exhausted; preserve work, never guess; return continue")
			}
			sc.fullReads++
		} else {
			prompt = fmt.Sprintf("Task context unchanged (anchor %s); current scoped read authority confirmed. Reuse your known task context. If details were actually lost, call get_task_context with full=true; never infer an absent requirement. This check does not renew submission authority.", sc.anchor)
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: prompt}}}, nil, nil
	})
}
