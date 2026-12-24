package desktop

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
	"uuid"
)

// The app server belongs to this attempt only. Never reuse a shared daemon
// whose permissions or scoped MCP configuration belong to a different client.
func codexChatArgs(dir, taskURL string) []string {
	mcp := "mcp_servers={}"
	if taskURL != "" {
		mcp = fmt.Sprintf(`mcp_servers={slate={url=%q,enabled_tools=["submit_task_batch"],tools={submit_task_batch={approval_mode="approve"}}}}`, taskURL)
	}
	return []string{"-a", "never", "-C", dir, "-c", `sandbox_mode="read-only"`, "-c", mcp, "app-server", "--stdio"}
}

type codexRPC struct {
	stdin    io.WriteCloser
	messages <-chan map[string]any
	next     int
}

func (r *codexRPC) send(v any) error {
	// Native transport must not indefinitely block while writing a bounded request.
	if pipe, ok := r.stdin.(*os.File); ok {
		_ = pipe.SetWriteDeadline(time.Now().Add(5 * time.Second))
		defer pipe.SetWriteDeadline(time.Time{})
	}
	return json.NewEncoder(r.stdin).Encode(v)
}
func (r *codexRPC) request(method string, params any) (int, error) {
	r.next++
	return r.next, r.send(map[string]any{"id": r.next, "method": method, "params": params})
}
func (r *codexRPC) rejectServerRequest(row map[string]any) error {
	// A server request for approval, input or another dynamic action cannot
	// broaden the read-only chat policy. No generic automatic approvals.
	if row["id"] == nil || row["method"] == nil {
		return nil
	}
	return r.send(map[string]any{"id": row["id"], "error": map[string]any{"code": -32601, "message": "Slate chat does not authorize this request"}})
}
func (r *codexRPC) response(ctx context.Context, id int, notification func(map[string]any)) (map[string]any, error) {
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case row, ok := <-r.messages:
			if !ok {
				return nil, errors.New("Codex app-server disconnected before RPC response")
			}
			if row["method"] != nil {
				if err := r.rejectServerRequest(row); err != nil {
					return nil, err
				}
				if notification != nil && row["id"] == nil {
					notification(row)
				}
				continue
			}
			if row["id"] != float64(id) {
				continue
			}
			if row["error"] != nil {
				return nil, fmt.Errorf("Codex app-server RPC rejected: %s", safeChatDetail(stringValue(mapValue(row, "error"), "message"), ""))
			}
			return mapValue(row, "result"), nil
		}
	}
}

// Keep the existing chat renderer and accounting contract, translating only
// the typed app-server events for the exact owned thread/turn.
func codexChatRecord(w io.Writer, event any) { _ = json.NewEncoder(w).Encode(event) }
func codexChatItem(item map[string]any) map[string]any {
	switch stringValue(item, "type") {
	case "agentMessage":
		item["type"] = "agent_message"
	case "commandExecution":
		item["type"] = "command_execution"
		item["aggregated_output"] = item["aggregatedOutput"]
		item["exit_code"] = item["exitCode"]
	case "mcpToolCall":
		item["type"] = "mcp_tool_call"
	}
	return item
}

