package mcpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"slate-kanban/internal/core/kanban"
)

// Even if a client obtains a real long-lived SSE subscription, it must not
// hold the review business gate. Production disables list change notices on
// static per-run servers; deliberately advertise them here to exercise the
// original long-lived transport path, using the same real SDK and handlers.
func TestReviewActiveSubscriptionDoesNotOwnBusinessGate(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "dynamic fixture", Version: "1"}, &mcp.ServerOptions{Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{ListChanged: true}}})
	seen := make(chan struct{}, 1)
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "subscriptions/listen" {
				select {
				case seen <- struct{}{}:
				default:
				}
			}
			return next(ctx, method, req)
		}
	})
	result, err := NewResultTool(json.RawMessage(`{"type":"object","properties":{"outcome":{"type":"string"}},"required":["outcome"],"additionalProperties":false}`), func(context.Context, json.RawMessage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	handler, _ := reviewToolsScoped(server, func(context.Context, []string) ([]kanban.PreparationHit, error) { return nil, nil }, func(context.Context, kanban.ReviewDeferral) ([]string, error) {
		t.Fatal("unexpected deferral")
		return nil, nil
	}, ReviewToolHooks{}, result)
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "fixture", Version: "1"}, &mcp.ClientOptions{ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) {}})
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: httpServer.URL}, &mcp.ClientSessionOptions{ProtocolVersion: "2026-07-28"})
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	select {
	case <-seen:
	case <-ctx.Done():
		t.Fatal("real active subscription not opened")
	}
	out, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "submit_result", Arguments: map[string]any{"outcome": "failed"}})
	if err != nil || out.IsError {
		t.Fatalf("active SSE blocked submission: %+v %v", out, err)
	}
	if _, ok := result.Accepted(); !ok {
		t.Fatal("result not staged")
	}
}
