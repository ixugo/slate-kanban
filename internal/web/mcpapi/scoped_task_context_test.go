package mcpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestScopedTaskContextRecoveryFenceAndBound(t *testing.T) {
	tool, e := NewResultTool(json.RawMessage(`{"type":"object"}`), func(context.Context, json.RawMessage) error { return nil })
	if e != nil {
		t.Fatal(e)
	}
	checks := 0
	tool.ScopeTaskContext("anchor", "full current role context", func(context.Context) error { checks++; return nil })
	server := httptest.NewServer(tool.Handler())
	defer server.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "context-fixture", Version: "1"}, nil)
	sess, e := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: server.URL}, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer sess.Close()
	call := func(anchor, reason string) *mcp.CallToolResult {
		t.Helper()
		r, e := sess.CallTool(t.Context(), &mcp.CallToolParams{Name: "get_task_context", Arguments: map[string]any{"anchor": anchor, "reason": reason}})
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	if !call("stale", "lost context").IsError {
		t.Fatal("foreign anchor allowed")
	}
	for i := 0; i < 2; i++ {
		got := call("anchor", "context compacted")
		if got.IsError || len(got.Content) != 1 || got.Content[0].(*mcp.TextContent).Text != "full current role context" || got.StructuredContent != nil {
			t.Fatal(got)
		}
	}
	if !call("anchor", "context compacted").IsError || checks != 3 {
		t.Fatal("unbounded context recovery", checks)
	}
	tool.Seal()
	if !call("anchor", "lost").IsError {
		t.Fatal("sealed task returned context")
	}
}
