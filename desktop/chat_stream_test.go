package desktop

import (
	"strings"
	"testing"
	"time"
)

func TestChatStreamNativeOutput(t *testing.T) {
	for _, tc := range []struct{ name, events, want string }{
		{"codex", `{"type":"thread.started","thread_id":"test"}
{"type":"item.completed","item":{"type":"reasoning","text":"hidden"}}
{"type":"item.started","item":{"type":"command_execution","command":"pwd"}}
{"type":"item.completed","item":{"type":"command_execution","aggregated_output":"/project"}}
{"type":"item.completed","item":{"type":"agent_message","text":"中文\n  done"}}`, "pwd\n/project\n中文\n  done"},
		{"claude", `{"type":"stream_event","event":{"delta":{"type":"text_delta","text":"原"}}}
{"type":"stream_event","event":{"delta":{"type":"text_delta","text":"文"}}}
{"type":"assistant","message":{"content":[{"type":"text","text":"原文"},{"type":"tool_use","input":{"file_path":"README.md"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","content":"file contents"}]}}
{"type":"result","session_id":"abc","result":"原文","usage":{"input_tokens":42}}`, "原文\nREADME.md\nfile contents"},
		{"pi", `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"hello "}}
{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"中文"}}
{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"hello 中文"}]}}
{"type":"tool_execution_start","args":{"command":"go test"}}
{"type":"tool_execution_end","result":{"content":[{"type":"text","text":"test output"}]}}`, "hello 中文\ngo test\ntest output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output strings.Builder
			stream := chatStream{emit: func(text string) { output.WriteString(text) }}
			// Split even inside UTF-8 characters and flush a final unterminated record.
			for _, b := range []byte(tc.events) {
				_, _ = stream.Write([]byte{b})
			}
			stream.flush()
			if output.String() != tc.want {
				t.Fatalf("%q", output.String())
			}
			if tc.name == "claude" {
				id, text := chatReply("claude", []byte(tc.events))
				usage := chatReplyUsage("claude", []byte(tc.events))
				if id != "abc" || text != "原文" || usage == nil || usage.Used != 42 {
					t.Fatal(id, text, usage)
				}
			}
		})
	}
}

func TestChatStreamTaskFence(t *testing.T) {
	var output strings.Builder
	stream := chatStream{task: true, emit: func(text string) { output.WriteString(text) }}
	for _, part := range []string{"hello\n`", "``sl", "ate-task", "\nprivate payload"} {
		stream.text(part, true)
	}
	stream.end("hello\n```slate-task\nprivate payload")
	if output.String() != "hello\n" {
		t.Fatal(output.String())
	}
}

func TestNativeToolHistory(t *testing.T) {
	for host, line := range map[string]string{
		"codex":  `{"type":"response_item","payload":{"type":"function_call_output","output":"**result**"}}`,
		"claude": `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"**result**"}]}}`,
		"pi":     `{"type":"message","message":{"role":"toolResult","content":[{"type":"text","text":"**result**"}]}}`,
	} {
		r, err := parseNativeChat("history.jsonl", host, strings.NewReader(line), time.Now())
		if err != nil || len(r.Messages) != 1 || r.Messages[0].Role != "tool" || r.Messages[0].Text != "**result**" {
			t.Fatal(host, r.Messages, err)
		}
	}
}

func TestChatActivityOmitsPrivateReasoning(t *testing.T) {
	var events []chatMessage
	stream := chatStream{emit: func(s string) { t.Fatal(s) }, activity: func(m chatMessage) { events = append(events, m) }}
	stream.Write([]byte(`{"type":"item.completed","item":{"type":"reasoning","text":"private"}}
{"type":"item.completed","item":{"type":"agent_message","phase":"commentary","text":"Checking tests"}}
{"type":"item.completed","item":{"type":"command_execution","aggregated_output":"Script completed"}}
`))
	r, err := parseNativeChat("history.jsonl", "codex", strings.NewReader(`{"type":"response_item","payload":{"type":"reasoning","text":"private"}}
{"type":"response_item","payload":{"type":"message","phase":"commentary","role":"assistant","content":[{"type":"output_text","text":"Checking tests"}]}}
{"type":"response_item","payload":{"type":"function_call_output","output":"Script completed"}}`), time.Now())
	if err != nil || len(events) != 3 || len(r.Messages) != 3 {
		t.Fatal(err, events, r.Messages)
	}
	for i, want := range []chatMessage{{Role: "thinking"}, {Role: "progress", Text: "Checking tests"}, {Role: "tool", Text: "Script completed"}} {
		if events[i] != want || r.Messages[i] != want {
			t.Fatal(i, events, r.Messages)
		}
	}
}

func TestChatCommandCorrelation(t *testing.T) {
	const history = `{"type":"response_item","payload":{"type":"function_call","call_id":"a","name":"exec_command","arguments":"{\"cmd\":\"pwd\"}"}}
{"type":"response_item","payload":{"type":"function_call","call_id":"b","name":"mcp__slate__list_cards","arguments":"{}"}}
{"type":"response_item","payload":{"type":"function_call_output","call_id":"a","output":"example"}}`
	record, err := parseNativeChat("history.jsonl", "codex", strings.NewReader(history), time.Now())
	if err != nil || len(record.Messages) != 3 || record.Messages[0].Text != "pwd" || record.Messages[1].Tool != "mcp__slate__list_cards" || record.Messages[2].CallID != "a" {
		t.Fatal(record.Messages, err)
	}
	var events []chatMessage
	stream := chatStream{activity: func(m chatMessage) { events = append(events, m) }}
	stream.Write([]byte(`{"type":"item.started","item":{"type":"command_execution","id":"a","command":"pwd"}}
{"type":"item.completed","item":{"type":"command_execution","id":"a","exit_code":0,"aggregated_output":""}}
`))
	if len(events) != 2 || events[0].Tool != "exec_command" || events[0].CallID != "a" || events[1].CallID != "a" || events[1].Exit == nil || *events[1].Exit != 0 {
		t.Fatal(events)
	}
}
