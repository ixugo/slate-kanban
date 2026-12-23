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
