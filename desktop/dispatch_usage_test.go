package desktop

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func usageWant(t *testing.T, got *int64, want int64) {
	t.Helper()
	if got == nil || *got != want {
		t.Fatalf("usage = %v; want %d", got, want)
	}
}

func usageFeed(t *testing.T, c *dispatchUsageCollector, lines ...string) {
	t.Helper()
	for _, line := range lines {
		text := line + "\n"
		// arbitrary output chunk boundaries, including split JSON numbers
		for len(text) > 0 {
			n := min(len(text), 7)
			got, err := c.Write([]byte(text[:n]))
			if err != nil || got != n {
				t.Fatalf("Write=%d,%v", got, err)
			}
			text = text[n:]
		}
	}
}

func TestDispatchUsageCodexCompleted(t *testing.T) {
	var updates []dispatchUsage
	c := newDispatchUsageCollector("codex", func(v dispatchUsage) { updates = append(updates, v) })
	turn := `{"type":"turn.completed","usage":{"input_tokens":100,"cached_input_tokens":60,"cache_write_input_tokens":10,"output_tokens":20,"reasoning_output_tokens":7}}`
	usageFeed(t, c,
		`{"type":"turn.started"}`,
		`{"type":"item.started","item":{"type":"command_execution","id":"one","command":"secret"}}`,
		`{"type":"item.updated","item":{"type":"command_execution","id":"one","aggregated_output":"secret"}}`,
		`{"type":"item.completed","item":{"type":"command_execution","id":"one"}}`,
		`{"type":"item.completed","item":{"type":"mcp_tool_call","id":"two"}}`,
		`{"type":"item.started","item":{"type":"web_search","id":"three"}}`,
		`{"type":"item.completed","item":{"type":"reasoning","id":"four"}}`,
		turn, turn)
	v := c.Finish()
	usageWant(t, v.InputTokens, 100)
	usageWant(t, v.OutputTokens, 20)
	usageWant(t, v.CacheReadTokens, 60)
	usageWant(t, v.CacheWriteTokens, 10)
	usageWant(t, v.ReasoningTokens, 7)
	usageWant(t, v.ToolCalls, 3)
	usageWant(t, v.CommandCalls, 1)
	usageWant(t, v.MCPCalls, 1)
	usageWant(t, v.OtherToolCalls, 1)
	if v.Source != "codex.turn_completed" || v.ToolInputBytes != nil || v.ToolOutputBytes != nil {
		t.Fatalf("unexpected usage: %#v", v)
	}
	if !reflect.DeepEqual(v, c.Finish()) || !reflect.DeepEqual(v, updates[len(updates)-1]) {
		t.Fatal("Finish not idempotent")
	}
	// A new exec invocation starts a new collector, even for resumed thread.
	d := newDispatchUsageCollector("codex", nil)
	usageFeed(t, d, `{"type":"turn.completed","usage":{"input_tokens":2,"output_tokens":0}}`)
	w := d.Finish()
	usageWant(t, w.InputTokens, 2)
	usageWant(t, w.OutputTokens, 0)
	if w.CacheReadTokens != nil || w.CacheWriteTokens != nil || w.ReasoningTokens != nil {
		t.Fatal("missing fields were invented")
	}
}

