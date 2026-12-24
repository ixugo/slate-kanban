package mcpapi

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
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"slate-kanban/internal/core/kanban"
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
	tool, err := NewResultTool(json.RawMessage(testResultSchema), func(_ context.Context, raw json.RawMessage) error {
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
	tool, err := NewResultTool(json.RawMessage(testResultSchema), func(_ context.Context, _ json.RawMessage) error {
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
	if tool.Attempts() != ResultToolMaxAttempts || checked.Load() != 4 || tool.LastError() != "specific blocker missing: R1-01" {
		t.Fatalf("attempts=%d checked=%d last=%q", tool.Attempts(), checked.Load(), tool.LastError())
	}
	if _, ok := tool.Accepted(); ok {
		t.Fatal("invalid result accepted")
	}
}

func TestResultToolConcurrentAcceptanceAndRawIntegrity(t *testing.T) {
	var checks atomic.Int32
	tool, err := NewResultTool(json.RawMessage(testResultSchema), func(_ context.Context, raw json.RawMessage) error {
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
		if _, err := NewResultTool(json.RawMessage(schema), func(context.Context, json.RawMessage) error { return nil }); err == nil {
			t.Fatalf("invalid/remote schema accepted: %s", schema)
		}
	}
	if _, err := NewResultTool(json.RawMessage(testResultSchema), nil); err == nil {
		t.Fatal("nil validator accepted")
	}
	tool, err := NewResultTool(json.RawMessage(testResultSchema), func(context.Context, json.RawMessage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, handler := range []http.Handler{
		ReviewTools(func([]string) ([]kanban.PreparationHit, error) { return nil, nil }, func(kanban.ReviewDeferral) ([]string, error) { t.Error("unexpected side effect"); return nil, nil }, tool),
		Preparation(nil, func([]int64, []string) error { t.Error("unexpected side effect"); return nil }, tool),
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
		tool, err := NewResultTool(json.RawMessage(testResultSchema), validate, limit)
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
	if _, err := NewResultTool(json.RawMessage(testResultSchema), validate, 5); err == nil {
		t.Fatal("budget was allowed to increase")
	}
	checks = 0
	tool, err := NewResultTool(json.RawMessage(testResultSchema), func(context.Context, json.RawMessage) error { checks++; return context.Canceled })
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(tool.Handler())
	defer server.Close()
	out := callResult(t, server.URL, `{"outcome":"ready","summary":false}`)
	if !out.Result.IsError || !errors.Is(tool.LastFailure(), ErrResultSchema) {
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
	var tool *ResultTool
	var err error
	tool, err = NewResultTool(schema, func(_ context.Context, raw json.RawMessage) error {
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
	tool, err := NewResultTool(json.RawMessage(testResultSchema), func(context.Context, json.RawMessage) error {
		checks++
		if checks == 1 {
			return StopResultValidation(leaseChanged)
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

func TestResultToolBlockingValidatorKeepsObserversResponsiveAndLateSuccessCannotStage(t *testing.T) {
	entered, release, lateDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	tool, err := NewResultTool(json.RawMessage(testResultSchema), func(ctx context.Context, _ json.RawMessage) error {
		calls.Add(1)
		close(entered)
		<-release // deliberately ignores cancellation
		defer close(lateDone)
		return nil
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	tool.validationTimeout = 400 * time.Millisecond
	server := httptest.NewServer(tool.Handler())
	defer server.Close()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	type response struct {
		out resultRPC
		err error
	}
	completed := make(chan response, 1)
	go func() {
		out, err := resultCall(server.URL, "tools/call", `{"name":"submit_result","arguments":{"outcome":"ready","summary":"evidence"}}`)
		completed <- response{out, err}
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("validator never started")
	}
	observed := make(chan error, 1)
	go func() {
		_, accepted := tool.Accepted()
		if accepted || tool.Attempts() != 1 || tool.LastFailure() != nil || tool.LastError() != "" || tool.Exhausted() {
			observed <- errors.New("in-flight last attempt must not look accepted or exhausted")
			return
		}
		observed <- nil
	}()
	select {
	case err := <-observed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(150 * time.Millisecond):
		t.Fatal("state observer blocked on validator")
	}
	select {
	case response := <-completed:
		if response.err != nil || response.out.Error != nil || !response.out.Result.IsError || len(response.out.Result.Content) != 1 || !strings.Contains(response.out.Result.Content[0].Text, ErrResultValidationTimeout.Error()) {
			t.Fatalf("timeout not returned as tool error: %+v", response)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocking callback held the HTTP response")
	}
	if !errors.Is(tool.LastFailure(), ErrResultValidationTimeout) || !tool.Exhausted() {
		t.Fatalf("timeout not terminal: %v", tool.LastFailure())
	}
	close(release)
	select {
	case <-lateDone:
	case <-time.After(time.Second):
		t.Fatal("late callback did not return")
	}
	if _, ok := tool.Accepted(); ok {
		t.Fatal("late validation success was staged after timeout")
	}
	out := callResult(t, server.URL, `{"outcome":"ready","summary":"second attempt"}`)
	if !out.Result.IsError || calls.Load() != 1 || tool.Attempts() != 1 {
		t.Fatalf("timeout allowed another validator: %+v calls=%d", out, calls.Load())
	}
}

func TestResultToolSharedOperationGateTimeoutIsTerminal(t *testing.T) {
	gate := newScopedOperationGate()
	release, err := gate.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	tool, err := NewResultTool(json.RawMessage(testResultSchema), func(context.Context, json.RawMessage) error { calls.Add(1); return nil })
	if err != nil {
		t.Fatal(err)
	}
	tool.validationTimeout = 50 * time.Millisecond
	request := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(`{"outcome":"ready","summary":"actual evidence"}`)}}
	out, err := tool.submitWithGate(t.Context(), request, gate)
	if err != nil || out == nil || !out.IsError || !errors.Is(tool.LastFailure(), ErrResultValidationTimeout) || !tool.Exhausted() || tool.Attempts() != 1 || calls.Load() != 0 {
		t.Fatalf("shared gate timeout was not a terminal attempted submission: %+v err=%v state=%v attempts=%d", out, err, tool.LastFailure(), tool.Attempts())
	}
	release()
	out, err = tool.submitWithGate(t.Context(), request, gate)
	if err != nil || !out.IsError || calls.Load() != 0 {
		t.Fatal("late shared gate availability allowed another receipt")
	}
}

func TestResultToolCanceledConcurrentWaiterDoesNotOverrideActiveResult(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	tool, err := NewResultTool(json.RawMessage(testResultSchema), func(context.Context, json.RawMessage) error { close(entered); <-release; return nil })
	if err != nil {
		t.Fatal(err)
	}
	tool.validationTimeout = 2 * time.Second
	request := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(`{"outcome":"ready","summary":"actual evidence"}`)}}
	accepted := make(chan *mcp.CallToolResult, 1)
	go func() { out, _ := tool.submit(t.Context(), request); accepted <- out }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("validator never started")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	out, err := tool.submit(ctx, request)
	if err != nil || out == nil || !out.IsError || tool.Attempts() != 1 || tool.Exhausted() {
		close(release)
		t.Fatalf("queued cancellation poisoned active submission: %+v err=%v attempts=%d", out, err, tool.Attempts())
	}
	close(release)
	select {
	case out := <-accepted:
		if out == nil || out.IsError {
			t.Fatal("valid active result did not succeed")
		}
	case <-time.After(time.Second):
		t.Fatal("active result did not finish")
	}
	if _, ok := tool.Accepted(); !ok || tool.Attempts() != 1 {
		t.Fatal("valid first result not staged")
	}
}

func TestResultToolHTTPDisconnectCancelsBusinessValidationAndDrain(t *testing.T) {
	entered, canceled := make(chan struct{}), make(chan error, 1)
	tool, err := NewResultTool(json.RawMessage(testResultSchema), func(ctx context.Context, _ json.RawMessage) error {
		close(entered)
		<-ctx.Done()
		canceled <- context.Cause(ctx)
		return context.Cause(ctx)
	})
	if err != nil {
		t.Fatal(err)
	}
	tool.validationTimeout = 3 * time.Second
	server := httptest.NewServer(tool.Handler())
	defer server.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: server.URL}, &mcp.ClientSessionOptions{ProtocolVersion: "2026-07-28"})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	completed := make(chan error, 1)
	go func() {
		_, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "submit_result", Arguments: map[string]any{"outcome": "ready", "summary": "actual evidence"}})
		completed <- err
	}()
	select {
	case <-entered:
	case err := <-completed:
		t.Fatalf("MCP call returned before validator started: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("validator never started")
	}
	waitCtx, stopWait := context.WithTimeout(t.Context(), 30*time.Millisecond)
	if err := tool.Drain(waitCtx); !errors.Is(err, context.DeadlineExceeded) {
		stopWait()
		t.Fatalf("drain should wait only within owner deadline: %v", err)
	}
	stopWait()
	cancel()
	select {
	case err := <-canceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("provider disconnect did not cancel validator: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("client disconnect did not propagate to callback")
	}
	select {
	case <-completed:
	case <-time.After(time.Second):
		t.Fatal("HTTP request didn't finish")
	}
	drainCtx, stopDrain := context.WithTimeout(t.Context(), time.Second)
	defer stopDrain()
	if err := tool.Drain(drainCtx); err != nil {
		t.Fatal(err)
	}
	if _, ok := tool.Accepted(); ok || !tool.Exhausted() || !errors.Is(tool.LastFailure(), context.Canceled) || tool.Attempts() != 1 {
		t.Fatalf("disconnect lost terminal cause: accepted=%v exhausted=%v attempts=%d err=%v", ok, tool.Exhausted(), tool.Attempts(), tool.LastFailure())
	}
}

func TestResultToolSealBeforeSDKHandlerDispatched(t *testing.T) {
	tool, err := NewResultTool(json.RawMessage(testResultSchema), func(context.Context, json.RawMessage) error {
		t.Error("sealed request reached business validation")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	entered, release, completed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	h := tool.ObserveRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(`{"outcome":"ready","summary":"evidence"}`)}}
		result, err := tool.submit(r.Context(), req)
		if err != nil || !result.IsError {
			t.Error("late handler accepted")
		}
	}))
	go func() {
		defer close(completed)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"submit_result","arguments":{"outcome":"failed"}}}`)))
	}()
	<-entered
	if !tool.HasSubmission() || !tool.SawFailedOutcome() || tool.Attempts() != 0 {
		t.Error("ingress not observed before SDK handler")
	}
	if err := tool.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	tool.Seal()
	if !errors.Is(tool.LastFailure(), ErrResultValidationInterrupted) || !tool.Exhausted() {
		t.Fatal("interrupted admission did not block fallback")
	}
	close(release)
	<-completed
	if _, ok := tool.Accepted(); ok || tool.Attempts() != 0 {
		t.Fatal("late handler mutated sealed state")
	}
}

func TestResultToolSealKeepsAcceptedAndRejectsLateIngress(t *testing.T) {
	tool, err := NewResultTool(json.RawMessage(testResultSchema), func(context.Context, json.RawMessage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	h := tool.Handler()
	discovery := httptest.NewRecorder()
	h.ServeHTTP(discovery, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)))
	if tool.HasSubmission() {
		t.Fatal("discovery marked as submission")
	}
	req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(`{"outcome":"ready","summary":"evidence"}`)}}
	if result, err := tool.submit(t.Context(), req); err != nil || result.IsError {
		t.Fatal("direct valid result rejected")
	}
	tool.Seal()
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"submit_result","arguments":{"outcome":"failed"}}}`)))
	if recorder.Code != http.StatusConflict || tool.SawFailedOutcome() || tool.Attempts() != 1 {
		t.Fatal("late ingress modified sealed state")
	}
	if _, ok := tool.Accepted(); !ok || tool.LastFailure() != nil {
		t.Fatal("seal altered accepted receipt")
	}
}

func TestResultToolSealDuringActiveValidatorDiscardsSuccess(t *testing.T) {
	entered, release, completed := make(chan struct{}), make(chan struct{}), make(chan *mcp.CallToolResult, 1)
	tool, err := NewResultTool(json.RawMessage(testResultSchema), func(context.Context, json.RawMessage) error { close(entered); <-release; return nil })
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		r, _ := tool.submit(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(`{"outcome":"ready","summary":"evidence"}`)}})
		completed <- r
	}()
	<-entered
	tool.Seal()
	if !errors.Is(tool.LastFailure(), ErrResultValidationInterrupted) {
		t.Error("seal interrupted active validation without diagnostic")
	}
	close(release)
	if r := <-completed; r == nil || !r.IsError {
		t.Error("late success accepted")
	}
	if _, ok := tool.Accepted(); ok {
		t.Error("late result staged")
	}
}

func TestResultToolSealDistinguishesLegacyCompletedErrorAndUnprocessedCorrection(t *testing.T) {
	for _, tc := range []struct {
		name           string
		first, delayed bool
	}{
		{"legacy", false, false}, {"completed-format-rejection", true, false}, {"unprocessed-correction", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool, err := NewResultTool(json.RawMessage(testResultSchema), func(context.Context, json.RawMessage) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			if tc.first {
				server := httptest.NewServer(tool.Handler())
				out := callResult(t, server.URL, `{"outcome":"ready","summary":false}`)
				server.Close()
				if !out.Result.IsError || !errors.Is(tool.LastFailure(), ErrResultSchema) {
					t.Fatal("missing completed format failure")
				}
			}
			if tc.delayed {
				// SDK may close before dispatching a received correction; its HTTP
				// handler has returned without ever entering the tool callback.
				h := tool.ObserveRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
				h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"submit_result","arguments":{"outcome":"ready","summary":"new evidence"}}}`)))
			}
			tool.Seal()
			if tool.HasSubmission() != tc.first {
				t.Fatal("wrong legacy fallback eligibility")
			}
			if errors.Is(tool.LastFailure(), ErrResultValidationInterrupted) != tc.delayed || errors.Is(tool.LastFailure(), ErrResultSchema) != tc.first {
				t.Fatalf("wrong sealed error classification: %v", tool.LastFailure())
			}
		})
	}
}

func TestResultToolSealObservesLegacyBatchBeforeSDK(t *testing.T) {
	tool, err := NewResultTool(json.RawMessage(testResultSchema), func(context.Context, json.RawMessage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	// Two result calls and unrelated discovery. Only the first result callback
	// completes; the second has arrived in the same batch but is undispatched.
	batch := `[{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}},{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"submit_result","arguments":{"outcome":"ready","summary":false}}},{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"submit_result","arguments":{"outcome":"failed"}}}]`
	var dispatched atomic.Int32
	h := tool.ObserveRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dispatched.Add(1)
		result, err := tool.submit(r.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(`{"outcome":"ready","summary":false}`)}})
		if err != nil || !result.IsError {
			t.Error("invalid receipt unexpectedly accepted")
		}
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(batch)))
	if !tool.HasSubmission() || !tool.SawFailedOutcome() || tool.Attempts() != 1 {
		t.Fatal("batch ingress did not track all results")
	}
	tool.Seal()
	if !errors.Is(tool.LastFailure(), ErrResultValidationInterrupted) {
		t.Fatal("second undispatched batch receipt not detected")
	}
	response := httptest.NewRecorder()
	h.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(batch)))
	if response.Code != http.StatusConflict || dispatched.Load() != 1 || tool.Attempts() != 1 {
		t.Fatal("sealed batch dispatch escaped gate")
	}
}

func TestCompatibleResultToolExactIntegerAndFailedIngress(t *testing.T) {
	modern := json.RawMessage(`{"type":"object","properties":{"result":{"type":"object","properties":{"outcome":{"type":"string"},"ids":{"type":"array","items":{"type":"integer"},"uniqueItems":true}},"required":["outcome","ids"],"additionalProperties":false}},"required":["result"],"additionalProperties":false}`)
	legacy := json.RawMessage(`{"type":"object","properties":{"version":{"type":"integer","enum":[2]},"outcome":{"type":"string"},"ids":{"type":"array","items":{"type":"integer"},"uniqueItems":true}},"required":["version","outcome","ids"],"additionalProperties":false}`)
	for _, version := range []string{"modern", "legacy"} {
		t.Run(version, func(t *testing.T) {
			tool, err := NewCompatibleResultTool(modern, legacy, func(context.Context, json.RawMessage) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(tool.Handler())
			defer server.Close()
			makeRaw := func(ids string) string {
				if version == "legacy" {
					return `{"version":2,"outcome":"failed","ids":` + ids + "}"
				}
				return `{"result":{"outcome":"failed","ids":` + ids + "}}"
			}
			out := callResult(t, server.URL, makeRaw("[1e400]"))
			if !out.Result.IsError || !tool.SawFailedOutcome() {
				t.Error("schema overflow lost failed detection")
			}
			out = callResult(t, server.URL, makeRaw("[9007199254740993,9007199254740993]"))
			if !out.Result.IsError {
				t.Fatal("duplicate large integer accepted")
			}
			out = callResult(t, server.URL, makeRaw("[9007199254740992,9007199254740993]"))
			if out.Result.IsError {
				t.Errorf("distinct large integers falsely rejected: %+v", out.Result)
			}
		})
	}
}

func TestDecodeReceiptShapeBoundsUntrustedPaths(t *testing.T) {
	deep := `{"result":{"outcome":"failed","unknown":` + strings.Repeat("[", 1000) + "0" + strings.Repeat("]", 1000) + "}}"
	long := `{"result":{"outcome":"failed","unknown":{` + `"` + strings.Repeat("a", 128<<10) + `":` + strings.Repeat("[", 1000) + "0" + strings.Repeat("]", 1000) + "}}}"
	for _, tc := range []struct{ name, raw, want string }{
		{"depth", deep, "nesting exceeds 32"},
		{"path", long, "field path exceeds 512"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started := time.Now()
			if !ReceiptObservedFailedOutcome(json.RawMessage(tc.raw)) {
				t.Fatal("valid explicit failure not observed")
			}
			if _, err := DecodeReceiptShape([]byte(tc.raw)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected bounded rejection: %v", err)
			}
			if time.Since(started) > time.Second {
				t.Fatal("bounded rejection took over one second")
			}
		})
	}
}

func TestResultToolCheckpointCorrectionsAreIndexedAndRedacted(t *testing.T) {
	checked := 0
	tool, err := NewCompatibleResultTool(StructuredReceiptSchema(false), LegacyStructuredReceiptSchema(false), func(_ context.Context, raw json.RawMessage) error {
		checked++
		_, err := ParseStructuredReceipt(raw, false)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(tool.Handler())
	defer server.Close()
	raw := `{"summary":"actual development result","solution":"","evidence":"actual observed test","risks":"","preview":"","screenshots":null,"tests":[{"id":"dev-113","revision":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","environment":"mac arm64","command":"pnpm test --token SECRET_VALUE","scope":"preview","start":100,"end":101,"state":"passed","exit":"0","intent":"normal","evidence":"observed exit zero"}],"result":{"outcome":"reported","task_items":[{"text":"fix","done":true}],"replies":null,"delivery_scope":{"kind":"full","unverified":null,"follow_up_of":null,"regression_of":null,"verifies":null},"decision_replies":null,"runtime_screenshot_deferral":null}}`
	got := callResult(t, server.URL, raw)
	feedback := got.Result.Content[0].Text
	for _, field := range []string{"environment", "command", "evidence"} {
		if !got.Result.IsError || !strings.Contains(feedback, "tests[0]."+field) {
			t.Fatalf("lost field %s: %s", field, feedback)
		}
	}
	if strings.Contains(feedback, "SECRET_VALUE") || checked != 0 {
		t.Fatalf("raw command leaked or callback incorrectly invoked: %s", feedback)
	}
	fixed := strings.NewReplacer("mac arm64", "mac-arm64", "pnpm test --token SECRET_VALUE", "pnpm-test", "observed exit zero", "exit-zero").Replace(raw)
	if got = callResult(t, server.URL, fixed); got.Result.IsError || checked != 1 || tool.Attempts() != 2 {
		t.Fatalf("single corrected receipt must succeed: %+v checked=%d", got, checked)
	}
}

func TestResultToolLastRejectedIsBoundedAndNeverAccepted(t *testing.T) {
	tool, err := NewResultTool(json.RawMessage(testResultSchema), func(context.Context, json.RawMessage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(tool.Handler())
	defer server.Close()
	raw := `{"outcome":"ready","summary":false}`
	if !callResult(t, server.URL, raw).Result.IsError {
		t.Fatal("malformed receipt accepted")
	}
	first := tool.LastRejected()
	if string(first) != raw {
		t.Fatalf("wrong diagnostic receipt: %s", first)
	}
	first[0] = 0
	if string(tool.LastRejected()) != raw {
		t.Fatal("diagnostic raw not isolated")
	}
	if _, ok := tool.Accepted(); ok {
		t.Fatal("diagnostic promoted to accepted")
	}
	// Oversized observations are rejected and never retained in this slot.
	oversize := `{"outcome":"ready","summary":"` + strings.Repeat("a", ReceiptObservationLimit) + `"}`
	_, err = tool.submit(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "submit_result", Arguments: json.RawMessage(oversize)}})
	if err != nil || len(tool.LastRejected()) != 0 {
		t.Fatalf("oversized diagnostic retained: %v", err)
	}
}

func TestResultToolIgnoresOnlyMatchingBoundCard(t *testing.T) {
	tool, err := NewResultTool(json.RawMessage(testResultSchema), func(_ context.Context, raw json.RawMessage) error {
		if bytes.Contains(raw, []byte(`"card_id"`)) {
			t.Fatal("untrusted routing field forwarded")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	tool.BindCard(123)
	server := httptest.NewServer(tool.Handler())
	defer server.Close()
	if out := callResult(t, server.URL, `{"card_id":124,"outcome":"ready","summary":"actual"}`); !out.Result.IsError {
		t.Fatal("foreign card accepted")
	}
	if out := callResult(t, server.URL, `{"card_id":123,"other":true,"outcome":"ready","summary":"actual"}`); !out.Result.IsError {
		t.Fatal("arbitrary extra property accepted")
	}
	if out := callResult(t, server.URL, `{"card_id":123,"outcome":"ready","summary":"actual"}`); out.Result.IsError {
		t.Fatalf("matching redundant card rejected: %+v", out)
	}
	got, ok := tool.Accepted()
	if !ok || bytes.Contains(got, []byte(`"card_id"`)) {
		t.Fatalf("unexpected staged receipt: %s", got)
	}
}