func runCodexChat(ctx context.Context, exe, dir string, args []string, source *chatHistoryItem, input chatTurn, files []chatAttachment, stdout, stderr io.Writer) (err error) {
	// Cancellation is first a protocol interrupt; only the private process can
	// be terminated after a bounded close. Existing exec dispatch stays unchanged.
	processCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	cmd := exec.CommandContext(processCtx, exe, args...)
	configureDispatchProcess(cmd)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "PATH="+desktopHostPath(exe))
	cmd.Stderr = stderr
	cmd.WaitDelay = 3 * time.Second
	stdin, e := cmd.StdinPipe()
	if e != nil {
		return e
	}
	reader, e := cmd.StdoutPipe()
	if e != nil {
		return e
	}
	if e = cmd.Start(); e != nil {
		return e
	}
	messages := make(chan map[string]any)
	done := make(chan struct{})
	go func() {
		defer close(messages)
		scanner := bufio.NewScanner(reader)
		scanner.Buffer(make([]byte, 64<<10), 8<<20)
		for scanner.Scan() {
			var row map[string]any
			if json.Unmarshal(scanner.Bytes(), &row) != nil {
				continue
			}
			select {
			case messages <- row:
			case <-done:
				// Shutdown: keep draining the private pipe until EOF.
			}
		}
	}()
	defer func() {
		close(done)
		_ = stdin.Close()
		// The stdio host normally exits on EOF. Drain stdout while waiting; after
		// this deadline terminate only our independently spawned process.
		timer := time.AfterFunc(3*time.Second, func() { cancel(); _ = reader.Close() })
		// Wait for the only stdout reader before reaping the private host.
		for range messages {
		}
		waitErr := cmd.Wait()
		timer.Stop()
		if err == nil && waitErr != nil && processCtx.Err() == nil {
			err = waitErr
		}
	}()
	rpc := codexRPC{stdin: stdin, messages: messages}
	id, e := rpc.request("initialize", map[string]any{"clientInfo": map[string]string{"name": "slate-kanban", "title": "Slate Kanban", "version": "1.0.0"}})
	if e != nil {
		return e
	}
	if _, e = rpc.response(ctx, id, nil); e != nil {
		return e
	}
	if e = rpc.send(map[string]any{"method": "initialized"}); e != nil {
		return e
	}
	params := map[string]any{"cwd": dir, "model": input.Profile.Model, "sandbox": "read-only", "approvalPolicy": "never"}
	method := "thread/start"
	if source != nil {
		if _, e = uuid.Parse(source.NativeID); e != nil {
			return e
		}
		method = "thread/resume"
		params["threadId"] = source.NativeID
		params["excludeTurns"] = true
	} else {
		params["threadSource"] = "user"
		params["ephemeral"] = false
	}
	id, e = rpc.request(method, params)
	if e != nil {
		return e
	}
	result, e := rpc.response(ctx, id, nil)
	if e != nil {
		return e
	}
	// Fail closed if the native server did not honor our session boundary.
	sandbox := mapValue(result, "sandbox")
	if sandbox["type"] != "readOnly" || sandbox["networkAccess"] != false || result["approvalPolicy"] != "never" || !sameChatDirectory(stringValue(result, "cwd"), dir) {
		return errors.New("Codex app-server did not confirm the read-only chat policy or working directory")
	}
	thread := mapValue(result, "thread")
	threadID := stringValue(thread, "id")
	if _, e = uuid.Parse(threadID); e != nil || (source != nil && threadID != source.NativeID) {
		return errors.New("Codex app-server returned an invalid or different thread ID")
	}
	codexChatRecord(stdout, map[string]any{"type": "thread.started", "thread_id": threadID})
	// Only the explicitly selected attachments are supplied.
	parts := []any{map[string]any{"type": "text", "text": input.Prompt}}
	for _, f := range files {
		if f.picture {
			parts = append(parts, map[string]any{"type": "localImage", "path": f.path})
		}
	}
	turnParams := map[string]any{"threadId": threadID, "input": parts, "model": input.Profile.Model, "approvalPolicy": "never"}
	if input.Profile.Effort != "" {
		turnParams["effort"] = input.Profile.Effort
	}
	id, e = rpc.request("turn/start", turnParams)
	if e != nil {
		return e
	}
	var early []map[string]any
	size := 0
	result, e = rpc.response(ctx, id, func(row map[string]any) {
		if stringValue(mapValue(row, "params"), "threadId") != threadID {
			return
		}
		raw, _ := json.Marshal(row)
		size += len(raw)
		if size <= 8<<20 && len(early) < 128 {
			early = append(early, row)
		}
	})
	if size > 8<<20 || len(early) >= 128 {
		return errors.New("Codex app-server emitted too many events before turn acknowledgement")
	}
	if e != nil {
		return e
	}
	turnID := stringValue(mapValue(result, "turn"), "id")
	if turnID == "" {
		return errors.New("Codex app-server returned no turn ID")
	}
	codexChatRecord(stdout, map[string]any{"type": "turn.started"})
	var usage map[string]any
	// Deltas are only rendered when the native item declared final-answer
	// phase; unknown phase is rendered at item/completed (never leak reasoning).
	finalItems := map[string]bool{}
	handle := func(row map[string]any) (bool, error) {
		p := mapValue(row, "params")
		if stringValue(p, "threadId") != threadID {
			return false, nil
		}
		method := stringValue(row, "method")
		if method == "turn/completed" {
			turn := mapValue(p, "turn")
			if stringValue(turn, "id") != turnID {
				return false, nil
			}
			if stringValue(turn, "status") != "completed" {
				message := stringValue(mapValue(turn, "error"), "message")

				codexChatRecord(stdout, map[string]any{"type": "turn.failed", "error": map[string]any{"message": message}})
				return true, errors.New("Codex app-server turn " + stringValue(turn, "status"))
			}
			codexChatRecord(stdout, map[string]any{"type": "turn.completed", "usage": usage})
			return true, nil
		}
		if stringValue(p, "turnId") != turnID {
			return false, nil
		}
		switch method {
		case "item/started", "item/completed":
			item := codexChatItem(mapValue(p, "item"))
			// The user item is an echo, not model/tool activity; never emit
			// the prompt or let it conceal a structured pre-execution error.
			if item["type"] == "userMessage" {
				return false, nil
			}
			if method == "item/started" && item["type"] == "agent_message" && item["phase"] == "final_answer" {
				finalItems[stringValue(item, "id")] = true
			}
			codexChatRecord(stdout, map[string]any{"type": strings.ReplaceAll(method, "/", "."), "item": item})
		case "item/agentMessage/delta":
			if finalItems[stringValue(p, "itemId")] {
				codexChatRecord(stdout, map[string]any{"type": "item.agent_delta", "delta": stringValue(p, "delta")})
			}
		case "thread/tokenUsage/updated":
			usage = mapValue(mapValue(p, "tokenUsage"), "last")
		}
		return false, nil
	}
	for _, row := range early {
		if finished, e := handle(row); finished {
			return e
		}
	}
	var stop <-chan time.Time
	stopped := false
	ctxDone := ctx.Done()
	for {
		select {
		case <-ctxDone:
			ctxDone = nil
			stopped = true
			_, _ = rpc.request("turn/interrupt", map[string]string{"threadId": threadID, "turnId": turnID})
			stop = time.After(3 * time.Second)
		case <-stop:
			return ctx.Err()
		case row, ok := <-messages:
			if !ok {
				if stopped {
					return ctx.Err()
				}
				return errors.New("Codex app-server disconnected before turn completion")
			}
			if e = rpc.rejectServerRequest(row); e != nil {
				return e
			}
			if row["id"] != nil {
				continue
			}
			if finished, e := handle(row); finished {
				if stopped || ctx.Err() != nil {
					return ctx.Err()
				}
				return e
			}
		}
	}
}
