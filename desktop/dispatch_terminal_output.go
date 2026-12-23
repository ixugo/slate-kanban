package desktop

import (
	"bytes"
	"context"
	stdjson "encoding/json"
	"encoding/json/v2"
	"io"
	"regexp"
	"strings"
)

// Keep the protocol output for receipt/session parsing, but present only human-facing
// messages and diagnostics in the execution terminal.
type dispatchDiagnosticWriter struct{ entry *dispatchTranscript }

func (w dispatchDiagnosticWriter) Write(p []byte) (int, error) {
	return w.entry.writeBounded(&w.entry.diagnostics, p)
}

type dispatchTerminalOutput struct {
	sink         io.Writer
	pending      []byte
	discard      bool
	diagnostic   bool
	last         string
	plain        bool
	stream       chatStream
	assistant    string
	receipt      strings.Builder
	updates      map[string]string
	presentation *terminalPresentation
}

func terminalDispatchOutput(ctx context.Context, raw io.Writer, diagnostic bool) (io.Writer, func() string) {
	entry, ok := ctx.Value(dispatchTranscriptContextKey{}).(*dispatchTranscript)
	if !ok {
		return raw, func() string { return "" }
	}
	var sink io.Writer = entry
	if entry.run.Phase == "context" && !diagnostic {
		sink = io.Discard
	} else if diagnostic {
		sink = dispatchDiagnosticWriter{entry}
	}
	stream := &dispatchTerminalOutput{sink: sink, diagnostic: diagnostic}
	stream.stream.emit = func(text string) { _, _ = io.WriteString(sink, text) }
	if !diagnostic && entry.run.Phase != "context" {
		stream.presentation = newTerminalPresentation(entry)
	}
	return io.MultiWriter(raw, stream), func() string {
		stream.flush()
		return stream.assistant
	}
}

func (w *dispatchTerminalOutput) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		line, rest, found := bytes.Cut(p, []byte("\n"))
		// JSON events are framed by newlines. Plain CLI output has no such boundary.
		if w.diagnostic && !w.discard && len(w.pending) == 0 && !found && len(line) > 0 {
			w.plain = true
		}
		if !w.diagnostic && !w.discard && !w.plain && len(w.pending) == 0 {
			if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 && trimmed[0] != '{' {
				w.plain = true
			}
		}
		if w.plain {
			if w.diagnostic {
				_, _ = w.sink.Write(line)
				if found {
					_, _ = io.WriteString(w.sink, "\n")
				}
			} else {
				w.stream.text(string(line), true)
				if w.presentation != nil {
					w.presentation.stream.text(string(line), true)
				}
			}
			if found {
				w.stream.end("")
				if w.presentation != nil {
					w.presentation.stream.end("")
				}
				w.plain = false
			}
		} else if !w.discard && len(w.pending)+len(line) <= 1<<20 {
			w.pending = append(w.pending, line...)
		} else {
			w.pending = nil
			w.discard = true
		}
		if !found {
			if len(w.pending) > 0 && w.pending[len(w.pending)-1] == '}' && stdjson.Valid(w.pending) {
				w.flush()
			}
			break
		}
		w.flush()
		p = rest
	}
	return n, nil
}

