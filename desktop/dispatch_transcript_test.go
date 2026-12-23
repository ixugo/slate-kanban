package desktop

import (
	"context"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestDesktopDispatchTranscriptStreamsThroughPrivateBridge 验证终端输出经私有桥接按任务所属看板和任务隔离。
func TestDesktopDispatchTranscriptStreamsThroughPrivateBridge(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable fixture is a POSIX shell script")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	// The formal CLI fixture must also answer model discovery when the shared
	// snapshot has expired; otherwise the catalog probe waits for "finish"
	// before the transcript has even started.
	resetDispatchCatalogCache()
	t.Cleanup(resetDispatchCatalogCache)
	t.Setenv("CODEX_HOME", filepath.Join(dir, "codex-home"))
	const host = `#!/bin/sh
if [ "$*" = "debug models --bundled" ]; then
  printf '{"models":[]}\n'
  exit 0
fi
printf 'live stdout'
printf 'live stderr' >&2
while [ ! -f finish ]; do sleep 0.01; done
while [ "$#" -gt 1 ]; do
  if [ "$1" = "--output-last-message" ]; then
    printf '{"outcome":"plan","summary":"Fixture","items":""}' > "$2"
    printf 'Fixture finished\n'
    exit 0
  fi
  shift
done
exit 1
`
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(host), 0o700); err != nil {
		t.Fatal(err)
	}
	const origin = "http://localhost:4321"
	d := &desktopDispatch{path: "/dispatch"}
	bridge := d.wrap(origin, http.NotFoundHandler())
	read := func(query, from string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, origin+d.path+"?"+query, nil)
		req.Header.Set("X-Slate-Desktop", "dispatch")
		req.Header.Set("Origin", from)
		res := httptest.NewRecorder()
		bridge.ServeHTTP(res, req)
		return res
	}
	view := func(query string) dispatchTranscriptView {
		t.Helper()
		res := read(query, origin)
		var data dispatchTranscriptView
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &data) != nil {
			t.Fatalf("transcript request failed: %d %s", res.Code, res.Body.String())
		}
		return data
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	run := &dispatchRun{host: localDispatchHost, transcripts: &d.transcripts}
	done := make(chan error, 1)
	go func() {
		reply, _, err := run.hostWithBackoff(ctx, dispatchJob{id: 34, boardID: 12, profile: testDispatchProfile("codex")}, dir, "test", true, dispatchSession{}, nil, "plan")
		if err == nil && (reply.Outcome != "plan" || reply.Summary != "Fixture") {
			err = errUnconfirmedRun
		}
		done <- err
	}()
	const key = "board_id=12&card_id=34"
	for {
		live := view(key)
		if strings.Contains(live.Text, "live stdout") && strings.Contains(live.Diagnostics, "live stderr") {
			if len(live.Runs) != 1 || live.Runs[0].State != "running" || live.Runs[0].Phase != "plan" || live.RunID == 0 {
				t.Fatalf("invalid live transcript: %+v", live)
			}
			break
		}
		select {
		case err := <-done:
			t.Fatalf("host exited before output was observed: %v", err)
		case <-ctx.Done():
			t.Fatal("timed out waiting for live output")
		case <-time.After(10 * time.Millisecond):
		}
	}
	for _, query := range []string{"board_id=13&card_id=34", "board_id=12&card_id=35"} {
		if other := view(query); len(other.Runs) != 0 || other.Text != "" || other.Diagnostics != "" {
			t.Fatalf("transcript leaked across cards: %+v", other)
		}
	}
	if res := read(key, "https://other.example"); res.Code != http.StatusForbidden {
		t.Fatalf("cross-origin response: %d", res.Code)
	}
	if err := os.WriteFile(filepath.Join(dir, "finish"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if finished := view(key); finished.Runs[0].State != "finished" || !strings.Contains(finished.Text, "Fixture") {
		t.Fatalf("invalid completed transcript: %+v", finished)
	}
}

func TestDispatchTranscriptBoundsAndKeepsConcurrentRun(t *testing.T) {
	var store dispatchTranscripts
	key := dispatchTranscriptKey{1, 2}
	active, stop := store.start(t.Context(), key, "development", dispatchProfile{Host: "codex"})
	writer := mirrorDispatchOutput(active, io.Discard)
	_, _ = io.WriteString(writer, strings.Repeat("a", dispatchTranscriptBytes)+"tail")
	first := store.view(key, 0)
	if len(first.Text) != dispatchTranscriptBytes || !strings.HasSuffix(first.Text, "tail") || !first.Runs[0].Truncated {
		t.Fatal("transcript did not preserve the bounded tail")
	}
	for range dispatchTranscriptRuns {
		_, finish := store.start(t.Context(), key, "review", dispatchProfile{Host: "pi"})
		finish(errUnconfirmedRun)
	}
	if got := store.view(key, first.RunID); got.RunID != first.RunID || got.Text != first.Text || len(got.Runs) != dispatchTranscriptRuns {
		t.Fatal("retention evicted a running entry or exceeded the run limit")
	}
	stop(context.Canceled)
	if got := store.view(key, first.RunID); got.Runs[len(got.Runs)-1].State != "canceled" || got.Runs[0].State != "failed" {
		t.Fatal("transcript did not record failed and canceled runs")
	}
}

func TestTerminalDisplaysAgentMessagesNotProtocol(t *testing.T) {
	var store dispatchTranscripts
	key := dispatchTranscriptKey{1, 2}
	ctx, done := store.start(t.Context(), key, "development", dispatchProfile{Host: "codex"})
	var raw strings.Builder
	out, flush := terminalDispatchOutput(ctx, &raw, false)
	for _, part := range []string{
		"{\"type\":\"thread.started\",\"thread_id\":\"abc\"}\n{\"type\":\"item.completed\",",
		"\"item\":{\"type\":\"agent_message\",\"text\":\"Working on tests\"}}\n",
		"{\"type\":\"item.completed\",\"item\":{\"type\":\"reasoning\",\"text\":\"private\"}}\n",
		"{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"{\\\"outcome\\\":\\\"ready\\\",\\\"summary\\\":\\\"Tests passed\\\",\\\"items\\\":\\\"- [x] Done\\\"}\"}}\n",
		"{\"type\":\"error\",\"message\":\"Reconnecting...\"}",
	} {
		_, _ = io.WriteString(out, part)
	}
	flush()
	stderr, flushErr := terminalDispatchOutput(ctx, io.Discard, true)
	_, _ = io.WriteString(stderr, "2026-12-08T03:04:19Z ERROR network: request timed out\n2026-12-08T03:04:20Z ERROR network: request timed out\n")
	flushErr()
	done(nil)
	view := store.view(key, 0)
	got := view.Text
	for _, want := range []string{"Working on tests", "Tests passed", "- [x] Done", "Reconnecting..."} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q from %q", want, got)
		}
	}
	if strings.Contains(got, "thread.started") || strings.Contains(got, "private") || strings.Contains(got, "\"outcome\"") || strings.Count(view.Diagnostics, "Error: network: request timed out") != 1 || !strings.Contains(raw.String(), "thread.started") {
		t.Fatalf("unexpected display or lost raw protocol: %q, raw=%q", got, raw.String())
	}
}

