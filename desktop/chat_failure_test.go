package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const badEffort = `{"error":{"message":"Unsupported value: 'xhigh'. Supported values are: 'low', 'medium', and 'high'.","type":"invalid_request_error","param":"reasoning.effort","code":"unsupported_value"}}`

func TestChatFailureDetails(t *testing.T) {
	event := fmt.Sprintf(`{"type":"turn.failed","error":{"message":%q}}`, badEffort)
	msg, level := chatDiagnostic(event, "WARNING: unrelated")
	if level != "medium" || !strings.HasPrefix(msg, "Unsupported value:") {
		t.Fatal(msg, level)
	}
	if _, level = chatDiagnostic("{\"type\":\"item.started\"}\n"+event, ""); level != "" {
		t.Fatal("unsafe replay")
	}
	for _, tc := range []struct{ raw, stderr, want, hint string }{
		{`{"type":"turn.failed","error":{"message":"401 Unauthorized Bearer abcsecret"}}`, "warning", "401", "auth"},
		{`{"type":"error","message":"429 Too Many Requests"}`, "", "429", "quota"},
		{`{"is_error":true,"result":"connection failed https://example.com/abcsecret"}`, "", "connection", "network"},
		{"", "Error: unknown option token=abcsecret\nUsage: codex", "unknown option", "cli"},
	} {
		detail, retry := chatDiagnostic(tc.raw, tc.stderr)
		err := chatRunError(t.Context(), chatTurn{Profile: dispatchProfile{Host: "codex", Model: "test-model"}}, errors.New("exit status 1"), detail)
		failure, ok := errors.AsType[*chatFailure](err)
		if !ok || failure.Hint != tc.hint || !strings.Contains(failure.Detail, tc.want) || strings.Contains(failure.Detail, "abcsecret") || retry != "" {
			t.Fatal(err, retry)
		}
	}
}

// Opt in with an installed Codex binary. Only the loopback Responses fixture
// is used, with an isolated home, no API keys and no user conversation data.
func TestChatRealCodexRecovery(t *testing.T) {
	if os.Getenv("SLATE_TEST_CODEX") != "1" {
		t.Skip("requires Codex CLI")
	}
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	t.Setenv("HOME", home)
	for _, key := range []string{"CODEX_API_KEY", "OPENAI_API_KEY", "OPENAI_BASE_URL", "CODEX_THREAD_ID"} {
		t.Setenv(key, "")
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		var req struct{ Reasoning struct{ Effort string } }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		n := calls.Add(1)
		t.Logf("request %d, reasoning effort %q", n, req.Reasoning.Effort)
		if n == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(400)
			fmt.Fprint(w, badEffort)
			return
		}
		if n >= 2 && req.Reasoning.Effort != "medium" {
			t.Errorf("unexpected retry: %+v", req)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `event: response.created
data: {"type":"response.created","response":{"id":"resp_1"}}

event: response.output_item.done
data: {"type":"response.output_item.done","item":{"type":"message","role":"assistant","id":"msg_1","content":[{"type":"output_text","text":"local test ok"}]}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_1","usage":{"input_tokens":10,"output_tokens":4,"total_tokens":14}}}

`)
	}))
	defer srv.Close()
	cfg := fmt.Sprintf(`model_provider="slate"
model_reasoning_effort="xhigh"
[model_providers.slate]
name="slate"
base_url="%s/v1"
wire_api="responses"
request_max_retries=0
stream_max_retries=0
`, srv.URL)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	b := newChatBridge(t.Context(), home, nil)
	turn := chatTurn{Prompt: "Hello", Profile: dispatchProfile{Host: "codex", Model: "gpt-5.4"}}
	var streamed strings.Builder
	turn.emit = func(text string) { streamed.WriteString(text) }
	first, err := b.run(t.Context(), turn)
	if err != nil || streamed.String() != "local test ok" || first.RecoveredEffort != "medium" || first.Reply != "local test ok" || calls.Load() != 2 {
		t.Fatal(first, err, calls.Load(), streamed.String())
	}
	turn.SourceID = first.ID
	turn.Prompt = "Continue"
	next, err := b.run(t.Context(), turn)
	if err != nil || next.NativeID != first.NativeID || next.Reply != first.Reply || calls.Load() != 3 {
		t.Fatal(next, err, calls.Load())
	}
}

// Real Codex stdio transport and real scoped MCP server, with an isolated home
// and loopback Responses fixture. No model account or real task card involved.
func TestChatRealCodexAppServerScopedMCP(t *testing.T) {
	if os.Getenv("SLATE_TEST_CODEX") != "1" {
		t.Skip("requires Codex CLI")
	}
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	t.Setenv("HOME", home)
	for _, key := range []string{"CODEX_API_KEY", "OPENAI_API_KEY", "OPENAI_BASE_URL", "CODEX_THREAD_ID"} {
		t.Setenv(key, "")
	}
	var calls atomic.Int32
	var receipt atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		n := calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			toolFound := false
			var namespace string
			for _, v := range listValue(request, "tools") {
				tool, _ := v.(map[string]any)
				if tool["name"] == "mcp__slate__submit_task_batch" {
					toolFound = true
					break
				}
				if tool["type"] == "namespace" {
					for _, inner := range listValue(tool, "tools") {
						nested, _ := inner.(map[string]any)
						if nested["name"] == "submit_task_batch" {
							toolFound = true
							namespace = stringValue(tool, "name")
						}
					}
				}
			}
			if !toolFound {
				t.Error("scoped MCP tool missing from real Codex tools")
				return
			}
			item := map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": "mcp__slate__submit_task_batch", "arguments": `{"tasks":[]}`, "status": "completed"}
			if namespace != "" {
				item["namespace"] = namespace
				item["name"] = "submit_task_batch"
			}
			out, _ := json.Marshal(map[string]any{"type": "response.output_item.done", "item": item})
			fmt.Fprintf(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\"}}\n\nevent: response.output_item.done\ndata: %s\n\nevent: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"usage\":{\"input_tokens\":10,\"output_tokens\":4,\"total_tokens\":14}}}\n\n", out)
			return
		}
		for _, v := range listValue(request, "input") {
			item, _ := v.(map[string]any)
			if item["type"] == "function_call_output" && item["call_id"] == "call_1" && strings.Contains(stringValue(item, "output"), `{"staged":true}`) {
				receipt.Store(true)
			}
		}

		fmt.Fprint(w, `event: response.created
data: {"type":"response.created","response":{"id":"resp_2"}}

event: response.output_item.done
data: {"type":"response.output_item.done","item":{"type":"message","role":"assistant","id":"msg_1","content":[{"type":"output_text","text":"local staged discussion"}]}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_2","usage":{"input_tokens":10,"output_tokens":4,"total_tokens":14}}}

`)
	}))
	defer srv.Close()
	cfg := fmt.Sprintf(`model_provider="slate"
[model_providers.slate]
name="slate"
base_url="%s/v1"
wire_api="responses"
request_max_retries=0
stream_max_retries=0
`, srv.URL)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	core, _, board, _ := newDispatchTestBoard(t)
	b := newChatBridge(t.Context(), home, core)
	b.createTask = core.CreateCard
	got, err := b.run(t.Context(), chatTurn{Profile: dispatchProfile{Host: "codex", Model: "gpt-5.4"}, TaskBoardID: board.ID, Prompt: "Discussion only"})
	if err != nil || got.TaskError != "" || !receipt.Load() || calls.Load() != 2 || len(got.Tasks) != 0 {
		t.Fatalf("real app-server MCP receipt missing: %+v %v calls=%d receipt=%v", got, err, calls.Load(), receipt.Load())
	}
}
