package desktop

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// The existing bounded text/log path stays available to MCP and older clients.
// The desktop also retains the same typed messages used by the chat renderer.
type dispatchDisplayMessage struct {
	chatMessage
	key string
}

const dispatchDisplayMessageLimit = 512

func displayMessageSize(m chatMessage) int {
	return len(m.Text) + len(m.CallID) + len(m.Tool) + len(m.Role)
}

// Both cumulative tool results and streamed assistant text are kept as one
// stable row. Copies in snapshots are immutable; pruning never renumbers rows.
func (e *dispatchTranscript) recordDisplay(message chatMessage, key string, appendText bool) {
	e.store.mu.Lock()
	defer e.store.mu.Unlock()
	index := -1
	if key != "" {
		for i := len(e.messages) - 1; i >= 0; i-- {
			if e.messages[i].key == key {
				index = i
				break
			}
		}
	} else if appendText && len(e.messages) > 0 && e.messages[len(e.messages)-1].Role == message.Role {
		index = len(e.messages) - 1
	}
	if index >= 0 {
		old := e.messages[index].chatMessage
		e.messageBytes -= displayMessageSize(old)
		message.Sequence = old.Sequence
		if appendText {
			message.Text = old.Text + message.Text
		}
	} else {
		e.messageSequence++
		message.Sequence = e.messageSequence
		index = len(e.messages)
		e.messages = append(e.messages, dispatchDisplayMessage{})
	}
	// Preserve the same bounded tail policy as the old textual transcript.
	budget := dispatchTranscriptBytes - len(message.CallID) - len(message.Tool) - len(message.Role)
	if budget < 0 {
		budget = 0
	}
	if len(message.Text) > budget {
		message.Text = strings.Clone(message.Text[len(message.Text)-budget:])
		e.run.Truncated = true
	}
	message.Text = strings.ToValidUTF8(message.Text, "�")
	e.messages[index] = dispatchDisplayMessage{chatMessage: message, key: key}
	e.messageBytes += displayMessageSize(message)
	for len(e.messages) > dispatchDisplayMessageLimit || e.messageBytes > dispatchTranscriptBytes && len(e.messages) > 1 {
		e.messageBytes -= displayMessageSize(e.messages[0].chatMessage)
		e.messages[0] = dispatchDisplayMessage{}
		e.messages = e.messages[1:]
		e.run.Truncated = true
	}
	e.store.notify(e.key, false)
}

type terminalPresentation struct {
	entry        *dispatchTranscript
	stream       chatStream
	receiptIndex int
}

func newTerminalPresentation(entry *dispatchTranscript) *terminalPresentation {
	p := &terminalPresentation{entry: entry}
	p.stream.emit = func(text string) {
		p.entry.recordDisplay(chatMessage{Role: "assistant", Text: text}, "", p.stream.partial)
	}
	p.stream.activity = func(message chatMessage) {
		p.entry.recordDisplay(message, "", false)
	}
	return p
}

func (p *terminalPresentation) message(role, text, key string) {
	if text != "" || role == "thinking" {
		p.entry.recordDisplay(chatMessage{Role: role, Text: text}, key, false)
	}
}

func (p *terminalPresentation) receipt(text string, final bool) {
	key := "receipt:" + strconv.Itoa(p.receiptIndex)
	p.message("assistant", text, key)
	if final {
		p.receiptIndex++
	}
}