func TestTerminalDeltasBeforeFinalReceipt(t *testing.T) {
	for _, host := range []string{"pi", "claude"} {
		t.Run(host, func(t *testing.T) {
			var store dispatchTranscripts
			key := dispatchTranscriptKey{1, 2}
			ctx, finish := store.start(t.Context(), key, "plan", dispatchProfile{Host: host})
			out, flush := terminalDispatchOutput(ctx, io.Discard, false)
			send := func(v any) {
				b, err := json.Marshal(v)
				if err != nil {
					t.Fatal(err)
				}
				_, _ = out.Write(append(b, '\n'))
			}
			var receipt string
			for _, part := range []string{`{"outcome":"plan","summary":"正在`, `检查","items":""}`} {
				receipt += part
				if host == "pi" {
					send(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]string{"type": "text_delta", "delta": part}})
				} else {
					send(map[string]any{"type": "stream_event", "event": map[string]any{"delta": map[string]string{"type": "text_delta", "text": part}}})
				}
				if got := store.view(key, 0); got.Runs[0].State != "running" || !strings.HasPrefix(got.Text, "正在") {
					t.Fatalf("missing live summary: %+v", got)
				}
			}
			kind := "assistant"
			if host == "pi" {
				kind = "message_end"
			}
			send(map[string]any{"type": kind, "message": map[string]any{"role": "assistant", "content": []map[string]string{{"type": "text", "text": receipt}}}})
			if host == "claude" {
				send(map[string]string{"type": "result", "result": receipt})
			}
			if host == "pi" {
				send(map[string]string{"type": "agent_end", "padding": strings.Repeat("x", 1<<20)})
			}
			if flush() != receipt {
				t.Fatal("lost the last complete assistant message")
			}
			finish(nil)
			view := store.view(key, 0)
			if view.Text != "正在检查" || len(view.Messages) != 1 || view.Messages[0].Text != view.Text || view.Messages[0].Role != "assistant" {
				t.Fatalf("raw or duplicated receipt: %+v", view)
			}
		})
	}
}