func TestDispatchUsageClaudeResultAndCrashFallback(t *testing.T) {
	c := newDispatchUsageCollector("claude", nil)
	assistant := `{"type":"assistant","parent_tool_use_id":null,"message":{"id":"msg-a","usage":{"input_tokens":10,"output_tokens":1,"cache_creation_input_tokens":20,"cache_read_input_tokens":30},"content":[{"type":"tool_use","id":"cmd","name":"Bash","input":{"command":"secret"}},{"type":"tool_use","id":"mcp","name":"mcp__slate__get_card"}]}}`
	usageFeed(t, c, assistant, assistant,
		`{"type":"assistant","parent_tool_use_id":"child","message":{"id":"sub","usage":{"input_tokens":9999,"output_tokens":9999,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}}}`,
		`{"type":"assistant","message":{"id":"msg-b","usage":{"input_tokens":5,"output_tokens":1,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}}}`)
	partial := c.Snapshot()
	usageWant(t, partial.InputTokens, 65)
	usageWant(t, partial.CacheReadTokens, 30)
	usageWant(t, partial.CacheWriteTokens, 20)
	if partial.OutputTokens != nil || partial.ReasoningTokens != nil {
		t.Fatal("placeholder output must not be counted")
	}
	if partial.Source != "claude.assistant_observed" {
		t.Fatalf("source = %s", partial.Source)
	}
	result := `{"type":"result","subtype":"success","num_turns":2,"usage":{"input_tokens":15,"output_tokens":40,"cache_creation_input_tokens":20,"cache_read_input_tokens":30,"output_tokens_details":{"thinking_tokens":12}},"modelUsage":{"old-session":{"inputTokens":500000,"outputTokens":500000}}}`
	usageFeed(t, c, result, result, `{"type":"result","num_turns":0,"usage":{"input_tokens":0,"output_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}}`)
	v := c.Finish()
	usageWant(t, v.InputTokens, 65)
	usageWant(t, v.OutputTokens, 40)
	usageWant(t, v.ReasoningTokens, 12)
	usageWant(t, v.ToolCalls, 2)
	usageWant(t, v.MCPCalls, 1)
	usageWant(t, v.CommandCalls, 1)
	if v.Source != "claude.result_top_level" {
		t.Fatalf("source = %s", v.Source)
	}
	// no final result => retain only exact observed input/cache; no placeholder
	crash := newDispatchUsageCollector("claude", nil)
	usageFeed(t, crash, assistant)
	w := crash.Finish()
	usageWant(t, w.InputTokens, 60)
	if w.OutputTokens != nil {
		t.Fatal("crashed output must be unknown")
	}
}

func TestDispatchUsagePiFinalReplacesMessageEnd(t *testing.T) {
	c := newDispatchUsageCollector("on-my-pi", nil, "get_card")
	first := `{"role":"assistant","timestamp":1,"content":[{"type":"text","text":"same"}],"usage":{"input":10,"output":4,"cacheRead":11,"cacheWrite":2,"totalTokens":27}}`
	second := `{"role":"assistant","timestamp":2,"usage":{"input":3,"output":2,"cacheRead":7,"cacheWrite":0,"totalTokens":12}}`
	usageFeed(t, c, `{"type":"agent_start"}`, fmt.Sprintf(`{"type":"message_end","message":%s}`, first), fmt.Sprintf(`{"type":"message_end","message":%s}`, first),
		`{"type":"tool_execution_start","toolCallId":"x","toolName":"get_card"}`, `{"type":"tool_execution_end","toolCallId":"x","toolName":"get_card","result":{"content":"secret"}}`,
		`{"type":"tool_execution_start","toolCallId":"b","toolName":"bash"}`)
	usageWant(t, c.Snapshot().InputTokens, 23)
	final := fmt.Sprintf(`{"type":"agent_end","messages":[%s,{"role":"user","content":"ignore"},%s]}`, first, second)
	usageFeed(t, c, final, final)
	v := c.Snapshot()
	usageWant(t, v.InputTokens, 33)
	usageWant(t, v.OutputTokens, 6)
	usageWant(t, v.CacheReadTokens, 18)
	usageWant(t, v.CacheWriteTokens, 2)
	usageWant(t, v.ToolCalls, 2)
	usageWant(t, v.MCPCalls, 1)
	usageWant(t, v.CommandCalls, 1)
	if v.ReasoningTokens != nil || v.Source != "pi.agent_end" {
		t.Fatalf("unexpected Pi usage: %#v", v)
	}
	// Another agent loop in the same invocation is not a duplicate.
	usageFeed(t, c, `{"type":"agent_start"}`, fmt.Sprintf(`{"type":"message_end","message":%s}`, second))
	usageWant(t, c.Finish().InputTokens, 43)
}

func TestDispatchUsageUnknownMalformedAndBounds(t *testing.T) {
	c := newDispatchUsageCollector("codex", nil)
	usageFeed(t, c, `{"type":"turn.completed","usage":{"input_tokens":-1,"output_tokens":0.5,"cached_input_tokens":"123","cache_write_input_tokens":null,"reasoning_output_tokens":1000000000001}}`)
	v := c.Finish()
	if usageHasTokens(v) || v.Source != "unknown" {
		t.Fatalf("invalid values accepted: %#v", v)
	}
	// Over-limit line is dropped, and a valid no-newline final event survives.
	c = newDispatchUsageCollector("codex", nil)
	large := strings.Repeat("x", usageLineLimit+1)
	_, _ = c.Write([]byte(large))
	if len(c.pending) > usageLineLimit {
		t.Fatalf("buffer=%d", len(c.pending))
	}
	_, _ = c.Write([]byte("\n" + `{"type":"turn.completed","usage":{"input_tokens":9,"output_tokens":0}}`))
	usageWant(t, c.Finish().InputTokens, 9)
	c = newDispatchUsageCollector("future-host", nil)
	usageFeed(t, c, `{"type":"turn.completed","usage":{"input_tokens":9,"output_tokens":0}}`)
	if v := c.Finish(); usageHasTokens(v) || v.ToolCalls != nil {
		t.Fatal("unsupported host should be unknown")
	}
}

