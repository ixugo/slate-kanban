package mcpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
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
	call := func(anchor, reason string, full bool) *mcp.CallToolResult {
		t.Helper()
		r, e := sess.CallTool(t.Context(), &mcp.CallToolParams{Name: "get_task_context", Arguments: map[string]any{"anchor": anchor, "reason": reason, "full": full}})
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	if bad := call("stale", "lost context", true); !bad.IsError || len(bad.Content) != 1 || !strings.Contains(bad.Content[0].(*mcp.TextContent).Text, "omit anchor") {
		t.Fatal("foreign anchor not rejected with actionable explanation", bad)
	}
	for i := 0; i < 2; i++ {
		anchor := "anchor"
		if i == 0 {
			anchor = ""
		}
		got := call(anchor, "context compacted", true)
		if got.IsError || len(got.Content) != 1 || got.Content[0].(*mcp.TextContent).Text != "full current role context" || got.StructuredContent != nil {
			t.Fatal(got)
		}
	}
	if !call("anchor", "context compacted", true).IsError || checks != 3 {
		t.Fatal("unbounded context recovery", checks)
	}
	tool.Seal()
	if !call("anchor", "lost", true).IsError {
		t.Fatal("sealed task returned context")
	}
}

func TestScopedTaskContextDefaultCheckAndExplicitRecovery(t *testing.T) {
	tool, err := NewResultTool(json.RawMessage(`{"type":"object"}`), func(context.Context, json.RawMessage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	authoritative := strings.Repeat("current requirement. ", 3000)
	stale := false
	checks := 0
	tool.ScopeTaskContextStateReader("scope-anchor", func(context.Context) (string, bool, error) {
		checks++
		if stale {
			return "Slate task context is stale. New feedback 42; finish without submitting.", true, nil
		}
		return authoritative, false, nil
	})
	server := httptest.NewServer(tool.Handler())
	defer server.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "context-test"}, nil)
	sess, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: server.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	call := func(full bool) string {
		t.Helper()
		r, e := sess.CallTool(t.Context(), &mcp.CallToolParams{Name: "get_task_context", Arguments: map[string]any{"anchor": "scope-anchor", "reason": "check changed feedback or lost requirement", "full": full}})
		if e != nil || r.IsError {
			t.Fatalf("failed: %v %v", r, e)
		}
		return r.Content[0].(*mcp.TextContent).Text
	}
	if v := call(false); len(v) > 500 || !strings.Contains(v, "unchanged") {
		t.Fatalf("context check returned %d bytes", len(v))
	}
	if v := call(true); v != authoritative {
		t.Fatal("explicit full recovery lost details")
	}
	if v := call(false); len(v) > 500 || !strings.Contains(v, "unchanged") {
		t.Fatalf("repeat returned %d bytes", len(v))
	}
	stale = true
	if v := call(false); !strings.Contains(v, "New feedback 42") {
		t.Fatal("stale read lost new feedback")
	}
	if checks != 4 {
		t.Fatalf("not revalidated on each call: %d", checks)
	}
}
