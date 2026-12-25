package mcpapi

import (
	"context"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"slate-kanban/internal/core/kanban"
	"time"
)

type scopedGuardEvidence struct {
	read  func(context.Context, int64, int) (string, error)
	reads int
}

type guardEvidenceIn struct {
	CommentID int64 `json:"comment_id" jsonschema:"Existing comment ID from this card only."`
	Offset    int   `json:"offset,omitempty" jsonschema:"Unicode character offset from previous page, default zero."`
}

func (t *ResultTool) ScopeGuardEvidence(read func(context.Context, int64, int) (string, error)) {
	if read != nil {
		t.guardEvidence = &scopedGuardEvidence{read: read}
	}
}
func (t *ResultTool) HasGuardEvidence() bool { return t != nil && t.guardEvidence != nil }

func (t *ResultTool) registerGuardEvidence(s *mcp.Server, gate scopedOperationGate) {
	if !t.HasGuardEvidence() {
		return
	}
	scope := t.guardEvidence
	mcp.AddTool(s, &mcp.Tool{Name: "get_guard_evidence", Description: "Read one page of a cited comment on the current card only. Use when the evidence index alone is insufficient. Never read project files or other cards.", Annotations: kindRead.annotations()}, func(parent context.Context, _ *mcp.CallToolRequest, in guardEvidenceIn) (*mcp.CallToolResult, any, error) {
		ctx, cancel := context.WithTimeout(parent, 8*time.Second)
		defer cancel()
		release, err := gate.acquire(ctx)
		if err != nil {
			return nil, nil, err
		}
		defer release()
		t.mu.Lock()
		closed := t.sealed || t.terminal || len(t.accepted) != 0
		t.mu.Unlock()
		if closed || scope.reads >= 16 {
			return nil, nil, kanban.ErrInvalidInput.WithMsg("guard evidence read budget exhausted or decision already sealed")
		}
		if in.CommentID <= 0 || in.Offset < 0 {
			return nil, nil, kanban.ErrInvalidInput
		}
		scope.reads++
		body, err := scope.read(ctx, in.CommentID, in.Offset)
		if err != nil {
			return nil, nil, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: body}}}, nil, nil
	})
}
