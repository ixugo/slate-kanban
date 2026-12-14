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