func boundedTerminalID(value string) string {
	if len(value) <= 512 {
		return value
	}
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func (p *terminalPresentation) tool(callID, tool, text string, exit *int, failed bool) {
	callID = boundedTerminalID(callID)
	tool = boundedTerminalID(tool)
	var key string
	if callID != "" {
		key = "tool:" + callID
		if tool != "" {
			key += ":start"
		} else {
			key += ":result"
		}
	}
	p.entry.recordDisplay(chatMessage{Role: "tool", CallID: callID, Tool: tool, Text: text, Exit: exit, Failed: failed}, key, false)
}

func terminalExit(row map[string]any) *int {
	if value, ok := row["exit_code"].(float64); ok {
		code := int(value)
		return &code
	}
	return nil
}

func (p *terminalPresentation) event(row map[string]any, legacy *dispatchTerminalOutput) {
	kind := stringValue(row, "type")
	item := mapValue(row, "item")
	id := stringValue(item, "id")
	switch kind {
	case "item.started", "item.updated", "item.completed":
		switch stringValue(item, "type") {
		case "reasoning":
			if kind == "item.completed" {
				p.message("thinking", "", "")
			}
			return
		case "agent_message":
			if kind == "item.started" {
				return
			}
			text := stringValue(item, "text")
			if kind == "item.completed" {
				text = terminalReceipt(text)
			} else {
				text = terminalPreview(text)
			}
			role := "assistant"
			if stringValue(item, "phase") == "commentary" {
				role = "progress"
			}
			key := ""
			if id != "" {
				key = "message:" + boundedTerminalID(id)
			}
			p.message(role, text, key)
			return
		case "command_execution":
			if command := stringValue(item, "command"); command != "" {
				p.tool(id, "exec_command", command, nil, false)
			}
			if kind != "item.started" {
				p.tool(id, "", stringValue(item, "aggregated_output"), terminalExit(item), false)
			}
			return
		case "mcp_tool_call":
			tool := "mcp__" + stringValue(item, "server") + "__" + stringValue(item, "tool")
			p.tool(id, tool, toolInputText(mapValue(item, "arguments")), nil, false)
			if kind == "item.completed" {
				p.tool(id, "", chatText(mapValue(item, "result")["content"]), nil, item["status"] == "failed")
			}
			return
		case "error":
			p.message("error", stringValue(item, "message"), "")
			return
		}
	case "stream_event", "message_update":
		delta := mapValue(mapValue(row, "event"), "delta")
		field := "text"
		if kind == "message_update" {
			delta = mapValue(row, "assistantMessageEvent")
			field = "delta"
		}
		if delta["type"] == "text_delta" {
			text := stringValue(delta, field)
			if legacy.receipt.Len() > 0 || (!legacy.stream.partial && strings.HasPrefix(strings.TrimSpace(text), "{")) {
				if legacy.receipt.Len()+len(text) <= dispatchTranscriptBytes {
					p.receipt(terminalPreview(legacy.receipt.String()+text), false)
				}
			} else {
				p.stream.text(text, true)
			}
		}
		return
	case "assistant", "message_end":
		msg := mapValue(row, "message")
		if kind == "message_end" && msg["role"] != "assistant" {
			return
		}
		text := chatText(msg["content"])
		if legacy.receipt.Len() > 0 {
			p.receipt(terminalReceipt(text), true)
		} else {
			p.stream.end(terminalReceipt(text))
		}
		for _, part := range listValue(msg, "content") {
			block, _ := part.(map[string]any)
			if block["type"] == "tool_use" {
				p.tool(stringValue(block, "id"), stringValue(block, "name"), toolInputText(mapValue(block, "input")), nil, false)
			} else if block["type"] == "thinking" || block["type"] == "redacted_thinking" {
				p.message("thinking", "", "")
			}
		}
		return
	case "user":
		for _, part := range listValue(mapValue(row, "message"), "content") {
			block, _ := part.(map[string]any)
			if block["type"] == "tool_result" {
				p.tool(stringValue(block, "tool_use_id"), "", chatText(block["content"]), nil, block["is_error"] == true)
			}
		}
		return
	case "tool_execution_start", "tool_execution_update", "tool_execution_end":
		call := stringValue(row, "toolCallId")
		if kind == "tool_execution_start" {
			p.tool(call, stringValue(row, "toolName"), toolInputText(mapValue(row, "args")), nil, false)
		} else {
			key := "partialResult"
			if kind == "tool_execution_end" {
				key = "result"
			}
			result := mapValue(row, key)
			p.tool(call, "", chatText(result["content"]), terminalExit(mapValue(result, "details")), row["isError"] == true)
		}
		return
	case "error":
		p.message("error", stringValue(row, "message"), "")
		return
	case "turn.failed":
		p.message("error", stringValue(mapValue(row, "error"), "message"), "")
		return
	case "result", "":
		result := stringValue(row, "result")
		if result == "" && row["type"] == nil {
			return
		} // untyped receipt is handled by the legacy text fallback
		if result != legacy.assistant {
			if legacy.receipt.Len() > 0 {
				p.receipt(terminalReceipt(result), true)
			} else {
				p.stream.end(terminalReceipt(result))
			}
		}
		return
	}
	p.stream.event(row)
}
