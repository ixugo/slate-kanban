package desktop

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"io"
	"strings"
)

// Keep the protocol output for receipt/session parsing, but present only human-facing
// messages and diagnostics in the execution terminal.
type dispatchDiagnosticWriter struct{ entry *dispatchTranscript }

func (w dispatchDiagnosticWriter) Write(p []byte) (int, error) {
	return w.entry.writeBounded(&w.entry.diagnostics, p)
}

type dispatchTerminalOutput struct {
	sink       io.Writer
	pending    []byte
	discard    bool
	diagnostic bool
	last       string
}

func terminalDispatchOutput(ctx context.Context, raw io.Writer, diagnostic bool) (io.Writer, func()) {
	entry, ok := ctx.Value(dispatchTranscriptContextKey{}).(*dispatchTranscript)
	if !ok {
		return raw, func() {}
	}
	var sink io.Writer = entry
	if diagnostic {
		sink = dispatchDiagnosticWriter{entry}
	}
	stream := &dispatchTerminalOutput{sink: sink, diagnostic: diagnostic}
	return io.MultiWriter(raw, stream), stream.flush
}

func (w *dispatchTerminalOutput) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		line, rest, found := bytes.Cut(p, []byte("\n"))
		if !w.discard && len(w.pending)+len(line) <= 1<<20 {
			w.pending = append(w.pending, line...)
		} else {
			w.pending = nil
			w.discard = true
		}
		if !found {
			break
		}
		w.flush()
		p = rest
	}
	return n, nil
}

func (w *dispatchTerminalOutput) flush() {
	if !w.discard {
		line := strings.TrimSpace(string(w.pending))
		text := terminalMessage(line, w.diagnostic)
		if text != "" && (!w.diagnostic || text != w.last) {
			_, _ = io.WriteString(w.sink, text+"\n")
			w.last = text
		}
	}
	w.pending = nil
	w.discard = false
}

func terminalMessage(line string, diagnostic bool) string {
	if line == "" {
		return ""
	}
	if diagnostic {
		// Rust tracing logs prefix every retry with a different timestamp.
		if _, rest, ok := strings.Cut(line, "Z ERROR "); ok {
			return "Error: " + rest
		}
		if _, rest, ok := strings.Cut(line, "Z WARN "); ok {
			return "Warning: " + rest
		}
		return line
	}
	var event struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Result  string `json:"result"`
		Item    struct {
			Type    string `json:"type"`
			Text    string `json:"text"`
			Message string `json:"message"`
		} `json:"item"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(line), &event) != nil {
		return line
	}
	switch event.Type {
	case "item.completed":
		switch event.Item.Type {
		case "agent_message":
			return terminalReceipt(event.Item.Text)
		case "error":
			return event.Item.Message
		}
	case "error":
		return event.Message
	case "turn.failed":
		return event.Error.Message
	case "result":
		return terminalReceipt(event.Result)
	case "":
		if event.Result != "" {
			return terminalReceipt(event.Result)
		}
		return terminalReceipt(line)
	}
	return ""
}

func terminalReceipt(text string) string {
	if reply, err := parseDispatchReply([]byte(text)); err == nil {
		// Suppress machine-only context retrieval receipts; they are not AI progress.
		if reply.Outcome == "keywords" || reply.Outcome == "related" {
			return ""
		}
		return strings.TrimSpace(reply.Summary + "\n\n" + reply.Items)
	}
	return text
}
