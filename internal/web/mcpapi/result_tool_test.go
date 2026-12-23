package mcpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

const testResultSchema = `{"type":"object","properties":{"outcome":{"type":"string","enum":["ready","blocked"]},"summary":{"type":"string"}},"required":["outcome","summary"],"additionalProperties":false}`

type resultRPC struct {
	Error  any `json:"error"`
	Result struct {
		IsError           bool                    `json:"isError"`
		Content           []struct{ Text string } `json:"content"`
		StructuredContent map[string]any          `json:"structuredContent"`
		Tools             []struct {
			Name        string
			InputSchema map[string]any
		} `json:"tools"`
	} `json:"result"`
}

func resultCall(url, method, params string) (resultRPC, error) {
	var out resultRPC
	request, err := http.NewRequest(http.MethodPost, url, strings.NewReader(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q,"params":%s}`, method, params)))
	if err != nil {
		return out, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(request)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("unexpected HTTP %d", resp.StatusCode)
	}
	err = json.NewDecoder(resp.Body).Decode(&out)
	return out, err
}

func callResult(t *testing.T, url, raw string) resultRPC {
	t.Helper()
	out, err := resultCall(url, "tools/call", `{"name":"submit_result","arguments":`+raw+`}`)
	if err != nil || out.Error != nil || len(out.Result.Content) != 1 {
		t.Fatalf("tool response = %+v, err=%v", out, err)
	}
	return out
}

func TestResultToolCorrectionBudgetAndFirstAccepted(t *testing.T) {
	var checked int
	tool, err := mcpapi.NewResultTool(json.RawMessage(testResultSchema), func(_ context.Context, raw json.RawMessage) error {
		checked++
		if !bytes.Contains(raw, []byte("actual evidence")) {
			return errors.New("missing actual evidence for this run")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(tool.Handler())
	defer server.Close()
	listed, err := resultCall(server.URL, "tools/list", `{}`)
	if err != nil || listed.Error != nil || len(listed.Result.Tools) != 1 || listed.Result.Tools[0].Name != "submit_result" || listed.Result.Tools[0].InputSchema["type"] != "object" {
		t.Fatalf("only role-specific result tool should be listed: %+v %v", listed, err)
	}
	for i, tc := range []struct{ raw, diagnostic string }{
		{`[]`, "JSON object"},
		{`{"outcome":"ready","summary":false}`, "summary"},
		{`{"outcome":"ready","summary":"placeholder"}`, "missing actual evidence"},
	} {
		out := callResult(t, server.URL, tc.raw)
		if !out.Result.IsError || !strings.Contains(out.Result.Content[0].Text, tc.diagnostic) || !strings.Contains(out.Result.Content[0].Text, fmt.Sprintf("submission %d/4", i+1)) {
			t.Fatalf("invalid attempt %d lost correction diagnostic: %+v", i+1, out)
		}
		if _, ok := tool.Accepted(); ok {
			t.Fatal("invalid result staged")
		}
	}
	valid := `{"outcome":"ready","summary":"actual evidence"}`
	if out := callResult(t, server.URL, valid); out.Result.IsError {
		t.Fatalf("fourth submission failed: %+v", out)
	}
	if tool.Attempts() != 4 || tool.LastError() != "" || checked != 2 {
		t.Fatalf("attempts=%d checked=%d last=%q", tool.Attempts(), checked, tool.LastError())
	}
	if out := callResult(t, server.URL, `{"outcome":"blocked","summary":"another actual evidence"}`); !out.Result.IsError {
		t.Fatal("second receipt replaced accepted one")
	}
	got, ok := tool.Accepted()
	if !ok || string(got) != valid {
		t.Fatalf("staged=%q", got)
	}
	got[0] = '['
	if again, _ := tool.Accepted(); string(again) != valid {
		t.Fatalf("caller mutated staged bytes: %q", again)
	}
}

func TestResultToolExhaustedAndConcurrent(t *testing.T) {
	var checked atomic.Int32
	tool, err := mcpapi.NewResultTool(json.RawMessage(testResultSchema), func(_ context.Context, _ json.RawMessage) error {
		checked.Add(1)
		return errors.New("specific blocker missing: R1-01")
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(tool.Handler())
	defer server.Close()
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			out, err := resultCall(server.URL, "tools/call", `{"name":"submit_result","arguments":{"outcome":"ready","summary":"incomplete"}}`)
			if err != nil || out.Error != nil || !out.Result.IsError || len(out.Result.Content) != 1 || !strings.Contains(out.Result.Content[0].Text, "R1-01") {
				t.Errorf("concurrent rejected result omitted cause: %+v %v", out, err)
			}
		})
	}
	wg.Wait()
	if tool.Attempts() != mcpapi.ResultToolMaxAttempts || checked.Load() != 4 || tool.LastError() != "specific blocker missing: R1-01" {
		t.Fatalf("attempts=%d checked=%d last=%q", tool.Attempts(), checked.Load(), tool.LastError())
	}
	if _, ok := tool.Accepted(); ok {
		t.Fatal("invalid result accepted")
	}
}

func TestResultToolConcurrentAcceptanceAndRawIntegrity(t *testing.T) {
	var checks atomic.Int32
	tool, err := mcpapi.NewResultTool(json.RawMessage(testResultSchema), func(_ context.Context, raw json.RawMessage) error {
		checks.Add(1)
		raw[0] = '[' // validation gets a copy
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(tool.Handler())
	defer server.Close()
	var wg sync.WaitGroup
	var accepted atomic.Int32
	for range 8 {
		wg.Go(func() {
			out, err := resultCall(server.URL, "tools/call", `{"name":"submit_result","arguments":{"outcome":"ready","summary":"complete"}}`)
			if err != nil || out.Error != nil {
				t.Errorf("call: %+v %v", out, err)
				return
			}
			if !out.Result.IsError {
				accepted.Add(1)
			}
		})
	}
	wg.Wait()
	if raw, ok := tool.Accepted(); !ok || string(raw) != `{"outcome":"ready","summary":"complete"}` || accepted.Load() != 1 || checks.Load() != 1 || tool.Attempts() != 1 {
		t.Fatalf("multiple accepts or mutated staged bytes: %q accepted=%d checks=%d attempts=%d", raw, accepted.Load(), checks.Load(), tool.Attempts())
	}
}

func TestResultToolCompositionAndIsolation(t *testing.T) {
	for _, schema := range []string{`null`, `{"type":"array"}`, `{"type":"object","properties":{"nested":{"$ref":"https://example.invalid/schema"}}}`} {
		if _, err := mcpapi.NewResultTool(json.RawMessage(schema), func(context.Context, json.RawMessage) error { return nil }); err == nil {
			t.Fatalf("invalid/remote schema accepted: %s", schema)
		}
	}
	if _, err := mcpapi.NewResultTool(json.RawMessage(testResultSchema), nil); err == nil {
		t.Fatal("nil validator accepted")
	}
	tool, err := mcpapi.NewResultTool(json.RawMessage(testResultSchema), func(context.Context, json.RawMessage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, handler := range []http.Handler{
		mcpapi.ReviewTools(func([]string) ([]kanban.PreparationHit, error) { return nil, nil }, func(kanban.ReviewDeferral) ([]string, error) { t.Error("unexpected side effect"); return nil, nil }, tool),
		mcpapi.Preparation(nil, func([]int64, []string) error { t.Error("unexpected side effect"); return nil }, tool),
	} {
		server := httptest.NewServer(handler)
		out, err := resultCall(server.URL, "tools/list", `{}`)
		server.Close()
		if err != nil || out.Error != nil {
			t.Fatalf("list: %v %+v", err, out)
		}
		found := false
		for _, item := range out.Result.Tools {
			if item.Name == "submit_result" {
				found = true
			}
		}
		if !found {
			t.Fatal("submit_result not composed with the existing local tools")
		}
	}
}

func TestResultToolRemainingBudgetAndInterruptedValidation(t *testing.T) {
	var checks int
	validate := func(context.Context, json.RawMessage) error { checks++; return errors.New("still malformed") }
	for _, limit := range []int{0, 2} {
		tool, err := mcpapi.NewResultTool(json.RawMessage(testResultSchema), validate, limit)
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(tool.Handler())
		for range 6 {
			out := callResult(t, server.URL, `{"outcome":"ready","summary":"placeholder"}`)
			if !out.Result.IsError {
				t.Fatal("invalid result accepted")
			}
		}
		server.Close()
		if tool.Attempts() != limit || checks != limit {
			t.Fatalf("remaining budget reset: attempts=%d checks=%d limit=%d", tool.Attempts(), checks, limit)
		}
	}
	if _, err := mcpapi.NewResultTool(json.RawMessage(testResultSchema), validate, 5); err == nil {
		t.Fatal("budget was allowed to increase")
	}
	checks = 0
	tool, err := mcpapi.NewResultTool(json.RawMessage(testResultSchema), func(context.Context, json.RawMessage) error { checks++; return context.Canceled })
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(tool.Handler())
	defer server.Close()
	out := callResult(t, server.URL, `{"outcome":"ready","summary":false}`)
	if !out.Result.IsError || !errors.Is(tool.LastFailure(), mcpapi.ErrResultSchema) {
		t.Fatalf("schema rejection lost typed classification: %+v %v", out, tool.LastFailure())
	}
	for range 4 {
		out = callResult(t, server.URL, `{"outcome":"ready","summary":"actual evidence"}`)
		if !out.Result.IsError || !strings.Contains(out.Result.Content[0].Text, "context canceled") {
			t.Fatalf("interrupted validation turned into correction: %+v", out)
		}
	}
	if checks != 1 || tool.Attempts() != 2 || !errors.Is(tool.LastFailure(), context.Canceled) {
		t.Fatalf("cancellation failed to stop submissions checks=%d attempts=%d err=%v", checks, tool.Attempts(), tool.LastFailure())
	}
}

func TestResultToolObservesFailedBeforeSchemaValidation(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"outcome":{"type":"string","enum":["failed","passed"]},"summary":{"type":"string"}},"required":["outcome","summary"],"additionalProperties":false}`)
	var tool *mcpapi.ResultTool
	var err error
	tool, err = mcpapi.NewResultTool(schema, func(_ context.Context, raw json.RawMessage) error {
		if tool.SawFailedOutcome() && bytes.Contains(raw, []byte(`"passed"`)) {
			return errors.New("cannot change failed verdict into passed")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(tool.Handler())
	defer server.Close()
	out := callResult(t, server.URL, `{"outcome":"failed","outcome":"passed","summary":"duplicate keys"}`)
	if !out.Result.IsError || tool.SawFailedOutcome() {
		t.Fatal("duplicate outcome improperly interpreted")
	}
	out = callResult(t, server.URL, `{"outcome":"failed","summary":false}`)
	if !out.Result.IsError || !tool.SawFailedOutcome() {
		t.Fatal("explicit failed outcome was lost when schema failed")
	}
	out = callResult(t, server.URL, `{"outcome":"passed","summary":"looks corrected"}`)
	if !out.Result.IsError || !strings.Contains(out.Result.Content[0].Text, "cannot change failed verdict") {
		t.Fatalf("failed verdict guard not visible to callback: %+v", out)
	}
	out = callResult(t, server.URL, `{"outcome":"failed","summary":"valid failure report"}`)
	if out.Result.IsError || !tool.SawFailedOutcome() {
		t.Fatal("valid failure receipt not accepted")
	}
}

func TestResultToolStopsOperationalFailure(t *testing.T) {
	leaseChanged := errors.New("claim lease changed")
	var checks int
	tool, err := mcpapi.NewResultTool(json.RawMessage(testResultSchema), func(context.Context, json.RawMessage) error {
		checks++
		if checks == 1 {
			return mcpapi.StopResultValidation(leaseChanged)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(tool.Handler())
	defer server.Close()
	for range 3 {
		out := callResult(t, server.URL, `{"outcome":"ready","summary":"actual evidence"}`)
		if !out.Result.IsError || !strings.Contains(out.Result.Content[0].Text, leaseChanged.Error()) {
			t.Fatalf("operational error overwritten: %+v", out)
		}
	}
	if checks != 1 || tool.Attempts() != 1 || !errors.Is(tool.LastFailure(), leaseChanged) {
		t.Fatalf("stopped validation allowed a correction: checks=%d attempts=%d error=%v", checks, tool.Attempts(), tool.LastFailure())
	}
	if _, ok := tool.Accepted(); ok {
		t.Fatal("operational failure was overridden")
	}
}
