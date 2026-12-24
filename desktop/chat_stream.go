package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// Lines carry assistant text, typed activity or the final turn result/error.
// Keep JSON protocol metadata, reasoning and echoed user input out of the UI.
func (b *chatBridge) streamTurn(w http.ResponseWriter, r *http.Request, input chatTurn) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	w.Header().Set("Content-Type", "application/x-ndjson")
	enc := json.NewEncoder(w)
	ctl := http.NewResponseController(w)
	send := func(text any) {
		if ctx.Err() == nil && (enc.Encode(text) != nil || ctl.Flush() != nil) {
			cancel()
		}
	}
	input.emit = func(text string) { send(text) }
	input.activity = func(event chatMessage) { send(event) }
	result, err := b.run(ctx, input)
	if ctx.Err() != nil {
		return
	}
	if err == nil {
		_ = enc.Encode(result)
		return
	}
	if failure, ok := errors.AsType[*chatFailure](err); ok {
		_ = enc.Encode(failure)
		return
	}
	_ = enc.Encode(chatFailure{Detail: err.Error()})
}

type chatStream struct {
	emit     func(string)
	activity func(chatMessage)
	pending  []byte
	discard  bool
	task     bool
	held     string
	hidden   bool
	partial  bool
	wrote    bool
}

func (s *chatStream) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		line, rest, done := bytes.Cut(p, []byte("\n"))
		if len(s.pending)+len(line) > 1<<20 {
			s.discard = true
		}
		if !s.discard {
			s.pending = append(s.pending, line...)
		}
		if !done {
			break
		}
		s.flush()
		p = rest
	}
	return n, nil
}

func (s *chatStream) flush() {
	var row map[string]any
	if !s.discard && json.Unmarshal(s.pending, &row) == nil {
		s.event(row)
	}
	s.pending = s.pending[:0]
	s.discard = false
}

// Hold only a possible split task fence, never show the private create-card payload.
func (s *chatStream) text(value string, delta bool) {
	if value == "" || s.hidden {
		return
	}
	if s.task {
		value = s.held + value
		s.held = ""
		const marker = "```slate-task"
		if before, _, ok := strings.Cut(value, marker); ok {
			value = before
			s.hidden = true
		} else if delta {
			for n := min(len(value), len(marker)-1); n > 0; n-- {
				if strings.HasSuffix(value, marker[:n]) {
					s.held = value[len(value)-n:]
					value = value[:len(value)-n]
					break
				}
			}
		}
	}
	if value == "" {
		return
	}
	if s.wrote && !s.partial {
		value = "\n" + value
	}
	s.emit(value)
	s.wrote = true
	s.partial = delta
}

func (s *chatStream) end(text string) {
	if !s.partial {
		s.text(text, false)
	}
	if s.held != "" {
		s.emit(s.held)
		s.held = ""
	}
	s.partial = false
}

func (s *chatStream) showActivity(role, text string) {
	if s.activity == nil {
		s.text(text, false)
		return
	}
	if !s.hidden && (text != "" || role == "thinking") {
		s.activity(chatMessage{Role: role, Text: text})
	}
}

func (s *chatStream) codexTool(item map[string]any, tool, text string) {
	if s.activity == nil {
		s.showActivity("tool", text)
		return
	}
	if s.hidden {
		return
	}
	msg := chatMessage{Role: "tool", Text: text, CallID: stringValue(item, "id"), Tool: tool}
	if value, ok := item["exit_code"].(float64); ok {
		code := int(value)
		msg.Exit = &code
	}
	if text != "" || msg.Exit != nil {
		s.activity(msg)
	}
}

func (s *chatStream) event(row map[string]any) {
	item := mapValue(row, "item")
	switch stringValue(row, "type") {
	case "item.agent_delta":
		s.text(stringValue(row, "delta"), true)
	case "item.started":
		if stringValue(item, "type") == "command_execution" {
			s.codexTool(item, "exec_command", stringValue(item, "command"))
		}
	case "item.completed":
		switch stringValue(item, "type") {
		case "reasoning":
			s.showActivity("thinking", "")
		case "agent_message":
			if stringValue(item, "phase") == "commentary" {
				s.showActivity("progress", stringValue(item, "text"))
			} else {
				s.end(stringValue(item, "text"))
			}
		case "command_execution":
			s.codexTool(item, "", stringValue(item, "aggregated_output"))
		case "mcp_tool_call":
			s.codexTool(item, "mcp__"+stringValue(item, "server")+"__"+stringValue(item, "tool"), chatText(mapValue(item, "result")["content"]))
		}
	case "stream_event": // Claude Code
		delta := mapValue(mapValue(row, "event"), "delta")
		if stringValue(delta, "type") == "text_delta" {
			s.text(stringValue(delta, "text"), true)
		}
	case "assistant":
		content := mapValue(row, "message")["content"]
		s.end(chatText(content))
		for _, part := range listValue(mapValue(row, "message"), "content") {
			block, _ := part.(map[string]any)
			if stringValue(block, "type") == "tool_use" {
				s.showActivity("tool", toolInputText(mapValue(block, "input")))
			}
		}
	case "user":
		for _, part := range listValue(mapValue(row, "message"), "content") {
			block, _ := part.(map[string]any)
			if stringValue(block, "type") == "tool_result" {
				s.showActivity("tool", chatText(block["content"]))
			}
		}
	case "message_update": // Pi and Oh My Pi
		event := mapValue(row, "assistantMessageEvent")
		if stringValue(event, "type") == "text_delta" {
			s.text(stringValue(event, "delta"), true)
		}
	case "message_end":
		msg := mapValue(row, "message")
		if stringValue(msg, "role") == "assistant" {
			s.end(chatText(msg["content"]))
		}
	case "tool_execution_start":
		s.showActivity("tool", toolInputText(mapValue(row, "args")))
	case "tool_execution_end":
		s.showActivity("tool", chatText(mapValue(row, "result")["content"]))
	}
}

// Echo the command or file being read without rendering the tool's argument object.
func toolInputText(input map[string]any) string {
	for _, key := range []string{"command", "cmd", "file_path", "path"} {
		if value := stringValue(input, key); value != "" {
			return value
		}
	}
	return ""
}
