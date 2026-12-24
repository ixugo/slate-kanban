package mcpapi_test

import (
	"context"
	"encoding/json"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http/httptest"
	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
	"strings"
	"testing"
)

func TestAcceptanceMatrixMCPRoundTrip(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "MATRIX")
	card := s.card(t, b, b.doing, "验证配置")
	sess := s.agent(t, "matrix")
	ok(t, sess, "claim_card", map[string]any{"card_id": card.ID, "engineer_id": b.Engineers[0].ID})
	criterion := map[string]any{"id": "config", "assertion": "默认配置可加载"}
	ok(t, sess, "put_acceptance_criterion", map[string]any{"card_id": card.ID, "criterion": criterion})
	target := map[string]any{"revision": strings.Repeat("a", 40), "environment": "isolated", "binary": "not-applicable", "parameters": "fixture"}
	scope := map[string]any{"criterion_id": "config", "assertion": "默认配置可加载", "target": target}
	run := ok(t, sess, "start_test_run", map[string]any{"card_id": card.ID, "request_id": "config", "revision": target["revision"], "environment": target["environment"], "command": "unit", "scope": "config", "acceptance": scope}).Data
	ok(t, sess, "finish_test_run", map[string]any{"card_id": card.ID, "run_id": run["id"], "exit_code": 0})
	proof := map[string]any{"card_id": card.ID, "source_body": "实际加载默认配置成功，关键字段符合断言", "evidence": []map[string]any{{"scope": scope, "outcome": "passed", "run_id": run["id"]}}}
	ok(t, sess, "record_acceptance_evidence", proof)
	ok(t, sess, "record_acceptance_evidence", proof)
	result := ok(t, sess, "get_acceptance_matrix", map[string]any{"card_id": card.ID, "target": target}).Data
	m := items(t, result, "items")
	if len(m) != 1 || m[0]["development"].(map[string]any)["state"] != "valid" || m[0]["review"].(map[string]any)["state"] != "unknown" {
		t.Fatalf("MCP 验收结果错误: %v", result)
	}
	if _, exists := result["history"]; exists {
		t.Fatalf("日常读不应返回完整历史: %v", result)
	}
}

func TestScopedAcceptanceMatrixMCP(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SCOPE")
	card := s.card(t, b, b.doing, "验证配置")
	other := s.card(t, b, b.doing, "另一任务")
	sess := s.agent(t, "matrix")
	ok(t, sess, "claim_card", map[string]any{"card_id": card.ID, "engineer_id": b.Engineers[0].ID})
	tool, err := mcpapi.NewResultTool(json.RawMessage(`{"type":"object","properties":{"summary":{"type":"string"}},"required":["summary"]}`), func(context.Context, json.RawMessage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	stale := false
	actor := kanban.Actor{Kind: kanban.ActorAgent, Name: "matrix"}
	detail, err := s.core.GetCardDetail(t.Context(), card.ID)
	if err != nil {
		t.Fatal(err)
	}
	tool.ScopeAcceptance(s.core, card.ID, actor, kanban.NewAcceptanceFence(detail, actor), func(context.Context) error {
		if stale {
			return kanban.ErrNotHolder
		}
		return nil
	})
	srv := httptest.NewServer(tool.Handler())
	defer srv.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "scoped", Version: "1"}, nil)
	scoped, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: srv.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer scoped.Close()
	criterion := map[string]any{"id": "config", "assertion": "默认配置可加载"}
	deny := func(name string, args map[string]any) {
		t.Helper()
		r, err := scoped.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err == nil && !r.IsError {
			t.Fatalf("unexpected success on %s: %+v", name, r)
		}
	}
	deny("put_acceptance_criterion", map[string]any{"card_id": other.ID, "criterion": criterion})
	ok(t, scoped, "put_acceptance_criterion", map[string]any{"card_id": card.ID, "criterion": criterion})
	target := map[string]any{"revision": strings.Repeat("a", 40), "environment": "isolated", "binary": "not-applicable", "parameters": "fixture"}
	scope := map[string]any{"criterion_id": "config", "assertion": "默认配置可加载", "target": target}
	run := ok(t, scoped, "start_test_run", map[string]any{"card_id": card.ID, "request_id": "config", "revision": target["revision"], "environment": "isolated", "command": "unit", "scope": "config", "acceptance": scope}).Data
	ok(t, scoped, "finish_test_run", map[string]any{"card_id": card.ID, "run_id": run["id"], "exit_code": 0})
	ok(t, scoped, "record_acceptance_evidence", map[string]any{"card_id": card.ID, "source_body": "配置字段实测符合断言", "evidence": []map[string]any{{"scope": scope, "outcome": "passed", "run_id": run["id"]}}})
	result := ok(t, scoped, "get_acceptance_matrix", map[string]any{"card_id": card.ID, "target": target}).Data
	matrix := items(t, result, "items")
	if len(matrix) != 1 || matrix[0]["development"].(map[string]any)["state"] != "valid" {
		t.Fatalf("invalid evidence: %v", result)
	}
	stale = true
	deny("get_acceptance_matrix", map[string]any{"card_id": card.ID})
	stale = false
	r, err := scoped.CallTool(t.Context(), &mcp.CallToolParams{Name: "submit_result", Arguments: map[string]any{"summary": "done"}})
	if err != nil || r.IsError {
		t.Fatalf("result: %+v %v", r, err)
	}
	deny("get_acceptance_matrix", map[string]any{"card_id": card.ID})
}