func (w *dispatchTerminalOutput) flush() {
	line := strings.TrimSpace(string(w.pending))
	w.pending = w.pending[:0]
	w.discard = false
	if line == "" {
		return
	}
	if w.diagnostic {
		if _, rest, ok := strings.Cut(line, "Z ERROR "); ok {
			line = "Error: " + rest
		} else if _, rest, ok := strings.Cut(line, "Z WARN "); ok {
			line = "Warning: " + rest
		}
		if line != w.last {
			_, _ = io.WriteString(w.sink, line+"\n")
			w.last = line
		}
		return
	}
	var row map[string]any
	if json.Unmarshal([]byte(line), &row) != nil {
		w.stream.text(line, false)
		if w.presentation != nil {
			w.presentation.stream.text(line, false)
		}
		return
	}
	if w.presentation != nil {
		w.presentation.event(row, w)
	}
	item := mapValue(row, "item")
	kind := stringValue(item, "type")
	switch stringValue(row, "type") {
	case "item.started":
		if kind == "mcp_tool_call" {
			w.stream.text(strings.Trim(stringValue(item, "server")+"."+stringValue(item, "tool"), "."), false)
			return
		}
	case "item.updated", "item.completed":
		switch kind {
		case "agent_message", "command_execution":
			value := stringValue(item, "text")
			if kind == "command_execution" {
				value = stringValue(item, "aggregated_output")
			}
			if kind == "agent_message" {
				if row["type"] == "item.completed" {
					value = terminalReceipt(value)
				} else {
					value = terminalPreview(value)
				}
			}
			w.progress(stringValue(item, "id"), value, row["type"] == "item.completed")
			return
		case "error":
			w.stream.text(stringValue(item, "message"), false)
			return
		}
	case "tool_execution_update", "tool_execution_end":
		key := "partialResult"
		if row["type"] == "tool_execution_end" {
			key = "result"
		}
		w.progress(stringValue(row, "toolCallId"), chatText(mapValue(row, key)["content"]), key == "result")
		return
	case "stream_event", "message_update":
		delta := mapValue(mapValue(row, "event"), "delta")
		field := "text"
		if row["type"] == "message_update" {
			delta = mapValue(row, "assistantMessageEvent")
			field = "delta"
		}
		if delta["type"] == "text_delta" {
			text := stringValue(delta, field)
			if w.receipt.Len() > 0 || (!w.stream.partial && strings.HasPrefix(strings.TrimSpace(text), "{")) {
				if w.receipt.Len()+len(text) <= dispatchTranscriptBytes {
					w.receipt.WriteString(text)
					w.progress("receipt", terminalPreview(w.receipt.String()), false)
				}
			} else {
				w.stream.text(text, true)
			}
		}
		return
	case "assistant", "message_end":
		msg := mapValue(row, "message")
		if row["type"] == "message_end" && msg["role"] != "assistant" {
			return
		}
		w.assistant = chatText(msg["content"])
		w.finishMessage(w.assistant)
		for _, part := range listValue(msg, "content") {
			block, _ := part.(map[string]any)
			if block["type"] == "tool_use" {
				w.stream.text(toolInputText(mapValue(block, "input")), false)
			}
		}
		return
	case "error":
		w.stream.text(stringValue(row, "message"), false)
		return
	case "turn.failed":
		w.stream.text(stringValue(mapValue(row, "error"), "message"), false)
		return
	case "result", "":
		result := stringValue(row, "result")
		if result == "" && row["type"] == nil {
			result = line
			if w.presentation != nil {
				w.presentation.stream.end(terminalReceipt(result))
			}
		}
		if result != w.assistant {
			w.finishMessage(result)
		}
		return
	}
	w.stream.event(row)
}

func (w *dispatchTerminalOutput) finishMessage(text string) {
	if w.receipt.Len() > 0 {
		w.receipt.Reset()
		w.progress("receipt", terminalReceipt(text), true)
		return
	}
	w.stream.end(terminalReceipt(text))
}

var summaryStart = regexp.MustCompile(`"summary"\s*:\s*"`)

// Project the visible summary from a partial JSON receipt. A split escape
// sequence waits for its next delta. Only the complete receipt drives dispatch.
func terminalPreview(text string) string {
	if !strings.HasPrefix(strings.TrimSpace(text), "{") {
		return text
	}
	loc := summaryStart.FindStringIndex(text)
	if loc == nil {
		return ""
	}
	var value string
	if stdjson.NewDecoder(io.MultiReader(strings.NewReader(text[loc[1]-1:]), strings.NewReader(`"`))).Decode(&value) != nil {
		return ""
	}
	if strings.HasPrefix(value, "[") {
		return ""
	}
	return value
}

// Tool updates carry cumulative text. Append only newly received bytes.
func (w *dispatchTerminalOutput) progress(id, value string, done bool) {
	if !done && value == "" {
		return
	}
	previous := w.updates[id]
	if previous != "" && strings.HasPrefix(value, previous) {
		w.stream.emit(value[len(previous):])
	} else {
		w.stream.text(value, false)
	}
	if done {
		delete(w.updates, id)
	} else if len(w.updates) < 64 && len(value) <= dispatchTranscriptBytes {
		if w.updates == nil {
			w.updates = make(map[string]string)
		}
		w.updates[id] = value
	}
}

func terminalReceipt(text string) string {
	if strings.Contains(text, `"version"`) {
		for _, review := range []bool{false, true} {
			if reply, err := parseStructuredReceipt([]byte(text), review); err == nil {
				return strings.TrimSpace(reply.Summary + "\n\n" + reply.Items)
			}
		}
	}
	if reply, err := parseDispatchReply([]byte(text)); err == nil {
		return strings.TrimSpace(reply.Summary + "\n\n" + reply.Items)
	}
	return text
}