func TestDispatchUsageObservedToolSerializedBytes(t *testing.T) {
	t.Run("codex", func(t *testing.T) {
		c := newDispatchUsageCollector("codex", nil)
		usageFeed(t, c, `{"type":"item.started","item":{"type":"command_execution","id":"x","command":"echo 中文"}}`)
		usageWant(t, c.Snapshot().ToolInputBytes, int64(len("echo 中文")))
		if c.Snapshot().ToolOutputBytes != nil {
			t.Fatal("missing output must remain unknown")
		}
		usageFeed(t, c,
			`{"type":"item.updated","item":{"type":"command_execution","id":"x","aggregated_output":"12345"}}`,
			`{"type":"item.completed","item":{"type":"command_execution","id":"x","command":"echo 中文","aggregated_output":"123"}}`,
			`{"type":"item.started","item":{"type":"mcp_tool_call","id":"y","arguments":{"limit":2}}}`,
			`{"type":"item.completed","item":{"type":"mcp_tool_call","id":"y","arguments":{"limit":2},"result":{"content":[{"type":"text","text":"done"}]}}}`,
			`{"type":"item.completed","item":{"type":"mcp_tool_call","id":"y","arguments":{"limit":2},"result":{"content":[{"type":"text","text":"done"}]}}}`)
		v := c.Finish()
		usageWant(t, v.ToolCalls, 2)
		usageWant(t, v.ToolInputBytes, int64(len("echo 中文")+len(`{"limit":2}`)))
		usageWant(t, v.ToolOutputBytes, int64(5+len(`{"content":[{"type":"text","text":"done"}]}`)))
	})
	t.Run("claude", func(t *testing.T) {
		c := newDispatchUsageCollector("claude", nil)
		usageFeed(t, c, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"old","content":"historical"}]}}`,
			`{"type":"assistant","message":{"id":"a","content":[{"type":"tool_use","id":"x","name":"Bash","input":{"command":"echo hi"}}]}}`,
			`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"x","content":"中文"}]}}`,
			`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"x","content":"中文"}]}}`)
		v := c.Finish()
		usageWant(t, v.ToolCalls, 1)
		usageWant(t, v.ToolInputBytes, int64(len(`{"command":"echo hi"}`)))
		usageWant(t, v.ToolOutputBytes, int64(len("中文")))
	})
	t.Run("pi", func(t *testing.T) {
		c := newDispatchUsageCollector("pi", nil)
		usageFeed(t, c, `{"type":"tool_execution_start","toolCallId":"x","toolName":"bash","args":{"command":"whoami"}}`,
			`{"type":"tool_execution_update","toolCallId":"x","partialResult":{"content":[{"type":"text","text":"output"}]}}`,
			`{"type":"tool_execution_end","toolCallId":"x","toolName":"bash","result":{"content":[{"type":"text","text":"output"}]}}`)
		v := c.Finish()
		usageWant(t, v.ToolCalls, 1)
		usageWant(t, v.ToolInputBytes, int64(len(`{"command":"whoami"}`)))
		usageWant(t, v.ToolOutputBytes, int64(len(`{"content":[{"type":"text","text":"output"}]}`)))
	})
	t.Run("missing_field", func(t *testing.T) {
		c := newDispatchUsageCollector("codex", nil)
		usageFeed(t, c, `{"type":"item.completed","item":{"type":"command_execution","id":"x","command":"","aggregated_output":""}}`)
		usageWant(t, c.Snapshot().ToolInputBytes, 0)
		usageWant(t, c.Snapshot().ToolOutputBytes, 0)
		usageFeed(t, c, `{"type":"item.completed","item":{"type":"mcp_tool_call","id":"y","arguments":null}}`)
		v := c.Finish()
		if v.ToolInputBytes != nil || v.ToolOutputBytes != nil {
			t.Fatal("missing fields are not zero or a complete aggregate")
		}
	})
}

func TestDispatchUsageUncachedInputIsIndependent(t *testing.T) {
	claude := newDispatchUsageCollector("claude", nil)
	usageFeed(t, claude, `{"type":"result","usage":{"input_tokens":12,"output_tokens":4,"cache_read_input_tokens":3}}`)
	v := claude.Finish()
	usageWant(t, v.UncachedInputTokens, 12)
	if v.InputTokens != nil {
		t.Fatal("missing cache write means full input is unknown")
	}
	pi := newDispatchUsageCollector("pi", nil)
	usageFeed(t, pi,
		`{"type":"message_end","message":{"role":"assistant","timestamp":1,"usage":{"input":10,"output":2,"cacheRead":3,"cacheWrite":4}}}`,
		`{"type":"message_end","message":{"role":"assistant","timestamp":2,"usage":{"input":5,"output":1,"cacheRead":2,"cacheWrite":0}}}`)
	v = pi.Finish()
	usageWant(t, v.UncachedInputTokens, 15)
	usageWant(t, v.InputTokens, 24)
	codex := newDispatchUsageCollector("codex", nil)
	usageFeed(t, codex, `{"type":"turn.completed","usage":{"input_tokens":10,"cached_input_tokens":3,"output_tokens":2}}`)
	v = codex.Finish()
	usageWant(t, v.InputTokens, 10)
	if v.UncachedInputTokens != nil {
		t.Fatal("Codex uncached input not explicitly reported")
	}
}

func TestUsageOversizeCannotClaimNoTools(t *testing.T) {
	c := newDispatchUsageCollector("codex", nil)
	_, _ = c.Write([]byte("{\"type\":\"item.completed\",\"item\":{\"type\":\"command_execution\",\"aggregated_output\":\"" + strings.Repeat("x", usageLineLimit) + "\"}}\n"))
	_, _ = c.Write([]byte("{\"type\":\"turn.completed\",\"usage\":{\"input_tokens\":10,\"output_tokens\":1}}\n"))
	got := c.Finish()
	if got.InputTokens == nil || *got.InputTokens != 10 || got.ToolCalls != nil || got.MCPCalls != nil {
		t.Fatalf("oversized line must not claim exact tool count: %+v", got)
	}
}

func TestCodexUsageCountsFileChangesAndGenericToolsOnce(t *testing.T) {
	c := newDispatchUsageCollector("codex", nil)
	usageFeed(t, c,
		`{"type":"item.started","item":{"type":"file_change","id":"patch","changes":[{"path":"src/file","kind":"update"}]}}`,
		`{"type":"item.completed","item":{"type":"file_change","id":"patch","changes":[{"path":"src/file","kind":"update"}]}}`,
		`{"type":"item.started","item":{"type":"tool_call","id":"file-read","tool":"read_file"}}`,
		`{"type":"item.completed","item":{"type":"tool_call","id":"file-read","tool":"read_file"}}`,
		`{"type":"item.started","item":{"type":"tool_call","id":"exec","tool":"exec_command"}}`,
		`{"type":"item.completed","item":{"type":"tool_call","id":"exec","tool":"exec_command"}}`,
		`{"type":"item.completed","item":{"type":"tool_call","id":"mcp","tool":"mcp__slate__get_card"}}`,
		`{"type":"item.completed","item":{"type":"function_call_output","id":"output","call_id":"file-read","output":"contents"}}`,
		`{"type":"turn.completed","usage":{"input_tokens":10,"output_tokens":4}}`)
	got := c.Finish()
	usageWant(t, got.ToolCalls, 4)
	usageWant(t, got.CommandCalls, 1)
	usageWant(t, got.MCPCalls, 1)
	usageWant(t, got.OtherToolCalls, 2)
	if got.ToolInputBytes != nil || got.ToolOutputBytes != nil {
		t.Fatal("file change/MCP incomplete parameters are unknown")
	}
}

func TestDispatchUsagePiIncompletePreviousLoopNotPromoted(t *testing.T) {
	c := newDispatchUsageCollector("pi", nil)
	first := `{"role":"assistant","timestamp":1,"usage":{"input":100,"output":4,"cacheRead":0,"cacheWrite":0}}`
	second := `{"role":"assistant","timestamp":2,"usage":{"input":3,"output":2,"cacheRead":7,"cacheWrite":0}}`
	usageFeed(t, c, `{"type":"agent_start"}`, fmt.Sprintf(`{"type":"message_end","message":%s}`, first), `{"type":"agent_start"}`, fmt.Sprintf(`{"type":"agent_end","messages":[%s]}`, second))
	v := c.Finish()
	usageWant(t, v.InputTokens, 110)
	if v.Source != "pi.partial_observed" {
		t.Fatalf("provisional earlier loop was promoted to final: %+v", v)
	}
}