// Both the card terminal and chat use typed messages. Cumulative tool results
// must keep one stable entry, while the raw receipt stays in the legacy log.
func TestTerminalStructuredChatTranscript(t *testing.T) {
	var store dispatchTranscripts
	key := dispatchTranscriptKey{1, 2}
	ctx, finish := store.start(t.Context(), key, "development", dispatchProfile{Host: "codex"})
	var raw strings.Builder
	out, flush := terminalDispatchOutput(ctx, &raw, false)
	for _, event := range []string{
		`{"type":"item.completed","item":{"type":"agent_message","phase":"commentary","text":"**Running checks**"}}`,
		`{"type":"item.completed","item":{"type":"reasoning","text":"private"}}`,
		`{"type":"item.started","item":{"id":"cmd1","type":"command_execution","command":"git status"}}`,
		`{"type":"item.updated","item":{"id":"cmd1","type":"command_execution","aggregated_output":"clean"}}`,
		`{"type":"item.completed","item":{"id":"cmd1","type":"command_execution","aggregated_output":"clean\nmore","exit_code":2}}`,
		`{"type":"error","message":"network error"}`,
		`{"type":"item.completed","item":{"type":"agent_message","text":"{\"outcome\":\"ready\",\"summary\":\"Done\",\"items\":\"- [x] Test\"}"}}`,
	} {
		_, _ = io.WriteString(out, event+"\n")
	}
	flush()
	finish(nil)
	view := store.view(key, 0)
	b, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Messages []chatMessage `json:"messages"`
	}
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	msgs := decoded.Messages
	if len(msgs) != 6 {
		t.Fatalf("expected progress, thinking marker, invocation/result, error and final: %+v", msgs)
	}
	if msgs[0].Role != "progress" || msgs[0].Text != "**Running checks**" || msgs[1].Role != "thinking" || msgs[1].Text != "" || msgs[2].Tool != "exec_command" || msgs[2].CallID != "cmd1" || msgs[2].Text != "git status" || msgs[3].CallID != "cmd1" || msgs[3].Text != "clean\nmore" || msgs[3].Exit == nil || *msgs[3].Exit != 2 || msgs[4].Role != "error" || msgs[5].Role != "assistant" || msgs[5].Text != "Done\n\n- [x] Test" {
		t.Fatalf("incorrect typed messages: %+v", msgs)
	}
	for i, m := range msgs {
		if m.Sequence == 0 || (i > 0 && msgs[i-1].Sequence >= m.Sequence) {
			t.Fatalf("unstable identity: %+v", msgs)
		}
	}
	if strings.Contains(string(b), "private") || strings.Contains(msgs[5].Text, "outcome") || !strings.Contains(raw.String(), "private") {
		t.Fatalf("protocol/privacy changed: %s", b)
	}
}

func TestTerminalStructuredToolEventsAndBoundedHistory(t *testing.T) {
	for _, host := range []string{"claude", "pi"} {
		t.Run(host, func(t *testing.T) {
			var store dispatchTranscripts
			key := dispatchTranscriptKey{1, 2}
			ctx, finish := store.start(t.Context(), key, "development", dispatchProfile{Host: host})
			out, flush := terminalDispatchOutput(ctx, io.Discard, false)
			start, update, end := "", "", ""
			if host == "claude" {
				start = `{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"private"},{"type":"tool_use","id":"one","name":"Bash","input":{"command":"pwd"}}]}}`
				end = `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"one","is_error":true,"content":"error output"}]}}`
			} else {
				start = `{"type":"tool_execution_start","toolCallId":"one","toolName":"bash","args":{"command":"pwd"}}`
				update = `{"type":"tool_execution_update","toolCallId":"one","partialResult":{"content":[{"type":"text","text":"error"}]}}`
				end = `{"type":"tool_execution_end","toolCallId":"one","isError":true,"result":{"content":[{"type":"text","text":"error output"}]}}`
			}
			_, _ = io.WriteString(out, start+"\n")
			if update != "" {
				_, _ = io.WriteString(out, update+"\n")
			}
			before := store.view(key, 0)
			_, _ = io.WriteString(out, end+"\n")
			flush()
			got := store.view(key, 0)
			last := got.Messages[len(got.Messages)-1]
			command := got.Messages[len(got.Messages)-2]
			if command.CallID != "one" || command.Text != "pwd" || last.CallID != "one" || last.Text != "error output" || !last.Failed || (host == "pi" && last.Sequence != before.Messages[len(before.Messages)-1].Sequence) {
				t.Fatalf("tool result not correlated or replaced: %+v", got.Messages)
			}
			entry := ctx.Value(dispatchTranscriptContextKey{}).(*dispatchTranscript)
			for range dispatchDisplayMessageLimit + 5 {
				entry.recordDisplay(chatMessage{Role: "thinking"}, "", false)
			}
			entry.recordDisplay(chatMessage{Role: "assistant", Text: strings.Repeat("x", dispatchTranscriptBytes) + "tail"}, "", false)
			finish(nil)
			bounded := store.view(key, 0)
			if len(bounded.Messages) > dispatchDisplayMessageLimit || !bounded.Runs[0].Truncated || !strings.HasSuffix(bounded.Messages[len(bounded.Messages)-1].Text, "tail") || len(bounded.Messages[len(bounded.Messages)-1].Text) > dispatchTranscriptBytes {
				t.Fatalf("typed history exceeded bound or lost tail")
			}
		})
	}
}
